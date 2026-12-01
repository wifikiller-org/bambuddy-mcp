package analysis

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

func configOf(t *testing.T, raw string) map[string]json.RawMessage {
	t.Helper()
	cfg := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestFilamentChangesAddressOnePosition(t *testing.T) {
	cfg := configOf(t, `{"filament_settings_id":["A","B"],"fan_max_speed":["80","90"],"fan_min_speed":["10","20"],"textured_plate_temp":["60","65"],
		"nozzle_temperature":["240","250","245"],"filament_self_index":["1","2","2"],"nozzle_temperature_range_low":["230","240"],"nozzle_temperature_range_high":["260","255"]}`)
	plan, warnings, err := ApplyFilamentChanges(cfg, []FilamentChange{
		{Position: 2, Key: "fan_max_speed", Value: 60},
		{Position: 2, Key: "nozzle_temperature", Value: 260},
		{Position: 1, Key: "textured_plate_temp", Value: 60},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 2 || string(cfg["fan_max_speed"]) != `["80","60"]` || string(cfg["nozzle_temperature"]) != `["240","260","260"]` || string(cfg["textured_plate_temp"]) != `["60","65"]` {
		t.Fatalf("plan %+v cfg %s %s", plan, cfg["fan_max_speed"], cfg["nozzle_temperature"])
	}
	if plan[1].Profile != "B" || len(plan[1].Indices) != 2 || len(warnings) != 1 || !strings.Contains(warnings[0], "outside the profile range") {
		t.Fatalf("plan %+v warnings %v", plan, warnings)
	}
}

func TestFilamentChangesRejectInvalidInput(t *testing.T) {
	base := `{"filament_settings_id":["A","B"],"fan_max_speed":["80","90"],"fan_min_speed":["10","20"],"overhang_fan_threshold":["25%","25%"],"filament_flow_ratio":["0.98"]}`
	for name, tc := range map[string]struct {
		change FilamentChange
		want   string
	}{
		"range":       {FilamentChange{1, "fan_max_speed", 101}, "0–100"},
		"fraction":    {FilamentChange{1, "fan_max_speed", 50.5}, "integer"},
		"type":        {FilamentChange{1, "fan_max_speed", "60"}, "integer"},
		"choice":      {FilamentChange{1, "overhang_fan_threshold", "30%"}, "requires one of"},
		"position":    {FilamentChange{3, "fan_max_speed", 60}, "outside 1–2"},
		"process key": {FilamentChange{1, "sparse_infill_pattern", "gyroid"}, "process setting"},
		"unknown":     {FilamentChange{1, "filament_cost", 20}, "unsupported"},
		"ambiguous":   {FilamentChange{1, "filament_flow_ratio", 0.95}, "ambiguous"},
		"min > max":   {FilamentChange{2, "fan_max_speed", 15}, "exceeds fan_max_speed"},
		"not present": {FilamentChange{1, "slow_down_layer_time", 8}, "not embedded"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := ApplyFilamentChanges(configOf(t, base), []FilamentChange{tc.change}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v", err)
			}
		})
	}
	if _, err := EncodeProcessSetting("fan_max_speed", json.RawMessage("50")); err == nil || !strings.Contains(err.Error(), "filament_changes") {
		t.Fatalf("process scope accepted filament key: %v", err)
	}
	if _, err := EncodeModelOverride(ModelTarget{ObjectID: "4"}, "overhang_fan_speed", json.RawMessage("50"), nil); err == nil || !strings.Contains(err.Error(), "filament-scoped") {
		t.Fatalf("object scope accepted filament key: %v", err)
	}
	if !SupportedModelOverride(ModelTarget{ObjectID: "4", PartID: "1"}, "internal_solid_infill_pattern") || SupportedModelOverride(ModelTarget{ObjectID: "4", PartID: "1"}, "support_base_pattern_spacing") {
		t.Fatal("object/part scopes differ from Bambu Studio")
	}
	for key, value := range map[string]string{"sparse_infill_pattern": `"gyroid"`, "internal_solid_infill_pattern": `"monotonicline"`, "infill_wall_overlap": "15", "bridge_speed": "50", "overhang_3_4_speed": "10"} {
		if _, err := EncodeProcessSetting(key, json.RawMessage(value)); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
	}
}

func slicedResult(t *testing.T, labels string, config string, plate2 ...string) []byte {
	t.Helper()
	members := testfixtures.SlicedProject()
	members["Metadata/slice_info.config"] = strings.Replace(testfixtures.SliceInfo, `<object identify_id="101" name="Laptop Stand Base.stl" skipped="false"/>
    <object identify_id="102" name="Waterbottle Holder.stl" skipped="false"/>`, labels, 1)
	members["Metadata/plate_1.gcode"] = "; CONFIG_BLOCK_START\n" + config + "; CONFIG_BLOCK_END\nG1 X1\n"
	for _, c := range plate2 {
		members["Metadata/plate_2.gcode"] = "; CONFIG_BLOCK_START\n" + c + "; CONFIG_BLOCK_END\nG1 X1\n"
	}
	return testfixtures.Zip(members)
}

func TestSliceValidationChecksObjectLabelsAndEmbeddedConfig(t *testing.T) {
	source, err := SnapshotSlice(testfixtures.Zip(testfixtures.Unsliced()), 0)
	if err != nil {
		t.Fatal(err)
	}
	source.EmbeddedSettings = true
	good := `; sparse_infill_pattern = grid
; overhang_fan_speed = 90
; wall_loops = 5
; sparse_infill_density = 20%
`
	labels := `<object identify_id="101" name="Laptop Stand Base.stl" skipped="false"/><object identify_id="102" name="Waterbottle Holder.stl" skipped="false"/>`
	data := slicedResult(t, labels, good, good)
	report, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	out := ValidateSlice(source, data, report)
	if len(out.Failures) != 0 || out.Evidence["object_labels"] != "compared_for_all_sliced_plates" || !out.GCodeConfig[1]["sparse_infill_density"].Matches {
		t.Fatalf("valid result %+v", out)
	}
	extra := slicedResult(t, labels+`<object identify_id="105" name="Cable Clip.stl" skipped="false"/>`, good)
	if out := ValidateSlice(source, extra, report); out.State != "failed" || !strings.Contains(strings.Join(out.Failures, ";"), `"Cable Clip.stl"`) {
		t.Fatalf("extra object not detected %+v", out.Failures)
	}
	overridden := slicedResult(t, labels, strings.Replace(good, "= 90", "= 100", 1))
	if out := ValidateSlice(source, overridden, report); out.State != "failed" || !strings.Contains(strings.Join(out.Failures, ";"), "overhang_fan_speed = 100") {
		t.Fatalf("overridden filament value not detected %+v", out.Failures)
	}
	later := slicedResult(t, labels, good, strings.Replace(good, "= 90", "= 100", 1))
	if out := ValidateSlice(source, later, report); out.State != "failed" || !strings.Contains(strings.Join(out.Failures, ";"), "plate 2: G-code was sliced with overhang_fan_speed = 100") ||
		!out.GCodeConfig[1]["overhang_fan_speed"].Matches {
		t.Fatalf("override on a later plate not detected %+v", out.Failures)
	}
	if out := ValidateSlice(source, slicedResult(t, labels, good), report); out.State != "unknown" || !strings.Contains(strings.Join(out.Unknown, ";"), "plates [2]") {
		t.Fatalf("plate without CONFIG_BLOCK must stay unverified: %+v", out)
	}
	source.EmbeddedSettings = false
	if out := ValidateSlice(source, overridden, report); len(out.Failures) != 0 || out.GCodeConfig[1]["overhang_fan_speed"].Matches {
		t.Fatalf("presets mode should only report %+v", out)
	}
}

func TestSliceValidationIgnoresNonPrintableInstances(t *testing.T) {
	members := testfixtures.Unsliced()
	members["3D/3dmodel.model"] = strings.Replace(testfixtures.RootModel, `transform="1 0 0 0 1 0 0 0 1 170 20 0" printable="1"`, `transform="1 0 0 0 1 0 0 0 1 170 20 0" printable="0"`, 1)
	source, err := SnapshotSlice(testfixtures.Zip(members), 0)
	if err != nil {
		t.Fatal(err)
	}
	if source.Layout.Instances[0].Printable || !source.Layout.Instances[1].Printable {
		t.Fatalf("printable flags %+v", source.Layout.Instances[:2])
	}
	result := testfixtures.SlicedProject()
	result["3D/3dmodel.model"] = members["3D/3dmodel.model"]
	result["Metadata/slice_info.config"] = strings.Replace(testfixtures.SliceInfo, `<object identify_id="101" name="Laptop Stand Base.stl" skipped="false"/>`, "", 1)
	data := testfixtures.Zip(result)
	report, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if out := ValidateSlice(source, data, report); len(out.Failures) != 0 {
		t.Fatalf("disabled object expected in toolpath: %v", out.Failures)
	}
	members["3D/3dmodel.model"] = strings.Replace(testfixtures.RootModel, `printable="1"`, `printable="maybe"`, 1)
	if _, err := SnapshotSlice(testfixtures.Zip(members), 1); err == nil {
		t.Fatal("accepted invalid printable attribute")
	}
}

func TestLegacySnapshotInstancesDecodeAsPrintable(t *testing.T) {
	var legacy, explicit SliceExpectation
	if err := json.Unmarshal([]byte(`{"layout":{"instances":[{"object_id":2,"instance_id":0,"build_item":1}]}}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"layout":{"instances":[{"object_id":2,"instance_id":0,"printable":false}]}}`), &explicit); err != nil {
		t.Fatal(err)
	}
	if !legacy.Layout.Instances[0].Printable || explicit.Layout.Instances[0].Printable || legacy.Layout.Instances[0].ObjectID != 2 {
		t.Fatalf("legacy %+v explicit %+v", legacy.Layout.Instances, explicit.Layout.Instances)
	}
}

func TestEmbeddedConfigEvidenceGaps(t *testing.T) {
	labels := `<object identify_id="101" name="Laptop Stand Base.stl" skipped="false"/><object identify_id="102" name="Waterbottle Holder.stl" skipped="false"/>`
	full := "; sparse_infill_pattern = grid\n; overhang_fan_speed = 90\n; wall_loops = 5\n"
	validate := func(t *testing.T, unsliced map[string]string, plate1 string, plate2 ...string) SliceValidation {
		t.Helper()
		source, err := SnapshotSlice(testfixtures.Zip(unsliced), 0)
		if err != nil {
			t.Fatal(err)
		}
		source.EmbeddedSettings = true
		source.Settings = map[string]json.RawMessage{"sparse_infill_pattern": json.RawMessage(`"grid"`), "overhang_fan_speed": json.RawMessage(`["90"]`),
			"wall_loops": json.RawMessage(`"5"`), "curr_bed_type": json.RawMessage(`"Textured PEI Plate"`), "filament_settings_id": json.RawMessage(`["SUNLU PETG @BBL A1"]`)}
		data := slicedResult(t, labels, plate1, plate2...)
		report, err := Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		return ValidateSlice(source, data, report)
	}
	bed := "; curr_bed_type = Textured PEI Plate\n"
	t.Run("value missing from block", func(t *testing.T) {
		out := validate(t, testfixtures.Unsliced(), "; wall_loops = 5\n"+bed, full+bed)
		if out.State != "unknown" || !strings.Contains(strings.Join(out.Unknown, ";"), "plate 1: embedded sparse_infill_pattern, overhang_fan_speed missing") {
			t.Fatalf("%+v", out.Unknown)
		}
	})
	t.Run("all blocks absent", func(t *testing.T) {
		members := testfixtures.SlicedProject()
		members["Metadata/plate_1.gcode"], members["Metadata/plate_2.gcode"] = "G1 X1\n", "G1 X1\n"
		source, _ := SnapshotSlice(testfixtures.Zip(testfixtures.Unsliced()), 0)
		source.EmbeddedSettings = true
		data := testfixtures.Zip(members)
		report, _ := Parse(data)
		out := ValidateSlice(source, data, report)
		if out.State != "unknown" || !strings.Contains(strings.Join(out.Unknown, ";"), "plates [1 2] without G-code CONFIG_BLOCK") || out.Evidence["gcode_config_block"] != "unavailable" {
			t.Fatalf("%+v %+v", out.Unknown, out.Evidence)
		}
	})
	t.Run("plate bed override", func(t *testing.T) {
		members := testfixtures.Unsliced()
		members[ModelSettingsMember] = strings.Replace(members[ModelSettingsMember], `<metadata key="plater_name" value="Spare"/>`,
			`<metadata key="plater_name" value="Spare"/><metadata key="bed_type" value="Cool Plate"/>`, 1)
		out := validate(t, members, full+bed, full+"; curr_bed_type = Cool Plate\n")
		if out.State != "validated" || !out.GCodeConfig[2]["curr_bed_type"].Matches || out.GCodeConfig[2]["curr_bed_type"].Embedded != "Cool Plate" {
			t.Fatalf("%+v %+v", out.Failures, out.GCodeConfig)
		}
		out = validate(t, members, full+bed, full+bed)
		if out.State != "failed" || !strings.Contains(strings.Join(out.Failures, ";"), "plate 2: G-code was sliced with curr_bed_type = Textured PEI Plate, project embeds Cool Plate") {
			t.Fatalf("%+v", out.Failures)
		}
	})
}

func TestConfigValuesNormalizeJSONAndBambuProfileNames(t *testing.T) {
	for _, pair := range [][2]string{
		{`["SUNLU PETG @BBL A1","SUNLU PETG @BBL A1"]`, `"SUNLU PETG @BBL A1";"SUNLU PETG @BBL A1"`},
		{`["Name, with comma","Second"]`, `"Name, with comma";"Second"`},
		{`["70","70"]`, `70,70`},
	} {
		if !sameConfigValue(pair[0], pair[1]) {
			t.Errorf("values differ semantically: %q %q", pair[0], pair[1])
		}
	}
	if sameConfigValue(`["A","B"]`, `"B";"A"`) {
		t.Fatal("filament position order was ignored")
	}
}
