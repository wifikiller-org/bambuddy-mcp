package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

func sliceStructureMembers() map[string]string {
	const member = "3D/3dmodel.model"
	root := strings.Replace(rootLayoutModel, "<resources>", `<metadata name="BambuStudio:3mfVersion">1</metadata><resources>`, 1)
	root = strings.Replace(root, "</resources>", `<object id="4"><components><component objectid="1" p:path="/3D/Objects/part.model"/></components></object></resources>`, 1)
	root = strings.Replace(root, `objectid="2" transform="1 0 0 0 1 0 0 0 1 320 20 1"`, `objectid="4" transform="0 1 0 -1 0 0 0 0 1 350 30 1"`, 1)
	model := strings.Replace(modelLayoutSettings, `<object id="2">`, `<object id="4"><metadata key="name" value="Overhang"/><metadata key="support_type" value="tree(auto)"/><metadata key="extruder" value="2"/></object><object id="2"><metadata key="name" value="Bore"/>`, 1)
	model = strings.Replace(model, `value="2"/><metadata key="instance_id" value="1"/>`, `value="4"/><metadata key="instance_id" value="0"/>`, 1)
	return map[string]string{
		member: root, "3D/Objects/part.model": childLayoutModel, analysis.ModelSettingsMember: model,
		analysis.ProjectSettingsMember: `{"version":"02.09.01.70","printer_settings_id":"Bambu Lab A1 0.4 nozzle","printable_area":["0x0","256x0","256x256","0x256"],"curr_bed_type":"Textured PEI Plate","textured_plate_temp":["70","70"],"different_settings_to_system":["","\"textured_plate_temp\";\"quoted\\\"key\""],"filament_settings_id":["SUNLU PETG","SUNLU PETG"]}`,
	}
}

func sliceReportPlate(index int, grams string) string {
	return fmt.Sprintf(`<plate><metadata key="index" value="%d"/><metadata key="prediction" value="30"/><metadata key="weight" value="%s"/><filament id="1" used_g="6.13" used_m="2.1"/><filament id="2" used_g="16.69" used_m="5.4"/></plate>`, index, grams)
}

func TestNormalizeBambuLayoutPreservesSourceAndPayload(t *testing.T) {
	src := projectFixture(t, sliceStructureMembers())
	hash := digest(src)
	p, err := analysis.OpenProjectArchive(src)
	if err != nil {
		t.Fatal(err)
	}
	plan, newBytes, err := preparePlateChange(src, p, analysis.PlateChange{Operation: "normalize_bambu_layout"})
	if err != nil || plan["source_sha256"] != hash || digest(src) != hash {
		t.Fatalf("normalization %v, %v", plan, err)
	}
	read, err := analysis.SnapshotSlice(newBytes, 0)
	if err != nil || !read.BambuLayout || !reflect.DeepEqual(plan["before"], plan["after"]) {
		t.Fatalf("invalid normalized copy %+v, %v", read, err)
	}
	for _, name := range []string{analysis.ModelSettingsMember, analysis.ProjectSettingsMember, "3D/Objects/part.model"} {
		a, _ := analysis.Member(src, name, 8<<20)
		b, _ := analysis.Member(newBytes, name, 8<<20)
		if string(a) != string(b) {
			t.Fatalf("normalization changed %s", name)
		}
	}
	reopened, _ := analysis.OpenProjectArchive(newBytes)
	if _, _, err = preparePlateChange(newBytes, reopened, analysis.PlateChange{Operation: "normalize_bambu_layout"}); err == nil {
		t.Fatal("existing Application entry was accepted for normalization")
	}
}

func TestSliceArchiveValidation(t *testing.T) {
	for _, tc := range []struct {
		name, want, issue string
		plate             int
	}{
		{"multi", "validated", "", 0},
		{"single selected", "validated", "", 2},
		{"empty", "validated", "", 0},
		{"one plate", "validated", "", 0},
		{"missing plate", "failed", "plate 2 missing from slice report", 0},
		{"missing G-code", "failed", "plate 2 missing or unreadable G-code", 0},
		{"blank G-code", "failed", "plate 2 missing or unreadable G-code", 0},
		{"wrong assignment", "failed", "plate assignment changed", 0},
		{"rotation changed", "failed", "linear transform changed", 0},
		{"override lost", "failed", "recorded overrides", 0},
		{"identity lost", "unknown", "identity unresolved", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			members := sliceStructureMembers()
			model := members[analysis.ModelSettingsMember]
			if tc.name == "empty" {
				model = strings.Replace(model, "</config>", `<plate><metadata key="plater_id" value="3"/><metadata key="plater_name" value="empty"/></plate></config>`, 1)
			}
			if tc.name == "one plate" {
				prefix, _, _ := strings.Cut(model, `<plate><metadata key="plater_id" value="2"`)
				model = strings.Replace(prefix, "</plate>", `<model_instance><metadata key="object_id" value="4"/><metadata key="instance_id" value="0"/></model_instance></plate></config>`, 1)
			}
			members[analysis.ModelSettingsMember] = model
			src, err := analysis.SnapshotSlice(projectFixture(t, members), tc.plate)
			if err != nil {
				t.Fatal(err)
			}
			xml := "<config>"
			if tc.plate == 0 {
				xml += sliceReportPlate(1, "22.82")
				members["Metadata/plate_1.gcode"] = "M140 S60\nM104 S245\n"
			}
			if tc.name != "missing plate" && tc.name != "one plate" {
				xml += sliceReportPlate(2, "22.82")
				if tc.name != "missing G-code" {
					members["Metadata/plate_2.gcode"] = "M190 S60\n"
				}
			}
			switch tc.name {
			case "blank G-code":
				members["Metadata/plate_2.gcode"] = " \t\r\n"
			case "wrong assignment":
				moved := `<model_instance><metadata key="object_id" value="4"/><metadata key="instance_id" value="0"/></model_instance>`
				model = strings.Replace(strings.Replace(model, moved, "", 1), "</plate>", moved+"</plate>", 1)
			case "rotation changed":
				members["3D/3dmodel.model"] = strings.Replace(members["3D/3dmodel.model"], "0 1 0 -1 0 0 0 0 1 350", "1 0 0 0 1 0 0 0 1 350", 1)
			case "override lost":
				model = strings.Replace(model, `<metadata key="support_type" value="tree(auto)"/>`, "", 1)
			case "identity lost":
				model = strings.Replace(model, "Overhang", "unknown", 1)
			}
			members[analysis.ModelSettingsMember] = model
			members["Metadata/slice_info.config"] = xml + "</config>"
			members[analysis.ProjectSettingsMember] = strings.Replace(members[analysis.ProjectSettingsMember], `["70","70"]`, `["60","60"]`, 1)
			result := projectFixture(t, members)
			r, err := analysis.Parse(result)
			if err != nil {
				t.Fatal(err)
			}
			out := analysis.ValidateSlice(src, result, r)
			if out.State != tc.want || (tc.issue != "" && !strings.Contains(strings.Join(append(out.Failures, out.Unknown...), "\n"), tc.issue)) {
				t.Fatalf("unexpected evidence %+v", out)
			}
			bed := out.Parameters["textured_plate_temp"]
			if !bed.Changed || string(bed.Result) != `["60","60"]` || !reflect.DeepEqual(bed.ProjectOverrideGroups, []int{1}) {
				t.Fatalf("missing temperature change: %+v", bed)
			}
			if tc.plate == 0 && !reflect.DeepEqual(out.GCodeTemperatures[1]["M140 S"], []float64{60}) {
				t.Fatalf("missing explicit G-code setpoint: %+v", out.GCodeTemperatures)
			}
		})
	}
}

func TestSliceReadbackWithJournal(t *testing.T) {
	members := sliceStructureMembers()
	unmarked := projectFixture(t, members)
	broken := sliceStructureMembers()
	broken["3D/Objects/part.model"] = "<broken"
	unmarkedBroken := projectFixture(t, broken)
	members["3D/3dmodel.model"] = strings.Replace(members["3D/3dmodel.model"], "<resources>", `<metadata name="Application">BambuStudio-02.09.01.70</metadata><resources>`, 1)
	source := projectFixture(t, members)
	broken["3D/3dmodel.model"] = members["3D/3dmodel.model"]
	markedBroken := projectFixture(t, broken)
	members["Metadata/slice_info.config"] = "<config>" + sliceReportPlate(1, "22.82") + sliceReportPlate(2, "22.82") + "</config>"
	// Embedded-settings slices record the applied values in each plate's CONFIG_BLOCK.
	block := "; CONFIG_BLOCK_START\n; curr_bed_type = Textured PEI Plate\n; textured_plate_temp = 70,70\n; filament_settings_id = \"SUNLU PETG\";\"SUNLU PETG\"\n; CONFIG_BLOCK_END\n"
	members["Metadata/plate_1.gcode"], members["Metadata/plate_2.gcode"] = block+"M140 S60\n", block+"M140 S60\n"
	resultArchive := projectFixture(t, members)
	var reused atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/library/files/46/download":
			_, _ = w.Write(source)
		case "GET /api/v1/library/files/45/download":
			_, _ = w.Write(unmarked)
		case "GET /api/v1/library/files/44/download":
			_, _ = w.Write(unmarkedBroken)
		case "GET /api/v1/library/files/43/download":
			_, _ = w.Write(markedBroken)
		case "GET /api/v1/library/files/60":
			http.NotFound(w, r)
		case "POST /api/v1/library/files/46/slice":
			var payload struct {
				Plate int `json:"plate"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Plate != 0 {
				t.Errorf("unexpected plate selection %+v, %v", payload, err)
			}
			fmt.Fprint(w, `{"job_id":5}`)
		case "GET /api/v1/slice-jobs/5":
			created := "2026-11-29T16:19:44Z"
			if reused.Load() {
				created = "2026-11-29T17:19:44Z"
			}
			fmt.Fprintf(w, `{"job_id":5,"source_id":46,"kind":"library_file","created_at":%q,"status":"completed","result":{"library_file_id":47,"filament_used_g":6.13,"filament_used_mm":2100}}`, created)
		case "GET /api/v1/library/files/47/download":
			_, _ = w.Write(resultArchive)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	bb := bambuddy.New(srv.URL, "test")
	journal := t.TempDir() + "/slice.json"
	g, err := loadSliceGate(journal)
	if err != nil {
		t.Fatal(err)
	}
	server := newMCPServerWithGate(bb, g)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	in := Slice{ID: 45, Plate: 0, Printer: Preset{"standard", "Bambu Lab A1 0.4 nozzle"}, Process: &Preset{"standard", "process"}, Filaments: []Preset{{"standard", "PETG"}}}
	for id, want := range map[int]string{45: "lacks a recognized Bambu Studio Application", 44: "lacks a recognized Bambu Studio Application", 43: "pre-slice layout verification failed"} {
		in.ID = id
		result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "slice_model", Arguments: in})
		if err != nil || !result.IsError || !strings.Contains(result.Content[0].(*mcp.TextContent).Text, want) {
			t.Fatalf("unsafe source %d was not rejected: %+v %v", id, result, err)
		}
	}
	in.ID = 46
	mcpResult, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "slice_model", Arguments: in})
	if err != nil || mcpResult.IsError {
		t.Fatalf("marked multi-plate job was rejected: %+v %v", mcpResult, err)
	}
	restarted, err := loadSliceGate(journal)
	if err != nil {
		t.Fatal(err)
	}
	value, err := restarted.status(ctx, bb, 5)
	if err != nil {
		t.Fatal(err)
	}
	job := value.(map[string]any)
	stats := job["result"].(map[string]any)
	if job["result_validation"].(*analysis.SliceValidation).State != "validated" || job["source_sha256"] != digest(source) ||
		*stats["filament_used_g"].(*float64) != 45.64 || *stats["filament_used_mm"].(*float64) != 15000 {
		t.Fatalf("incorrect slice evidence: %+v %+v", job["result_validation"], stats)
	}
	target := 7
	if _, err := restarted.submit(ctx, bb, 60, nil, &target); err == nil {
		t.Fatal("placement preflight unexpectedly succeeded")
	}
	reused.Store(true)
	value, err = restarted.status(ctx, bb, 5)
	if err != nil {
		t.Fatal(err)
	}
	job = value.(map[string]any)
	validation := job["result_validation"].(*analysis.SliceValidation)
	if validation.State != "unknown" || job["successful"] != nil || !strings.Contains(strings.Join(validation.Unknown, " "), "job identity") {
		t.Fatalf("reused job was validated using stale evidence: %+v", job)
	}

}

func float64Pointer(value float64) *float64 { return &value }

func TestResolvedPlateTemperatureValidation(t *testing.T) {
	members := sliceStructureMembers()
	members["Metadata/plate_1.gcode"] = "; CONFIG_BLOCK_START\n; curr_bed_type = Textured PEI Plate\n; textured_plate_temp = 70\n; textured_plate_temp_initial_layer = 75\n; CONFIG_BLOCK_END\nM140 S70\nM190 S75\n"
	data := projectFixture(t, members)
	plan := &sliceValidationPlan{
		DesiredBedType: "Textured PEI Plate",
		FilamentProfiles: []sliceProfileEvidence{{LocalOverrides: map[string]json.RawMessage{
			"textured_plate_temp": json.RawMessage(`["70"]`), "textured_plate_temp_initial_layer": json.RawMessage(`["75"]`),
		}}},
	}
	out := analysis.SliceValidation{
		ExpectedSliced:          []int{1},
		GCodeTemperatures:       map[int]map[string][]float64{1: {"M140 S": {70}, "M190 S": {75}}},
		ActualBedTypes:          map[int]string{},
		ExpectedBedTemperatures: map[string][]float64{},
	}
	validateResolvedPlateSettings(data, plan, analysis.Report{Plates: []analysis.Plate{{Index: 1, Filaments: []analysis.Filament{{ID: 1, Grams: 1, UsedGrams: float64Pointer(1)}}}}}, &out)
	if out.State == "failed" || len(out.Failures) != 0 || out.ActualBedTypes[1] != "Textured PEI Plate" ||
		!reflect.DeepEqual(out.ExpectedBedTemperatures["textured_plate_temp"], []float64{70}) {
		t.Fatalf("temperature validation %+v", out)
	}

	members["Metadata/plate_1.gcode"] = strings.Replace(members["Metadata/plate_1.gcode"], "M190 S75", "M190 S60", 1)
	data = projectFixture(t, members)
	out = analysis.SliceValidation{ExpectedSliced: []int{1}, GCodeTemperatures: map[int]map[string][]float64{1: {"M140 S": {70}, "M190 S": {60}}}}
	validateResolvedPlateSettings(data, plan, analysis.Report{Plates: []analysis.Plate{{Index: 1, Filaments: []analysis.Filament{{ID: 1, Grams: 1, UsedGrams: float64Pointer(1)}}}}}, &out)
	if out.State != "failed" || !strings.Contains(strings.Join(out.Failures, "\n"), "initial_layer") {
		t.Fatalf("missing command mismatch %+v", out)
	}

	members["Metadata/plate_1.gcode"] = "; CONFIG_BLOCK_START\n; curr_bed_type = Textured PEI Plate\n; textured_plate_temp = 60\n; textured_plate_temp_initial_layer = 75\n; CONFIG_BLOCK_END\nM140 S70\nM190 S75\n"
	data = projectFixture(t, members)
	out = analysis.SliceValidation{ExpectedSliced: []int{1}, GCodeTemperatures: map[int]map[string][]float64{1: {"M140 S": {70}, "M190 S": {75}}}}
	validateResolvedPlateSettings(data, plan, analysis.Report{Plates: []analysis.Plate{{Index: 1, Filaments: []analysis.Filament{{ID: 1, Grams: 1, UsedGrams: float64Pointer(1)}}}}}, &out)
	if out.State != "failed" || !strings.Contains(strings.Join(out.Failures, "\n"), "differs from selected-profile") {
		t.Fatalf("incorrect config temperature accepted %+v", out)
	}
}

func TestResolvedBedTypeCheckedWithoutProfileTemperatures(t *testing.T) {
	members := sliceStructureMembers()
	members["Metadata/plate_1.gcode"] = "; CONFIG_BLOCK_START\n; curr_bed_type = Textured PEI Plate\n; CONFIG_BLOCK_END\n"
	data := projectFixture(t, members)
	plan := &sliceValidationPlan{DesiredBedType: "High Temp Plate", FilamentProfiles: []sliceProfileEvidence{{}}}
	out := analysis.SliceValidation{ExpectedSliced: []int{1}, GCodeTemperatures: map[int]map[string][]float64{1: {}}}
	validateResolvedPlateSettings(data, plan, analysis.Report{}, &out)
	if out.State != "failed" || !strings.Contains(strings.Join(out.Failures, "\n"), "bed type") {
		t.Fatalf("bed mismatch lost behind missing temperatures: %+v", out)
	}
}

func TestTargetedSliceChecksBedTypeWhenUsageIsUnavailable(t *testing.T) {
	members := sliceStructureMembers()
	members["Metadata/plate_1.gcode"] = "; CONFIG_BLOCK_START\n; curr_bed_type = Textured PEI Plate\n; hot_plate_temp = 80\n; hot_plate_temp_initial_layer = 85\n; CONFIG_BLOCK_END\n"
	data := projectFixture(t, members)
	plan := &sliceValidationPlan{
		DesiredBedType: "High Temp Plate",
		Filaments:      []resolvedSpool{{Name: "SUNLU PETG @BBL A1"}},
		FilamentProfiles: []sliceProfileEvidence{{LocalOverrides: map[string]json.RawMessage{
			"hot_plate_temp": json.RawMessage(`["80"]`), "hot_plate_temp_initial_layer": json.RawMessage(`["85"]`),
		}}},
	}
	out := analysis.SliceValidation{ExpectedSliced: []int{1}}
	validateResolvedPlateSettings(data, plan, analysis.Report{}, &out)
	validateResolvedSlice(data, plan, 1, analysis.Report{}, &out)
	joined := strings.Join(out.Failures, "\n")
	if out.State != "failed" || !strings.Contains(joined, "bed type") {
		t.Fatalf("bed mismatch hidden by unavailable usage: %+v", out)
	}
}

func TestResolvedTexturedCoolPlateUsesItsOwnTemperatures(t *testing.T) {
	members := sliceStructureMembers()
	members["Metadata/plate_1.gcode"] = "; CONFIG_BLOCK_START\n; curr_bed_type = Textured Cool Plate\n; textured_cool_plate_temp = 30\n; textured_cool_plate_temp_initial_layer = 35\n; CONFIG_BLOCK_END\nM140 S30\nM190 S35\n"
	data := projectFixture(t, members)
	plan := &sliceValidationPlan{DesiredBedType: "Textured Cool Plate", FilamentProfiles: []sliceProfileEvidence{{LocalOverrides: map[string]json.RawMessage{
		"textured_cool_plate_temp": json.RawMessage(`["30"]`), "textured_cool_plate_temp_initial_layer": json.RawMessage(`["35"]`),
	}}}}
	out := analysis.SliceValidation{ExpectedSliced: []int{1}, GCodeTemperatures: map[int]map[string][]float64{1: {"M140 S": {30}, "M190 S": {35}}}}
	validateResolvedPlateSettings(data, plan, analysis.Report{Plates: []analysis.Plate{{Index: 1, Filaments: []analysis.Filament{{ID: 1, Grams: 1, UsedGrams: float64Pointer(1)}}}}}, &out)
	if out.State == "failed" || len(out.Failures) != 0 {
		t.Fatalf("textured cool validation %+v", out)
	}
}

func TestResolvedPlateCommandsUseOnlyUsedFilamentPositions(t *testing.T) {
	members := sliceStructureMembers()
	members["Metadata/plate_1.gcode"] = "; CONFIG_BLOCK_START\n; curr_bed_type = Textured PEI Plate\n; textured_plate_temp = 70,80\n; textured_plate_temp_initial_layer = 75,85\n; CONFIG_BLOCK_END\nM140 S70\nM190 S75\n"
	data := projectFixture(t, members)
	plan := &sliceValidationPlan{
		DesiredBedType: "Textured PEI Plate",
		FilamentProfiles: []sliceProfileEvidence{
			{LocalOverrides: map[string]json.RawMessage{
				"textured_plate_temp": json.RawMessage(`["70"]`), "textured_plate_temp_initial_layer": json.RawMessage(`["75"]`),
			}},
			{LocalOverrides: map[string]json.RawMessage{
				"textured_plate_temp": json.RawMessage(`["80"]`), "textured_plate_temp_initial_layer": json.RawMessage(`["85"]`),
			}},
		},
	}
	used, unused := 1.0, 0.0
	report := analysis.Report{Plates: []analysis.Plate{{Index: 1, Filaments: []analysis.Filament{
		{ID: 1, Grams: 1, UsedGrams: &used}, {ID: 2, UsedGrams: &unused},
	}}}}
	out := analysis.SliceValidation{ExpectedSliced: []int{1}, GCodeTemperatures: map[int]map[string][]float64{1: {"M140 S": {70}, "M190 S": {75}}}}
	validateResolvedPlateSettings(data, plan, report, &out)
	if out.State == "failed" || len(out.Failures) != 0 {
		t.Fatalf("unused filament temperature rejected plate: %+v", out)
	}
}

func TestMissingFilamentUsageAttributesRemainUnknown(t *testing.T) {
	members := sliceStructureMembers()
	members["Metadata/slice_info.config"] = `<config><plate><metadata key="index" value="1"/><metadata key="prediction" value="30"/><filament id="1" used_g="1" used_m="0.5"/><filament id="2"/></plate></config>`
	report, err := analysis.Parse(projectFixture(t, members))
	if err != nil {
		t.Fatal(err)
	}
	if used, known := usedFilamentPositions(report, 1, 2); known || used != nil {
		t.Fatalf("missing usage evidence accepted as unused: %v, %v", used, known)
	}

	members["Metadata/slice_info.config"] = `<config><plate><metadata key="index" value="1"/><metadata key="prediction" value="30"/><filament id="1" used_g="1" used_m="0.5"/><filament id="2" used_g="0" used_m="0"/></plate></config>`
	report, err = analysis.Parse(projectFixture(t, members))
	if err != nil {
		t.Fatal(err)
	}
	used, known := usedFilamentPositions(report, 1, 2)
	if !known || !reflect.DeepEqual(used, []int{1}) {
		t.Fatalf("explicit zero usage not preserved: %v, %v", used, known)
	}
}

func TestProcessOverridesCheckedOnEveryPlateWithoutBedType(t *testing.T) {
	members := sliceStructureMembers()
	members["Metadata/plate_1.gcode"] = "; CONFIG_BLOCK_START\n; layer_height = 0.160\n; enable_support = 1\n; CONFIG_BLOCK_END\n"
	members["Metadata/plate_2.gcode"] = "; CONFIG_BLOCK_START\n; layer_height = 0.20\n; CONFIG_BLOCK_END\n"
	data := projectFixture(t, members)
	out := analysis.SliceValidation{State: "validated", ExpectedSliced: []int{1, 2}}
	validateResolvedPlateSettings(data, &sliceValidationPlan{ProcessOverrides: map[string]string{"layer_height": "0.16", "enable_support": "1"}}, analysis.Report{}, &out)
	if out.State != "failed" || len(out.Failures) != 1 || !strings.Contains(out.Failures[0], "plate 2: G-code layer_height") ||
		len(out.Unknown) != 1 || !strings.Contains(out.Unknown[0], "plate 2: explicit process value enable_support") {
		t.Fatalf("unexpected readback: %+v", out)
	}
}

func TestProcessOverridesCompareEquivalentConfigValues(t *testing.T) {
	config := map[string]string{"sparse_infill_density": "15.0%", "sparse_infill_pattern": `"gyroid"`, "wall_loops": `["3"]`, "top_shell_layers": "5%"}
	expected := map[string]string{"sparse_infill_density": "15%", "sparse_infill_pattern": "gyroid", "wall_loops": "3", "top_shell_layers": "5"}
	out := analysis.SliceValidation{State: "validated"}
	verifyProcessOverrides(config, expected, 1, &out)
	if out.State != "failed" || len(out.Failures) != 1 || !strings.Contains(out.Failures[0], "top_shell_layers") {
		t.Fatalf("unexpected comparison: %+v", out)
	}
}

func TestSequentialReadbackReportsCollisionUncertainty(t *testing.T) {
	members := sliceStructureMembers()
	source, err := analysis.SnapshotSlice(projectFixture(t, members), 1)
	if err != nil {
		t.Fatal(err)
	}

	members["Metadata/slice_info.config"] = `<config>` + sliceReportPlate(1, "22.82") + `</config>`
	members["Metadata/plate_1.gcode"] = "; CONFIG_BLOCK_START\n; print_sequence = by object\n; CONFIG_BLOCK_END\n"
	data := projectFixture(t, members)
	report, err := analysis.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	out := analysis.ValidateSlice(source, data, report)
	if out.State != "unknown" || !strings.Contains(out.Evidence["plate_1_sequential_collision_safety"], "unknown") {
		t.Fatalf("sequential slice was treated as collision-verified: %+v", out)
	}
	verifyProcessOverrides(map[string]string{"print_sequence": "by layer"}, map[string]string{"print_sequence": "by object"}, 1, &out)
	if out.State != "failed" || !strings.Contains(strings.Join(out.Failures, "\n"), "print_sequence") {
		t.Fatalf("mismatched sequence accepted: %+v", out)
	}
}

func TestSequentialReadbackReportsMarkerOrder(t *testing.T) {
	members := testfixtures.ArrangeProject(
		[]testfixtures.ArrangeObject{{Name: "part", Parts: []testfixtures.Prism{testfixtures.Box(-5, -5, 5, 5, 10)}}},
		[]testfixtures.ArrangeInstance{{X: 40, Y: 40, Plate: 1}, {X: 60, Y: 40, Plate: 1}, {X: 80, Y: 40, Plate: 1}}, 1, nil)
	source, err := analysis.SnapshotSlice(testfixtures.Zip(members), 1)
	if err != nil {
		t.Fatal(err)
	}
	members["Metadata/slice_info.config"] = `<config><plate><metadata key="index" value="1"/><metadata key="prediction" value="30"/><metadata key="weight" value="1"/><object identify_id="101" name="part"/><object identify_id="102" name="part"/><object identify_id="103" name="part"/></plate></config>`
	for _, tc := range []struct {
		name, markers, want string
	}{
		{"contiguous", "; OBJECT_ID: 102\n; OBJECT_ID: 101\n; OBJECT_ID: 103\n", "contiguous_marker_blocks"},
		{"interleaved", "; OBJECT_ID: 101\n; OBJECT_ID: 102\n; OBJECT_ID: 101\n; OBJECT_ID: 103\n", "interleaved"},
		{"interleaved incomplete", "; OBJECT_ID: 101\n; OBJECT_ID: 102\n; OBJECT_ID: 101\n", "interleaved"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			members["Metadata/plate_1.gcode"] = "; CONFIG_BLOCK_START\n; print_sequence = by object\n; CONFIG_BLOCK_END\n" + tc.markers
			data := testfixtures.Zip(members)
			report, err := analysis.Parse(data)
			if err != nil {
				t.Fatal(err)
			}
			out := analysis.ValidateSlice(source, data, report)
			if out.ObjectOrder[1].State != tc.want || !strings.Contains(out.Evidence["plate_1_sequential_collision_safety"], "unknown") {
				t.Fatalf("unexpected evidence: %+v", out)
			}
			if tc.want == "interleaved" && out.State != "failed" {
				t.Fatalf("interleaved sequence accepted: %+v", out)
			}
			if tc.name == "interleaved incomplete" && (!strings.Contains(strings.Join(out.Unknown, "\n"), "do not cover") ||
				!strings.Contains(strings.Join(out.Failures, "\n"), "return to a previous object")) {
				t.Fatalf("missing coverage or interleaving evidence: %+v", out)
			}
		})
	}
}
