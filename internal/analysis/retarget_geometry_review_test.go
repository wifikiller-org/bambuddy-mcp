package analysis

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestRetargetRejectsTargetExtruderAssignments(t *testing.T) {
	for _, category := range []string{"machine", "filament"} {
		for _, key := range retargetExtruderKeys {
			t.Run(category+"/"+key, func(t *testing.T) {
				source, req := retargetFixture(t)
				if category == "machine" {
					req.Machine.Values[key] = json.RawMessage(`["0"]`)
				} else {
					req.Filaments[0].Values[key] = json.RawMessage(`["0"]`)
				}
				if _, _, err := RetargetProject(context.Background(), source, req); err == nil || !strings.Contains(err.Error(), "unsupported extruder assignment") {
					t.Fatalf("assignment %s accepted: %v", key, err)
				}
			})
		}
	}
}

func TestRetargetExclusionVolumes(t *testing.T) {
	for _, test := range []struct {
		key, value string
		valid      bool
	}{
		{"bed_exclude_volumes", `""`, true},
		{"bed_exclude_volumes", `"1x1,2x2"`, false},
		{"bed_exclude_volumes", `null`, false},
		{"bed_exclude_volumes", `[]`, false},
		{"extruder_bed_exclude_volumes", `[""]`, true},
		{"extruder_bed_exclude_volumes", `[]`, true},
		{"extruder_bed_exclude_volumes", `["1x1,2x2"]`, false},
		{"extruder_bed_exclude_volumes", `[null]`, false},
		{"extruder_bed_exclude_volumes", `null`, false},
	} {
		for _, location := range []string{"source", "target"} {
			t.Run(location+"/"+test.key+"/"+test.value, func(t *testing.T) {
				source, req := retargetFixture(t)
				req.Machine.Values[test.key] = json.RawMessage(test.value)
				if location == "source" || test.valid {
					source = retargetEditedSettings(t, source, func(settings map[string]json.RawMessage) {
						settings[test.key] = json.RawMessage(test.value)
					})
				}
				if location == "source" && !test.valid {
					delete(req.Machine.Values, test.key)
				}
				_, _, err := RetargetProject(context.Background(), source, req)
				if test.valid && err != nil {
					t.Fatal(err)
				}
				if !test.valid && (err == nil || !strings.Contains(err.Error(), test.key)) {
					t.Fatalf("exclusion %s accepted: %v", test.key, err)
				}
			})
		}
	}
}

func TestRetargetWrappingExclusions(t *testing.T) {
	for _, test := range []struct {
		name, flag, area string
		valid            bool
	}{
		{"missing flag", "", "", true},
		{"disabled", `"0"`, "", true},
		{"boolean disabled", `false`, "", true},
		{"enabled missing", `"1"`, "", false},
		{"enabled malformed", `true`, `null`, false},
		{"enabled empty", `"true"`, `[]`, true},
		{"enabled valid", `"1"`, `["0x0"]`, true},
		{"malformed flag", `null`, `["0x0"]`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			source, req := retargetFixture(t)
			source = retargetEditedSettings(t, source, func(settings map[string]json.RawMessage) {
				delete(settings, "bed_exclude_area")
				if test.flag != "" {
					settings["enable_wrapping_detection"] = json.RawMessage(test.flag)
				}
				if test.area != "" {
					settings["wrapping_exclude_area"] = json.RawMessage(test.area)
					req.Machine.Values["wrapping_exclude_area"] = json.RawMessage(test.area)
				}
			})
			delete(req.Machine.Values, "bed_exclude_area")
			_, _, err := RetargetProject(context.Background(), source, req)
			if test.valid && err != nil {
				t.Fatal(err)
			}
			if !test.valid && (err == nil || !strings.Contains(err.Error(), "wrapping")) {
				t.Fatalf("invalid wrapping accepted: %v", err)
			}
		})
	}
}
