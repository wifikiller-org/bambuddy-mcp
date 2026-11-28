package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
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
	changes := map[string]json.RawMessage{"wall_loops": []byte("3")}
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
		settings map[string]json.RawMessage
	}{
		{map[string]string{"../evil": "x"}, changes},
		{map[string]string{"Metadata/plate_1.gcode": "x"}, changes},
		{nil, map[string]json.RawMessage{"layer_height": []byte("0.24")}},
		{nil, map[string]json.RawMessage{"machine_start_gcode": []byte(`"x"`)}},
	} {
		if _, _, err := prepareProjectChanges(projectFixture(t, tc.extra), tc.settings); err == nil {
			t.Fatalf("allowed %v", tc)
		}
	}
}
