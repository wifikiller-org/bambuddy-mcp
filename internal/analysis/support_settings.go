package analysis

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
)

const SupportDefinitionVersion = "Bambu Studio 02.09.01.70"

type ProcessParameterDefinition struct {
	Type      string   `json:"type"`
	Unit      string   `json:"unit,omitempty"`
	Minimum   float64  `json:"minimum"`
	Maximum   float64  `json:"maximum"`
	Choices   []string `json:"choices,omitempty"`
	Scopes    []string `json:"scopes"`
	Automatic *int     `json:"automatic_value,omitempty"`
}

func ProcessParameterDefinitions() map[string]ProcessParameterDefinition {
	out := map[string]ProcessParameterDefinition{}
	for key, rule := range processRules {
		d := ProcessParameterDefinition{Type: "number", Unit: rule.unit, Minimum: rule.min, Maximum: rule.max, Scopes: []string{"process_profile", "project", "slice_process_override"}}
		switch {
		case rule.choices != "":
			d.Type, d.Choices = "string", settingChoices(rule)
		case rule.unit == "bool":
			d.Type = "boolean"
		case rule.integer:
			d.Type = "integer"
		}
		if SupportedModelOverride(ModelTarget{ObjectID: "object"}, key) {
			d.Scopes = append(d.Scopes, "object")
		}
		if SupportedModelOverride(ModelTarget{ObjectID: "object", PartID: "part"}, key) {
			d.Scopes = append(d.Scopes, "part")
		}
		switch key {
		case "tree_support_wall_count":
			value := -1
			d.Automatic = &value
		case "support_filament", "support_interface_filament":
			value := 0
			d.Automatic = &value
		}
		out[key] = d
	}
	return out
}

func ProcessSettingKeys() []string {
	keys := make([]string, 0, len(processRules))
	for key := range processRules {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// ValidateSequentialConfiguration checks only combinations established by
// the pinned Bambu Studio definitions; absent values remain unknown.
func ValidateSequentialConfiguration(settings map[string]json.RawMessage) error {
	if configText(settings["print_sequence"]) == "by object" && configText(settings["timelapse_type"]) == "1" {
		return fmt.Errorf("print_sequence by object is incompatible with smooth timelapse (timelapse_type=1) for multiple objects")
	}
	return nil
}

// ValidateSupportFilament uses project positions, never AMS or spool IDs.
// Zero is the slicer's current/default filament, not the first position.
func ValidateSupportFilament(key, value string, project map[string]json.RawMessage) error {
	if key != "support_filament" && key != "support_interface_filament" {
		return nil
	}
	position, err := strconv.Atoi(value)
	if err != nil || position < 0 {
		return fmt.Errorf("%s requires a nonnegative integer project filament position", key)
	}
	if position == 0 {
		return nil
	}
	var names []string
	if json.Unmarshal(project["filament_settings_id"], &names) != nil || position > len(names) || strings.TrimSpace(names[position-1]) == "" {
		return fmt.Errorf("%s=%d does not reference an existing one-based project filament position (0 means automatic); AMS and spool IDs are not accepted", key, position)
	}
	return nil
}

type SettingLayer struct {
	Source string `json:"source"`
	Value  string `json:"value"`
}

type ScopedSettingEvidence struct {
	Target      ModelTarget    `json:"target"`
	Key         string         `json:"key"`
	Layers      []SettingLayer `json:"recorded_layers"`
	Resolved    string         `json:"resolved_configuration"`
	Source      string         `json:"resolved_source"`
	Shadowed    bool           `json:"shadows_global"`
	Effective   string         `json:"effective_slicer_value"`
	Unsupported bool           `json:"unsupported_explicit_scope,omitempty"`
}

// ResolveModelSettings reports recorded configuration inheritance, not
// geometry-dependent normalization or the config actually used for a path.
func ResolveModelSettings(model ModelSettings, project, profile, defaults map[string]json.RawMessage) []ScopedSettingEvidence {
	out := []ScopedSettingEvidence{}
	keys := ProcessSettingKeys()
	globalLayers := make(map[string][]SettingLayer, len(keys))
	for _, key := range keys {
		for _, layer := range []struct {
			source string
			values map[string]json.RawMessage
		}{{"standard_profile", defaults}, {"process_profile", profile}, {"project", project}} {
			if raw := layer.values[key]; raw != nil {
				globalLayers[key] = append(globalLayers[key], SettingLayer{layer.source, configText(raw)})
			}
		}
	}
	for _, object := range model.Objects {
		target := ModelTarget{ObjectID: object.ID}
		for _, key := range keys {
			if !SupportedModelOverride(target, key) {
				continue
			}
			row := resolveObjectSetting(object, key, globalLayers[key])
			if len(row.Layers) > 0 {
				out = append(out, row)
			}
		}
		for _, part := range object.Parts {
			partTarget := ModelTarget{ObjectID: object.ID, PartID: part.ID}
			for _, key := range slices.Sorted(maps.Keys(part.Settings)) {
				if !IsProcessSetting(key) || !SupportedModelOverride(target, key) {
					continue
				}
				global := globalLayers[key]
				row := resolveObjectSetting(object, key, global)
				row.Target = partTarget
				value := part.Settings[key]
				row.Layers = append(slices.Clip(row.Layers), SettingLayer{"part", value})
				if SupportedModelOverride(partTarget, key) {
					row.Shadowed = settingShadowsGlobal(key, value, global)
					row.Resolved, row.Source = value, "part"
				} else {
					row.Unsupported = true
				}
				out = append(out, row)
			}
		}
	}
	return out
}

func resolveObjectSetting(object ModelObject, key string, global []SettingLayer) ScopedSettingEvidence {
	row := ScopedSettingEvidence{Target: ModelTarget{ObjectID: object.ID}, Key: key, Layers: global,
		Effective: "unknown: configuration inheritance is not per-object slice or toolpath evidence"}
	if len(global) > 0 {
		last := global[len(global)-1]
		row.Resolved, row.Source = last.Value, last.Source
	}
	if value, ok := object.Settings[key]; ok {
		row.Layers = append(slices.Clip(global), SettingLayer{"object", value})
		row.Shadowed = settingShadowsGlobal(key, value, global)
		row.Resolved, row.Source = value, "object"
	}
	return row
}

func settingShadowsGlobal(key, value string, global []SettingLayer) bool {
	return len(global) > 0 && global[len(global)-1].Value != "" && !SameProcessConfigValue(key, global[len(global)-1].Value, value)
}

func ModelOverrideWarnings(model ModelSettings, changes map[string]string) []string {
	return ModelOverrideWarningsForPlate(model, changes, 0)
}

// ModelOverrideWarningsForPlate limits plate metadata warnings to the sliced
// plate; zero retains project-wide warnings.
func ModelOverrideWarningsForPlate(model ModelSettings, changes map[string]string, selectedPlate int) []string {
	warnings := []string{}
	project := map[string]json.RawMessage{}
	for key, value := range changes {
		project[key], _ = json.Marshal(value)
	}
	for _, row := range ResolveModelSettings(model, project, nil, nil) {
		if row.Shadowed && (row.Target.PartID == "" || row.Source == "part") {
			target := "object " + row.Target.ObjectID
			if row.Target.PartID != "" {
				target += " part " + row.Target.PartID
			}
			warnings = append(warnings, fmt.Sprintf("global %s=%s is shadowed by %s=%s; explicitly change or remove this override", row.Key, changes[row.Key], target, row.Resolved))
		}
		if row.Unsupported {
			warnings = append(warnings, fmt.Sprintf("object %s part %s contains unsupported %s metadata; it is not evidence of an effective part override", row.Target.ObjectID, row.Target.PartID, row.Key))
		}
	}
	for _, plate := range model.Plates {
		if selectedPlate != 0 && plate.Settings["plater_id"] != strconv.Itoa(selectedPlate) {
			continue
		}
		for _, key := range slices.Sorted(maps.Keys(changes)) {
			value := changes[key]
			if recorded, ok := plate.Settings[key]; ok && !SameProcessConfigValue(key, value, recorded) {
				warnings = append(warnings, fmt.Sprintf("global %s=%s differs from plate %s metadata %s=%s; effective plate settings are not verified", key, value, plate.Settings["plater_id"], key, recorded))
			}
		}
	}
	return warnings
}

func SupportConfigurationWarnings(model ModelSettings, project map[string]json.RawMessage) []string {
	warnings := []string{}
	if !SameConfigValue(configText(project["enable_prime_tower"]), "1") {
		return warnings
	}
	projectHeight := configText(project["layer_height"])
	for _, object := range model.Objects {
		heightValue, explicit := object.Settings["layer_height"]
		if !explicit {
			heightValue = projectHeight
		}
		height, err := strconv.ParseFloat(heightValue, 64)
		if err != nil || height <= 0 || math.IsNaN(height) || math.IsInf(height, 0) {
			warnings = append(warnings, fmt.Sprintf("object %s: prime tower is enabled but layer height is unavailable; support Z-gap rounding cannot be evaluated", object.ID))
			continue
		}
		for _, key := range []string{"support_bottom_z_distance", "support_top_z_distance"} {
			value, explicit := object.Settings[key]
			if !explicit {
				value = configText(project[key])
			}
			gap, err := strconv.ParseFloat(value, 64)
			if err == nil && !math.IsNaN(gap) && !math.IsInf(gap, 0) && math.Abs(gap/height-math.Round(gap/height)) > 1e-8 {
				warnings = append(warnings, fmt.Sprintf("object %s: %s=%s mm is not a multiple of layer_height=%g mm; prime tower disables independent support layer height in %s, so the actual gap may be rounded", object.ID, key, value, height, SupportDefinitionVersion))
			}
		}
	}
	return warnings
}

type ModelSettingChange struct {
	Target ModelTarget `json:"target"`
	Key    string      `json:"key"`
	Value  any         `json:"value,omitempty" jsonschema:"Typed new value; omit for removal"`
	Remove bool        `json:"remove,omitempty" jsonschema:"Explicitly remove only this override"`
}

type ModelSettingDelta struct {
	Target ModelTarget `json:"target"`
	Key    string      `json:"key"`
	Before *string     `json:"before"`
	After  *string     `json:"after"`
}

func ApplyModelSettingChanges(raw []byte, project map[string]json.RawMessage, changes []ModelSettingChange) ([]byte, []ModelSettingDelta, error) {
	if len(changes) > 128 {
		return nil, nil, fmt.Errorf("provide up to 128 model_changes")
	}
	deltas := []ModelSettingDelta{}
	seen := map[string]bool{}
	for _, change := range changes {
		t := change.Target
		identity := fmt.Sprintf("%q/%q/%q/%q", t.ObjectID, t.PartID, t.PlateID, change.Key)
		if seen[identity] || (t.ObjectID == "") == (t.PlateID == "") || (t.PartID != "" && t.ObjectID == "") {
			return nil, nil, fmt.Errorf("duplicate or ambiguous model_changes target")
		}
		seen[identity] = true
		if change.Key == "extruder" && t.PartID != "" && !change.Remove {
			var model ModelSettings
			if err := decodeEvidenceXML(raw, "config", &model); err != nil {
				return nil, nil, err
			}
			for _, object := range model.Objects {
				if object.ID == t.ObjectID && len(object.Parts) == 1 {
					return nil, nil, fmt.Errorf("set extruder at object scope for a single-part object")
				}
			}
		}
		if change.Remove == (change.Value != nil) || !SupportedModelOverride(t, change.Key) {
			return nil, nil, fmt.Errorf("model_changes %s requires a supported scope and either value or remove", change.Key)
		}
		var value *string
		if !change.Remove {
			encoded, err := json.Marshal(change.Value)
			if err != nil {
				return nil, nil, err
			}
			text, err := EncodeModelOverride(t, change.Key, encoded, project)
			if err != nil {
				return nil, nil, err
			}
			value = &text
		}
		next, before, err := ReplaceModelOverride(raw, t, change.Key, value)
		if err != nil {
			return nil, nil, fmt.Errorf("model_changes %s: %w", change.Key, err)
		}
		raw = next
		deltas = append(deltas, ModelSettingDelta{t, change.Key, before, value})
	}
	return raw, deltas, nil
}
