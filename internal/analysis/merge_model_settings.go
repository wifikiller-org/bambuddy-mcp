package analysis

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

type mergeModelSettings struct {
	objects, plates, instances, assembly [][]byte
	parts                                []MergePart
}

type MergePart struct {
	ObjectID int `json:"source_object_id"`
	PartID   int `json:"source_part_id"`
	ResultID int `json:"result_part_id"`
}

func allPartsHaveExtruder(object *mergeElement) bool {
	parts := 0
	for _, child := range object.children {
		if child.Name.Local != "part" {
			continue
		}
		parts++
		meta, err := child.metadata()
		// extruder=0 inherits the object's (default) filament.
		if err != nil || meta["extruder"] == nil {
			return false
		}
		if n, err := strconv.Atoi(strings.TrimSpace(meta["extruder"].attr("value"))); err != nil || n <= 0 {
			return false
		}
	}
	return parts > 0
}

func remapScopedSettings(raw []byte, node *mergeElement, filaments []int, edits *[]layoutEdit) error {
	meta, err := node.metadata()
	if err != nil {
		return err
	}
	for _, key := range []string{"extruder", "support_filament", "support_interface_filament"} {
		if entry := meta[key]; entry != nil {
			v, err := mergeFilamentID(entry.attr("value"), filaments)
			if err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
			if err := appendXMLPatch(edits, raw, entry, "value", v); err != nil {
				return err
			}
		}
	}
	// An object without its own extruder only uses the default filament if a
	// part inherits it; parts with an explicit extruder never do.
	usesDefault := node.Name.Local == "object" && meta["extruder"] == nil && !allPartsHaveExtruder(node)
	if usesDefault && len(filaments) > 1 && filaments[1] <= 0 {
		return fmt.Errorf("object without an explicit extruder uses unmapped default filament 1")
	}
	if usesDefault && filaments[1] != 1 {
		metadata := fmt.Appendf(nil, `<metadata key="extruder" value="%d"/>`, filaments[1])
		if node.closeAt == node.end {
			expanded := append(append([]byte{'>'}, metadata...), "</object>"...)
			*edits = append(*edits, layoutEdit{xmlSpan{node.openEnd - 2, node.openEnd}, expanded})
		} else {
			*edits = append(*edits, layoutEdit{xmlSpan{node.closeAt, node.closeAt}, metadata})
		}
	} else if node.Name.Local == "object" && meta["extruder"] != nil && meta["extruder"].attr("value") == "0" && filaments[1] != 1 {
		return fmt.Errorf("cannot remap implicit object filament 0")
	}
	for k := range meta {
		if !identityFilaments(filaments) && (strings.Contains(k, "filament") || strings.Contains(k, "extruder")) &&
			!slices.Contains([]string{"extruder", "support_filament", "support_interface_filament"}, k) {
			return fmt.Errorf("cannot remap object/part setting %s", k)
		}
	}
	return nil
}

func mergeObjectSettings(raw []byte, node *mergeElement, source, id int, n *mergeModelNamespace, filaments []int) ([]byte, []MergePart, error) {
	var edits []layoutEdit
	if err := appendXMLPatch(&edits, raw, node, "id", strconv.Itoa(n.ids[resourceNode{mergeRoot, id}])); err != nil {
		return nil, nil, err
	}
	if err := remapScopedSettings(raw, node, filaments, &edits); err != nil {
		return nil, nil, err
	}
	var parts []MergePart
	refs := n.models[mergeRoot].dependencies[id]
	partIDs := map[int]int{}
	for _, ref := range refs {
		to := n.ids[ref]
		if old := partIDs[ref.id]; old != 0 && old != to {
			return nil, nil, fmt.Errorf("ambiguous part resource ID %d for object %d", ref.id, id)
		}
		partIDs[ref.id] = to
	}
	seen := map[int]bool{}
	for _, p := range node.children {
		switch p.Name {
		case xml.Name{Local: "metadata"}, xml.Name{Local: "mesh_stat"}:
			continue
		case xml.Name{Local: "part"}:
		default:
			return nil, nil, fmt.Errorf("unsupported object metadata element %s", p.Name.Local)
		}
		from, err := parseCanonicalInt(p.attr("id"), 1)
		if err != nil || seen[from] {
			return nil, nil, fmt.Errorf("invalid or duplicate part ID %q", p.attr("id"))
		}
		seen[from] = true
		to := partIDs[from]
		if to == 0 && len(refs) == 0 && from == id {
			to = n.ids[resourceNode{mergeRoot, id}]
		}
		if to == 0 {
			return nil, nil, fmt.Errorf("unresolved part %d of object %d", from, id)
		}
		if err := appendXMLPatch(&edits, raw, p, "id", strconv.Itoa(to)); err != nil {
			return nil, nil, err
		}
		for _, a := range p.Attr {
			if a.Name.Space != "" || !slices.Contains([]string{"id", "subtype", "uuid", "part_guid"}, a.Name.Local) {
				return nil, nil, fmt.Errorf("unsupported part attribute %s", a.Name.Local)
			}
			if (a.Name.Local == "uuid" || a.Name.Local == "part_guid") && a.Value != "" {
				if err := appendXMLPatch(&edits, raw, p, a.Name.Local, mergeUUID(source, "part_guid", a.Value)); err != nil {
					return nil, nil, err
				}
			}
		}
		if err := remapScopedSettings(raw, p, filaments, &edits); err != nil {
			return nil, nil, err
		}
		meta, err := p.metadata()
		if err != nil {
			return nil, nil, err
		}
		if shared := meta["mesh_shared"]; shared != nil && shared.attr("value") != "-1" {
			return nil, nil, fmt.Errorf("part %d of object %d has an unsupported explicit mesh_shared reference", from, id)
		}
		for _, child := range p.children {
			if child.Name != (xml.Name{Local: "metadata"}) && child.Name != (xml.Name{Local: "mesh_stat"}) {
				return nil, nil, fmt.Errorf("unsupported part metadata element %s", child.Name.Local)
			}
		}
		parts = append(parts, MergePart{id, from, to})
	}
	b, err := editFragment(raw, node.span(), edits)
	return b, parts, err
}

func mergePlateSettings(raw []byte, node *mergeElement, old, dest int, name string, filaments []int) ([]byte, []byte, error) {
	meta, err := node.metadata()
	if err != nil {
		return nil, nil, err
	}
	var edits []layoutEdit
	for _, c := range node.children {
		switch c.Name {
		case xml.Name{Local: "model_instance"}:
			edits = append(edits, layoutEdit{c.span(), nil})
		case xml.Name{Local: "metadata"}:
		default:
			return nil, nil, fmt.Errorf("unsupported plate element %s", c.Name.Local)
		}
	}
	for _, key := range []string{"plater_id", "plater_name"} {
		n := meta[key]
		if n == nil {
			if key == "plater_id" {
				return nil, nil, fmt.Errorf("missing source plate ID %d", old)
			}
			var escaped bytes.Buffer
			if err := xml.EscapeText(&escaped, []byte(name)); err != nil {
				return nil, nil, err
			}
			edits = append(edits, layoutEdit{xmlSpan{node.closeAt, node.closeAt}, fmt.Appendf(nil, `<metadata key="plater_name" value="%s"/>`, escaped.Bytes())})
			continue
		}
		v := name
		if key == "plater_id" {
			v = strconv.Itoa(dest)
		}
		if err := appendXMLPatch(&edits, raw, n, "value", v); err != nil {
			return nil, nil, err
		}
	}
	settings := map[string]string{}
	for key, n := range meta {
		value := n.attr("value")
		switch {
		case key == "plater_id" || key == "plater_name":
			continue
		case previewMetadataKey(key):
			edits = append(edits, layoutEdit{n.span(), nil})
			continue
		case slices.Contains([]string{"locked", "bed_type", "print_sequence", "other_layers_print_sequence_nums", "spiral_mode", "filament_map_mode"}, key):
		case key == "first_layer_print_sequence" || key == "other_layers_print_sequence":
			fields := strings.Fields(value)
			// Each other-layers group starts with two layer bounds, which are
			// not filament references.
			stride, skip := 0, 0
			if key == "other_layers_print_sequence" && len(fields) > 0 {
				groups := 0
				if nums := meta["other_layers_print_sequence_nums"]; nums != nil {
					groups, _ = parseCanonicalInt(nums.attr("value"), 0)
				}
				if groups <= 0 || len(fields)%groups != 0 || len(fields)/groups < 3 {
					return nil, nil, fmt.Errorf("%s: cannot partition groups", key)
				}
				stride, skip = len(fields)/groups, 2
			}
			for i, field := range fields {
				if stride != 0 && i%stride < skip {
					continue
				}
				fields[i], err = mergeFilamentID(field, filaments)
				if err != nil {
					return nil, nil, fmt.Errorf("%s: %w", key, err)
				}
			}
			if !identityFilaments(filaments) {
				value = strings.Join(fields, " ")
				if err := appendXMLPatch(&edits, raw, n, "value", value); err != nil {
					return nil, nil, err
				}
			}
		case slices.Contains([]string{"filament_maps", "filament_volume_maps", "limit_filament_maps"}, key):
			if !identityFilaments(filaments) {
				return nil, nil, fmt.Errorf("cannot remap plate setting %s", key)
			}
		default:
			return nil, nil, fmt.Errorf("unsupported plate setting %s", key)
		}
		settings[key] = value
	}
	// All retained plate metadata is classified above. Compare its semantic
	// values when explicitly assigning two source plates to the same target.
	var signature bytes.Buffer
	for _, key := range sortedStrings(settings) {
		fmt.Fprintf(&signature, "%q=%q;", key, settings[key])
	}
	b, err := editFragment(raw, xmlSpan{node.start, node.closeAt}, edits)
	return b, signature.Bytes(), err
}

func mergeSettingsXML(raw []byte, src *mergeSource, index int, n *mergeModelNamespace, targetByID map[int]MergePlate, join func(int, string, string) error) (mergeModelSettings, error) {
	var out mergeModelSettings
	root, err := mergeXML(raw, 5, nil)
	if err != nil || root.Name != (xml.Name{Local: "config"}) || len(root.Attr) != 0 {
		return out, fmt.Errorf("unsupported model settings XML: %v", err)
	}
	objects, plates, assembly, err := scanSelectionSettings(raw)
	if err != nil {
		return out, err
	}
	nodes := map[int]*mergeElement{}
	var assembleNode *mergeElement
	for _, e := range root.children {
		nodes[e.start] = e
		switch e.Name {
		case xml.Name{Local: "object"}, xml.Name{Local: "plate"}:
		case xml.Name{Local: "assemble"}:
			if assembleNode != nil || len(e.Attr) != 0 || len(e.children) != len(assembly) {
				return out, fmt.Errorf("unsupported assemble settings")
			}
			assembleNode = e
			for _, child := range e.children {
				if child.Name != (xml.Name{Local: "assemble_item"}) || len(child.children) != 0 {
					return out, fmt.Errorf("unsupported assembly member %s", child.Name.Local)
				}
			}
		default:
			return out, fmt.Errorf("unknown model settings element %s", e.Name.Local)
		}
	}
	for _, obj := range root.children {
		if obj.Name.Local != "object" {
			continue
		}
		id, err := parseCanonicalInt(obj.attr("id"), 1)
		if err != nil || n.models[mergeRoot].objects[id] == nil {
			return out, fmt.Errorf("unresolved model settings object %q", obj.attr("id"))
		}
		if !src.objects[id] {
			continue
		}
		b, parts, err := mergeObjectSettings(raw, obj, index, id, n, src.filaments)
		if err != nil {
			return out, err
		}
		out.objects = append(out.objects, b)
		out.parts = append(out.parts, parts...)
	}
	for id := range src.objects {
		if _, ok := objects[strconv.Itoa(id)]; !ok {
			return out, fmt.Errorf("missing model settings for object %d", id)
		}
	}
	out.plates = make([][]byte, len(targetByID)+1)
	out.instances = make([][]byte, len(targetByID)+1)
	seen := map[InstanceIdentity]bool{}
	for _, plate := range plates {
		dest := src.plates[plate.id]
		if dest == 0 {
			continue
		}
		node := nodes[plate.element.start]
		b, signature, err := mergePlateSettings(raw, node, plate.id, dest, targetByID[dest].Name, src.filaments)
		if err != nil {
			return out, err
		}
		if err := join(dest, ModelSettingsMember, string(signature)); err != nil {
			return out, err
		}
		out.plates[dest] = b
		instanceNodes := map[int]*mergeElement{}
		for _, child := range node.children {
			instanceNodes[child.start] = child
		}
		for _, from := range plate.instances {
			to, ok := src.instances[from.identity]
			if !ok {
				continue
			}
			if seen[from.identity] {
				return out, fmt.Errorf("duplicate plate assignment %+v", from.identity)
			}
			seen[from.identity] = true
			i := instanceNodes[from.span.start]
			meta, err := i.metadata()
			if err != nil || len(i.children) != len(meta) || len(i.Attr) != 0 {
				return out, fmt.Errorf("unsupported model instance metadata: %v", err)
			}
			var edits []layoutEdit
			for key, value := range map[string]int{"object_id": to.Result.ObjectID, "instance_id": to.Result.InstanceID, "identify_id": to.ResultIdentifyID} {
				if meta[key] == nil {
					if key == "identify_id" {
						edits = append(edits, layoutEdit{xmlSpan{i.closeAt, i.closeAt}, fmt.Appendf(nil, `<metadata key="identify_id" value="%d"/>`, value)})
						continue
					}
					return out, fmt.Errorf("missing instance %s", key)
				}
				if err := appendXMLPatch(&edits, raw, meta[key], "value", strconv.Itoa(value)); err != nil {
					return out, err
				}
			}
			for k := range meta {
				if k != "object_id" && k != "instance_id" && k != "identify_id" {
					return out, fmt.Errorf("unknown instance metadata %q", k)
				}
			}
			b, err := editFragment(raw, from.span, edits)
			if err != nil {
				return out, err
			}
			out.instances[dest] = append(out.instances[dest], b...)
		}
	}
	if len(seen) != len(src.instances) {
		return out, fmt.Errorf("selected instances missing from model settings plates")
	}
	for i, item := range assembly {
		obj := item.identity.ObjectID
		to, ok := src.instances[item.identity]
		if item.volume && !src.objects[obj] || !item.volume && !ok {
			continue
		}
		node := assembleNode.children[i]
		var edits []layoutEdit
		if err := appendXMLPatch(&edits, raw, node, "object_id", strconv.Itoa(n.ids[resourceNode{mergeRoot, obj}])); err != nil {
			return out, err
		}
		if !item.volume {
			edits = append(edits, layoutEdit{item.ordinal, []byte(strconv.Itoa(to.Result.InstanceID))})
		}
		b, err := editFragment(raw, item.span, edits)
		if err != nil {
			return out, err
		}
		out.assembly = append(out.assembly, b)
	}
	return out, nil
}
