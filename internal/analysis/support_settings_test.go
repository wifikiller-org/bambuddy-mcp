package analysis

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestSupportGapRoundingWarning(t *testing.T) {
	model := ModelSettings{Objects: []ModelObject{
		{ID: "2", Settings: map[string]string{"support_top_z_distance": "0.10"}},
		{ID: "3"},
	}}
	project := map[string]json.RawMessage{"layer_height": json.RawMessage(`"0.1"`), "enable_prime_tower": json.RawMessage(`"1"`),
		"support_top_z_distance": json.RawMessage(`"0.25"`)}
	if warnings := SupportConfigurationWarnings(model, project); len(warnings) != 1 || !strings.Contains(warnings[0], "object 3:") || !strings.Contains(warnings[0], "rounded") {
		t.Fatal(warnings)
	}
	project["enable_prime_tower"] = json.RawMessage(`"0"`)
	if warnings := SupportConfigurationWarnings(model, project); len(warnings) != 0 {
		t.Fatal(warnings)
	}
}

func TestProcessPlateOverrideWarning(t *testing.T) {
	model := ModelSettings{Plates: []ModelPlate{{Settings: map[string]string{"plater_id": "2", "print_sequence": "by layer"}}}}
	warnings := ModelOverrideWarnings(model, map[string]string{"print_sequence": "by object"})
	if len(warnings) != 1 || !strings.Contains(warnings[0], "plate 2") {
		t.Fatalf("plate override not reported: %v", warnings)
	}
	if warnings := ModelOverrideWarnings(model, map[string]string{"print_sequence": "by layer"}); len(warnings) != 0 {
		t.Fatalf("matching plate metadata warned: %v", warnings)
	}
}

func TestSupportGapRoundingUsesObjectLayerHeight(t *testing.T) {
	model := ModelSettings{Objects: []ModelObject{
		{ID: "override", Settings: map[string]string{"layer_height": "0.2", "support_top_z_distance": "0.1"}},
		{ID: "inherited", Settings: map[string]string{"support_top_z_distance": "0.1"}},
		{ID: "invalid", Settings: map[string]string{"layer_height": "0", "support_top_z_distance": "0.1"}},
	}}
	project := map[string]json.RawMessage{"enable_prime_tower": json.RawMessage(`"1"`), "layer_height": json.RawMessage(`"0.1"`)}
	warnings := SupportConfigurationWarnings(model, project)
	if len(warnings) != 2 || !strings.Contains(warnings[0], "object override: support_top_z_distance=0.1 mm is not a multiple of layer_height=0.2 mm") ||
		!strings.Contains(warnings[1], "object invalid: prime tower is enabled but layer height is unavailable") {
		t.Fatal(warnings)
	}
	delete(project, "layer_height")
	warnings = SupportConfigurationWarnings(model, project)
	if len(warnings) != 3 || !strings.Contains(warnings[0], "layer_height=0.2 mm") || !strings.Contains(warnings[1], "object inherited:") {
		t.Fatal(warnings)
	}
}

func TestModelSettingsProvenanceOnlyListsExplicitPartSettings(t *testing.T) {
	object := ModelObject{ID: "2", Parts: []ModelPart{
		{ID: "plain"},
		{ID: "named", Settings: map[string]string{"name": "Mesh"}},
		{ID: "edited", Settings: map[string]string{"wall_loops": "4", "support_top_z_distance": "0.5"}},
	}}
	project := map[string]json.RawMessage{
		"wall_loops": json.RawMessage(`"2"`), "support_top_z_distance": json.RawMessage(`"0.1"`),
	}
	rows := ResolveModelSettings(ModelSettings{Objects: []ModelObject{object}}, project, nil, nil)
	if len(rows) != 4 {
		t.Fatalf("want two object rows and two explicit part rows, got %+v", rows)
	}
	for _, row := range rows {
		if row.Target.PartID == "" {
			if len(row.Layers) != 1 || row.Source != "project" {
				t.Fatalf("part metadata altered object evidence: %+v", row)
			}
		} else if row.Target.PartID != "edited" {
			t.Fatalf("unexpected inherited-only part row: %+v", row)
		}
	}
}

func TestSupportParameterTypesScopesAndAutomaticValues(t *testing.T) {
	valid := map[string]string{
		"tree_support_branch_diameter": `3`, "tree_support_wall_count": `-1`,
		"tree_support_branch_angle": `45.5`, "tree_support_branch_diameter_angle": `5`,
		"tree_support_branch_distance": `5`, "tree_support_tip_diameter": `0.8`,
		"enable_support": `true`, "support_type": `"tree(auto)"`, "support_style": `"tree_organic"`,
		"support_threshold_angle": `30`, "support_critical_regions_only": `false`,
		"support_on_build_plate_only": `true`, "support_remove_small_overhang": `false`,
		"support_top_z_distance": `0.1`, "support_bottom_z_distance": `0.1`,
		"support_object_xy_distance": `0.35`, "support_object_first_layer_gap": `1.4`,
		"support_line_width": `0`, "support_speed": `150`, "support_interface_speed": `80`,
		"support_base_pattern": `"hollow"`, "support_base_pattern_spacing": `2.5`,
		"support_interface_top_layers": `2`, "support_interface_bottom_layers": `-1`,
		"support_interface_spacing": `0`, "support_bottom_interface_spacing": `0.5`,
		"support_filament": `0`, "support_interface_filament": `3`,
	}
	definitions := ProcessParameterDefinitions()
	for key, value := range valid {
		t.Run(key, func(t *testing.T) {
			encoded, err := EncodeProcessSetting(key, json.RawMessage(value))
			if err != nil || encoded == "" {
				t.Fatalf("%s: %v", encoded, err)
			}
			if !SupportedModelOverride(ModelTarget{ObjectID: "2"}, key) ||
				SupportedModelOverride(ModelTarget{ObjectID: "2", PartID: "1"}, key) ||
				SupportedModelOverride(ModelTarget{PlateID: "1"}, key) ||
				!slices.Contains(definitions[key].Scopes, "object") {
				t.Fatalf("incorrect support scopes: %+v", definitions[key])
			}
			if _, err := EncodeProcessSetting(key, json.RawMessage(`null`)); err == nil {
				t.Fatal("accepted null")
			}
		})
	}
	for key, values := range map[string][]string{
		"tree_support_branch_diameter":       {`0.9`, `10.1`, `"3"`, `true`},
		"tree_support_wall_count":            {`-2`, `3`, `1.5`, `"auto"`},
		"tree_support_branch_angle":          {`-1`, `60.1`},
		"tree_support_branch_diameter_angle": {`-0.1`, `15.1`},
		"tree_support_branch_distance":       {`0.9`, `10.1`},
		"tree_support_tip_diameter":          {`0.09`, `10.1`},
		"support_filament":                   {`-1`, `1.5`, `"0"`, `false`},
		"support_critical_regions_only":      {`0`, `"false"`},
		"support_base_pattern":               {`"grid"`, `"none"`},
		"tree_support_auto_brim":             {`true`},
		"tree_support_brim_width":            {`8`},
		"brim_filament":                      {`4`},
	} {
		for _, raw := range values {
			if _, err := EncodeProcessSetting(key, json.RawMessage(raw)); err == nil {
				t.Errorf("accepted %s=%s", key, raw)
			}
		}
	}
	project := map[string]json.RawMessage{"filament_settings_id": json.RawMessage(`["PLA","PETG","PETG"]`)}
	for _, value := range []string{"0", "1", "3"} {
		if err := ValidateSupportFilament("support_filament", value, project); err != nil {
			t.Fatal(err)
		}
	}
	for _, value := range []string{"-1", "4", "1.1", "spool:3"} {
		if err := ValidateSupportFilament("support_interface_filament", value, project); err == nil {
			t.Errorf("accepted invalid position %s", value)
		}
	}
	project["filament_settings_id"] = json.RawMessage(`["PLA",""]`)
	if err := ValidateSupportFilament("support_filament", "2", project); err == nil {
		t.Fatal("accepted empty filament position")
	}
}

func TestSupportInheritanceAndExplicitRemoval(t *testing.T) {
	model := ModelSettings{Objects: []ModelObject{{ID: "2", Settings: map[string]string{"support_top_z_distance": "0.25"},
		Parts: []ModelPart{{ID: "1", Settings: map[string]string{"support_top_z_distance": "0.5", "wall_loops": "4"}}}}}}
	project := map[string]json.RawMessage{"support_top_z_distance": json.RawMessage(`"0.1"`), "wall_loops": json.RawMessage(`"2"`)}
	profile := map[string]json.RawMessage{"support_top_z_distance": json.RawMessage(`"0.2"`)}
	defaults := map[string]json.RawMessage{"support_top_z_distance": json.RawMessage(`"0.3"`)}
	rows := ResolveModelSettings(model, project, profile, defaults)
	foundPart := false
	for _, row := range rows {
		if row.Key == "support_top_z_distance" {
			if row.Resolved != "0.25" || row.Source != "object" || !row.Shadowed || !strings.Contains(row.Effective, "unknown") {
				t.Fatalf("%+v", row)
			}
			if row.Target.PartID != "" {
				foundPart = row.Unsupported && len(row.Layers) == 5
			}
		}
		if row.Target.PartID != "" && row.Key == "wall_loops" && (row.Resolved != "4" || row.Source != "part") {
			t.Fatalf("part inheritance: %+v", row)
		}
	}
	if !foundPart || len(ModelOverrideWarnings(model, map[string]string{"support_top_z_distance": "0.1"})) != 2 {
		t.Fatal("missing explicit conflict/scope evidence")
	}
	raw := []byte(`<config><object id="2"><metadata key="support_top_z_distance" value="0.25"/></object></config>`)
	changed, deltas, err := ApplyModelSettingChanges(raw, project, []ModelSettingChange{{Target: ModelTarget{ObjectID: "2"}, Key: "support_top_z_distance", Remove: true}})
	if err != nil || len(deltas) != 1 || deltas[0].After != nil || strings.Contains(string(changed), "0.25") {
		t.Fatalf("%s %+v %v", changed, deltas, err)
	}
	duplicate := []ModelSettingChange{{Target: ModelTarget{ObjectID: "2"}, Key: "tree_support_wall_count", Value: 2}, {Target: ModelTarget{ObjectID: "2"}, Key: "tree_support_wall_count", Value: 1}}
	if _, _, err := ApplyModelSettingChanges(raw, project, duplicate); err == nil {
		t.Fatal("accepted duplicate batch edit")
	}
}

func TestNewProcessOverrideScopesAndValidationVisibility(t *testing.T) {
	objectOnly := []string{
		"wall_generator", "wall_sequence", "elefant_foot_compensation",
		"xy_contour_compensation", "xy_hole_compensation",
	}
	objectAndPart := []string{"fuzzy_skin", "fuzzy_skin_point_distance", "fuzzy_skin_thickness"}
	definitions := ProcessParameterDefinitions()
	for _, key := range objectOnly {
		if !SupportedModelOverride(ModelTarget{ObjectID: "2"}, key) ||
			SupportedModelOverride(ModelTarget{ObjectID: "2", PartID: "1"}, key) ||
			!slices.Contains(definitions[key].Scopes, "object") ||
			slices.Contains(definitions[key].Scopes, "part") {
			t.Errorf("%s has incorrect object/part scopes: %+v", key, definitions[key].Scopes)
		}
	}
	for _, key := range objectAndPart {
		if !SupportedModelOverride(ModelTarget{ObjectID: "2"}, key) ||
			!SupportedModelOverride(ModelTarget{ObjectID: "2", PartID: "1"}, key) ||
			!slices.Contains(definitions[key].Scopes, "object") ||
			!slices.Contains(definitions[key].Scopes, "part") {
			t.Errorf("%s has incorrect object/part scopes: %+v", key, definitions[key].Scopes)
		}
	}

	model := ModelSettings{Objects: []ModelObject{{
		ID: "2",
		Settings: map[string]string{
			"xy_contour_compensation": "0.2",
			"fuzzy_skin":              "external",
		},
		Parts: []ModelPart{{
			ID: "1",
			Settings: map[string]string{
				"xy_contour_compensation": "0.3",
				"fuzzy_skin":              "all",
			},
		}},
	}}}
	globals := map[string]json.RawMessage{
		"xy_contour_compensation": json.RawMessage(`0.1`),
		"fuzzy_skin":              json.RawMessage(`"none"`),
	}
	rows := ResolveModelSettings(model, globals, nil, nil)
	seenObject, seenPart, seenUnsupportedPart := false, false, false
	for _, row := range rows {
		switch {
		case row.Key == "xy_contour_compensation" && row.Target.PartID == "":
			seenObject = row.Source == "object" && row.Shadowed && !row.Unsupported
		case row.Key == "fuzzy_skin" && row.Target.PartID == "1":
			seenPart = row.Source == "part" && row.Shadowed && !row.Unsupported
		case row.Key == "xy_contour_compensation" && row.Target.PartID == "1":
			seenUnsupportedPart = row.Unsupported
		}
	}
	if !seenObject || !seenPart || !seenUnsupportedPart {
		t.Fatalf("model override evidence missing: object=%t part=%t unsupported_part=%t rows=%+v", seenObject, seenPart, seenUnsupportedPart, rows)
	}
	warnings := ModelOverrideWarnings(model, map[string]string{
		"xy_contour_compensation": "0.1",
		"fuzzy_skin":              "none",
	})
	if len(warnings) != 4 {
		t.Fatalf("expected shadow and unsupported-part warnings, got %v", warnings)
	}
}

func TestSupportPathsFilamentsAndBrim(t *testing.T) {
	project := map[string]json.RawMessage{
		"printer_model": json.RawMessage(`"Bambu Lab A1"`), "nozzle_diameter": json.RawMessage(`["0.2"]`),
		"filament_settings_id": json.RawMessage(`["PLA","PETG Blue","PETG White"]`),
		"filament_self_index":  json.RawMessage(`["1","2","3"]`),
		"support_filament":     json.RawMessage(`"2"`), "support_interface_filament": json.RawMessage(`"3"`),
	}

	gcode := "; CONFIG_BLOCK_START\n; printer_model = Bambu Lab A1\n; filament_settings_id = PLA;PETG Blue;PETG White\n; filament_self_index = 1,2,3\n; CONFIG_BLOCK_END\n" +
		"G90\nM83\nG1 X0 Y0\n; CHANGE_LAYER\nT1\n; FEATURE: Support\nG1 X10 E1\nT2\n; FEATURE: Support interface\nG1 Y10 E1\nT0\n; FEATURE: Brim\nG1 X0 E1\n; FEATURE: Support brim\nG1 Y0 E1\n"
	check := SupportPathChecks(context.Background(), []byte(gcode), ModelSettings{}, project)
	if len(check.Failures) != 0 || check.ProjectPositions["1"] != 2 || check.Features["support"]["1"] != 10 ||
		check.Features["support_interface"]["2"] != 10 || check.Features["brim"]["0"] != 10 || check.Features["support_brim"]["0"] != 10 {
		t.Fatalf("%+v", check)
	}
	wrong := strings.Replace(gcode, "T1\n; FEATURE: Support", "T0\n; FEATURE: Support", 1)
	if mismatch := SupportPathChecks(context.Background(), []byte(wrong), ModelSettings{}, project); len(mismatch.Failures) != 1 {
		t.Fatalf("%+v", mismatch)
	}
	for _, feature := range []string{"Support transition", "Support ironing"} {
		separate := strings.Replace(wrong, "; FEATURE: Support\n", "; FEATURE: "+feature+"\n", 1)
		if check := SupportPathChecks(context.Background(), []byte(separate), ModelSettings{}, project); len(check.Failures) != 0 {
			t.Fatalf("%s incorrectly attributed to base support: %+v", feature, check)
		}
	}
	for _, replacement := range []string{"", "T255\n"} {
		unknown := SupportPathChecks(context.Background(), []byte(strings.Replace(gcode, "T1\n", replacement, 1)), ModelSettings{}, project)
		if len(unknown.Failures) != 0 || unknown.Features["support"]["-1"] != 10 {
			t.Fatalf("unknown tool treated as first filament: %+v", unknown)
		}
	}
	model := ModelSettings{Objects: []ModelObject{{ID: "2", Settings: map[string]string{"support_filament": "3"}}, {ID: "4", Settings: map[string]string{}}}}
	if check := SupportPathChecks(context.Background(), []byte(gcode), model, project); len(check.Failures) != 0 || !strings.Contains(strings.Join(check.Unknown, ";"), "object-dependent") {
		t.Fatalf("mixed object assignment: %+v", check)
	}
	project["support_filament"] = json.RawMessage(`"0"`)
	check = SupportPathChecks(context.Background(), []byte(gcode), ModelSettings{}, project)
	if len(check.Failures) != 0 || !strings.Contains(strings.Join(check.Unknown, ";"), "automatic") {
		t.Fatal(check)
	}
	project["printer_model"] = json.RawMessage(`"Other printer"`)
	if check := SupportPathChecks(context.Background(), []byte(gcode), ModelSettings{}, project); check.ProjectPositions != nil {
		t.Fatal("guessed mapping for unsupported printer")
	}
	project["printer_model"] = json.RawMessage(`"Bambu Lab A1"`)
	project["filament_self_index"] = json.RawMessage(`["3","2","1"]`)
	if check := SupportPathChecks(context.Background(), []byte(gcode), ModelSettings{}, project); check.ProjectPositions != nil {
		t.Fatal("guessed mapping for remapped project positions")
	}
}

func TestSupportConfigEvidenceUsesSharedRegistry(t *testing.T) {
	settings := map[string]json.RawMessage{
		"tree_support_branch_diameter": json.RawMessage(`"3"`),
		"tree_support_wall_count":      json.RawMessage(`"2"`),
		"support_line_width":           json.RawMessage(`"0.22"`),
		"support_base_pattern":         json.RawMessage(`"default"`),
		"support_filament":             json.RawMessage(`"0"`),
		"support_interface_filament":   json.RawMessage(`"3"`),
	}
	source := &SliceExpectation{Settings: settings, EmbeddedSettings: true}
	for _, mode := range []string{"matching", "mismatch", "missing"} {
		var block strings.Builder
		block.WriteString("; CONFIG_BLOCK_START\n")
		for key, raw := range settings {
			value := configText(raw)
			if key == "tree_support_wall_count" {
				if mode == "mismatch" {
					value = "1"
				} else if mode == "missing" {
					continue
				}
			}
			fmt.Fprintf(&block, "; %s = %s\n", key, value)
		}
		block.WriteString("; CONFIG_BLOCK_END\n")
		out := SliceValidation{ExpectedSliced: []int{1}, Parameters: CompareSliceParameters(settings, settings), Evidence: map[string]string{}}
		compareGCodeConfig(source, map[int][]byte{1: []byte(block.String())}, &out)
		if len(out.Parameters) != len(settings) || len(out.GCodeConfig[1]) != len(settings) ||
			(len(out.Failures) > 0) != (mode == "mismatch") || (len(out.Unknown) > 0) != (mode == "missing") {
			t.Fatalf("%s: %+v", mode, out)
		}
	}
}
