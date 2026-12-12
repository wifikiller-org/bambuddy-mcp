package analysis

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

type MergeConflict struct {
	Source   int             `json:"source"`
	Key      string          `json:"key"`
	Baseline json.RawMessage `json:"baseline,omitempty"`
	Value    json.RawMessage `json:"value,omitempty"`
	Reason   string          `json:"reason"`
}

type MergeSettingResolution struct {
	Key    string `json:"key" jsonschema:"Exact supported process key to make uniform; this intentionally changes source settings"`
	Source int    `json:"source" jsonschema:"One-based source whose value to use for this key"`
}

func equalJSON(a, b json.RawMessage) bool {
	var x, y bytes.Buffer
	return a == nil && b == nil || json.Compact(&x, a) == nil && json.Compact(&y, b) == nil && bytes.Equal(x.Bytes(), y.Bytes())
}

func mergeKeys(cfgs []map[string]json.RawMessage) []string {
	keys := map[string]bool{}
	for _, cfg := range cfgs {
		for k := range cfg {
			keys[k] = true
		}
	}
	out := make([]string, 0, len(keys))
	for k := range keys {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func mergeFilamentColumn(key string) bool {
	switch key {
	case "filament_settings_id", "filament_colour", "filament_type", "filament_ids", "filament_vendor", "filament_cost",
		"filament_density", "filament_diameter", "filament_soluble", "filament_is_support", "filament_extruder_variant",
		"filament_start_gcode", "filament_end_gcode", "filament_notes", "filament_colour_type", "filament_multi_colour":
		return true
	}
	return IsFilamentSetting(key)
}

func mergeJSONVector(raw json.RawMessage, size int) ([]json.RawMessage, bool) {
	var out []json.RawMessage
	return out, json.Unmarshal(raw, &out) == nil && len(out) == size
}

func mergeConfigs(cfgs []map[string]json.RawMessage, plan *MergePlan, resolutions []MergeSettingResolution) (map[string]json.RawMessage, error) {
	base := cfgs[0]
	out := make(map[string]json.RawMessage, len(base))
	for k, v := range base {
		out[k] = v
	}
	choices := map[string]int{}
	for _, r := range resolutions {
		if !IsProcessSetting(r.Key) || r.Source < 1 || r.Source > len(cfgs) || choices[r.Key] != 0 {
			return nil, fmt.Errorf("invalid or duplicate process resolution for %q", r.Key)
		}
		// These options can embed filament indices; accepting a raw source
		// value before remapping would not mean the same thing.
		if strings.Contains(r.Key, "filament") {
			return nil, fmt.Errorf("%s cannot be explicitly unified", r.Key)
		}
		choices[r.Key] = r.Source
	}
	keys := mergeKeys(cfgs)
	profiles, ok := stringArray(base, "filament_settings_id")
	if !ok || len(profiles) == 0 || len(profiles) > 32 {
		return nil, fmt.Errorf("merge requires 1–32 embedded filament positions")
	}
	for i, cfg := range cfgs {
		if cfg["printer_settings_id"] == nil || cfg["print_settings_id"] == nil || cfg["layer_height"] == nil || cfg["curr_bed_type"] == nil {
			return nil, fmt.Errorf("source %d has incomplete embedded machine/process/bed settings", i+1)
		}
		if diam, ok := stringArray(cfg, "nozzle_diameter"); !ok || len(diam) == 0 {
			return nil, fmt.Errorf("source %d has no embedded nozzle diameters", i+1)
		}
		p, ok := stringArray(cfg, "filament_settings_id")
		if !ok || len(p) != len(profiles) {
			plan.Conflicts = append(plan.Conflicts, MergeConflict{i + 1, "filament_settings_id", base["filament_settings_id"], cfg["filament_settings_id"], "different filament table widths cannot be merged losslessly"})
			continue
		}
		mapping := make([]int, len(p)+1)
		for j := 1; j < len(mapping); j++ {
			mapping[j] = j
		}
		allEqual := true
		for _, key := range keys {
			if mergeFilamentColumn(key) && !equalJSON(base[key], cfg[key]) {
				allEqual = false
				break
			}
		}
		if !allEqual {
			mapped, err := matchMergeFilaments(base, cfg, keys, len(p))
			if err != nil {
				plan.Conflicts = append(plan.Conflicts, MergeConflict{i + 1, "filament_profiles", base["filament_settings_id"], cfg["filament_settings_id"], err.Error()})
			} else {
				mapping = mapped
			}
		}
		plan.Sources[i].Filaments = mapping[1:]
		if !identityFilaments(mapping) {
			plan.Sources[i].FilamentCompatibility = "permutation_of_identical_embedded_profiles"
		} else if allEqual {
			plan.Sources[i].FilamentCompatibility = "identical"
		} else {
			plan.Sources[i].FilamentCompatibility = "conflict"
		}
	}
	for _, key := range keys {
		if mergeFilamentColumn(key) || key == "wipe_tower_x" || key == "wipe_tower_y" {
			continue
		}
		if slices.Contains([]string{"support_filament", "support_interface_filament", "wall_filament", "sparse_infill_filament", "solid_infill_filament"}, key) {
			mergeGlobalFilamentReference(cfgs, plan, key)
			continue
		}
		choice := choices[key]
		different := false
		for i, cfg := range cfgs[1:] {
			if equalJSON(base[key], cfg[key]) {
				continue
			}
			different = true
			if choice == 0 {
				reason := "global, unknown, or index-dependent setting differs; no proven lossless override"
				if IsProcessSetting(key) && !strings.Contains(key, "filament") {
					reason += "; explicit uniform process resolution is available"
				}
				plan.Conflicts = append(plan.Conflicts, MergeConflict{i + 2, key, base[key], cfg[key], reason})
			}
		}
		if !different {
			plan.IdenticalSettings = append(plan.IdenticalSettings, key)
		}
		if choice != 0 {
			if !different || cfgs[choice-1][key] == nil {
				return nil, fmt.Errorf("resolution for %s does not choose a recorded value of a conflicting setting", key)
			}
			out[key] = cfgs[choice-1][key]
			plan.Resolutions = append(plan.Resolutions, MergeSettingResolution{key, choice})
			delete(choices, key)
		}
	}
	if len(choices) != 0 {
		return nil, fmt.Errorf("process resolution refers to an absent or non-resolvable key")
	}
	return out, nil
}

func mergeGlobalFilamentReference(cfgs []map[string]json.RawMessage, plan *MergePlan, key string) {
	var baseline string
	validBaseline, compatible := true, true
	for i, cfg := range cfgs {
		mapping := plan.Sources[i].Filaments
		if len(mapping) == 0 {
			compatible = false
			continue
		}
		raw := cfg[key]
		position := ""
		if raw != nil {
			var text string
			if json.Unmarshal(raw, &text) != nil {
				text = string(bytes.TrimSpace(raw))
			}
			var err error
			position, err = mergeFilamentID(text, append([]int{0}, mapping...))
			if err != nil {
				plan.Conflicts = append(plan.Conflicts, MergeConflict{i + 1, key, cfgs[0][key], raw, err.Error()})
				if i == 0 {
					validBaseline = false
				}
				compatible = false
				continue
			}
		}
		if i == 0 {
			baseline = position
		} else if validBaseline && position != baseline {
			plan.Conflicts = append(plan.Conflicts, MergeConflict{i + 1, key, cfgs[0][key], raw, "global support filament differs after mapping to result positions"})
			compatible = false
		}
	}
	if compatible {
		plan.IdenticalSettings = append(plan.IdenticalSettings, key)
	}
}

func identityFilaments(mapping []int) bool {
	for i, to := range mapping {
		if i != to {
			return false
		}
	}
	return true
}

func matchMergeFilaments(base, src map[string]json.RawMessage, keys []string, count int) ([]int, error) {
	for _, cfg := range []map[string]json.RawMessage{base, src} {
		if raw := cfg["filament_self_index"]; raw != nil {
			v, ok := stringArray(cfg, "filament_self_index")
			if !ok || len(v) != count {
				return nil, fmt.Errorf("ambiguous filament variants")
			}
			for i, value := range v {
				if value != fmt.Sprint(i+1) {
					return nil, fmt.Errorf("ambiguous filament variants")
				}
			}
		}
	}
	mapping := make([]int, count+1)
	valid := make([][]bool, count)
	for j := range valid {
		valid[j] = make([]bool, count)
		for i := range valid[j] {
			valid[j][i] = true
		}
	}
	for _, key := range keys {
		if !mergeFilamentColumn(key) {
			continue
		}
		a, aOK := mergeJSONVector(base[key], count)
		b, bOK := mergeJSONVector(src[key], count)
		if !aOK || !bOK {
			return nil, fmt.Errorf("cannot establish complete per-position values for %s", key)
		}
		for j := range b {
			for i := range a {
				valid[j][i] = valid[j][i] && equalJSON(a[i], b[j])
			}
		}
	}
	used := map[int]bool{}
	for j, matches := range valid {
		for i, equal := range matches {
			if equal {
				if mapping[j+1] != 0 {
					return nil, fmt.Errorf("ambiguous duplicate filament profile at position %d", j+1)
				}
				mapping[j+1] = i + 1
			}
		}
		if mapping[j+1] == 0 || used[mapping[j+1]] {
			return nil, fmt.Errorf("filament position %d has no unique identical full profile; color and material are insufficient", j+1)
		}
		used[mapping[j+1]] = true
	}
	if !identityFilaments(mapping) {
		// Unknown vectors might be filament-indexed even when their bytes
		// are equal. Only allow opaque vectors if invariant under this map.
		for _, key := range keys {
			if mergeFilamentColumn(key) || slices.Contains([]string{"filament_self_index", "printable_area", "wipe_tower_x", "wipe_tower_y", "nozzle_diameter"}, key) {
				continue
			}
			v, ok := mergeJSONVector(src[key], count)
			if !ok {
				if count > 1 && strings.HasPrefix(string(src[key]), "[") && (strings.Contains(key, "filament") || strings.HasPrefix(key, "flush_")) {
					return nil, fmt.Errorf("cannot permute index-dependent setting %s", key)
				}
				continue
			}
			for j, i := range mapping[1:] {
				if !equalJSON(v[j], v[i-1]) {
					return nil, fmt.Errorf("cannot permute unclassified setting %s", key)
				}
			}
		}
	}
	return mapping, nil
}
