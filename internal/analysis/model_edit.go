package analysis

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
)

const ModelSettingsMember = "Metadata/model_settings.config"

type ModelTarget struct {
	ObjectID string `json:"object_id,omitempty"`
	PartID   string `json:"part_id,omitempty"`
	PlateID  string `json:"plate_id,omitempty"`
}

type scopedNode struct {
	start    xml.StartElement
	children []scopedMetadata
	closeAt  int
}

type scopedMetadata struct {
	start, end int
	element    xml.StartElement
}

func attribute(el xml.StartElement, name string) string {
	for _, attr := range el.Attr {
		if attr.Name.Space == "" && attr.Name.Local == name {
			return attr.Value
		}
	}
	return ""
}

func locateModelNode(raw []byte, target ModelTarget) (scopedNode, error) {
	decoder := xml.NewDecoder(bytes.NewReader(raw))
	stack := []scopedNode{}
	var found []scopedNode
	roots := 0
	for {
		from := int(decoder.InputOffset())
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return scopedNode{}, err
		}
		switch t := token.(type) {
		case xml.Directive:
			return scopedNode{}, fmt.Errorf("XML directives are unsupported")
		case xml.StartElement:
			if len(stack) == 0 {
				roots++
				if t.Name.Space != "" || t.Name.Local != "config" {
					return scopedNode{}, fmt.Errorf("expected Bambu model config")
				}
			}
			if len(stack) >= 64 {
				return scopedNode{}, fmt.Errorf("model XML nesting limit exceeded")
			}
			if t.Name == (xml.Name{Local: "metadata"}) && len(stack) > 0 {
				parent := &stack[len(stack)-1]
				parent.children = append(parent.children, scopedMetadata{from, int(decoder.InputOffset()), t})
			}
			stack = append(stack, scopedNode{start: t})
		case xml.EndElement:
			n := len(stack)
			current := stack[n-1]
			current.closeAt = from
			e := current.start
			match := false
			switch {
			case n == 2 && target.PlateID != "" && e.Name == (xml.Name{Local: "plate"}):
				ids := 0
				id := ""
				for _, m := range current.children {
					if attribute(m.element, "key") == "plater_id" {
						ids++
						id = attribute(m.element, "value")
					}
				}
				if ids != 1 || id == "" {
					return scopedNode{}, fmt.Errorf("plate must have exactly one plater_id")
				}
				match = id == target.PlateID
			case n == 2 && target.PartID == "" && target.PlateID == "" && e.Name == (xml.Name{Local: "object"}):
				match = attribute(e, "id") == target.ObjectID
			case n == 3 && target.PartID != "" && e.Name == (xml.Name{Local: "part"}) && stack[1].start.Name == (xml.Name{Local: "object"}):
				match = attribute(stack[1].start, "id") == target.ObjectID && attribute(e, "id") == target.PartID
			}
			if match {
				if int(decoder.InputOffset()) == from {
					return scopedNode{}, fmt.Errorf("self-closing override target is unsupported")
				}
				found = append(found, current)
			}
			stack = stack[:n-1]
		}
	}
	if roots != 1 || len(found) != 1 {
		return scopedNode{}, fmt.Errorf("%s: target object_id=%q part_id=%q plate_id=%q resolves to %d nodes; expected exactly one", ModelSettingsMember, target.ObjectID, target.PartID, target.PlateID, len(found))
	}
	return found[0], nil
}

// SupportedModelOverride follows the Bambu Studio object/part option lists.
func SupportedModelOverride(target ModelTarget, key string) bool {
	if target.PlateID != "" {
		return key == "bed_type"
	}
	switch key {
	case "wall_loops", "sparse_infill_density", "sparse_infill_pattern", "top_shell_layers", "bottom_shell_layers", "extruder",
		"inner_wall_speed", "outer_wall_speed", "sparse_infill_speed", "internal_solid_infill_speed", "top_surface_speed",
		"internal_solid_infill_pattern", "infill_wall_overlap", "bridge_speed",
		"overhang_1_4_speed", "overhang_2_4_speed", "overhang_3_4_speed", "overhang_4_4_speed", "overhang_totally_speed":
		return true
	case "seam_position", "brim_type", "brim_width", "brim_object_gap", "enable_support", "support_type", "support_style",
		"support_threshold_angle", "support_on_build_plate_only", "support_object_xy_distance", "support_top_z_distance",
		"support_bottom_z_distance", "support_interface_top_layers", "support_interface_bottom_layers",
		"support_interface_spacing", "support_bottom_interface_spacing", "support_speed", "support_interface_speed",
		"support_base_pattern_spacing", "raft_layers", "support_remove_small_overhang", "support_expansion",
		"support_critical_regions_only", "support_object_first_layer_gap":
		return target.PartID == ""
	default:
		return false
	}
}

func EncodeModelOverride(target ModelTarget, key string, value json.RawMessage, project map[string]json.RawMessage) (string, error) {
	if target.PlateID != "" {
		var bed string
		json.Unmarshal(value, &bed)
		if bed == "Smooth PEI Plate" {
			bed = "High Temp Plate"
		}
		if key == "bed_type" && (bed == "Textured PEI Plate" || bed == "High Temp Plate" || bed == "Cool Plate" || bed == "Engineering Plate") {
			return bed, nil
		}
		return "", fmt.Errorf("plate scope supports bed_type with a known Bambu plate name")
	}
	if key == "extruder" {
		var pos int
		var filaments []string
		if json.Unmarshal(project["filament_settings_id"], &filaments) != nil || json.Unmarshal(value, &pos) != nil || pos < 1 || pos > len(filaments) || filaments[pos-1] == "" {
			return "", fmt.Errorf("extruder must reference an existing one-based embedded filament position")
		}
		return strconv.Itoa(pos), nil
	}
	if SupportedModelOverride(target, key) {
		return EncodeProcessSetting(key, value)
	}
	if IsFilamentSetting(key) {
		return "", fmt.Errorf("%s is filament-scoped and has no object or part override; use filament_changes in preview_3mf_changes", key)
	}
	return "", fmt.Errorf("setting %q cannot be verified for the requested model scope", key)
}

func ReplaceModelOverride(raw []byte, target ModelTarget, key string, value *string) ([]byte, *string, error) {
	node, err := locateModelNode(raw, target)
	if err != nil {
		return nil, nil, err
	}
	if target.PartID != "" {
		kind := attribute(node.start, "subtype")
		if kind != "normal_part" && kind != "modifier_part" {
			return nil, nil, fmt.Errorf("unsupported part subtype %q", kind)
		}
	}
	from, to := node.closeAt, node.closeAt
	if !bytes.HasPrefix(raw[from:], []byte("</")) {
		return nil, nil, fmt.Errorf("target must have a closing element")
	}
	var old *string
	for _, m := range node.children {
		if attribute(m.element, "key") != key {
			continue
		}
		if old != nil || !plainOverrideAttributes(m.element) || !bytes.HasSuffix(raw[m.start:m.end], []byte("/>")) {
			return nil, nil, fmt.Errorf("ambiguous or unsupported override element")
		}
		previous := attribute(m.element, "value")
		old = &previous
		from, to = m.start, m.end
	}
	if value == nil && old == nil {
		return nil, nil, fmt.Errorf("no explicit override to remove")
	}
	if value != nil && old != nil && *value == *old {
		return nil, old, fmt.Errorf("override is unchanged")
	}
	var s bytes.Buffer
	s.Write(raw[:from])
	if value != nil {
		s.WriteString(`<metadata key="`)
		xml.EscapeText(&s, []byte(key))
		s.WriteString(`" value="`)
		xml.EscapeText(&s, []byte(*value))
		s.WriteString(`"/>`)
	}
	s.Write(raw[to:])
	return s.Bytes(), old, nil
}

func plainOverrideAttributes(el xml.StartElement) bool {
	if len(el.Attr) != 2 {
		return false
	}
	a, b := el.Attr[0].Name, el.Attr[1].Name
	key, value := xml.Name{Local: "key"}, xml.Name{Local: "value"}
	return (a == key && b == value) || (a == value && b == key)
}
