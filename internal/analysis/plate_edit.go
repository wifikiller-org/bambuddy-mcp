package analysis

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

type PlateChange struct {
	Operation string            `json:"operation" jsonschema:"add, rename, move_instance, or normalize_bambu_layout"`
	PlateID   int               `json:"plate_id,omitempty" jsonschema:"Plate to rename or destination plate to move to. Omit when adding a plate."`
	Name      string            `json:"name,omitempty"`
	Target    *InstanceIdentity `json:"target,omitempty" jsonschema:"Exact instance for move_instance, or optionally for add"`
}

type xmlSpan struct{ start, end int }

type instanceXML struct {
	xmlSpan
	openEnd             int
	inheritedNamespaces []byte
}

type plateXML struct {
	element     xmlSpan
	closeAt     int
	name        xmlSpan
	nameOpenEnd int
	instances   map[InstanceIdentity]instanceXML
}

type layoutEdit struct {
	xmlSpan
	data []byte
}

func plateXMLSpans(raw []byte, layout InstanceLayout) ([]plateXML, error) {
	decoder := xml.NewDecoder(bytes.NewReader(raw))
	type element struct {
		start, openEnd int
		xml.StartElement
		Metadata []Metadata
	}
	var stack []element
	var plates []plateXML
	for {
		start := int(decoder.InputOffset())
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		end := int(decoder.InputOffset())
		switch e := token.(type) {
		case xml.StartElement:
			stack = append(stack, element{start: start, openEnd: end, StartElement: e})
			if len(stack) == 2 && stack[0].Name == (xml.Name{Local: "config"}) && e.Name == (xml.Name{Local: "plate"}) {
				plates = append(plates, plateXML{element: xmlSpan{start, 0}, instances: map[InstanceIdentity]instanceXML{}})
			}
		case xml.EndElement:
			closing := stack[len(stack)-1]
			switch {
			case len(stack) == 2 && stack[0].Name == (xml.Name{Local: "config"}) && e.Name == (xml.Name{Local: "plate"}):
				if start == closing.openEnd && end == closing.openEnd {
					return nil, fmt.Errorf("self-closing plate structure unsupported")
				}
				plates[len(plates)-1].closeAt = start
				plates[len(plates)-1].element.end = end
			case len(stack) == 3 && len(plates) > 0 && stack[0].Name == (xml.Name{Local: "config"}) && stack[1].Name == (xml.Name{Local: "plate"}):
				current := &plates[len(plates)-1]
				switch e.Name {
				case xml.Name{Local: "metadata"}:
					if attribute(closing.StartElement, "key") == "plater_name" {
						current.name = xmlSpan{closing.start, end}
						current.nameOpenEnd = closing.openEnd
					}
				case xml.Name{Local: "model_instance"}:
					values, err := uniqueMetadata(closing.Metadata)
					if err != nil {
						return nil, err
					}
					object, objectErr := parseCanonicalInt(values["object_id"], 1)
					ordinal, ordinalErr := parseCanonicalInt(values["instance_id"], 0)
					if objectErr != nil || ordinalErr != nil {
						return nil, fmt.Errorf("unresolved instance in plate")
					}
					namespaces, err := instanceNamespaces(stack[0].Attr, stack[1].Attr, closing.Attr)
					if err != nil {
						return nil, err
					}
					current.instances[InstanceIdentity{object, ordinal}] = instanceXML{xmlSpan{closing.start, end}, closing.openEnd, namespaces}
				}
			case len(stack) == 4 && stack[0].Name == (xml.Name{Local: "config"}) &&
				stack[1].Name == (xml.Name{Local: "plate"}) && stack[2].Name == (xml.Name{Local: "model_instance"}) &&
				e.Name == (xml.Name{Local: "metadata"}):
				stack[2].Metadata = append(stack[2].Metadata, Metadata{Key: attribute(closing.StartElement, "key"), Value: attribute(closing.StartElement, "value")})
			}
			stack = stack[:len(stack)-1]
		}
	}
	if len(plates) != len(layout.Plates) || len(plates) == 0 {
		return nil, fmt.Errorf("expected explicit Bambu plate configuration")
	}
	return plates, nil
}

// Pin inherited declarations on a moved instance so destination declarations
// cannot rebind extension prefixes. Instance-local declarations take precedence.
func instanceNamespaces(root, plate, local []xml.Attr) ([]byte, error) {
	var out bytes.Buffer
	seen := map[xml.Name]bool{}
	for scope, attrs := range [][]xml.Attr{local, plate, root} {
		for _, attr := range attrs {
			if (attr.Name.Space != "xmlns" && attr.Name != (xml.Name{Local: "xmlns"})) || seen[attr.Name] {
				continue
			}
			seen[attr.Name] = true
			if scope == 0 {
				continue
			}
			out.WriteString(" xmlns")
			if attr.Name.Space == "xmlns" {
				out.WriteByte(':')
				out.WriteString(attr.Name.Local)
			}
			out.WriteString(`="`)
			if err := xml.EscapeText(&out, []byte(attr.Value)); err != nil {
				return nil, err
			}
			out.WriteByte('"')
		}
	}
	return out.Bytes(), nil
}

func applyLayoutEdits(raw []byte, edits []layoutEdit) ([]byte, error) {
	sort.SliceStable(edits, func(i, j int) bool { return edits[i].start < edits[j].start })
	var result bytes.Buffer
	offset := 0
	for _, e := range edits {
		if e.start < offset || e.end < e.start || e.end > len(raw) {
			return nil, fmt.Errorf("overlapping layout edits")
		}
		result.Write(raw[offset:e.start])
		result.Write(e.data)
		offset = e.end
	}
	result.Write(raw[offset:])
	return result.Bytes(), nil
}

func ChangeProjectPlate(data []byte, archive *ProjectArchive, in PlateChange) ([]byte, InstanceLayout, InstanceLayout, error) {
	var empty InstanceLayout
	replacements, before, err := planPlateChange(data, archive, in)
	if err != nil {
		return nil, before, empty, err
	}
	var edited []byte
	if in.Operation == "rename" || in.Operation == "normalize_bambu_layout" {
		edited, err = archive.replaceMembers(replacements, nil)
	} else {
		edited, err = archive.replaceLayout(replacements)
	}
	if err != nil {
		return nil, before, empty, err
	}
	p, err := OpenProjectArchive(edited)
	if err == nil {
		err = p.Verify()
	}
	if err != nil {
		return nil, before, empty, err
	}
	after, err := InspectProjectInstances(edited, p)
	if err != nil {
		return nil, before, after, err
	}
	wantCount, dest := len(before.Plates), in.PlateID
	if in.Operation == "add" {
		wantCount++
		dest = wantCount
	}
	if len(after.Plates) != wantCount || len(after.Instances) != len(before.Instances) ||
		(in.Name != "" && after.Plates[dest-1].Name != in.Name) {
		return nil, before, after, fmt.Errorf("plate changes could not be verified")
	}
	for i, instance := range before.Instances {
		actual := after.Instances[i]
		if instance.InstanceIdentity != actual.InstanceIdentity || !verifiedPlateMembership(instance, actual, in.Target, dest) {
			return nil, before, after, fmt.Errorf("plate assignment after edit could not be verified")
		}
	}
	return edited, before, after, nil
}

func verifiedPlateMembership(before, after ProjectInstance, target *InstanceIdentity, dest int) bool {
	if target != nil && before.InstanceIdentity == *target {
		if after.PlateID == nil || *after.PlateID != dest {
			return false
		}
	} else {
		if before.PlateID == nil || after.PlateID == nil {
			return before.PlateID == nil && after.PlateID == nil
		}
		if *before.PlateID != *after.PlateID {
			return false
		}
	}
	if before.PlatePosition == nil || after.PlatePosition == nil {
		return before.Transform == after.Transform
	}
	a, b := *before.PlatePosition, *after.PlatePosition
	return math.Abs(a.X-b.X) < 1e-6 && math.Abs(a.Y-b.Y) < 1e-6 && math.Abs(a.Z-b.Z) < 1e-6
}

func planPlateChange(data []byte, archive *ProjectArchive, in PlateChange) (map[string][]byte, InstanceLayout, error) {
	var layout InstanceLayout
	if archive.Sliced {
		return nil, layout, fmt.Errorf("use an unsliced project")
	}
	switch in.Operation {
	case "add", "rename":
		if in.Name == "" || len(in.Name) > 128 || strings.TrimSpace(in.Name) != in.Name || !utf8.ValidString(in.Name) || strings.IndexFunc(in.Name, unicode.IsControl) >= 0 {
			return nil, layout, fmt.Errorf("provide a nonempty plate name of up to 128 UTF-8 bytes")
		}
		if (in.Operation == "add" && in.PlateID != 0) || (in.Operation == "rename" && (in.PlateID < 1 || in.Target != nil)) {
			return nil, layout, fmt.Errorf("invalid add or rename arguments")
		}
	case "normalize_bambu_layout":
		if in.Name != "" || in.PlateID != 0 || in.Target != nil {
			return nil, layout, fmt.Errorf("layout normalization takes no plate, name or instance in change")
		}
	case "move_instance":
		if in.Name != "" || in.PlateID < 1 || in.Target == nil {
			return nil, layout, fmt.Errorf("provide a target instance and an exact destination plate ID")
		}
	default:
		return nil, layout, fmt.Errorf("unsupported plate operation")
	}
	layout, err := InspectProjectInstances(data, archive)
	if err != nil {
		return nil, layout, err
	}
	raw, err := archive.Read(ModelSettingsMember)
	if err != nil {
		return nil, layout, err
	}
	xmlPlates, err := plateXMLSpans(raw, layout)
	if err != nil {
		return nil, layout, err
	}
	for i, plate := range layout.Plates {
		if plate.ID != i+1 {
			return nil, layout, fmt.Errorf("plate edits require ordered contiguous Bambu plate IDs")
		}
	}
	if in.Operation == "normalize_bambu_layout" {
		members, err := normalizeBambuProject(archive, layout)
		return members, layout, err
	}
	dest, count := in.PlateID, len(xmlPlates)
	if in.Operation == "add" {
		if count >= 36 {
			return nil, layout, fmt.Errorf("Bambu plate limit reached")
		}
		count++
		dest = count
	}
	if dest > count || dest < 1 {
		return nil, layout, fmt.Errorf("unknown plate ID")
	}
	name, err := xml.Marshal(struct {
		XMLName xml.Name `xml:"metadata"`
		Metadata
	}{Metadata: Metadata{Key: "plater_name", Value: in.Name}})
	if err != nil {
		return nil, layout, err
	}
	var edits []layoutEdit
	taken := []byte(nil)
	if in.Target != nil {
		for _, plate := range xmlPlates {
			if span, ok := plate.instances[*in.Target]; ok {
				at := span.openEnd - 1
				if raw[at-1] == '/' {
					at--
				}
				taken = bytes.Join([][]byte{raw[span.start:at], span.inheritedNamespaces, raw[at:span.end]}, nil)
				edits = append(edits, layoutEdit{span.xmlSpan, nil})
				break
			}
		}
		if taken == nil {
			return nil, layout, fmt.Errorf("target instance is unknown or unassigned")
		}
	}
	switch in.Operation {
	case "rename":
		if layout.Plates[dest-1].Name == in.Name {
			return nil, layout, fmt.Errorf("plate name is already set")
		}
		plate := xmlPlates[dest-1]
		if plate.name.end == 0 {
			edits = append(edits, layoutEdit{xmlSpan{plate.closeAt, plate.closeAt}, name})
		} else {
			tag := raw[plate.name.start:plate.nameOpenEnd]
			start, end, err := layoutAttributeRange(tag, "value")
			if err != nil || start < 0 {
				return nil, layout, fmt.Errorf("plate name has an invalid value attribute")
			}
			var value bytes.Buffer
			if err := xml.EscapeText(&value, []byte(in.Name)); err != nil {
				return nil, layout, err
			}
			edits = append(edits, layoutEdit{xmlSpan{plate.name.start + start, plate.name.start + end}, value.Bytes()})
		}
	case "add":
		newPlate := fmt.Appendf(nil, `<plate><metadata key="plater_id" value="%d"/><metadata key="locked" value="false"/>`, dest)
		newPlate = append(newPlate, name...)
		newPlate = append(newPlate, taken...)
		newPlate = append(newPlate, []byte("</plate>")...)
		at := xmlPlates[len(xmlPlates)-1].element.end
		edits = append(edits, layoutEdit{xmlSpan{at, at}, newPlate})
	case "move_instance":
		at := xmlPlates[dest-1].closeAt
		edits = append(edits, layoutEdit{xmlSpan{at, at}, taken})
	}
	metadata, err := applyLayoutEdits(raw, edits)
	if err != nil {
		return nil, layout, err
	}
	members := map[string][]byte{ModelSettingsMember: metadata}
	if in.Operation == "rename" {
		return members, layout, nil
	}
	cfg, err := ReadProjectConfig(archive)
	if err != nil {
		return nil, layout, err
	}
	bed, ok := rectangularBed(cfg["printable_area"])
	if !ok {
		return nil, layout, fmt.Errorf("layout moves require a rectangular embedded bed")
	}
	updates := map[int]matrix{}
	for _, instance := range layout.Instances {
		if instance.PlateID == nil || instance.PlatePosition == nil {
			return nil, layout, fmt.Errorf("layout moves require unambiguous plate assignments for all instances")
		}
		oldID, newID := *instance.PlateID, *instance.PlateID
		if in.Target != nil && instance.InstanceIdentity == *in.Target {
			if layout.Plates[oldID-1].Settings["locked"] == "true" || (dest <= len(layout.Plates) && layout.Plates[dest-1].Settings["locked"] == "true") {
				return nil, layout, fmt.Errorf("source or destination plate is locked")
			}
			if oldID == dest {
				return nil, layout, fmt.Errorf("instance is already on the destination plate")
			}
			newID = dest
		}
		a, b := bambuPlateOrigin(oldID-1, len(layout.Plates), bed), bambuPlateOrigin(newID-1, count, bed)
		if a == b {
			continue
		}
		m := instance.Transform
		m[9] += (b.X - a.X) / instance.unitScale
		m[10] += (b.Y - a.Y) / instance.unitScale
		updates[instance.BuildItem] = m
	}
	if len(updates) > 0 {
		root := strings.TrimPrefix(rootModel, "/")
		raw, err := archive.Read(root)
		if err != nil {
			return nil, layout, err
		}
		members[root], err = rewriteBuildTransforms(raw, updates)
		if err != nil {
			return nil, layout, err
		}
	}
	return members, layout, nil
}
