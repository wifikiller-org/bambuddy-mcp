package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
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

func TestSupportNoOpGlobalPreviewStillWarnsAboutObjectOverride(t *testing.T) {
	source := supportAcceptanceFixture(t)
	_, updated, err := prepareSettingsChanges(source, map[string]any{"support_top_z_distance": 0.1}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	plan, data, err := prepareSettingsChanges(updated, map[string]any{"support_top_z_distance": 0.1}, nil, true)
	if err != nil || data != nil || len(plan.Process) != 0 || !strings.Contains(strings.Join(plan.Warnings, ";"), "shadowed") {
		t.Fatalf("%+v %v", plan, err)
	}
}

func TestSupportSliceVectorBoundsIncludeObjectAssignments(t *testing.T) {
	source := &analysis.SliceExpectation{
		Settings: map[string]json.RawMessage{"filament_settings_id": json.RawMessage(`["Unused","PLA","PETG"]`)},
		Model:    analysis.ModelSettings{Objects: []analysis.ModelObject{{ID: "2", Settings: map[string]string{"support_filament": "3"}}}},
	}
	profile := map[string]json.RawMessage{"support_interface_filament": json.RawMessage(`"2"`)}
	if err := validateSliceSupportFilaments(source, profile, nil, 2); err == nil {
		t.Fatal("object assignment would be silently clamped by shorter selected vector")
	}
	if err := validateSliceSupportFilaments(source, profile, nil, 3); err != nil {
		t.Fatal(err)
	}
	if err := validateSliceSupportFilaments(source, profile, map[string]string{"support_interface_filament": "4"}, 4); err == nil {
		t.Fatal("selected vector is not evidence that project position 4 exists")
	}
}

func TestSliceSupportFilamentCarryOverPrecedence(t *testing.T) {
	for _, key := range []string{"support_filament", "support_interface_filament"} {
		for _, tc := range []struct {
			name, enabled, source, profile, override, wantError string
		}{
			{"carried assignment exceeds selected vector", `"1"`, `"3"`, `0`, "", "source project carry-over"},
			{"carried automatic beats profile", `true`, `0`, `"3"`, "", ""},
			{"explicit automatic beats carry-over", `1`, `3`, `"3"`, "0", ""},
			{"invalid explicit assignment beats carry-over", `"1"`, `0`, `0`, "3", "selected filament vector"},
			{"disabled source falls back to profile", `"False"`, `3`, `0`, "", ""},
			{"missing enable flag falls back to profile", "", `3`, `0`, "", ""},
			{"missing source key falls back to profile", `true`, "", `"3"`, "", "selected profile"},
		} {
			t.Run(key+"/"+tc.name, func(t *testing.T) {
				source := &analysis.SliceExpectation{Settings: map[string]json.RawMessage{
					"filament_settings_id": json.RawMessage(`["PLA","PETG","PVA"]`),
				}}
				if tc.enabled != "" {
					source.Settings["enable_support"] = json.RawMessage(tc.enabled)
				}
				if tc.source != "" {
					source.Settings[key] = json.RawMessage(tc.source)
				}
				overrides := map[string]string{}
				if tc.override != "" {
					overrides[key] = tc.override
				}
				err := validateSliceSupportFilaments(source, map[string]json.RawMessage{key: json.RawMessage(tc.profile)}, overrides, 2)
				if tc.wantError == "" && err != nil || tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
					t.Fatalf("got %v, want error containing %q (empty means success)", err, tc.wantError)
				}
			})
		}
	}
}

func supportAcceptanceFixture(t *testing.T) []byte {
	t.Helper()
	members := testfixtures.Unsliced()
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal([]byte(members[analysis.ProjectSettingsMember]), &cfg); err != nil {
		t.Fatal(err)
	}
	for key, raw := range map[string]string{
		"version": `"02.09.01.70"`, "printer_model": `"Bambu Lab A1"`,
		"printer_settings_id": `"Bambu Lab A1 0.2 nozzle"`, "nozzle_diameter": `["0.2"]`,
		"layer_height": `"0.1"`, "initial_layer_print_height": `"0.14"`,
		"brim_type": `"outer_only"`, "brim_width": `"8"`, "brim_object_gap": `"0"`,
		"sparse_infill_pattern": `"gyroid"`, "enable_prime_tower": `"1"`,
		"support_type": `"tree(auto)"`, "tree_support_branch_diameter": `"2"`,
		"support_top_z_distance": `"0.1"`, "support_bottom_z_distance": `"0.1"`,
		"support_critical_regions_only": `"0"`, "support_filament": `"0"`, "support_interface_filament": `"0"`,
		"filament_settings_id":              `["Unused PETG","Unused PETG","SUNLU PETG White","eSUN PLA Matte Dark Grey","ELEGOO PETG Pro Light Blue"]`,
		"filament_type":                     `["PETG","PETG","PETG","PLA","PETG"]`,
		"filament_colour":                   `["#FFFFFF","#FFFFFF","#FFFFFF","#626D78","#0066FF"]`,
		"filament_self_index":               `["1","2","3","4","5"]`,
		"nozzle_temperature_initial_layer":  `["250","250","250","220","245"]`,
		"nozzle_temperature":                `["245","245","245","220","245"]`,
		"fan_max_speed":                     `["30","30","30","60","80"]`,
		"overhang_fan_speed":                `["90","90","90","100","90"]`,
		"textured_plate_temp":               `["65","65","65","65","65"]`,
		"textured_plate_temp_initial_layer": `["65","65","65","65","65"]`,
		"different_settings_to_system":      `["","","","","","",""]`,
	} {
		cfg[key] = json.RawMessage(raw)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	members[analysis.ProjectSettingsMember] = string(raw)
	members[analysis.ModelSettingsMember] = strings.Replace(members[analysis.ModelSettingsMember],
		`<metadata key="enable_support" value="1"/>`, `<metadata key="enable_support" value="1"/>
<metadata key="support_type" value="tree(auto)"/><metadata key="support_critical_regions_only" value="1"/>
<metadata key="tree_support_branch_diameter" value="2"/><metadata key="support_top_z_distance" value="0.25"/>
<metadata key="support_bottom_z_distance" value="0.25"/><metadata key="support_object_first_layer_gap" value="1.4"/>`, 1)
	members["Metadata/filament_sequence.json"] = `{"plates":[{"plate_id":1,"sequence":[5,4,3]}]}`
	return testfixtures.Zip(members)
}

func TestSupportAcceptancePreservesUnrequestedProjectData(t *testing.T) {
	source := supportAcceptanceFixture(t)
	hash := digest(source)
	process := map[string]any{"tree_support_branch_diameter": 3, "tree_support_wall_count": 2,
		"support_critical_regions_only": false, "support_top_z_distance": 0.1, "support_bottom_z_distance": 0.1}
	filaments := []analysis.FilamentChange{
		{Position: 4, Key: "nozzle_temperature_initial_layer", Value: 220},
		{Position: 4, Key: "nozzle_temperature", Value: 210},
		{Position: 4, Key: "fan_max_speed", Value: 100},
		{Position: 4, Key: "overhang_fan_speed", Value: 100},
	}
	globalOnly, _, err := prepareSettingsChanges(source, process, filaments, true)
	if err != nil || len(globalOnly.Warnings) < 3 {
		t.Fatalf("global shadowing not reported: %+v %v", globalOnly.Warnings, err)
	}
	models := []analysis.ModelSettingChange{}
	for key, value := range process {
		models = append(models, analysis.ModelSettingChange{Target: analysis.ModelTarget{ObjectID: "4"}, Key: key, Value: value})
	}
	preview, dry, err := prepareSettingsChanges(source, process, filaments, true, models)
	if err != nil || dry != nil || len(preview.Model) != 5 || len(preview.Warnings) != 0 {
		t.Fatalf("preview %+v %v", preview, err)
	}
	plan, edited, err := prepareSettingsChanges(source, process, filaments, false, models)
	if err != nil || len(plan.Model) != 5 || digest(source) != hash {
		t.Fatalf("write %+v %v", plan, err)
	}
	if !reflect.DeepEqual(preview, plan) {
		t.Fatal("preview and write disagree on proposed settings or provenance")
	}
	p, _ := analysis.OpenProjectArchive(edited)
	cfg, err := analysis.ReadProjectConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	original, _ := analysis.OpenProjectArchive(source)
	before, _ := analysis.ReadProjectConfig(original)
	allowed := map[string]bool{"different_settings_to_system": true}
	for key := range process {
		allowed[key] = true
		raw, err := json.Marshal(process[key])
		if err != nil {
			t.Fatal(err)
		}
		want, err := analysis.EncodeProcessSetting(key, raw)
		if err != nil || !analysis.SameProcessConfigValue(key, string(cfg[key]), want) {
			t.Fatalf("global %s=%s, want %s: %v", key, cfg[key], want, err)
		}
	}
	for _, change := range filaments {
		allowed[change.Key] = true
	}
	for key, value := range before {
		if !allowed[key] && !analysis.SameConfigValue(string(value), string(cfg[key])) {
			t.Errorf("unrequested setting %s changed: %s -> %s", key, value, cfg[key])
		}
	}
	for key, want := range map[string]string{"nozzle_temperature": `["245","245","245","210","245"]`,
		"fan_max_speed": `["30","30","30","100","80"]`, "nozzle_temperature_initial_layer": `["250","250","250","220","245"]`} {
		if !analysis.SameConfigValue(string(cfg[key]), want) {
			t.Errorf("%s=%s", key, cfg[key])
		}
	}
	model, err := analysis.ReadModelSettings(edited)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range model.SettingProvenance {
		if row.Target.ObjectID == "4" && row.Target.PartID == "" {
			if value, requested := process[row.Key]; requested {
				raw, err := json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				want, err := analysis.EncodeProcessSetting(row.Key, raw)
				if err != nil || row.Shadowed || row.Source != "object" || !analysis.SameProcessConfigValue(row.Key, row.Resolved, want) {
					t.Errorf("unresolved request: %+v want %s: %v", row, want, err)
				}
			}
		}
	}
	if model.Objects[1].Settings["support_object_first_layer_gap"] != "1.4" {
		t.Fatal("unrequested gap changed")
	}
	members, _ := analysis.PackageMembers(source)
	for _, member := range members {
		if member.Name == analysis.ModelSettingsMember || member.Name == analysis.ProjectSettingsMember {
			continue
		}
		a, _ := original.Read(member.Name)
		b, err := p.Read(member.Name)
		if err != nil || !bytes.Equal(a, b) {
			t.Errorf("geometry/paint/layout/sequence member changed: %s %v", member.Name, err)
		}
	}
}

func TestSupportPreviewRetainsReplacementValidation(t *testing.T) {
	members := testfixtures.Unsliced()
	for _, tc := range []struct {
		member, content, want string
	}{
		{"_xmlsignatures/sig1.xml", "<Signature/>", "editing signed packages is unsupported"},
		{analysis.ModelSettingsMember, `<config><object id="1"/><object id="1"/></config>`, "duplicate object ID"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			before, exists := members[tc.member]
			members[tc.member] = tc.content
			defer func() {
				if exists {
					members[tc.member] = before
				} else {
					delete(members, tc.member)
				}
			}()
			_, data, err := prepareSettingsChanges(testfixtures.Zip(members), map[string]any{"tree_support_wall_count": 2}, nil, true)
			if data != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("preview must reject %s, got %v", tc.member, err)
			}
		})
	}
}

func TestSupportReconstructionAndScopedEdits(t *testing.T) {
	source := supportAcceptanceFixture(t)
	p, _ := analysis.OpenProjectArchive(source)
	model, _ := p.Read(analysis.ModelSettingsMember)
	plan, edited, err := prepareModelPatch(source, ModelPatch{Target: analysis.ModelTarget{ObjectID: "4"}, Key: "tree_support_branch_diameter", Value: 3})
	if err != nil || *plan["new_override"].(*string) != "3" {
		t.Fatalf("%+v %v", plan, err)
	}

	changed, _ := analysis.Member(edited, analysis.ModelSettingsMember, 8<<20)
	want := strings.Replace(string(model), `key="tree_support_branch_diameter" value="2"`, `key="tree_support_branch_diameter" value="3"`, 1)
	if string(changed) != want {
		t.Fatal("unrequested model bytes changed")
	}
	for _, key := range []string{"support_filament", "support_interface_filament"} {
		if _, _, err := prepareModelPatch(source, ModelPatch{Target: analysis.ModelTarget{ObjectID: "4"}, Key: key, Value: 5}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := prepareModelPatch(source, ModelPatch{Target: analysis.ModelTarget{ObjectID: "4"}, Key: key, Value: 6}); err == nil {
			t.Fatal("accepted out-of-range support filament")
		}
	}
	sliced := testfixtures.SlicedProject()
	sliced["Metadata/filament_sequence.json"] = `{"unmodified":"opaque sequence"}`
	reconstruction, data, err := buildEditableProject(testfixtures.Zip(sliced), EditableProjectInput{
		Changes:      map[string]any{"tree_support_wall_count": 2},
		ModelChanges: []analysis.ModelSettingChange{{Target: analysis.ModelTarget{ObjectID: "4"}, Key: "tree_support_wall_count", Value: 2}},
	})
	if err != nil || reconstruction["validation"] != "passed" {
		t.Fatalf("%+v %v", reconstruction, err)
	}
	sequence, err := analysis.Member(data, "Metadata/filament_sequence.json", 4096)
	if err != nil || string(sequence) != sliced["Metadata/filament_sequence.json"] {
		t.Fatalf("%s %v", sequence, err)
	}
}

func TestEditableProjectPlateChangesUseSourceIDs(t *testing.T) {
	source := testfixtures.Zip(testfixtures.SlicedProject())
	for _, tc := range []struct {
		name, layout, target, resultID, resultName, wantError string
		instances                                             []analysis.InstanceIdentity
	}{
		{name: "renumbered", layout: "single_plate", target: "2", resultID: "1", resultName: "Spare"},
		{name: "removed colliding ID", layout: "single_plate", target: "1", wantError: "not retained"},
		{name: "empty retained plate", layout: "keep_plates", target: "1", resultID: "1", resultName: "Main"},
		{name: "merged primary", layout: "single_plate", target: "1", wantError: "multiple source plates",
			instances: []analysis.InstanceIdentity{{ObjectID: 4, InstanceID: 0}, {ObjectID: 6, InstanceID: 0}}},
		{name: "merged secondary", layout: "single_plate", target: "2", wantError: "multiple source plates",
			instances: []analysis.InstanceIdentity{{ObjectID: 4, InstanceID: 0}, {ObjectID: 6, InstanceID: 0}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			instances := tc.instances
			if instances == nil {
				instances = []analysis.InstanceIdentity{{ObjectID: 4, InstanceID: 1}}
			}
			in := EditableProjectInput{
				Selection: &analysis.ProjectSelection{Layout: tc.layout, Instances: instances},
				ModelChanges: []analysis.ModelSettingChange{
					{Target: analysis.ModelTarget{PlateID: tc.target}, Key: "bed_type", Value: "Cool Plate"},
				},
			}
			plan, edited, err := buildEditableProject(source, in)
			if in.ModelChanges[0].Target.PlateID != tc.target {
				t.Fatal("source target was modified")
			}
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) || edited != nil {
					t.Fatalf("want rejection %q without result, got %v", tc.wantError, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			deltas := plan["settings"].(settingsPlan).Model
			if len(deltas) != 1 || deltas[0].Target.PlateID != tc.resultID {
				t.Fatalf("unexpected result targets: %+v", deltas)
			}
			model, err := analysis.ReadModelSettings(edited)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, plate := range model.Plates {
				if plate.Settings["bed_type"] == "Cool Plate" {
					count++
					if plate.Settings["plater_id"] != tc.resultID || plate.Settings["plater_name"] != tc.resultName {
						t.Fatalf("wrong plate edited: %+v", plate.Settings)
					}
				}
			}
			if count != 1 {
				t.Fatalf("want exactly one plate edited, got %d", count)
			}
		})
	}
}

func TestSupportPatchWireReadbackHashAndLegacyClients(t *testing.T) {
	source := supportAcceptanceFixture(t)
	for _, mode := range []string{"legacy", "scoped", "stale hash", "bad readback"} {
		t.Run(mode, func(t *testing.T) {
			var posts atomic.Int32
			var stored atomic.Value
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == "GET" && r.URL.Path == "/api/v1/library/files/1/download":
					w.Write(source)
				case r.Method == "GET" && r.URL.Path == "/api/v1/library/files/1":
					fmt.Fprint(w, `{"id":1,"filename":"source.3mf"}`)
				case r.Method == "GET" && r.URL.Path == "/api/v1/library/files":
					fmt.Fprint(w, `[]`)
				case r.Method == "POST" && r.URL.Path == "/api/v1/library/files":
					posts.Add(1)
					f, _, err := r.FormFile("file")
					if err != nil {
						t.Error(err)
						w.WriteHeader(400)
						return
					}
					defer f.Close()
					data, err := io.ReadAll(f)
					if err != nil {
						t.Error(err)
						w.WriteHeader(400)
						return
					}
					stored.Store(data)
					fmt.Fprint(w, `{"id":2}`)
				case r.Method == "GET" && r.URL.Path == "/api/v1/library/files/2/download":
					if mode == "bad readback" {
						w.Write(source)
					} else {
						w.Write(stored.Load().([]byte))
					}
				case r.Method == "GET" && r.URL.Path == "/api/v1/library/files/2":
					fmt.Fprint(w, `{"id":2,"filename":"support-copy.3mf","folder_id":null}`)
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
					w.WriteHeader(500)
				}
			}))
			defer server.Close()
			s := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
			registerProjectSettings(s, bambuddy.New(server.URL, "test"))
			client := reviewMCPSession(t, s)
			args := map[string]any{"id": 1, "changes": map[string]any{"tree_support_branch_diameter": 3, "support_interface_filament": 3}}
			if mode != "legacy" {
				args["model_changes"] = []any{map[string]any{"target": map[string]any{"object_id": "4"}, "key": "tree_support_branch_diameter", "value": 3}}
			}
			result, err := client.CallTool(context.Background(), &mcp.CallToolParams{Name: "preview_3mf_changes", Arguments: args})
			if err != nil || result.IsError || posts.Load() != 0 {
				t.Fatalf("preview: %v %v", result, err)
			}
			plan := result.StructuredContent.(map[string]any)["data"].(map[string]any)
			args["expected_source_sha256"] = plan["source_sha256"]
			if mode == "stale hash" {
				args["expected_source_sha256"] = "stale"
			}
			args["filename"] = "support-copy.3mf"
			result, err = client.CallTool(context.Background(), &mcp.CallToolParams{Name: "patch_3mf_settings", Arguments: args})
			wantError := mode == "stale hash" || mode == "bad readback"
			if err != nil || result.IsError != wantError {
				t.Fatalf("%v %v", result, err)
			}
			wantPosts := int32(1)
			if mode == "stale hash" {
				wantPosts = 0
			}
			if posts.Load() != wantPosts {
				t.Fatalf("write count %d want %d", posts.Load(), wantPosts)
			}
			if !wantError {
				data := stored.Load().([]byte)
				model, err := analysis.ReadModelSettings(data)
				if err != nil {
					t.Fatal(err)
				}
				want := "3"
				if mode == "legacy" {
					want = "2"
				}
				if model.Objects[1].Settings["tree_support_branch_diameter"] != want {
					t.Fatal("object override silently removed or changed")
				}
			}
		})
	}
}
