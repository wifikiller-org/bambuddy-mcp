package analysis

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"path"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

type ProjectSelection struct {
	Instances []InstanceIdentity `json:"instances,omitempty" jsonschema:"Exact object and zero-based instance IDs from the source file to keep"`
	Plates    []int              `json:"plates,omitempty" jsonschema:"Keep every instance on these exact source plate IDs"`
	Layout    string             `json:"layout,omitempty" jsonschema:"keep_plates (default) keeps plate assignments; single_plate puts the selection on one plate, keeping plate-local positions"`
	Center    bool               `json:"center_on_plate,omitempty" jsonschema:"Translate each resulting plate's selection so its XY bounding box is centred on the bed; Z and rotation stay unchanged"`
}

func (s ProjectSelection) Empty() bool {
	return len(s.Instances) == 0 && len(s.Plates) == 0 && s.Layout == "" && !s.Center
}

type SelectedInstance struct {
	Source      InstanceIdentity `json:"source"`
	Result      InstanceIdentity `json:"result"`
	SourcePlate int              `json:"source_plate_id"`
	ResultPlate int              `json:"result_plate_id"`
	Translation XYZ              `json:"workspace_translation_mm"`
	Dimensions  XYZ              `json:"dimensions_mm"`
	Rotation    *XYZ             `json:"rotation_xyz_degrees"`
	PlateBounds *Bounds3D        `json:"result_plate_bounds_mm"`
}

type SelectionResult struct {
	Layout            string             `json:"layout"`
	Kept              []SelectedInstance `json:"kept_instances"`
	Removed           []InstanceIdentity `json:"removed_instances"`
	RemovedObjects    []int              `json:"removed_objects"`
	RemovedMembers    []string           `json:"removed_members"`
	RemovedReferences []PackageReference `json:"removed_references"`
	SourcePlates      int                `json:"source_plates"`
	ResultPlates      int                `json:"result_plates"`
	Validation        LayoutValidation   `json:"result_geometry"`
	Checks            map[string]string  `json:"checks"`
}

type selectionPlan struct {
	keep    map[int]bool // one-based build item index
	newID   map[InstanceIdentity]InstanceIdentity
	plate   map[InstanceIdentity]int
	delta   map[InstanceIdentity]XYZ
	objects map[int]bool // root objects that keep at least one instance
	primary int
	single  bool
	sources map[int]bool // source plates of the kept instances
}

// SelectProjectInstances creates a project that only contains the selected
// instances. Object and part IDs are kept; instance ordinals of an object are
// renumbered when earlier instances of the same object are removed.
func SelectProjectInstances(data []byte, archive *ProjectArchive, sel ProjectSelection) (*SelectionResult, []byte, error) {
	if archive.Sliced {
		return nil, nil, fmt.Errorf("use an unsliced project")
	}
	layout, err := InspectProjectInstances(data, archive)
	if err != nil {
		return nil, nil, err
	}
	plan, err := planSelection(layout, archive, sel)
	if err != nil {
		return nil, nil, err
	}
	modelBefore, err := ReadModelSettings(data)
	if err != nil {
		return nil, nil, err
	}
	cfg, err := ReadProjectConfig(archive)
	if err != nil {
		return nil, nil, err
	}
	root := strings.TrimPrefix(rootModel, "/")
	rootRaw, err := archive.Read(root)
	if err != nil {
		return nil, nil, err
	}
	updates := map[int]matrix{}
	for _, in := range layout.Instances {
		if d, ok := plan.delta[in.InstanceIdentity]; ok && plan.keep[in.BuildItem] && (d.X != 0 || d.Y != 0) {
			m := in.Transform
			m[9] += d.X / in.unitScale
			m[10] += d.Y / in.unitScale
			updates[in.BuildItem] = m
		}
	}
	if len(updates) > 0 {
		if rootRaw, err = rewriteBuildTransforms(rootRaw, updates); err != nil {
			return nil, nil, err
		}
	}
	removedObjects, orphanMembers, err := orphanedResources(archive, rootRaw, plan.objects)
	if err != nil {
		return nil, nil, err
	}
	if err := checkPositionalObjectFiles(archive, rootRaw, removedObjects); err != nil {
		return nil, nil, err
	}
	if rootRaw, err = removeBuildAndResources(rootRaw, plan.keep, removedObjects); err != nil {
		return nil, nil, err
	}
	settingsRaw, err := archive.Read(ModelSettingsMember)
	if err != nil {
		return nil, nil, err
	}
	settingsRaw, err = rewriteSelectionSettings(settingsRaw, plan, removedObjects)
	if err != nil {
		return nil, nil, err
	}
	replacements := map[string][]byte{root: rootRaw, ModelSettingsMember: settingsRaw}
	if plan.single && len(layout.Plates) > 1 {
		project, err := archive.Read(ProjectSettingsMember)
		if err != nil {
			return nil, nil, err
		}
		if project, err = singlePlateProjectSettings(project, cfg, plan.primary, len(layout.Plates)); err != nil {
			return nil, nil, err
		}
		replacements[ProjectSettingsMember] = project
		if err := checkPerPlateCustomGcode(archive, plan.primary); err != nil {
			return nil, nil, err
		}
	}
	extra := map[string]bool{}
	if plan.single && archive.members[filamentSequenceMember] != nil {
		raw, err := archive.Read(filamentSequenceMember)
		if err != nil {
			return nil, nil, err
		}
		sequence, err := singlePlateFilamentSequence(raw, plan)
		if err != nil {
			return nil, nil, err
		}
		if sequence == nil {
			extra[filamentSequenceMember] = true
		} else if !bytes.Equal(sequence, raw) {
			replacements[filamentSequenceMember] = sequence
		}
	}
	for _, name := range orphanMembers {
		extra[name] = true
	}
	result := &SelectionResult{Layout: "keep_plates", Kept: []SelectedInstance{}, Removed: []InstanceIdentity{}, RemovedObjects: removedObjects,
		RemovedMembers: orphanMembers, RemovedReferences: []PackageReference{}, SourcePlates: len(layout.Plates), Checks: map[string]string{}}
	if plan.single {
		result.Layout = "single_plate"
	}
	edited, err := archive.replaceLayoutRemoving(replacements, extra, &result.RemovedReferences)
	if err != nil {
		return nil, nil, err
	}
	if err = verifySelection(data, archive, edited, layout, modelBefore, plan, result); err != nil {
		return nil, nil, fmt.Errorf("selected project could not be verified: %w", err)
	}
	return result, edited, nil
}

// Bambu Studio stores these per-object side files by the 1-based position of
// the object in the root model (bbs_3mf.cpp, object_id=%d| and <object id>).
// Removing an object shifts every later position, so entries at or after the
// first removed position would attach to the wrong object.
var positionalObjectFiles = []string{"Metadata/layer_heights_profile.txt", "Metadata/layer_config_ranges.xml", "Metadata/brim_ear_points.txt", "Metadata/cut_information.xml"}

var positionalTextEntry = regexp.MustCompile(`^object_id=([0-9]+)\|`)

// positionalObjectIDs returns the 1-based object positions referenced by a
// positional side file. Unreadable files and invalid IDs are errors.
func positionalObjectIDs(name string, raw []byte) ([]int, error) {
	var out []int
	if !strings.HasSuffix(name, ".xml") {
		for line := range bytes.SplitSeq(raw, []byte{'\n'}) {
			text := strings.TrimSpace(string(line))
			if text == "" {
				continue
			}
			match := positionalTextEntry.FindStringSubmatch(text)
			if match == nil {
				return nil, fmt.Errorf("%s has an unrecognised entry", name)
			}
			id, err := parseCanonicalInt(match[1], 1)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			out = append(out, id)
		}
		return out, nil
	}
	d := xml.NewDecoder(bytes.NewReader(raw))
	for {
		token, err := d.Token()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%s is unreadable: %w", name, err)
		}
		if e, ok := token.(xml.StartElement); ok && e.Name.Local == "object" {
			id, err := parseCanonicalInt(attribute(e, "id"), 1)
			if err != nil {
				return nil, fmt.Errorf("%s: object %w", name, err)
			}
			out = append(out, id)
		}
	}
}

func checkPositionalObjectFiles(archive *ProjectArchive, root []byte, removed []int) error {
	if len(removed) == 0 {
		return nil
	}
	var model meshModel
	if err := xml.Unmarshal(root, &model); err != nil {
		return err
	}
	first := 0
	for i, object := range model.Objects {
		if slices.Contains(removed, object.ID) {
			first = i + 1
			break
		}
	}
	for _, name := range positionalObjectFiles {
		if archive.members[name] == nil {
			continue
		}
		raw, err := archive.Read(name)
		if err != nil {
			return err
		}
		positions, err := positionalObjectIDs(name, raw)
		if err != nil {
			return err
		}
		for _, position := range positions {
			if first == 0 || position >= first {
				return fmt.Errorf("%s stores per-object data by object position; removing object(s) %v would reassign it. Keep those objects or remove the variable layer height, height range, brim ear or cut data first", name, removed)
			}
		}
	}
	return nil
}

func planSelection(layout InstanceLayout, archive *ProjectArchive, sel ProjectSelection) (*selectionPlan, error) {
	switch sel.Layout {
	case "", "keep_plates", "single_plate":
	default:
		return nil, fmt.Errorf("layout must be keep_plates or single_plate")
	}
	if len(sel.Instances) == 0 && len(sel.Plates) == 0 {
		return nil, fmt.Errorf("select at least one exact instance or plate")
	}
	if len(sel.Instances) > 1024 || len(sel.Plates) > 64 {
		return nil, fmt.Errorf("selection is too large")
	}
	if len(layout.Plates) == 0 {
		return nil, fmt.Errorf("selection requires explicit Bambu plate metadata")
	}
	plates := map[int]ProjectPlate{}
	for i, plate := range layout.Plates {
		if plate.ID != i+1 {
			return nil, fmt.Errorf("selection requires ordered contiguous Bambu plate IDs")
		}
		plates[plate.ID] = plate
	}
	index := map[InstanceIdentity]ProjectInstance{}
	for _, in := range layout.Instances {
		if in.PlateID == nil {
			return nil, fmt.Errorf("object %d instance %d has no plate assignment", in.ObjectID, in.InstanceID)
		}
		index[in.InstanceIdentity] = in
	}
	selected := map[InstanceIdentity]bool{}
	for _, id := range sel.Instances {
		if _, ok := index[id]; !ok {
			return nil, fmt.Errorf("object %d instance %d does not exist in this source file; read inspect_project_instances for its exact IDs", id.ObjectID, id.InstanceID)
		}
		if selected[id] {
			return nil, fmt.Errorf("object %d instance %d is selected twice", id.ObjectID, id.InstanceID)
		}
		selected[id] = true
	}
	for _, plate := range sel.Plates {
		if _, ok := plates[plate]; !ok {
			return nil, fmt.Errorf("plate %d does not exist in this source file", plate)
		}
		for _, in := range layout.Instances {
			if *in.PlateID == plate {
				selected[in.InstanceIdentity] = true
			}
		}
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("the selected plates contain no instances")
	}
	plan := &selectionPlan{keep: map[int]bool{}, newID: map[InstanceIdentity]InstanceIdentity{}, plate: map[InstanceIdentity]int{},
		delta: map[InstanceIdentity]XYZ{}, objects: map[int]bool{}, sources: map[int]bool{}, single: sel.Layout == "single_plate"}
	ordinals := map[int]int{}
	for _, in := range layout.Instances {
		if !selected[in.InstanceIdentity] {
			continue
		}
		plan.keep[in.BuildItem] = true
		plan.objects[in.ObjectID] = true
		plan.newID[in.InstanceIdentity] = InstanceIdentity{in.ObjectID, ordinals[in.ObjectID]}
		ordinals[in.ObjectID]++
		plan.plate[in.InstanceIdentity] = *in.PlateID
		plan.sources[*in.PlateID] = true
		if plan.primary == 0 || *in.PlateID < plan.primary {
			plan.primary = *in.PlateID
		}
	}
	if len(selected) == len(layout.Instances) && !plan.single && !sel.Center {
		return nil, fmt.Errorf("the selection keeps the whole project unchanged")
	}
	if !plan.single && !sel.Center {
		return plan, nil
	}
	cfg, err := ReadProjectConfig(archive)
	if err != nil {
		return nil, err
	}
	bed, ok := rectangularBed(cfg["printable_area"])
	if !ok {
		return nil, fmt.Errorf("single_plate and centering require a rectangular embedded bed")
	}
	count := len(layout.Plates)
	if plan.single {
		count = 1
	}
	groups := map[int][]ProjectInstance{}
	for id := range plan.newID {
		in := index[id]
		if in.PlatePosition == nil || in.PlateBounds == nil {
			return nil, fmt.Errorf("plate coordinates are unresolved for object %d instance %d", id.ObjectID, id.InstanceID)
		}
		if plates[*in.PlateID].Settings["locked"] == "true" {
			return nil, fmt.Errorf("plate %d is locked", *in.PlateID)
		}
		resultPlate := *in.PlateID
		if plan.single {
			resultPlate = 1
		}
		plan.plate[id] = resultPlate
		from := bambuPlateOrigin(*in.PlateID-1, len(layout.Plates), bed)
		to := bambuPlateOrigin(resultPlate-1, count, bed)
		plan.delta[id] = XYZ{X: to.X - from.X, Y: to.Y - from.Y}
		groups[resultPlate] = append(groups[resultPlate], in)
	}
	if sel.Center {
		for _, members := range groups {
			lo, hi := XYZ{X: math.Inf(1), Y: math.Inf(1)}, XYZ{X: math.Inf(-1), Y: math.Inf(-1)}
			for _, in := range members {
				lo.X, lo.Y = math.Min(lo.X, in.PlateBounds.Min.X), math.Min(lo.Y, in.PlateBounds.Min.Y)
				hi.X, hi.Y = math.Max(hi.X, in.PlateBounds.Max.X), math.Max(hi.Y, in.PlateBounds.Max.Y)
			}
			shift := XYZ{X: (bed.Min.X+bed.Max.X)/2 - (lo.X+hi.X)/2, Y: (bed.Min.Y+bed.Max.Y)/2 - (lo.Y+hi.Y)/2}
			for _, in := range members {
				d := plan.delta[in.InstanceIdentity]
				plan.delta[in.InstanceIdentity] = XYZ{X: d.X + shift.X, Y: d.Y + shift.Y}
			}
		}
	}
	return plan, nil
}

type componentGraphModel struct {
	Objects []struct {
		ID         int        `xml:"id,attr"`
		Components []instance `xml:"components>component"`
	} `xml:"resources>object"`
}

type resourceNode struct {
	member string
	id     int
}

// orphanedResources lists root objects and sub-model members that are no
// longer reachable from the kept build objects. Reachability follows nested
// components across model members, so dependencies of kept objects are kept.
// Members that no original build object referenced are left untouched.
func orphanedResources(archive *ProjectArchive, root []byte, kept map[int]bool) ([]int, []string, error) {
	rootName := strings.TrimPrefix(rootModel, "/")
	graph := map[resourceNode][]resourceNode{}
	var rootObjects []int
	var total uint64
	for name, f := range archive.members {
		if !strings.HasSuffix(strings.ToLower(name), ".model") {
			continue
		}
		raw := root
		if name != rootName {
			total += f.UncompressedSize64
			if f.UncompressedSize64 > 64<<20 || total > 128<<20 {
				return nil, nil, errModelLimit
			}
			r, err := f.Open()
			if err != nil {
				return nil, nil, err
			}
			raw, err = io.ReadAll(io.LimitReader(r, 64<<20+1))
			r.Close()
			if err != nil {
				return nil, nil, err
			}
		}
		var model componentGraphModel
		if err := xml.Unmarshal(raw, &model); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", name, err)
		}
		member := "/" + name
		for _, object := range model.Objects {
			node := resourceNode{member, object.ID}
			graph[node] = []resourceNode{}
			for _, c := range object.Components {
				graph[node] = append(graph[node], resourceNode{componentPath(member, c.Path), c.ID})
			}
			if name == rootName {
				rootObjects = append(rootObjects, object.ID)
			}
		}
	}
	reach := func(start []resourceNode) map[resourceNode]bool {
		seen := map[resourceNode]bool{}
		for len(start) > 0 {
			n := start[len(start)-1]
			start = start[:len(start)-1]
			if seen[n] || len(seen) > 100000 {
				continue
			}
			seen[n] = true
			start = append(start, graph[n]...)
		}
		return seen
	}
	var keptRoots, allRoots []resourceNode
	for _, id := range rootObjects {
		allRoots = append(allRoots, resourceNode{rootModel, id})
		if kept[id] {
			keptRoots = append(keptRoots, resourceNode{rootModel, id})
		}
	}
	keptReach, allReach := reach(keptRoots), reach(allRoots)
	var objects []int
	for _, id := range rootObjects {
		if !keptReach[resourceNode{rootModel, id}] {
			objects = append(objects, id)
		}
	}
	keptMembers := map[string]bool{}
	for n := range keptReach {
		keptMembers[n.member] = true
	}
	removable := map[string]bool{}
	for n := range allReach {
		name := strings.TrimPrefix(n.member, "/")
		if !keptMembers[n.member] && name != rootName && archive.members[name] != nil {
			removable[name] = true
		}
	}
	members := make([]string, 0, len(removable))
	for name := range removable {
		members = append(members, name)
	}
	sort.Ints(objects)
	sort.Strings(members)
	return objects, members, nil
}

func removeBuildAndResources(raw []byte, keep map[int]bool, objects []int) ([]byte, error) {
	drop := map[string]bool{}
	for _, id := range objects {
		drop[strconv.Itoa(id)] = true
	}
	item := 0
	out, _, err := filterLayoutXML(raw, func(stack []xml.Name, elem xml.StartElement) bool {
		if len(stack) != 2 || stack[0].Local != "model" || elem.Name.Space != stack[0].Space || stack[1].Space != stack[0].Space {
			return false
		}
		switch {
		case stack[1].Local == "build" && elem.Name.Local == "item":
			item++
			return !keep[item]
		case stack[1].Local == "resources" && elem.Name.Local == "object":
			return drop[attribute(elem, "id")]
		}
		return false
	})
	return out, err
}

type settingsInstance struct {
	span       xmlSpan
	openEnd    int
	identity   InstanceIdentity
	ordinal    xmlSpan // value of instance_id metadata
	namespaces []byte
}

type settingsPlate struct {
	element   xmlSpan
	closeAt   int
	id        int
	idValue   xmlSpan
	instances []settingsInstance
}

// Bambu Studio writes instance-scoped assemble items (object_id,
// instance_id) and volume-scoped ones (object_id, volume_id).
type settingsAssembleItem struct {
	span     xmlSpan
	identity InstanceIdentity
	ordinal  xmlSpan
	volume   bool
}

func scanSelectionSettings(raw []byte) (map[string]xmlSpan, []settingsPlate, []settingsAssembleItem, error) {
	d := xml.NewDecoder(bytes.NewReader(raw))
	type element struct {
		start, openEnd int
		xml.StartElement
		values map[string]string
		spans  map[string]xmlSpan
	}
	var stack []element
	objects := map[string]xmlSpan{}
	var plates []settingsPlate
	var assemble []settingsAssembleItem
	valueSpan := func(start, end int, key string) (xmlSpan, error) {
		a, b, err := layoutAttributeRange(raw[start:end], key)
		if err != nil || a < 0 {
			return xmlSpan{}, fmt.Errorf("missing %s attribute", key)
		}
		return xmlSpan{start + a, start + b}, nil
	}
	for {
		start := int(d.InputOffset())
		token, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, nil, err
		}
		end := int(d.InputOffset())
		switch e := token.(type) {
		case xml.StartElement:
			if len(stack) >= 64 {
				return nil, nil, nil, fmt.Errorf("model settings nesting limit exceeded")
			}
			stack = append(stack, element{start: start, openEnd: end, StartElement: e, values: map[string]string{}, spans: map[string]xmlSpan{}})
			if len(stack) == 2 && e.Name == (xml.Name{Local: "plate"}) {
				plates = append(plates, settingsPlate{element: xmlSpan{start, 0}})
			}
			if len(stack) == 3 && stack[1].Name == (xml.Name{Local: "assemble"}) && e.Name == (xml.Name{Local: "assemble_item"}) {
				object, e1 := parseCanonicalInt(attribute(e, "object_id"), 1)
				instanceAttr, volumeAttr := attribute(e, "instance_id"), attribute(e, "volume_id")
				if e1 == nil && instanceAttr == "" && volumeAttr != "" {
					if _, err := parseCanonicalInt(volumeAttr, 0); err != nil {
						return nil, nil, nil, fmt.Errorf("invalid volume assemble item")
					}
					assemble = append(assemble, settingsAssembleItem{span: xmlSpan{start, 0}, identity: InstanceIdentity{ObjectID: object}, volume: true})
					break
				}
				ordinal, e2 := parseCanonicalInt(instanceAttr, 0)
				span, e3 := valueSpan(start, end, "instance_id")
				if e1 != nil || e2 != nil || e3 != nil || volumeAttr != "" {
					return nil, nil, nil, fmt.Errorf("invalid assemble item")
				}
				assemble = append(assemble, settingsAssembleItem{span: xmlSpan{start, 0}, identity: InstanceIdentity{object, ordinal}, ordinal: span})
			}
			if e.Name == (xml.Name{Local: "metadata"}) && len(stack) >= 2 {
				parent := &stack[len(stack)-2]
				key := attribute(e, "key")
				if _, dup := parent.values[key]; dup && (parent.Name.Local == "model_instance" || key == "plater_id") {
					return nil, nil, nil, fmt.Errorf("duplicate %s metadata", key)
				}
				parent.values[key] = attribute(e, "value")
				if key == "instance_id" || key == "plater_id" {
					span, err := valueSpan(start, end, "value")
					if err != nil {
						return nil, nil, nil, err
					}
					parent.spans[key] = span
				}
			}
		case xml.EndElement:
			closing := stack[len(stack)-1]
			switch {
			case len(stack) == 2 && e.Name == (xml.Name{Local: "object"}):
				id := attribute(closing.StartElement, "id")
				if _, dup := objects[id]; dup {
					return nil, nil, nil, fmt.Errorf("duplicate model settings object %s", id)
				}
				objects[id] = xmlSpan{closing.start, end}
			case len(stack) == 2 && e.Name == (xml.Name{Local: "plate"}):
				if start == closing.openEnd && end == closing.openEnd {
					return nil, nil, nil, fmt.Errorf("self-closing plate structure unsupported")
				}
				id, err := parseCanonicalInt(closing.values["plater_id"], 1)
				if err != nil {
					return nil, nil, nil, err
				}
				p := &plates[len(plates)-1]
				p.element.end, p.closeAt, p.id, p.idValue = end, start, id, closing.spans["plater_id"]
			case len(stack) == 3 && stack[1].Name == (xml.Name{Local: "plate"}) && e.Name == (xml.Name{Local: "model_instance"}):
				object, e1 := parseCanonicalInt(closing.values["object_id"], 1)
				ordinal, e2 := parseCanonicalInt(closing.values["instance_id"], 0)
				if e1 != nil || e2 != nil {
					return nil, nil, nil, fmt.Errorf("unresolved instance in plate")
				}
				namespaces, err := instanceNamespaces(stack[0].Attr, stack[1].Attr, closing.Attr)
				if err != nil {
					return nil, nil, nil, err
				}
				p := &plates[len(plates)-1]
				p.instances = append(p.instances, settingsInstance{xmlSpan{closing.start, end}, closing.openEnd, InstanceIdentity{object, ordinal}, closing.spans["instance_id"], namespaces})
			case len(stack) == 3 && stack[1].Name == (xml.Name{Local: "assemble"}) && e.Name == (xml.Name{Local: "assemble_item"}):
				assemble[len(assemble)-1].span.end = end
			}
			stack = stack[:len(stack)-1]
		}
	}
	return objects, plates, assemble, nil
}

func rewriteSelectionSettings(raw []byte, plan *selectionPlan, removedObjects []int) ([]byte, error) {
	objects, plates, assemble, err := scanSelectionSettings(raw)
	if err != nil {
		return nil, err
	}
	var edits []layoutEdit
	for _, id := range removedObjects {
		if span, ok := objects[strconv.Itoa(id)]; ok {
			edits = append(edits, layoutEdit{span, nil})
		}
	}
	instanceText := func(in settingsInstance, id InstanceIdentity, pin bool) []byte {
		at := in.openEnd - 1
		if raw[at-1] == '/' {
			at--
		}
		var parts [][]byte
		if pin {
			parts = append(parts, raw[in.span.start:at], in.namespaces, raw[at:in.ordinal.start])
		} else {
			parts = append(parts, raw[in.span.start:in.ordinal.start])
		}
		parts = append(parts, []byte(strconv.Itoa(id.InstanceID)), raw[in.ordinal.end:in.span.end])
		return bytes.Join(parts, nil)
	}
	found := map[InstanceIdentity]bool{}
	var moved [][]byte
	for _, plate := range plates {
		keepPlate := !plan.single || plate.id == plan.primary
		if !keepPlate {
			edits = append(edits, layoutEdit{plate.element, nil})
		}
		if plan.single && plate.id == plan.primary && plate.id != 1 {
			edits = append(edits, layoutEdit{plate.idValue, []byte("1")})
		}
		for _, in := range plate.instances {
			id, kept := plan.newID[in.identity]
			if found[in.identity] {
				return nil, fmt.Errorf("duplicate plate assignment for object %d instance %d", in.identity.ObjectID, in.identity.InstanceID)
			}
			found[in.identity] = true
			switch {
			case !kept:
				if keepPlate {
					edits = append(edits, layoutEdit{in.span, nil})
				}
			case !keepPlate:
				moved = append(moved, instanceText(in, id, true))
			case id != in.identity:
				edits = append(edits, layoutEdit{in.ordinal, []byte(strconv.Itoa(id.InstanceID))})
			}
		}
	}
	for identity := range plan.newID {
		if !found[identity] {
			return nil, fmt.Errorf("object %d instance %d has no plate entry", identity.ObjectID, identity.InstanceID)
		}
	}
	if len(moved) > 0 {
		for _, plate := range plates {
			if plate.id == plan.primary {
				edits = append(edits, layoutEdit{xmlSpan{plate.closeAt, plate.closeAt}, bytes.Join(moved, nil)})
			}
		}
	}
	removed := map[int]bool{}
	for _, id := range removedObjects {
		removed[id] = true
	}
	for _, item := range assemble {
		if item.volume {
			if removed[item.identity.ObjectID] {
				edits = append(edits, layoutEdit{item.span, nil})
			}
			continue
		}
		id, kept := plan.newID[item.identity]
		switch {
		case !kept:
			edits = append(edits, layoutEdit{item.span, nil})
		case id != item.identity:
			edits = append(edits, layoutEdit{item.ordinal, []byte(strconv.Itoa(id.InstanceID))})
		}
	}
	return applyLayoutEdits(raw, edits)
}

// Per-plate arrays (one entry per plate) keep the primary plate's entry. All
// other bytes of the settings file are preserved.
func singlePlateProjectSettings(raw []byte, cfg map[string]json.RawMessage, primary, plates int) ([]byte, error) {
	replace := map[string][]byte{}
	for _, key := range []string{"wipe_tower_x", "wipe_tower_y"} {
		var values []json.RawMessage
		if cfg[key] == nil {
			continue
		}
		if json.Unmarshal(cfg[key], &values) != nil {
			return nil, fmt.Errorf("unsupported %s representation", key)
		}
		if len(values) != plates {
			continue
		}
		encoded, err := json.Marshal([]json.RawMessage{values[primary-1]})
		if err != nil {
			return nil, err
		}
		replace[key] = encoded
	}
	return replaceTopLevelJSON(raw, replace)
}

// replaceTopLevelJSON substitutes values of top-level keys in place.
func replaceTopLevelJSON(raw []byte, replace map[string][]byte) ([]byte, error) {
	if len(replace) == 0 {
		return raw, nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, fmt.Errorf("invalid project settings object")
	}
	var edits []layoutEdit
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return nil, err
		}
		key, _ := t.(string)
		start := int(d.InputOffset())
		var value json.RawMessage
		if err = d.Decode(&value); err != nil {
			return nil, err
		}
		end := int(d.InputOffset())
		if data, ok := replace[key]; ok {
			at := bytes.Index(raw[start:end], value)
			if at < 0 {
				return nil, fmt.Errorf("could not locate %s", key)
			}
			edits = append(edits, layoutEdit{xmlSpan{start + at, start + at + len(value)}, data})
		}
	}
	if len(edits) != len(replace) {
		return nil, fmt.Errorf("could not locate all project settings")
	}
	return applyLayoutEdits(raw, edits)
}

const filamentSequenceMember = "Metadata/filament_sequence.json"

// singlePlateFilamentSequence keeps the primary plate's filament and nozzle
// sequence as plate_1. Bambu Studio keys this file by plate_N. Selected plates
// with different sequences cannot share one plate. A nil result removes the
// member because no entry remains.
func singlePlateFilamentSequence(raw []byte, plan *selectionPlan) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("unreadable %s: %w", filamentSequenceMember, err)
	}
	key := func(plate int) string { return fmt.Sprintf("plate_%d", plate) }
	primary, ok := doc[key(plan.primary)]
	var want any
	if ok {
		if err := json.Unmarshal(primary, &want); err != nil {
			return nil, err
		}
	}
	for plate := range plan.sources {
		raw, present := doc[key(plate)]
		var got any
		if present {
			if err := json.Unmarshal(raw, &got); err != nil {
				return nil, err
			}
		}
		if present != ok || !reflect.DeepEqual(got, want) {
			return nil, fmt.Errorf("selected plates %d and %d have different filament or nozzle sequences in %s; use keep_plates", plan.primary, plate, filamentSequenceMember)
		}
	}
	if !ok {
		if len(doc) == 0 {
			return raw, nil
		}
		return nil, nil
	}
	return json.Marshal(map[string]json.RawMessage{"plate_1": primary})
}

func checkPerPlateCustomGcode(archive *ProjectArchive, primary int) error {
	const name = "Metadata/custom_gcode_per_layer.xml"
	if archive.members[name] == nil {
		return nil
	}
	raw, err := archive.Read(name)
	if err != nil {
		return err
	}
	var doc struct {
		Plates []struct {
			Info []struct {
				ID string `xml:"id,attr"`
			} `xml:"plate_info"`
			Layers []struct{} `xml:"layer"`
		} `xml:"plate"`
	}
	if err = xml.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("unreadable per-layer custom G-code: %w", err)
	}
	for _, plate := range doc.Plates {
		if len(plate.Layers) == 0 {
			continue
		}
		if len(plate.Info) != 1 || plate.Info[0].ID != "1" || primary != 1 {
			return fmt.Errorf("per-layer custom G-code is stored for plate %v; single_plate would reassign it, use keep_plates", plate.Info)
		}
	}
	return nil
}

func (p *ProjectArchive) replaceLayoutRemoving(replacements map[string][]byte, extra map[string]bool, log *[]PackageReference) ([]byte, error) {
	remove := map[string]bool{}
	for name := range p.members {
		if bambuPlatePreview.MatchString(name) || extra[name] {
			remove[name] = true
		}
	}
	return p.rewritePackage(replacements, remove, func(key, target string) bool {
		if !previewMetadataKey(key) {
			return false
		}
		if p.members[target] != nil && strings.HasPrefix(target, "Metadata/") && (strings.EqualFold(path.Ext(target), ".png") || bambuPlatePreview.MatchString(target)) {
			remove[target] = true
		}
		return true
	}, log, false)
}

func verifySelection(source []byte, archive *ProjectArchive, edited []byte, before InstanceLayout, modelBefore ModelSettings, plan *selectionPlan, out *SelectionResult) error {
	q, err := OpenProjectArchive(edited)
	if err != nil {
		return err
	}
	if q.Sliced {
		return fmt.Errorf("slicing artifacts present")
	}
	if err = q.Verify(); err != nil {
		return err
	}
	after, err := InspectProjectInstances(edited, q)
	if err != nil {
		return err
	}
	if len(after.Instances) != len(plan.newID) {
		return fmt.Errorf("result has %d instances, expected %d", len(after.Instances), len(plan.newID))
	}
	out.ResultPlates = len(after.Plates)
	if plan.single && len(after.Plates) != 1 || !plan.single && len(after.Plates) != len(before.Plates) {
		return fmt.Errorf("unexpected plate count %d", len(after.Plates))
	}
	resultIndex := map[InstanceIdentity]ProjectInstance{}
	for _, in := range after.Instances {
		resultIndex[in.InstanceIdentity] = in
	}
	for _, in := range before.Instances {
		id, kept := plan.newID[in.InstanceIdentity]
		if !kept {
			out.Removed = append(out.Removed, in.InstanceIdentity)
			continue
		}
		got, ok := resultIndex[id]
		if !ok || got.PlateID == nil || *got.PlateID != plan.plate[in.InstanceIdentity] {
			return fmt.Errorf("object %d instance %d is missing or on the wrong plate", in.ObjectID, in.InstanceID)
		}
		want := in.Transform
		d := plan.delta[in.InstanceIdentity]
		want[9] += d.X / in.unitScale
		want[10] += d.Y / in.unitScale
		for i := range want {
			if math.Abs(want[i]-got.Transform[i]) > 1e-9*math.Max(1, math.Abs(want[i])) {
				return fmt.Errorf("object %d instance %d transform differs", in.ObjectID, in.InstanceID)
			}
		}
		if !closeXYZ(in.Dimensions, got.Dimensions) {
			return fmt.Errorf("object %d instance %d dimensions differ", in.ObjectID, in.InstanceID)
		}
		if in.PlateBounds != nil && got.PlateBounds != nil && len(plan.delta) == 0 &&
			(!closeXYZ(in.PlateBounds.Min, got.PlateBounds.Min) || !closeXYZ(in.PlateBounds.Max, got.PlateBounds.Max)) {
			return fmt.Errorf("object %d instance %d plate position differs", in.ObjectID, in.InstanceID)
		}
		out.Kept = append(out.Kept, SelectedInstance{Source: in.InstanceIdentity, Result: id, SourcePlate: *in.PlateID, ResultPlate: *got.PlateID,
			Translation: d, Dimensions: got.Dimensions, Rotation: got.Rotation, PlateBounds: got.PlateBounds})
	}
	modelAfter, err := ReadModelSettings(edited)
	if err != nil {
		return err
	}
	keptObjects := map[string]ModelObject{}
	for _, object := range modelAfter.Objects {
		keptObjects[object.ID] = object
	}
	for _, object := range modelBefore.Objects {
		id, _ := strconv.Atoi(object.ID)
		got, ok := keptObjects[object.ID]
		if plan.objects[id] != ok {
			return fmt.Errorf("object %s settings were not kept or removed as planned", object.ID)
		}
		if ok && !sameModelObject(object, got) {
			return fmt.Errorf("object %s parts or overrides changed", object.ID)
		}
	}
	if len(modelAfter.Objects) != len(plan.objects) {
		return fmt.Errorf("unexpected model settings objects")
	}
	for name, f := range archive.members {
		g := q.members[name]
		if g == nil || !strings.HasSuffix(strings.ToLower(name), ".model") || name == strings.TrimPrefix(rootModel, "/") {
			continue
		}
		if f.CRC32 != g.CRC32 || f.UncompressedSize64 != g.UncompressedSize64 {
			return fmt.Errorf("mesh member %s changed", name)
		}
	}
	validation, err := ValidateProjectLayout(after, q, 0)
	if err != nil {
		return err
	}
	if len(plan.delta) != 0 && validation.PairCoverage != "complete" {
		return fmt.Errorf("moved instances cannot be checked for overlaps (%s); select fewer instances or use keep_plates without centering", validation.PairCoverage)
	}
	for _, pair := range validation.Nearby {
		if pair.Overlap3D && !overlappedBefore(before, sourceOf(plan, pair.First), sourceOf(plan, pair.Second)) {
			return fmt.Errorf("selected instances %v and %v would overlap on plate %d", sourceOf(plan, pair.First), sourceOf(plan, pair.Second), pair.PlateID)
		}
	}
	out.Validation = validation
	out.Checks["mesh_members"] = "byte_identical"
	out.Checks["object_parts_overrides_and_paint"] = "identical_for_kept_objects"
	out.Checks["kept_instances"] = "exact_ids_plates_and_transforms_verified"
	out.Checks["orientation"] = "unchanged"
	if len(plan.delta) == 0 {
		out.Checks["plate_positions"] = "unchanged"
	} else {
		out.Checks["plate_positions"] = "translated_as_reported"
	}
	return nil
}

func sourceOf(plan *selectionPlan, result InstanceIdentity) InstanceIdentity {
	for source, id := range plan.newID {
		if id == result {
			return source
		}
	}
	return result
}

func overlappedBefore(layout InstanceLayout, a, b InstanceIdentity) bool {
	var x, y *ProjectInstance
	for i := range layout.Instances {
		switch layout.Instances[i].InstanceIdentity {
		case a:
			x = &layout.Instances[i]
		case b:
			y = &layout.Instances[i]
		}
	}
	if x == nil || y == nil || x.PlateID == nil || y.PlateID == nil || *x.PlateID != *y.PlateID {
		return false
	}
	p, q := x.Bounds, y.Bounds
	return p.Min.X < q.Max.X && q.Min.X < p.Max.X && p.Min.Y < q.Max.Y && q.Min.Y < p.Max.Y && p.Min.Z < q.Max.Z && q.Min.Z < p.Max.Z
}

func sameModelObject(a, b ModelObject) bool {
	if len(a.Parts) != len(b.Parts) || len(a.Settings) != len(b.Settings) {
		return false
	}
	for k, v := range a.Settings {
		if b.Settings[k] != v {
			return false
		}
	}
	for i := range a.Parts {
		x, y := a.Parts[i], b.Parts[i]
		if x.ID != y.ID || x.UUID != y.UUID || x.Subtype != y.Subtype || len(x.Settings) != len(y.Settings) {
			return false
		}
		for k, v := range x.Settings {
			if y.Settings[k] != v {
				return false
			}
		}
	}
	return true
}
