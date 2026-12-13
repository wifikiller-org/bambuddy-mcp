package analysis

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

const MaxMergeSources = 8

type MergeSelection struct {
	Plates    []int              `json:"plates,omitempty" jsonschema:"Exact one-based source plate IDs; union with objects and instances"`
	Objects   []int              `json:"objects,omitempty" jsonschema:"Exact source object IDs; selects all their instances"`
	Instances []InstanceIdentity `json:"instances,omitempty" jsonschema:"Exact source object and zero-based instance IDs"`
}

type MergePlateAssignment struct {
	Source      int     `json:"source" jsonschema:"One-based source index"`
	SourcePlate int     `json:"source_plate_id"`
	Target      int     `json:"target_plate_id" jsonschema:"One-based destination plate ID; sharing an ID explicitly combines plates"`
	Name        *string `json:"name,omitempty" jsonschema:"Optional target name, including empty to clear"`
}

type MergeInput struct {
	Data      []byte
	Selection MergeSelection
}

type MergeInstance struct {
	Source           InstanceIdentity `json:"source"`
	Result           InstanceIdentity `json:"result"`
	SourcePlate      int              `json:"source_plate_id"`
	ResultPlate      int              `json:"result_plate_id"`
	ResultIdentifyID int              `json:"result_identify_id"`
}

type MergeSourcePlan struct {
	Plates                []MergePlate       `json:"plates"`
	Instances             []MergeInstance    `json:"instances"`
	Resources             []MergeResource    `json:"resources"`
	Parts                 []MergePart        `json:"parts"`
	Filaments             []int              `json:"filaments_to_result_positions"`
	FilamentCompatibility string             `json:"filament_compatibility"`
	Reconstruction        *Reconstruction    `json:"reconstruction"`
	RetainedMembers       []string           `json:"retained_or_remapped_members"`
	RemovedMembers        []RemovedMember    `json:"removed_members"`
	RemovedReferences     []PackageReference `json:"removed_references"`
	ExcludedPositions     map[string][]int   `json:"excluded_object_positions,omitempty"`
}

type MergePlate struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type MergePlan struct {
	Sources           []MergeSourcePlan        `json:"sources"`
	Plates            []MergePlate             `json:"target_plates"`
	IdenticalSettings []string                 `json:"identical_global_settings"`
	Resolutions       []MergeSettingResolution `json:"explicit_uniform_process_resolutions"`
	Conflicts         []MergeConflict          `json:"conflicts"`
	Geometry          *LayoutValidation        `json:"geometry,omitempty"`
	SlicePreflight    string                   `json:"slice_preflight"`
	Blocker           string                   `json:"blocker,omitempty"`
	Warnings          []string                 `json:"warnings"`
}

type mergeSource struct {
	archive   *ProjectArchive
	layout    InstanceLayout
	cfg       map[string]json.RawMessage
	keep      map[int]bool
	objects   map[int]bool
	plates    map[int]int
	instances map[InstanceIdentity]MergeInstance
	filaments []int
}

type mergePlateKey struct{ source, plate int }

func selectMergeSource(s *mergeSource, sel MergeSelection) error {
	s.keep, s.objects, s.plates = map[int]bool{}, map[int]bool{}, map[int]int{}
	picked := map[int]bool{}
	plateSelection := map[int]bool{}
	for _, id := range sel.Plates {
		if id < 1 || id > len(s.layout.Plates) || plateSelection[id] {
			return fmt.Errorf("invalid or duplicate plate ID %d", id)
		}
		plateSelection[id] = true
		s.plates[id] = 0
	}
	objects, objectSeen := map[int]bool{}, map[int]bool{}
	for _, id := range sel.Objects {
		if objects[id] || id < 1 {
			return fmt.Errorf("invalid or duplicate object ID %d", id)
		}
		objects[id] = true
	}
	instances, instanceSeen := map[InstanceIdentity]bool{}, map[InstanceIdentity]bool{}
	for _, id := range sel.Instances {
		if instances[id] || id.ObjectID < 1 || id.InstanceID < 0 {
			return fmt.Errorf("invalid or duplicate instance %+v", id)
		}
		instances[id] = true
	}
	all := len(sel.Plates)+len(sel.Objects)+len(sel.Instances) == 0
	for i, p := range s.layout.Plates {
		if p.ID != i+1 || p.Origin == nil {
			return fmt.Errorf("merge requires ordered contiguous plates with known origins")
		}
		if all {
			s.plates[p.ID] = 0
		}
	}
	for _, in := range s.layout.Instances {
		if in.PlateID == nil || in.PlatePosition == nil || in.PlateBounds == nil {
			return fmt.Errorf("could not resolve coordinates for build item %d", in.BuildItem)
		}
		objectSeen[in.ObjectID] = true
		instanceSeen[in.InstanceIdentity] = true
		if all || plateSelection[*in.PlateID] || objects[in.ObjectID] || instances[in.InstanceIdentity] {
			picked[in.BuildItem] = true
			s.objects[in.ObjectID] = true
			s.plates[*in.PlateID] = 0
		}
	}
	for id := range objects {
		if !objectSeen[id] {
			return fmt.Errorf("unknown selected object %d", id)
		}
	}
	for id := range instances {
		if !instanceSeen[id] {
			return fmt.Errorf("unknown selected instance %+v", id)
		}
	}
	if len(picked) == 0 {
		return fmt.Errorf("source selection has no instances")
	}
	s.keep = picked
	return nil
}

func assignMergePlates(sources []mergeSource, requested []MergePlateAssignment, plan *MergePlan) (map[int]MergePlate, map[int]int, error) {
	explicit := map[mergePlateKey]MergePlateAssignment{}
	names := map[int]string{}
	used := map[int]int{}
	for _, r := range requested {
		k := mergePlateKey{r.Source, r.SourcePlate}
		if r.Source < 1 || r.Source > len(sources) || r.Target < 1 || r.Target > 64 || explicit[k].Target != 0 {
			return nil, nil, fmt.Errorf("invalid or duplicate target plate assignment %+v", r)
		}
		if _, ok := sources[r.Source-1].plates[r.SourcePlate]; !ok {
			return nil, nil, fmt.Errorf("assignment refers to unselected source %d plate %d", r.Source, r.SourcePlate)
		}
		if r.Name != nil {
			if old, ok := names[r.Target]; ok && old != *r.Name || len(*r.Name) > 128 || strings.ContainsAny(*r.Name, "\x00\r\n") {
				return nil, nil, fmt.Errorf("invalid or conflicting name for target plate %d", r.Target)
			}
			names[r.Target] = *r.Name
		}
		explicit[k] = r
		used[r.Target]++
	}
	targets := map[int]MergePlate{}
	next := 1
	for i := range sources {
		s := &sources[i]
		for _, p := range s.layout.Plates {
			if _, ok := s.plates[p.ID]; !ok {
				continue
			}
			id := explicit[mergePlateKey{i + 1, p.ID}].Target
			if id == 0 {
				for used[next] != 0 {
					next++
				}
				id = next
				used[id] = 1
			}
			if id > 64 {
				return nil, nil, fmt.Errorf("merge supports at most 64 result plates")
			}
			name, ok := names[id]
			if !ok {
				name = p.Name
				if prev, exists := targets[id]; exists && prev.Name != name {
					return nil, nil, fmt.Errorf("provide an explicit name to combine differently named plates on target %d", id)
				}
			}
			targets[id] = MergePlate{id, name}
			s.plates[p.ID] = id
			plan.Sources[i].Plates = append(plan.Sources[i].Plates, MergePlate{p.ID, p.Name})
		}
	}
	for i := 1; i <= len(targets); i++ {
		p, ok := targets[i]
		if !ok {
			return nil, nil, fmt.Errorf("target plate IDs must be contiguous from 1")
		}
		plan.Plates = append(plan.Plates, p)
	}
	return targets, used, nil
}

func sourceMergePlan(input MergeInput) (mergeSource, *Reconstruction, error) {
	reconstruction, editable, err := ReconstructProject(input.Data)
	if err != nil {
		return mergeSource{}, nil, err
	}
	p, err := OpenProjectArchive(editable)
	if err != nil {
		return mergeSource{}, nil, err
	}
	layout, err := InspectProjectInstances(editable, p)
	if err != nil {
		return mergeSource{}, nil, err
	}
	cfg, err := ReadProjectConfig(p)
	if err != nil {
		return mergeSource{}, nil, err
	}
	s := mergeSource{archive: p, layout: layout, cfg: cfg}
	return s, reconstruction, selectMergeSource(&s, input.Selection)
}

// BuildMergedProject returns a blocked plan (and no bytes) for an identified
// incompatibility. It never edits an input or invokes a slicer.
func BuildMergedProject(inputs []MergeInput, assignments []MergePlateAssignment, resolutions []MergeSettingResolution) (*MergePlan, []byte, error) {
	if len(inputs) < 2 || len(inputs) > MaxMergeSources {
		return nil, nil, fmt.Errorf("merge requires 2–%d sources", MaxMergeSources)
	}
	plan := &MergePlan{Sources: make([]MergeSourcePlan, len(inputs)), SlicePreflight: "not_run", Warnings: []string{
		"Bounds and package preflight do not prove equal toolpaths, support, brim, layer count, consumption or time.",
		"No global differences are automatically localized to objects or parts; effective inheritance at that scope is not proven.",
	}}
	blocked := func(err error) (*MergePlan, []byte, error) {
		plan.Blocker = err.Error()
		return plan, nil, nil
	}
	var expanded uint64
	var total int64
	sources := make([]mergeSource, len(inputs))
	cfgs := make([]map[string]json.RawMessage, len(inputs))
	for i, in := range inputs {
		total += int64(len(in.Data))
		if total > ArchiveLimit() {
			return blocked(fmt.Errorf("combined compressed sources exceed the 3MF archive limit"))
		}
		src, reconstruction, err := sourceMergePlan(in)
		if err != nil {
			return blocked(fmt.Errorf("source %d: %w", i+1, err))
		}
		for _, member := range src.archive.members {
			expanded += member.UncompressedSize64
		}
		if err := checkMergeExpanded(expanded); err != nil {
			return blocked(err)
		}
		sources[i], cfgs[i] = src, src.cfg
		plan.Sources[i].Reconstruction = reconstruction
	}
	targets, occupancy, err := assignMergePlates(sources, assignments, plan)
	if err != nil {
		return blocked(err)
	}
	cfg, err := mergeConfigs(cfgs, plan, resolutions)
	if err != nil {
		return blocked(err)
	}
	if len(plan.Conflicts) > 0 {
		return blocked(fmt.Errorf("embedded project settings are incompatible"))
	}
	return composeVerifiedMerge(plan, sources, targets, occupancy, cfg, false)
}

// composeVerifiedMerge builds and verifies the result package; it is shared by
// merges and reconstructions, with a reconstruction-only lower Z check.
func composeVerifiedMerge(plan *MergePlan, sources []mergeSource, targets map[int]MergePlate, occupancy map[int]int, cfg map[string]json.RawMessage, reconstruct bool) (*MergePlan, []byte, error) {
	blocked := func(err error) (*MergePlan, []byte, error) {
		plan.Blocker = err.Error()
		return plan, nil, nil
	}
	bed, ok := rectangularBed(cfg["printable_area"])
	height, heightKnown := positiveConfigNumber(cfg["printable_height"])
	if !ok || !heightKnown {
		return blocked(fmt.Errorf("merge requires a supported rectangular printable area and known build height"))
	}
	for i := range sources {
		sources[i].filaments = append([]int{0}, plan.Sources[i].Filaments...)
	}
	data, before, err := composeMerge(sources, targets, occupancy, bed, cfg, plan)
	if err != nil {
		return blocked(err)
	}
	p, err := OpenProjectArchive(data)
	if err == nil {
		err = p.Verify()
	}
	if err != nil || p.Sliced {
		return blocked(fmt.Errorf("result package failed verification: %v", err))
	}
	expectation, err := PrepareSlice(data, 0)
	if err != nil {
		plan.SlicePreflight = "failed"
		return blocked(fmt.Errorf("result slice preflight failed: %w", err))
	}
	if err := verifyMergeLayout(expectation.Layout, before, plan); err != nil {
		return blocked(err)
	}
	geometry, err := ValidateProjectLayout(expectation.Layout, p, 0)
	if err != nil {
		return blocked(err)
	}
	plan.Geometry = &geometry
	if reconstruct {
		if err := checkReconstructionBuildZ(data, expectation, height, geometry.Checks); err != nil {
			return blocked(err)
		}
	}
	for _, in := range geometry.Checks {
		if in.PlateXY == "outside" || in.BuildZ == "outside" || in.Exclusions == "possible_conflict" {
			return blocked(fmt.Errorf("result object %d instance %d fails bounds or exclusion checks (XY: %s, Z: %s, exclusions: %s)",
				in.ObjectID, in.InstanceID, in.PlateXY, in.BuildZ, in.Exclusions))
		}
	}
	for _, pair := range geometry.Nearby {
		if occupancy[pair.PlateID] > 1 && pair.Overlap3D {
			return blocked(fmt.Errorf("explicitly combined plate %d has possible overlapping geometry", pair.PlateID))
		}
	}
	if geometry.PairCoverage != "complete" {
		for _, count := range occupancy {
			if count > 1 {
				return blocked(fmt.Errorf("insufficient pair coverage to verify explicitly combined plates"))
			}
		}
	}
	plan.SlicePreflight = "package_and_layout_passed_slicer_not_run"
	return plan, data, nil
}

func checkMergeExpanded(size uint64) error {
	// A merge holds transformed members in memory, unlike a single-project scan.
	if size > 256<<20 {
		return fmt.Errorf("combined expanded editable sources exceed 256 MiB")
	}
	return nil
}

func verifyMergeLayout(layout InstanceLayout, before map[InstanceIdentity]ProjectInstance, plan *MergePlan) error {
	if len(layout.Instances) != len(before) || len(layout.Plates) != len(plan.Plates) {
		return fmt.Errorf("result instance or plate count mismatch")
	}
	for i, p := range layout.Plates {
		if p.ID != plan.Plates[i].ID || p.Name != plan.Plates[i].Name {
			return fmt.Errorf("result plate %d identity or name mismatch", p.ID)
		}
	}
	near := func(a, b XYZ) bool {
		return math.Abs(a.X-b.X) <= layoutEpsilon && math.Abs(a.Y-b.Y) <= layoutEpsilon && math.Abs(a.Z-b.Z) <= layoutEpsilon
	}
	target := map[InstanceIdentity]int{}
	for _, source := range plan.Sources {
		for _, in := range source.Instances {
			target[in.Result] = in.ResultPlate
		}
	}
	for _, in := range layout.Instances {
		old, ok := before[in.InstanceIdentity]
		if !ok || in.PlateID == nil || *in.PlateID != target[in.InstanceIdentity] || in.PlatePosition == nil || in.PlateBounds == nil ||
			in.Printable != old.Printable || !linearEqual(in.Transform, old.Transform) || !near(*in.PlatePosition, *old.PlatePosition) ||
			!near(in.PlateBounds.Min, old.PlateBounds.Min) || !near(in.PlateBounds.Max, old.PlateBounds.Max) {
			return fmt.Errorf("result layout differs for object %d instance %d", in.ObjectID, in.InstanceID)
		}
	}
	return nil
}

func composeMerge(sources []mergeSource, targets map[int]MergePlate, occupancy map[int]int, bed Bounds3D, cfg map[string]json.RawMessage, plan *MergePlan) ([]byte, map[InstanceIdentity]ProjectInstance, error) {
	pkg := &mergePackage{map[string][]byte{}, map[string]string{}, map[string]string{}}
	checks := map[int]map[string]string{}
	join := func(target int, key, value string) error {
		if checks[target] == nil {
			checks[target] = map[string]string{}
		}
		if previous, exists := checks[target][key]; exists && previous != value {
			return fmt.Errorf("combined target plate %d has conflicting %s", target, key)
		}
		checks[target][key] = value
		return nil
	}
	var resources, build, modelHeader, buildHeader, settings, assembly bytes.Buffer
	plateXML := make([][]byte, len(targets)+1)
	plateInstances := make([][]byte, len(targets)+1)
	positions := map[string][][]byte{}
	headers := map[string]string{}
	sequence := map[string]json.RawMessage{}
	tower := map[string][]json.RawMessage{}
	presets := map[string][]byte{}
	before := map[InstanceIdentity]ProjectInstance{}
	var nextResource, nextPosition, nextCut int
	for i := range sources {
		src, sp := &sources[i], &plan.Sources[i]
		n, mapping, err := mergeNamespace(src.archive, i+1, src.objects, &nextResource)
		if err != nil {
			return nil, nil, fmt.Errorf("source %d: %w", i+1, err)
		}
		sp.Resources = mapping
		m := n.models[mergeRoot]
		header, err := mergeModelHeader(m)
		if err != nil {
			return nil, nil, err
		}
		if i == 0 {
			modelHeader.Write(header)
		} else if !bytes.Equal(header, modelHeader.Bytes()) {
			return nil, nil, fmt.Errorf("source %d root namespaces or project-level model metadata differ", i+1)
		}

		var buildItem int
		ordinals := map[int]int{}
		moves := map[int]matrix{}
		src.instances = map[InstanceIdentity]MergeInstance{}
		for _, in := range src.layout.Instances {
			if !src.keep[in.BuildItem] {
				continue
			}
			buildItem++
			dest := src.plates[*in.PlateID]
			id := InstanceIdentity{n.ids[resourceNode{mergeRoot, in.ObjectID}], ordinals[in.ObjectID]}
			ordinals[in.ObjectID]++
			mapping := MergeInstance{in.InstanceIdentity, id, *in.PlateID, dest, len(before) + 1}
			src.instances[in.InstanceIdentity] = mapping
			sp.Instances = append(sp.Instances, mapping)
			before[id] = in
			origin := bambuPlateOrigin(dest-1, len(targets), bed)
			moved := in.Transform
			moved[9] = (in.PlatePosition.X + origin.X) / in.unitScale
			moved[10] = (in.PlatePosition.Y + origin.Y) / in.unitScale
			moves[buildItem] = moved
		}
		root, parsed, err := n.rewrite(i+1, mergeRoot, src.keep, moves, src.filaments)
		if err != nil {
			return nil, nil, fmt.Errorf("source %d root model: %w", i+1, err)
		}
		if i == 0 {
			buildHeader.Write(root[parsed.build.start:parsed.build.openEnd])
		}
		resources.Write(mergeInner(root, parsed.resources))
		build.Write(mergeInner(root, parsed.build))

		raw, err := src.archive.Read(ModelSettingsMember)
		if err != nil {
			return nil, nil, err
		}
		model, err := mergeSettingsXML(raw, src, i+1, n, targets, join)
		if err != nil {
			return nil, nil, fmt.Errorf("source %d model settings: %w", i+1, err)
		}
		sp.Parts = model.parts
		settings.Write(bytes.Join(model.objects, nil))
		assembly.Write(bytes.Join(model.assembly, nil))
		for id := 1; id <= len(targets); id++ {
			if plateXML[id] == nil {
				plateXML[id] = model.plates[id]
			}
			plateInstances[id] = append(plateInstances[id], model.instances[id]...)
		}
		for _, key := range []string{"wipe_tower_x", "wipe_tower_y"} {
			raw := src.cfg[key]
			if (raw == nil) != (cfg[key] == nil) {
				return nil, nil, fmt.Errorf("source %d lacks compatible presence of %s", i+1, key)
			}
			if raw == nil {
				continue
			}
			values, ok := mergeJSONVector(raw, len(src.layout.Plates))
			if !ok {
				return nil, nil, fmt.Errorf("source %d has ambiguous per-plate %s", i+1, key)
			}
			if tower[key] == nil {
				tower[key] = make([]json.RawMessage, len(targets))
			}
			for j := range values {
				if dest := src.plates[j+1]; dest != 0 {
					if err := join(dest, key, string(values[j])); err != nil {
						return nil, nil, err
					}
					tower[key][dest-1] = values[j]
				}
			}
		}
		posMap, endPosition := buildObjectPositions(src.layout, src.keep, nextPosition)
		fullPos, _ := buildObjectPositions(src.layout, nil, 0)
		nextPosition = endPosition
		cutIDs := map[int]int{}
		presentPresets := map[string]bool{}
		for _, name := range sortedArchiveMembers(src.archive) {
			f := src.archive.members[name]
			switch {
			case f.FileInfo().IsDir():
				continue
			case name == mergeRoot || name == ModelSettingsMember || name == ProjectSettingsMember:
				sp.RetainedMembers = append(sp.RetainedMembers, name)
			case name == contentTypesMember:
				if err := pkg.mergeTypes(src.archive, n); err != nil {
					return nil, nil, fmt.Errorf("source %d: %w", i+1, err)
				}
			case name == rootRelsMember || name == modelRelsMember || name == configRelsMember:
				if err := verifyMergeRelations(src.archive, name, sp); err != nil {
					return nil, nil, fmt.Errorf("source %d: %w", i+1, err)
				}
			case n.models[name] != nil:
				if n.paths[name] == "" {
					sp.RemovedMembers = append(sp.RemovedMembers, RemovedMember{name, "out of selection", f.UncompressedSize64})
					continue
				}
				b, _, err := n.rewrite(i+1, name, nil, nil, src.filaments)
				if err != nil {
					return nil, nil, fmt.Errorf("source %d %s: %w", i+1, name, err)
				}
				if err := pkg.add(n.paths[name], b); err != nil {
					return nil, nil, err
				}
				sp.RetainedMembers = append(sp.RetainedMembers, name)
			case bambuPlatePreview.MatchString(name):
				sp.RemovedMembers = append(sp.RemovedMembers, RemovedMember{name, "stale derived preview after merge", f.UncompressedSize64})
			case slices.Contains(positionalObjectFiles, name):
				raw, err := src.archive.Read(name)
				if err != nil {
					return nil, nil, err
				}
				header, rows, dropped, err := remapPositionEntries(name, raw, posMap, len(fullPos), func(entry positionEntry) ([]layoutEdit, error) {
					return remapMergePositionPayload(name, entry, src.filaments, cutIDs, &nextCut)
				})
				if err != nil {
					return nil, nil, fmt.Errorf("source %d: %w", i+1, err)
				}
				if prev, ok := headers[name]; ok && prev != header {
					return nil, nil, fmt.Errorf("different format headers for %s", name)
				}
				headers[name] = header
				positions[name] = append(positions[name], rows...)
				if len(dropped) != 0 {
					if sp.ExcludedPositions == nil {
						sp.ExcludedPositions = map[string][]int{}
					}
					sp.ExcludedPositions[name] = dropped
				}
				sp.RetainedMembers = append(sp.RetainedMembers, name)
			case name == filamentSequenceMember:
				raw, err := src.archive.Read(name)
				if err != nil {
					return nil, nil, err
				}
				if err := mergeSequence(raw, src.plates, len(src.layout.Plates), src.filaments, sequence, join); err != nil {
					return nil, nil, fmt.Errorf("source %d %s: %w", i+1, name, err)
				}
				sp.RetainedMembers = append(sp.RetainedMembers, name)
			case embedded3MFPreset.MatchString(name):
				raw, err := src.archive.Read(name)
				if err != nil {
					return nil, nil, err
				}
				if i == 0 {
					presets[name] = raw
				} else if !bytes.Equal(presets[name], raw) {
					return nil, nil, fmt.Errorf("source %d has different embedded preset %s", i+1, name)
				}
				presentPresets[name] = true
				sp.RetainedMembers = append(sp.RetainedMembers, name)
			default:
				return nil, nil, fmt.Errorf("source %d has unsupported package member %s; no metadata was silently dropped", i+1, name)
			}
		}
		if len(presentPresets) != len(presets) {
			return nil, nil, fmt.Errorf("source %d is missing an embedded preset", i+1)
		}
		if src.archive.members[rootRelsMember] == nil {
			return nil, nil, fmt.Errorf("source %d lacks root package relationships", i+1)
		}
		for _, plate := range src.layout.Plates {
			dest := src.plates[plate.ID]
			if dest == 0 {
				continue
			}
			for _, key := range sortedStrings(plate.Settings) {
				if previewMetadataKey(key) {
					sp.RemovedReferences = append(sp.RemovedReferences, PackageReference{ModelSettingsMember, "plate_metadata", key, plate.Settings[key]})
				}
			}
			// Combining an explicit sequence and the absence of a sequence
			// would silently apply a setting to the other source plate.
			if occupancy[dest] > 1 {
				raw, err := readOptionalSequence(src.archive, plate.ID)
				if err != nil {
					return nil, nil, err
				}
				if err := join(dest, "sequence_presence", strconv.FormatBool(raw)); err != nil {
					return nil, nil, err
				}
			}
		}
	}
	for name, rows := range positions {
		if len(rows) != 0 {
			pkg.members[name] = positionDocument(name, headers[name], rows)
		}
	}
	for name, data := range presets {
		pkg.members[name] = data
	}
	for key, vector := range tower {
		b, err := json.Marshal(vector)
		if err != nil {
			return nil, nil, err
		}
		cfg[key] = b
	}
	cfgBytes, err := json.Marshal(cfg)
	if err != nil {
		return nil, nil, err
	}
	pkg.members[ProjectSettingsMember] = cfgBytes
	if len(sequence) != 0 {
		b, err := json.Marshal(sequence)
		if err != nil {
			return nil, nil, err
		}
		pkg.members[filamentSequenceMember] = b
	}
	for id := 1; id <= len(targets); id++ {
		settings.Write(plateXML[id])
		settings.Write(plateInstances[id])
		settings.WriteString("</plate>")
	}
	pkg.members[ModelSettingsMember] = bytes.Join([][]byte{[]byte("<config>"), settings.Bytes(), []byte("<assemble>"), assembly.Bytes(), []byte("</assemble></config>")}, nil)
	pkg.members[mergeRoot] = bytes.Join([][]byte{modelHeader.Bytes(), []byte("<resources>"), resources.Bytes(), []byte("</resources>"), buildHeader.Bytes(), build.Bytes(), []byte("</build></model>")}, nil)
	data, err := pkg.zip()
	return data, before, err
}
