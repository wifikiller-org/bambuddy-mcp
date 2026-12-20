package analysis

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

func retargetFixture(t *testing.T) ([]byte, RetargetRequest) {
	t.Helper()
	settings := map[string]string{
		"printer_settings_id": `"Bambu Lab A1 mini 0.4 nozzle"`,
		"printer_model":       `"Bambu Lab A1 mini"`, "printable_area": `["0x0","180x0","180x180","0x180"]`,
		"printable_height": `"180"`, "nozzle_diameter": `["0.4"]`, "print_settings_id": `"0.20mm Standard @BBL A1M"`,
		"filament_settings_id": `["Bambu PETG HF @BBL A1M"]`, "filament_ids": `["source-id"]`,
		"filament_type": `["PETG"]`, "filament_vendor": `["Bambu Lab"]`, "filament_flow_ratio": `["0.98"]`,
		"curr_bed_type": `"Supertack Plate"`, "layer_height": `"0.20"`, "wall_loops": `"2"`,
		"sparse_infill_density": `"25%"`, "sparse_infill_pattern": `"grid"`,
		"outer_wall_speed": `"200"`, "inner_wall_speed": `"300"`, "sparse_infill_speed": `"270"`,
		"brim_type": `"auto_brim"`, "brim_width": `"5"`, "brim_object_gap": `"0.1"`,
		"enable_support": `"1"`, "support_type": `"tree(auto)"`, "support_critical_regions_only": `"1"`,
		"support_on_build_plate_only": `"1"`, "unknown_process_key": `"preserve-me"`,
		"ironing_expansion":            `"0.4"`,
		"different_settings_to_system": `["unknown_process_key;wall_loops","",""]`,
	}
	members := testfixtures.ArrangeProject(
		[]testfixtures.ArrangeObject{{Name: "Tent Stake", Parts: []testfixtures.Prism{testfixtures.Box(-10, -5, 10, 5, 10)}, Paint: true, Settings: map[string]string{"wall_loops": "3", "unknown_object_override": "keep"}}},
		[]testfixtures.ArrangeInstance{{Object: 0, X: 80, Y: 80, RotZ: 90, Plate: 1}}, 1, settings)
	members[ModelSettingsMember] = strings.Replace(members[ModelSettingsMember], `</part></object>`,
		`</part><part id="2" subtype="modifier_part"><metadata key="name" value="Modifier"/><metadata key="unknown_modifier_override" value="keep"/></part></object>`, 1)
	members["3D/Objects/object_1.model"] = strings.Replace(members["3D/Objects/object_1.model"], `</resources>`,
		testfixtures.MeshObject(2, []testfixtures.Prism{testfixtures.Box(-3, -3, 3, 3, 5)}, false)+`</resources>`, 1)
	members["3D/3dmodel.model"] = strings.Replace(members["3D/3dmodel.model"], `</components>`,
		`<component p:path="/3D/Objects/object_1.model" objectid="2" transform="1 0 0 0 1 0 0 0 1 0 0 0"/></components>`, 1)
	members[ModelSettingsMember] = strings.Replace(members[ModelSettingsMember], `<metadata key="locked" value="false"/>`,
		`<metadata key="locked" value="false"/><metadata key="unknown_plate_override" value="keep"/>`, 1)
	members["Metadata/custom.txt"] = "untouched unrelated metadata"
	values := func(raw string) map[string]json.RawMessage {
		t.Helper()
		result, err := decodeProfileObject([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	version := "2.5.4"
	ownership, err := LoadOrcaOwnership(orca254Ownership)
	if err != nil {
		t.Fatal(err)
	}
	request := RetargetRequest{
		Machine: ResolvedProfileBundle{Category: "machine", Name: "Bambu Lab A1 0.4 nozzle", SlicerVersion: version,
			Values: values(`{"printer_model":"Bambu Lab A1","nozzle_diameter":["0.4"],"printable_area":["0x0","256x0","256x256","0x256"],"printable_height":"256","bed_exclude_area":["0x0"]}`)},
		Filaments: []ResolvedProfileBundle{{Category: "filament", Name: "SUNLU PETG @BBL A1", SlicerVersion: version,
			Values: values(`{"filament_id":"GFSNL08","compatible_printers":["Bambu Lab A1 0.4 nozzle"],"filament_type":["PETG"],"filament_vendor":["SUNLU"],"filament_flow_ratio":["0.94"]}`)}},
		Colors: []string{"#FF0000"}, BedType: "Textured PEI Plate",
		SourceProcess: ResolvedProfileBundle{Category: "process", Name: "0.20mm Standard @BBL A1M", SlicerVersion: version,
			Values: values(`{"layer_height":"0.2","wall_loops":"2","unknown_process_key":"preserve-me"}`)},
		Provenance: ProfileBundleIdentity{SlicerVersion: version, BundleDigest: strings.Repeat("0", 64), Provenance: "synthetic fixture"},
		Ownership:  ownership,
	}
	return testfixtures.Zip(members), request
}

func TestRetargetProjectAcceptance(t *testing.T) {
	source, req := retargetFixture(t)
	root := t.TempDir()
	writeProfileFixture(t, root, "BBL.json", `{"machine_list":[{"name":"Bambu Lab A1 0.4 nozzle","sub_path":"machine/a1.json"}],"filament_list":[{"name":"SUNLU PETG @BBL A1","sub_path":"filament/sunlu.json"}],"process_list":[{"name":"0.20mm Standard @BBL A1M","sub_path":"process/a1m.json"}]}`)
	for _, profile := range []struct {
		path string
		data ResolvedProfileBundle
	}{
		{"BBL/machine/a1.json", req.Machine}, {"BBL/filament/sunlu.json", req.Filaments[0]}, {"BBL/process/a1m.json", req.SourceProcess},
	} {
		profile.data.Values["name"], _ = json.Marshal(profile.data.Name)
		profile.data.Values["type"], _ = json.Marshal(profile.data.Category)
		raw, err := json.Marshal(profile.data.Values)
		if err != nil {
			t.Fatal(err)
		}
		writeProfileFixture(t, root, profile.path, string(raw))
	}
	provider, err := LoadLocalProfileBundle(context.Background(), root, "BBL", req.Provenance.SlicerVersion, "", "synthetic fixture bundle")
	if err != nil {
		t.Fatal(err)
	}
	provider, err = LoadLocalProfileBundle(context.Background(), root, "BBL", req.Provenance.SlicerVersion, provider.Identity().BundleDigest, "synthetic fixture bundle")
	if err != nil {
		t.Fatal(err)
	}
	req.Machine, err = ResolveProvidedProfile(context.Background(), provider, "machine", req.Machine.Name)
	if err != nil {
		t.Fatal(err)
	}
	req.Filaments[0], err = ResolveProvidedProfile(context.Background(), provider, "filament", req.Filaments[0].Name)
	if err != nil {
		t.Fatal(err)
	}
	req.SourceProcess, err = ResolveProvidedProfile(context.Background(), provider, "process", req.SourceProcess.Name)
	if err != nil {
		t.Fatal(err)
	}
	req.Provenance = provider.Identity()
	copySource := append([]byte(nil), source...)
	result, output, err := RetargetProject(context.Background(), source, req)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(source, copySource) || bytes.Equal(source, output) || result.SourceSHA256 != retargetSHA(source) || result.OutputSHA256 != retargetSHA(output) {
		t.Fatal("source/output bytes or digests are wrong")
	}
	before, err := OpenProjectArchive(source)
	if err != nil {
		t.Fatal(err)
	}
	after, err := OpenProjectArchive(output)
	if err != nil {
		t.Fatal(err)
	}
	if err := after.Verify(); err != nil {
		t.Fatal(err)
	}
	if err := verifyRetargetMembers(context.Background(), before, after); err != nil {
		t.Fatal(err)
	}
	a, err := PrepareSlice(source, 0)
	if err != nil {
		t.Fatal(err)
	}
	b, err := PrepareSlice(output, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a.Layout, b.Layout) || !reflect.DeepEqual(a.Model, b.Model) {
		t.Fatal("layout or scoped settings changed")
	}
	if len(b.Model.Objects) != 1 || len(b.Model.Objects[0].Parts) != 2 ||
		b.Model.Objects[0].Parts[1].Subtype != "modifier_part" ||
		b.Model.Objects[0].Parts[1].Settings["unknown_modifier_override"] != "keep" ||
		b.Model.Plates[0].Settings["unknown_plate_override"] != "keep" ||
		b.Model.Objects[0].Settings["unknown_object_override"] != "keep" {
		t.Fatal("scoped plate, object or modifier override was lost")
	}
	cfg, err := ReadProjectConfig(after)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"printer_settings_id": `"Bambu Lab A1 0.4 nozzle"`, "printer_model": `"Bambu Lab A1"`, "nozzle_diameter": `["0.4"]`,
		"filament_settings_id": `["SUNLU PETG @BBL A1"]`, "filament_ids": `["GFSNL08"]`, "filament_colour": `["#FF0000"]`,
		"curr_bed_type": `"Textured PEI Plate"`, "filament_vendor": `["SUNLU"]`, "filament_flow_ratio": `["0.94"]`,
		"layer_height": `"0.20"`, "wall_loops": `"2"`, "sparse_infill_density": `"25%"`, "sparse_infill_pattern": `"grid"`,
		"outer_wall_speed": `"200"`, "inner_wall_speed": `"300"`, "sparse_infill_speed": `"270"`,
		"brim_type": `"auto_brim"`, "brim_width": `"5"`, "brim_object_gap": `"0.1"`, "support_type": `"tree(auto)"`,
		"support_critical_regions_only": `"1"`, "support_on_build_plate_only": `"1"`, "unknown_process_key": `"preserve-me"`,
	} {
		if !retargetEqual(cfg[key], json.RawMessage(want)) {
			t.Errorf("%s = %s, want %s", key, cfg[key], want)
		}
	}
	changed := map[string]RetargetChange{}
	for _, diff := range result.Diff {
		changed[diff.Key] = diff
		if !retargetEqual(diff.Original, a.Settings[diff.Key]) || !retargetEqual(diff.Transformed, cfg[diff.Key]) || diff.Scope != "project" || diff.Reason == "" {
			t.Errorf("incorrect actual diff: %+v", diff)
		}
	}
	for key, value := range cfg {
		if !retargetEqual(value, a.Settings[key]) {
			if _, ok := changed[key]; !ok {
				t.Errorf("changed key %q missing from diff", key)
			}
		} else if _, ok := changed[key]; ok {
			t.Errorf("unchanged key %q in diff", key)
		}
	}
	if len(result.Geometry.Checks) != 1 || result.Geometry.Checks[0].PlateXY != "inside" || result.Geometry.Checks[0].BuildZ != "inside" {
		t.Fatalf("unexpected bounding-box result: %+v", result.Geometry)
	}
}

func TestRetargetProjectRejectsUnsafeInput(t *testing.T) {
	tests := []struct {
		name string
		edit func(*RetargetRequest)
		want string
	}{
		{"invalid machine", func(r *RetargetRequest) { r.Machine.Category = "filament" }, "identity/version"},
		{"mismatched profile name", func(r *RetargetRequest) { r.Machine.Values["name"] = json.RawMessage(`"different printer"`) }, "identity/version"},
		{"unclassified setting", func(r *RetargetRequest) { delete(r.Ownership.Keys, "printer_model") }, "printer_model"},
		{"overlapping ownership", func(r *RetargetRequest) {
			r.Machine.Values["filament_vendor"] = json.RawMessage(`["Bambu Lab"]`)
		}, "filament_vendor"},
		{"unexpected process change", func(r *RetargetRequest) {
			r.Machine.Values["unknown_process_key"] = json.RawMessage(`"changed"`)
			r.Ownership.Keys["unknown_process_key"] = "machine"
		}, "unknown_process_key"},
		{"incompatible printable area", func(r *RetargetRequest) {
			r.Machine.Values["printable_area"] = json.RawMessage(`["0x0","50x0","50x50","0x50"]`)
		}, "target geometry"},
		{"incompatible filament", func(r *RetargetRequest) {
			r.Filaments[0].Values["compatible_printers"] = json.RawMessage(`["different printer"]`)
		}, "compatibility"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			source, request := retargetFixture(t)
			tc.edit(&request)
			result, output, err := RetargetProject(context.Background(), source, request)
			if err == nil || !strings.Contains(err.Error(), tc.want) || result != nil || output != nil {
				t.Fatalf("got result=%v, %d output bytes, error=%v; want %q", result, len(output), err, tc.want)
			}
		})
	}
	_, request := retargetFixture(t)
	if _, _, err := RetargetProject(context.Background(), []byte("not a ZIP"), request); err == nil {
		t.Fatal("malformed archive accepted")
	}
}

func TestRetargetSourceSafety(t *testing.T) {
	for _, tc := range []struct {
		name, key, value, want string
	}{
		{"missing nozzle", "nozzle_diameter", "", "source nozzle"},
		{"dual nozzle", "nozzle_diameter", `["0.4","0.4"]`, "source nozzle"},
		{"null nozzle", "nozzle_diameter", `[null]`, "source nozzle"},
		{"malformed nozzle", "nozzle_diameter", `["invalid"]`, "source nozzle"},
		{"physical assignment", "physical_extruder_map", `["0","1"]`, "physical_extruder_map"},
		{"multicolor", "filament_multi_colour", `["#00FF00;#0000FF"]`, "filament_multi_colour"},
		{"color type", "filament_colour_type", `["1"]`, "filament_colour_type"},
		{"null process group", "different_settings_to_system", `[null,"",""]`, "null group"},
		{"null filament group", "different_settings_to_system", `["",null,""]`, "null group"},
		{"null machine group", "different_settings_to_system", `["","",null]`, "null group"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, req := retargetFixture(t)
			archive, err := OpenProjectArchive(source)
			if err != nil {
				t.Fatal(err)
			}
			settings, err := ReadProjectConfig(archive)
			if err != nil {
				t.Fatal(err)
			}
			if tc.value == "" {
				delete(settings, tc.key)
			} else {
				settings[tc.key] = json.RawMessage(tc.value)
			}
			raw, err := json.Marshal(settings)
			if err != nil {
				t.Fatal(err)
			}
			source, err = archive.ReplaceSettings(map[string][]byte{ProjectSettingsMember: raw})
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := RetargetProject(context.Background(), source, req); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %s", err, tc.want)
			}
		})
	}
	for _, tc := range []struct{ kind, key string }{{"machine", "machine_start_gcode"}, {"filament", "filament_flow_ratio"}} {
		t.Run("missing "+tc.kind+" target", func(t *testing.T) {
			source, req := retargetFixture(t)
			if tc.kind == "machine" {
				archive, err := OpenProjectArchive(source)
				if err != nil {
					t.Fatal(err)
				}
				settings, err := ReadProjectConfig(archive)
				if err != nil {
					t.Fatal(err)
				}
				settings[tc.key] = json.RawMessage(`"old start"`)
				raw, err := json.Marshal(settings)
				if err != nil {
					t.Fatal(err)
				}
				source, err = archive.ReplaceSettings(map[string][]byte{ProjectSettingsMember: raw})
				if err != nil {
					t.Fatal(err)
				}
			} else {
				delete(req.Filaments[0].Values, tc.key)
			}
			if _, _, err := RetargetProject(context.Background(), source, req); err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("missing target setting accepted or wrong error: %v", err)
			}
		})
	}
}

func TestRetargetPlateBedOverride(t *testing.T) {
	for _, tc := range []struct {
		name, bed string
		ok        bool
	}{
		{"matching", "Textured PEI Plate", true},
		{"inherited", "Default Plate", true},
		{"conflicting", "Supertack Plate", false},
		{"malformed", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, req := retargetFixture(t)
			archive, err := OpenProjectArchive(source)
			if err != nil {
				t.Fatal(err)
			}

			model, err := archive.Read(ModelSettingsMember)
			if err != nil {
				t.Fatal(err)
			}
			edited := strings.Replace(string(model), `<metadata key="locked" value="false"/>`, `<metadata key="locked" value="false"/><metadata key="bed_type" value="`+tc.bed+`"/>`, 1)
			source, err = archive.ReplaceSettings(map[string][]byte{ModelSettingsMember: []byte(edited)})
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = RetargetProject(context.Background(), source, req)
			if (err == nil) != tc.ok {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
}
