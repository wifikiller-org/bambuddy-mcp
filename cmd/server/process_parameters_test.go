package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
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
