package analysis

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
)

type SupportPathEvidence struct {
	State            string                        `json:"state"`
	Features         map[string]map[string]float64 `json:"feature_path_mm_by_gcode_tool,omitempty"`
	ProjectPositions map[string]int                `json:"gcode_tool_to_project_position,omitempty"`
	Assignments      map[string]string             `json:"uniform_support_assignments,omitempty"`
	Failures         []string                      `json:"failures"`
	Unknown          []string                      `json:"unknown"`
}

func ValidateProjectSupportAssignments(model ModelSettings, project map[string]json.RawMessage) error {
	for _, key := range []string{"support_filament", "support_interface_filament"} {
		if raw := project[key]; raw != nil {
			if err := ValidateSupportFilament(key, configText(raw), project); err != nil {
				return err
			}
		}
		for _, object := range model.Objects {
			if value, ok := object.Settings[key]; ok {
				if err := ValidateSupportFilament(key, value, project); err != nil {
					return fmt.Errorf("object %s: %w", object.ID, err)
				}
			}
		}
	}
	return nil
}

// SupportPathChecks deliberately maps tools only for the verified single-nozzle
// A1 configuration with an unchanged full, ordered filament vector.
func SupportPathChecks(ctx context.Context, data []byte, model ModelSettings, project map[string]json.RawMessage) SupportPathEvidence {
	layers, _, err := ParseLayers(ctx, data, 0)
	if err != nil {
		return SupportPathEvidence{State: "unknown", Failures: []string{}, Unknown: []string{err.Error()}}
	}
	return supportPathChecks(data, model, project, layers)
}

func supportPathChecks(data []byte, model ModelSettings, project map[string]json.RawMessage, layers LayerReport) SupportPathEvidence {
	out := SupportPathEvidence{State: "unknown", Failures: []string{}, Unknown: []string{}}
	out.Features = layers.FeatureToolPathMM
	config := GCodeConfigBlock(data)
	var names []string
	var printer string
	json.Unmarshal(project["printer_model"], &printer)
	json.Unmarshal(project["filament_settings_id"], &names)
	var nozzles []string
	json.Unmarshal(project["nozzle_diameter"], &nozzles)
	var selfIndices []string
	json.Unmarshal(project["filament_self_index"], &selfIndices)
	canonical := len(selfIndices) == len(names)
	for i, value := range selfIndices {
		canonical = canonical && value == strconv.Itoa(i+1)
	}
	mapping := printer == "Bambu Lab A1" && config["printer_model"] == printer && len(nozzles) == 1 && len(names) > 0 &&
		canonical && SameConfigValue(string(project["filament_settings_id"]), config["filament_settings_id"]) &&
		SameConfigValue(string(project["filament_self_index"]), config["filament_self_index"])
	if mapping {
		out.ProjectPositions = map[string]int{}
		for i := range names {
			out.ProjectPositions[strconv.Itoa(i)] = i + 1
		}
	} else {
		out.Unknown = append(out.Unknown, "G-code T indices cannot be mapped unambiguously to project positions; AMS/spool mapping is never inferred")
	}
	out.Assignments = map[string]string{}
	for _, key := range []string{"support_filament", "support_interface_filament"} {
		global := configText(project[key])
		value := global
		uniform := true
		for i, object := range model.Objects {
			resolved := global
			if explicit, ok := object.Settings[key]; ok {
				resolved = explicit
			}
			if i == 0 {
				value = resolved
			}
			uniform = uniform && SameConfigValue(value, resolved)
		}
		if !uniform || value == "" {
			out.Unknown = append(out.Unknown, key+": object-dependent assignment; paths have no verified object attribution")
			continue
		}
		out.Assignments[key] = value
		position, err := strconv.Atoi(value)
		if err != nil || position < 0 || position > len(names) {
			out.Unknown = append(out.Unknown, key+": invalid or unavailable recorded assignment")
			continue
		}
		feature := "support"
		if key == "support_interface_filament" {
			feature = "support_interface"
		}
		tools := out.Features[feature]
		if len(tools) == 0 {
			out.Unknown = append(out.Unknown, feature+": no positively extruding labeled paths observed")
		}
		if position == 0 {
			out.Unknown = append(out.Unknown, key+": automatic/current filament is not a fixed material assignment")
			continue
		}
		if mapping {
			for tool, distance := range tools {
				actual, known := out.ProjectPositions[tool]
				if !known {
					out.Unknown = append(out.Unknown, feature+": unknown/unselected tool "+tool)
				} else if distance > 0 && actual != position {
					out.Failures = append(out.Failures, fmt.Sprintf("%s paths use project filament %d, configured %d", feature, actual, position))
				}
			}
		}
	}
	if layers.UnsupportedArcs > 0 {
		out.Unknown = append(out.Unknown, "unsupported arcs make path evidence incomplete")
	}
	out.Unknown = append(out.Unknown, "support brim may share Support labels; absent explicit support-brim labels cannot prove its absence", "firmware conditions, physical materials and mechanical stability are not verified")
	if len(out.Failures) > 0 {
		out.State = "mismatch"
	} else {
		out.State = "observed_paths_with_limits"
	}
	return out
}
