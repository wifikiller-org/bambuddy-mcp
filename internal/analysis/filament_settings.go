package analysis

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// FilamentChange addresses one filament-scoped project setting at a one-based
// filament position. Bambu stores these settings as arrays per position.
type FilamentChange struct {
	Position int    `json:"position" jsonschema:"One-based filament position in the project's filament list"`
	Key      string `json:"key" jsonschema:"Filament-scoped setting key"`
	Value    any    `json:"value" jsonschema:"Typed value: integers for temperatures and fan percentages, numbers for flow, booleans for switches, overhang_fan_threshold as a percentage string"`
}

type FilamentSettingChange struct {
	Position int             `json:"position"`
	Key      string          `json:"key"`
	Profile  string          `json:"filament_profile"`
	Indices  []int           `json:"array_indices"`
	Before   json.RawMessage `json:"before"`
	After    json.RawMessage `json:"after"`
}

type filamentRule struct {
	unit     string
	min, max float64
	integer  bool
	boolean  bool
	choices  string
}

// Types and ranges follow Bambu Studio 02.08.02.61 PrintConfig.cpp. Nozzle
// temperatures use 500 °C instead of the internal 1500 °C limit; flow ratio
// and speeds without an upstream minimum or maximum use the bounds listed here.
var filamentRules = map[string]filamentRule{
	"nozzle_temperature":                     {unit: "°C", min: 0, max: 500, integer: true},
	"nozzle_temperature_initial_layer":       {unit: "°C", min: 0, max: 500, integer: true},
	"cool_plate_temp":                        {unit: "°C", min: 0, max: 120, integer: true},
	"cool_plate_temp_initial_layer":          {unit: "°C", min: 0, max: 120, integer: true},
	"eng_plate_temp":                         {unit: "°C", min: 0, max: 120, integer: true},
	"eng_plate_temp_initial_layer":           {unit: "°C", min: 0, max: 120, integer: true},
	"hot_plate_temp":                         {unit: "°C", min: 0, max: 120, integer: true},
	"hot_plate_temp_initial_layer":           {unit: "°C", min: 0, max: 120, integer: true},
	"textured_plate_temp":                    {unit: "°C", min: 0, max: 120, integer: true},
	"textured_plate_temp_initial_layer":      {unit: "°C", min: 0, max: 120, integer: true},
	"textured_cool_plate_temp":               {unit: "°C", min: 0, max: 120, integer: true},
	"textured_cool_plate_temp_initial_layer": {unit: "°C", min: 0, max: 120, integer: true},
	"supertack_plate_temp":                   {unit: "°C", min: 0, max: 120, integer: true},
	"supertack_plate_temp_initial_layer":     {unit: "°C", min: 0, max: 120, integer: true},
	"filament_max_volumetric_speed":          {unit: "mm³/s", min: 0, max: 200},
	"filament_flow_ratio":                    {min: 0.01, max: 2},
	"fan_min_speed":                          {unit: "%", min: 0, max: 100, integer: true},
	"fan_max_speed":                          {unit: "%", min: 0, max: 100, integer: true},
	"overhang_fan_speed":                     {unit: "%", min: 0, max: 100, integer: true},
	"overhang_fan_threshold":                 {choices: "0% 10% 25% 50% 75% 95%"},
	"enable_overhang_bridge_fan":             {boolean: true},
	"close_fan_the_first_x_layers":           {unit: "layers", min: 0, max: 100000, integer: true},
	"full_fan_speed_layer":                   {unit: "layer", min: 0, max: 100000, integer: true},
	"slow_down_for_layer_cooling":            {boolean: true},
	"slow_down_layer_time":                   {unit: "s", min: 0, max: 1000, integer: true},
	"slow_down_min_speed":                    {unit: "mm/s", min: 0, max: 1000},
}

// Bambu indexes these per filament and extruder variant through
// filament_self_index (filament_options_with_variant).
var filamentVariantKeys = map[string]bool{
	"nozzle_temperature": true, "nozzle_temperature_initial_layer": true, "filament_flow_ratio": true,
	"filament_max_volumetric_speed": true, "slow_down_min_speed": true,
}

func IsFilamentSetting(key string) bool { _, ok := filamentRules[key]; return ok }
func IsProcessSetting(key string) bool  { _, ok := processRules[key]; return ok }

// FilamentSettingKeys lists the supported filament-scoped keys.
func FilamentSettingKeys() []string {
	keys := make([]string, 0, len(filamentRules))
	for key := range filamentRules {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// EncodeFilamentSetting validates and converts one typed filament value to the
// string representation used in Bambu profile JSON.
func EncodeFilamentSetting(key string, raw json.RawMessage) (string, error) {
	r, ok := filamentRules[key]
	if !ok {
		if IsProcessSetting(key) {
			return "", fmt.Errorf("%s is a process setting; use changes instead of filament_changes", key)
		}
		return "", fmt.Errorf("unsupported filament setting %q", key)
	}
	switch {
	case r.choices != "":
		var choice string
		if json.Unmarshal(raw, &choice) == nil {
			for _, value := range strings.Fields(r.choices) {
				if choice == value {
					return choice, nil
				}
			}
		}
		return "", fmt.Errorf("%s requires one of %s", key, r.choices)
	case r.boolean:
		var b *bool
		if json.Unmarshal(raw, &b) != nil || b == nil {
			return "", fmt.Errorf("%s requires a boolean", key)
		}
		if *b {
			return "1", nil
		}
		return "0", nil
	}
	var n *float64
	if json.Unmarshal(raw, &n) != nil || n == nil || math.IsNaN(*n) || math.IsInf(*n, 0) || *n < r.min || *n > r.max || (r.integer && math.Trunc(*n) != *n) {
		kind := "a number"
		if r.integer {
			kind = "an integer"
		}
		return "", fmt.Errorf("%s requires %s in %g–%g %s", key, kind, r.min, r.max, r.unit)
	}
	return strconv.FormatFloat(*n, 'f', -1, 64), nil
}

func stringArray(cfg map[string]json.RawMessage, key string) ([]string, bool) {
	var values []string
	if raw, ok := cfg[key]; !ok || json.Unmarshal(raw, &values) != nil {
		return nil, false
	}
	return values, true
}

func filamentIndices(cfg map[string]json.RawMessage, key string, position, filaments int, length int) ([]int, error) {
	if self, ok := stringArray(cfg, "filament_self_index"); ok && filamentVariantKeys[key] {
		if len(self) != length {
			return nil, fmt.Errorf("%s has %d entries but filament_self_index has %d; the variant layout is ambiguous", key, length, len(self))
		}
		var out []int
		for i, raw := range self {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > filaments {
				return nil, fmt.Errorf("invalid filament_self_index entry %q", raw)
			}
			if n == position {
				out = append(out, i)
			}
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("%s has no variant entry for filament position %d", key, position)
		}
		return out, nil
	}
	if length != filaments {
		return nil, fmt.Errorf("%s has %d entries for %d filament positions; the array layout is ambiguous", key, length, filaments)
	}
	return []int{position - 1}, nil
}

// ApplyFilamentChanges edits only the addressed array entries in cfg.
func ApplyFilamentChanges(cfg map[string]json.RawMessage, changes []FilamentChange) ([]FilamentSettingChange, []string, error) {
	if len(changes) == 0 {
		return nil, nil, nil
	}
	profiles, ok := stringArray(cfg, "filament_settings_id")
	if !ok || len(profiles) == 0 {
		return nil, nil, fmt.Errorf("embedded filament profile list unavailable")
	}
	seen := map[string]bool{}
	var plan []FilamentSettingChange
	touched := map[int]bool{}
	for _, change := range changes {
		if change.Position < 1 || change.Position > len(profiles) {
			return nil, nil, fmt.Errorf("filament position %d is outside 1–%d", change.Position, len(profiles))
		}
		id := fmt.Sprintf("%d/%s", change.Position, change.Key)
		if seen[id] {
			return nil, nil, fmt.Errorf("duplicate filament change %s", id)
		}
		seen[id] = true
		raw, err := json.Marshal(change.Value)
		if err != nil {
			return nil, nil, err
		}
		value, err := EncodeFilamentSetting(change.Key, raw)
		if err != nil {
			return nil, nil, err
		}
		values, ok := stringArray(cfg, change.Key)
		if !ok {
			return nil, nil, fmt.Errorf("%s is not embedded as a filament array; its project representation cannot be established", change.Key)
		}
		indices, err := filamentIndices(cfg, change.Key, change.Position, len(profiles), len(values))
		if err != nil {
			return nil, nil, err
		}
		before := cfg[change.Key]
		unchanged := true
		for _, i := range indices {
			unchanged = unchanged && values[i] == value
			values[i] = value
		}
		if unchanged {
			continue
		}
		after, err := json.Marshal(values)
		if err != nil {
			return nil, nil, err
		}
		cfg[change.Key] = after
		touched[change.Position] = true
		plan = append(plan, FilamentSettingChange{Position: change.Position, Key: change.Key, Profile: profiles[change.Position-1], Indices: indices, Before: before, After: after})
	}
	var warnings []string
	for position := range touched {
		value := func(key string) (float64, bool) {
			values, ok := stringArray(cfg, key)
			if !ok {
				return 0, false
			}
			indices, err := filamentIndices(cfg, key, position, len(profiles), len(values))
			if err != nil {
				return 0, false
			}
			n, err := strconv.ParseFloat(values[indices[0]], 64)
			return n, err == nil
		}
		if lo, ok := value("fan_min_speed"); ok {
			if hi, ok := value("fan_max_speed"); ok && lo > hi {
				return nil, nil, fmt.Errorf("filament position %d: fan_min_speed %g exceeds fan_max_speed %g", position, lo, hi)
			}
		}
		low, okLow := value("nozzle_temperature_range_low")
		high, okHigh := value("nozzle_temperature_range_high")
		for _, key := range []string{"nozzle_temperature", "nozzle_temperature_initial_layer"} {
			if t, ok := value(key); ok && okLow && okHigh && (t < low || t > high) {
				warnings = append(warnings, fmt.Sprintf("filament position %d: %s %g °C is outside the profile range %g–%g °C", position, key, t, low, high))
			}
		}
	}
	sort.Strings(warnings)
	return plan, warnings, nil
}
