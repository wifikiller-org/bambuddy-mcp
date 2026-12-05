package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"slices"

	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
)

func projectFixture(t *testing.T, extra map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	entries := map[string]string{"[Content_Types].xml": "<Types/>", "3D/3dmodel.model": "<model geometry='preserved'/>", analysis.ProjectSettingsMember: `{"wall_loops":"2","nozzle_diameter":["0.2"],"filament_colour":["#ABCDEF"]}`}
	for k, v := range extra {
		entries[k] = v
	}
	for name, data := range entries {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestEditProjectPreservesOriginalAndGeometry(t *testing.T) {
	original := projectFixture(t, nil)
	hash := digest(original)
	changes := map[string]any{"wall_loops": 3}
	plan, edited, err := prepareProjectChanges(original, changes)
	if err != nil || len(plan) != 1 || string(plan[0].Before) != `"2"` || string(plan[0].After) != `"3"` {
		t.Fatalf("%v %v", plan, err)
	}
	if hash != digest(original) {
		t.Fatal("source changed")
	}
	a, _ := analysis.Member(original, "3D/3dmodel.model", 1024)
	b, _ := analysis.Member(edited, "3D/3dmodel.model", 1024)
	if len(a) == 0 || !bytes.Equal(a, b) {
		t.Fatal("geometry changed")
	}
	for _, tc := range []struct {
		extra    map[string]string
		settings map[string]any
	}{
		{map[string]string{"../evil": "x"}, changes},
		{map[string]string{"Metadata/plate_1.gcode": "x"}, changes},
		{nil, map[string]any{"layer_height": 0.24}},
		{nil, map[string]any{"machine_start_gcode": "x"}},
	} {
		if _, _, err := prepareProjectChanges(projectFixture(t, tc.extra), tc.settings); err == nil {
			t.Fatalf("allowed %v", tc)
		}
	}
}

func TestProjectUsesSerializedTokensAndPreservesVectors(t *testing.T) {
	original := projectFixture(t, map[string]string{analysis.ProjectSettingsMember: `{"initial_layer_speed":["25","40"],"default_acceleration":["500","1000"]}`})
	for _, key := range []string{"initial_layer_speed", "default_acceleration"} {
		if _, _, err := prepareProjectChanges(original, map[string]any{key: 20}); err == nil {
			t.Fatalf("accepted vector rewrite: %s", key)
		}
	}
	for key, tc := range map[string][2]string{"sparse_infill_pattern": {"zig-zag", "rectilinear"}, "brim_type": {"auto_brim", "auto"}} {
		plan, _, err := prepareProjectChanges(original, map[string]any{key: tc[0]})
		if err != nil || len(plan) != 1 || string(plan[0].After) != `"`+tc[0]+`"` {
			t.Fatalf("%s: %v %v", key, plan, err)
		}
		if _, _, err = prepareProjectChanges(original, map[string]any{key: tc[1]}); err == nil {
			t.Fatalf("accepted obsolete %s", tc[1])
		}
	}
}

func TestProjectRecordsProcessOverridesWithoutTouchingOtherPresets(t *testing.T) {
	data := projectFixture(t, map[string]string{analysis.ProjectSettingsMember: `{"wall_loops":"2","different_settings_to_system":["\"custom; key\";\"wall_loops\"","filament","machine"]}`})
	_, edited, err := prepareProjectChanges(data, map[string]any{"wall_loops": 3, "brim_width": 6})
	if err != nil {
		t.Fatal(err)
	}
	p, err := analysis.OpenProjectArchive(edited)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := analysis.ReadProjectConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	if err = json.Unmarshal(cfg["different_settings_to_system"], &got); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{`"custom; key";"wall_loops";brim_width`, "filament", "machine"}) {
		t.Fatal(got)
	}
}

func TestProjectValidatesFinalSolidInfillPair(t *testing.T) {
	fixture := func(d, p string) []byte {
		return projectFixture(t, map[string]string{analysis.ProjectSettingsMember: `{"sparse_infill_density":"` + d + `","sparse_infill_pattern":"` + p + `"}`})
	}
	if _, _, err := prepareProjectChanges(fixture("20%", "grid"), map[string]any{"sparse_infill_density": 100}); err == nil {
		t.Fatal("grid accepted at 100%")
	}
	if _, _, err := prepareProjectChanges(fixture("100%", "zig-zag"), map[string]any{"sparse_infill_pattern": "gyroid"}); err == nil {
		t.Fatal("gyroid accepted at 100%")
	}
	if _, _, err := prepareProjectChanges(fixture("20%", "grid"), map[string]any{"sparse_infill_density": 100, "sparse_infill_pattern": "zig-zag"}); err != nil {
		t.Fatal(err)
	}
}

func TestSliceProcessOverridesValidateTargetAndEffectiveInfill(t *testing.T) {
	base := map[string]json.RawMessage{
		"sparse_infill_density": json.RawMessage(`"100%"`),
		"sparse_infill_pattern": json.RawMessage(`"gyroid"`),
	}
	for _, tc := range []struct {
		name   string
		values map[string]string
		err    bool
	}{
		{"layer too high", map[string]string{"layer_height": "0.24"}, true},
		{"first layer too high", map[string]string{"initial_layer_print_height": "0.24"}, true},
		{"nozzle limit", map[string]string{"layer_height": "0.16"}, false},
		{"override density only", map[string]string{"sparse_infill_density": "100%"}, true},
		{"override pattern only", map[string]string{"sparse_infill_pattern": "gyroid"}, true},
		{"override both", map[string]string{"sparse_infill_density": "100%", "sparse_infill_pattern": "gyroid"}, true},
		{"replace pattern with compatible choice", map[string]string{"sparse_infill_pattern": "concentric"}, false},
		{"reduce density", map[string]string{"sparse_infill_density": "15%"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateSliceProcessOverrides(tc.values, "0.2", base)
			if (err != nil) != tc.err {
				t.Fatalf("got %v, want error %v", err, tc.err)
			}
		})
	}
}
