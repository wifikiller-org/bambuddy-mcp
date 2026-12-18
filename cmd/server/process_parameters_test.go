package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

func TestExpandedProcessSettingsPreserveBambuRepresentations(t *testing.T) {
	original := projectFixture(t, map[string]string{
		analysis.ProjectSettingsMember: `{"outer_wall_speed":["90"],"initial_layer_speed":"20","filament_colour":["#00AE42"],"different_settings_to_system":["wall_loops","",""]}`,
	})
	plan, edited, err := prepareProjectChanges(original, map[string]any{
		"outer_wall_speed": 75, "initial_layer_speed": 15, "initial_layer_acceleration": 500,
		"support_type": "tree(auto)", "support_style": "tree_organic", "support_on_build_plate_only": true,
		"support_interface_bottom_layers": -1, "brim_object_gap": 0.2,
	})
	if err != nil || len(plan) != 8 {
		t.Fatalf("plan=%+v err=%v", plan, err)
	}
	checkExpandedProcessRepresentations(t, original, edited)
}

func TestRaftAndExtendedSupportSettings(t *testing.T) {
	valid := map[string]any{
		"raft_layers": 3, "raft_expansion": 3.0, "raft_contact_distance": 0.1,
		"raft_first_layer_density": 90, "raft_first_layer_expansion": -1,
		"support_remove_small_overhang": false, "support_expansion": -1.25,
		"support_critical_regions_only": true, "support_interface_not_for_body": false,
		"support_object_first_layer_gap": 0.2, "support_interface_loop_pattern": true,
		"support_bottom_interface_spacing": 0.25, "support_top_z_distance": 0.16,
	}
	original := projectFixture(t, map[string]string{
		analysis.ProjectSettingsMember: `{"raft_layers":"0","filament_settings_id":["Original"],"filament_colour":["#123456"],"different_settings_to_system":["","filament","printer"],"unrequested":"keep"}`,
		analysis.ModelSettingsMember:   `<config><object id="1"><metadata key="matrix" value="1 0 0 0 1 0 0 0 1 10 20 30"/></object></config>`,
		"3D/Objects/object_1.model":    "mesh and paint bytes",
	})
	hash := digest(original)
	preview, dry, err := prepareSettingsChanges(original, valid, nil, true)
	if err != nil || dry != nil || len(preview.Process) != len(valid) {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	plan, edited, err := prepareProjectChanges(original, valid)
	if err != nil || len(plan) != len(valid) || digest(original) != hash {
		t.Fatalf("patch: %+v %v", plan, err)
	}
	p, err := analysis.OpenProjectArchive(edited)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Verify(); err != nil {
		t.Fatal(err)
	}
	cfg, err := analysis.ReadProjectConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range plan {
		if !bytes.Equal(cfg[change.Key], change.After) {
			t.Errorf("readback %s", change.Key)
		}
	}
	for key, want := range map[string]string{
		"raft_layers": `"3"`, "raft_first_layer_density": `"90%"`, "raft_first_layer_expansion": `"-1"`,
		"support_remove_small_overhang": `"0"`, "support_critical_regions_only": `"1"`,
		"support_expansion": `"-1.25"`, "filament_settings_id": `["Original"]`, "unrequested": `"keep"`,
	} {
		if !analysis.SameConfigValue(string(cfg[key]), want) {
			t.Errorf("%s = %s want %s", key, cfg[key], want)
		}
	}
	var groups []string
	if err := json.Unmarshal(cfg["different_settings_to_system"], &groups); err != nil {
		t.Fatal(err)
	}
	keys, err := analysis.ProcessOverrideKeys(groups[0])
	if err != nil {
		t.Fatal(err)
	}
	for key := range valid {
		if !keys[key] {
			t.Errorf("missing process override %s", key)
		}
	}
	if !slices.Equal(groups[1:], []string{"filament", "printer"}) {
		t.Fatal(groups)
	}
	for _, name := range []string{"3D/3dmodel.model", "3D/Objects/object_1.model", analysis.ModelSettingsMember} {
		before, err := analysis.Member(original, name, 4096)
		if err != nil {
			t.Fatal(err)
		}
		after, err := analysis.Member(edited, name, 4096)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatalf("changed %s: %v", name, err)
		}
	}
	if _, disabled, err := prepareProjectChanges(edited, map[string]any{"raft_layers": 0}); err != nil || disabled == nil {
		t.Fatalf("disable raft: %v", err)
	}
	for key, values := range map[string][]any{
		"raft_layers":                    {-1, 101, 3.5, "3", true, nil},
		"raft_expansion":                 {-0.1, "3", false},
		"raft_contact_distance":          {-0.1, []int{1}},
		"raft_first_layer_density":       {9.9, 101, "90%"},
		"raft_first_layer_expansion":     {-1.01, "-1"},
		"support_remove_small_overhang":  {0, "false", nil},
		"support_object_first_layer_gap": {-0.01, 10.01},
	} {
		for _, value := range values {
			if _, _, err := prepareProjectChanges(original, map[string]any{key: value}); err == nil {
				t.Errorf("accepted %s=%v", key, value)
			}
		}
	}
	for _, value := range []any{0, 100} {
		if _, _, err := prepareProjectChanges(original, map[string]any{"raft_layers": value}); err != nil {
			t.Error(err)
		}
	}
	for _, key := range []string{"raft_expansion", "raft_contact_distance", "raft_first_layer_expansion", "support_expansion"} {
		if _, _, err := prepareProjectChanges(original, map[string]any{key: 1000.25}); err != nil {
			t.Errorf("invented maximum for %s: %v", key, err)
		}
	}
}

func TestRaftReconstructionAndScope(t *testing.T) {
	changes := map[string]any{"raft_layers": 3, "raft_first_layer_expansion": -1, "raft_first_layer_density": 90, "support_remove_small_overhang": false}
	plan, data, err := buildEditableProject(testfixtures.Zip(testfixtures.SlicedProject()), EditableProjectInput{Changes: changes})
	if err != nil || plan["validation"] != "passed" {
		t.Fatalf("%v %v", plan, err)
	}
	p, err := analysis.OpenProjectArchive(data)
	if err != nil || p.Sliced {
		t.Fatalf("%v %v", p, err)
	}
	cfg, err := analysis.ReadProjectConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range changes {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := analysis.EncodeProcessSetting(key, raw)
		if err != nil || !analysis.SameConfigValue(string(cfg[key]), encoded) {
			t.Errorf("%s: %s %v", key, cfg[key], err)
		}
	}
	for _, key := range []string{"raft_layers", "support_expansion", "support_remove_small_overhang", "support_critical_regions_only", "support_object_first_layer_gap"} {
		if !analysis.SupportedModelOverride(analysis.ModelTarget{ObjectID: "1"}, key) ||
			analysis.SupportedModelOverride(analysis.ModelTarget{ObjectID: "1", PartID: "1"}, key) {
			t.Errorf("scope %s", key)
		}
	}
	for _, key := range []string{"raft_expansion", "raft_contact_distance", "raft_first_layer_density", "raft_first_layer_expansion", "support_interface_not_for_body", "support_interface_loop_pattern"} {
		if analysis.SupportedModelOverride(analysis.ModelTarget{ObjectID: "1"}, key) {
			t.Errorf("unexposed object scope %s", key)
		}
	}
}

func TestUnchangedRaftValueStillRecordsExplicitOverride(t *testing.T) {
	original := projectFixture(t, map[string]string{analysis.ProjectSettingsMember: `{"raft_layers":"3","different_settings_to_system":["","",""]}`})
	plan, edited, err := prepareProjectChanges(original, map[string]any{"raft_layers": 3})
	if err != nil || len(plan) != 1 || edited == nil || !plan[0].OverrideAdded {
		t.Fatalf("%v %v", plan, err)
	}
	cfg, err := analysis.Member(edited, analysis.ProjectSettingsMember, 4096)
	if err != nil || !strings.Contains(string(cfg), "raft_layers") {
		t.Fatalf("%s %v", cfg, err)
	}
	next, _, err := prepareProjectChanges(edited, map[string]any{"raft_layers": 3})
	if err != nil || len(next) != 0 {
		t.Fatalf("not a no-op after override: %v %v", next, err)
	}
}
func checkExpandedProcessRepresentations(t *testing.T, original, edited []byte) {
	t.Helper()
	pkg, err := analysis.OpenProjectArchive(edited)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := analysis.ReadProjectConfig(pkg)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"outer_wall_speed": `["75"]`, "initial_layer_speed": `"15"`, "initial_layer_acceleration": `["500"]`,
		"support_type": `"tree(auto)"`, "support_style": `"tree_organic"`, "support_on_build_plate_only": `"1"`,
		"support_interface_bottom_layers": `"-1"`, "brim_object_gap": `"0.2"`, "filament_colour": `["#00AE42"]`,
	} {
		var compact bytes.Buffer
		if err := json.Compact(&compact, cfg[key]); err != nil || compact.String() != want {
			t.Errorf("%s: got %s want %s", key, cfg[key], want)
		}
	}
	for key, value := range map[string]any{
		"support_type": "unexpected", "support_threshold_angle": 30.5,
		"support_interface_top_layers": -1, "machine_start_gcode": "G1",
	} {
		if _, _, err := prepareProjectChanges(original, map[string]any{key: value}); err == nil {
			t.Errorf("accepted invalid %s", key)
		}
	}
	for _, raw := range []string{`["50","80"]`, `"50,80"`, `["50,80"]`} {
		multi := projectFixture(t, map[string]string{analysis.ProjectSettingsMember: `{"outer_wall_speed":` + raw + `}`})
		if _, _, err := prepareProjectChanges(multi, map[string]any{"outer_wall_speed": 75}); err == nil {
			t.Errorf("accepted ambiguous multi-axis speed edit: %s", raw)
		}
	}
}

func TestExpandedProcessSettingScope(t *testing.T) {
	object := analysis.ModelTarget{ObjectID: "2"}
	part := analysis.ModelTarget{ObjectID: "2", PartID: "1"}
	if value, err := analysis.EncodeModelOverride(object, "support_type", json.RawMessage(`"tree(auto)"`), nil); err != nil || value != "tree(auto)" {
		t.Fatalf("support override: %q %v", value, err)
	}
	if value, err := analysis.EncodeModelOverride(part, "inner_wall_speed", json.RawMessage(`125`), nil); err != nil || value != "125" {
		t.Fatalf("speed override: %q %v", value, err)
	}
	if analysis.SupportedModelOverride(part, "support_type") || analysis.SupportedModelOverride(object, "default_acceleration") {
		t.Fatal("unsupported scopes accepted")
	}
}

func TestSequentialProcessParameters(t *testing.T) {
	valid := map[string]string{
		"print_sequence": `"by object"`, "timelapse_type": `"0"`, "reduce_crossing_wall": `true`,
		"wall_generator": `"arachne"`, "wall_sequence": `"inner wall/outer wall"`,
		"elefant_foot_compensation": `0.075`, "xy_contour_compensation": `-0.1`,
		"xy_hole_compensation": `0.2`, "fuzzy_skin": `"external"`,
		"fuzzy_skin_point_distance": `0.8`, "fuzzy_skin_thickness": `0.3`,
	}
	for key, raw := range valid {
		if _, err := analysis.EncodeProcessSetting(key, json.RawMessage(raw)); err != nil {
			t.Errorf("%s=%s: %v", key, raw, err)
		}
	}
	for key, values := range map[string][]string{
		"print_sequence": {`"by layer"`, `"by object"`},
		"wall_sequence":  {`"inner wall/outer wall"`, `"outer wall/inner wall"`, `"inner-outer-inner wall"`},
	} {
		for _, raw := range values {
			if _, err := analysis.EncodeProcessSetting(key, json.RawMessage(raw)); err != nil {
				t.Errorf("%s=%s: %v", key, raw, err)
			}
		}
	}
	for key, values := range map[string][]string{
		"print_sequence":            {`"by"`, `"object"`, `false`, `null`},
		"timelapse_type":            {`0`, `"smooth"`},
		"reduce_crossing_wall":      {`"1"`, `1`},
		"wall_generator":            {`"unknown"`},
		"wall_sequence":             {`"inner"`},
		"elefant_foot_compensation": {`-0.1`},
		"xy_contour_compensation":   {`"0"`},
		"xy_hole_compensation":      {`false`},
		"fuzzy_skin":                {`"unknown"`},
		"fuzzy_skin_point_distance": {`-0.1`, `5.1`},
		"fuzzy_skin_thickness":      {`-0.1`, `1.1`},
	} {
		for _, raw := range values {
			if _, err := analysis.EncodeProcessSetting(key, json.RawMessage(raw)); err == nil {
				t.Errorf("accepted %s=%s", key, raw)
			}
		}
	}
	definitions := analysis.ProcessParameterDefinitions()
	if !slices.Equal(definitions["print_sequence"].Choices, []string{"by layer", "by object"}) {
		t.Fatal(definitions["print_sequence"])
	}
}

func TestSequentialConflictsAcrossSettingsPaths(t *testing.T) {
	cfg := projectFixture(t, map[string]string{analysis.ProjectSettingsMember: `{"print_sequence":"by layer","timelapse_type":"1"}`})
	if _, _, err := prepareProjectChanges(cfg, map[string]any{"print_sequence": "by object"}); err == nil {
		t.Fatal("project accepted sequential smooth timelapse")
	}
	if _, _, err := applyProcessChanges(map[string]any{"print_sequence": "by object", "timelapse_type": "0"}, map[string]any{"timelapse_type": "1"}); err == nil {
		t.Fatal("profile accepted sequential smooth timelapse")
	}
	profile := map[string]json.RawMessage{"print_sequence": json.RawMessage(`"by layer"`), "timelapse_type": json.RawMessage(`"1"`)}
	if err := validateSliceProcessOverrides(map[string]string{"print_sequence": "by object"}, "0.6", profile); err == nil {
		t.Fatal("slice accepted sequential smooth timelapse")
	}
	if err := validateSliceProcessOverrides(map[string]string{"print_sequence": "by object", "timelapse_type": "0"}, "0.6", profile); err != nil {
		t.Fatal(err)
	}
	profile["print_sequence"] = json.RawMessage(`"by object"`)
	for _, overrides := range []map[string]string{nil, {"wall_loops": "3"}} {
		if err := validateSliceProcessOverrides(overrides, "0.6", profile); err == nil {
			t.Fatalf("slice accepted conflicting selected profile with overrides %v", overrides)
		}
	}
	if err := validateSliceProcessOverrides(map[string]string{"print_sequence": "by layer"}, "0.6", profile); err != nil {
		t.Fatal(err)
	}
}

func TestSequentialTPUProcessOverridesReadback(t *testing.T) {
	overrides, err := sliceProcessOverrides(map[string]any{
		"print_sequence": "by object", "sparse_infill_density": 10,
		"sparse_infill_pattern": "gyroid", "wall_loops": 3,
		"enable_support": false, "enable_prime_tower": false,
	})
	if err != nil {
		t.Fatal(err)
	}
	profile := map[string]json.RawMessage{
		"print_sequence":        json.RawMessage(`"by layer"`),
		"timelapse_type":        json.RawMessage(`"0"`),
		"sparse_infill_density": json.RawMessage(`"15%"`),
		"sparse_infill_pattern": json.RawMessage(`"grid"`),
	}
	if err := validateSliceProcessOverrides(overrides, "0.6", profile); err != nil {
		t.Fatal(err)
	}
	config := map[string]string{
		"print_sequence": "by object", "sparse_infill_density": "10%",
		"sparse_infill_pattern": "gyroid", "wall_loops": "3",
		"enable_support": "0", "enable_prime_tower": "0",
	}
	out := analysis.SliceValidation{State: "validated"}
	verifyProcessOverrides(config, overrides, 1, &out)
	if len(out.Failures) != 0 || len(out.Unknown) != 0 {
		t.Fatalf("matching requested settings: %+v", out)
	}
	config["print_sequence"] = "by layer"
	verifyProcessOverrides(config, overrides, 1, &out)
	if out.State != "failed" {
		t.Fatalf("sequence mismatch not detected: %+v", out)
	}
}
