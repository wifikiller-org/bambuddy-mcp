package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

func TestSelectedSequenceRequiresGCodeEvidence(t *testing.T) {
	members := sliceStructureMembers()
	members["Metadata/plate_1.gcode"] = "; CONFIG_BLOCK_START\n; wall_loops = 3\n; CONFIG_BLOCK_END\n"
	members["Metadata/plate_2.gcode"] = "; CONFIG_BLOCK_START\n; print_sequence = by layer\n; CONFIG_BLOCK_END\n"
	data := projectFixture(t, members)
	for _, tc := range []struct {
		name     string
		profile  string
		override string
		safety   bool
	}{
		{"selected by object", "by object", "", true},
		{"selected by layer", "by layer", "", false},
		{"override takes precedence", "by object", "by layer", false},
		{"override requests sequential", "by layer", "by object", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := &sliceValidationPlan{ProcessProfile: sliceProfileEvidence{State: "resolved", Values: map[string]json.RawMessage{
				"print_sequence": json.RawMessage(`"` + tc.profile + `"`),
			}}}
			if tc.override != "" {
				plan.ProcessOverrides = map[string]string{"print_sequence": tc.override}
			}

			out := analysis.SliceValidation{State: "validated", ExpectedSliced: []int{1, 2}}
			validateSelectedSequence(data, plan, &out)
			if out.State != "unknown" || len(out.Unknown) != 1 || !strings.Contains(out.Unknown[0], "plate 1") {
				t.Fatalf("unexpected missing-sequence evidence: %+v", out)
			}
			_, ok := out.Evidence["plate_1_sequential_collision_safety"]
			if ok != tc.safety {
				t.Fatalf("unexpected collision evidence: %+v", out.Evidence)
			}
		})
	}
}

func TestResultSequenceWithoutGCodeRemainsUnknown(t *testing.T) {
	members := testfixtures.ArrangeProject(
		[]testfixtures.ArrangeObject{{Name: "part", Parts: []testfixtures.Prism{testfixtures.Box(-5, -5, 5, 5, 10)}}},
		[]testfixtures.ArrangeInstance{{X: 40, Y: 40, Plate: 1}}, 1, nil)
	source, err := analysis.SnapshotSlice(testfixtures.Zip(members), 1)
	if err != nil {
		t.Fatal(err)
	}
	members[analysis.ProjectSettingsMember] = strings.Replace(members[analysis.ProjectSettingsMember], `"print_sequence": "by layer"`, `"print_sequence": "by object"`, 1)
	members["Metadata/slice_info.config"] = `<config><plate><metadata key="index" value="1"/><metadata key="prediction" value="30"/><metadata key="weight" value="1"/><object identify_id="101" name="part"/></plate></config>`
	members["Metadata/plate_1.gcode"] = "; CONFIG_BLOCK_START\n; wall_loops = 3\n; CONFIG_BLOCK_END\n; OBJECT_ID: 101\n"
	data := testfixtures.Zip(members)
	report, err := analysis.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	out := analysis.ValidateSlice(source, data, report)
	if out.State != "unknown" || !strings.Contains(strings.Join(out.Unknown, "\n"), "G-code print_sequence unavailable") ||
		!strings.Contains(out.Evidence["plate_1_sequential_collision_safety"], "unknown") {
		t.Fatalf("result-only sequence accepted: %+v", out)
	}
}

func TestPresetSequenceMissingFromGCodeDoesNotReportSuccess(t *testing.T) {
	members := testfixtures.ArrangeProject(
		[]testfixtures.ArrangeObject{{Name: "part", Parts: []testfixtures.Prism{testfixtures.Box(-5, -5, 5, 5, 10)}}},
		[]testfixtures.ArrangeInstance{{X: 40, Y: 40, Plate: 1}}, 1, nil)
	source, err := analysis.SnapshotSlice(testfixtures.Zip(members), 1)
	if err != nil {
		t.Fatal(err)
	}
	members["Metadata/slice_info.config"] = `<config><plate><metadata key="index" value="1"/><metadata key="prediction" value="30"/><metadata key="weight" value="1"/><object identify_id="101" name="part"/></plate></config>`
	members["Metadata/plate_1.gcode"] = "; CONFIG_BLOCK_START\n; wall_loops = 3\n; CONFIG_BLOCK_END\n; OBJECT_ID: 101\n"
	data := testfixtures.Zip(members)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/library/files/47/download" {
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	defer server.Close()
	plan := &sliceValidationPlan{Job: 5, Source: 46, CreatedAt: "test", Expectation: source, ProcessProfile: sliceProfileEvidence{
		State: "resolved", Values: map[string]json.RawMessage{"print_sequence": json.RawMessage(`"by object"`)},
	}}
	job := map[string]any{"job_id": float64(5), "source_id": float64(46), "kind": "library_file", "created_at": "test", "status": "completed", "result": map[string]any{"library_file_id": float64(47)}}
	attachSliceEvidence(context.Background(), bambuddy.New(server.URL, "test"), job, plan)
	out := job["result_validation"].(*analysis.SliceValidation)
	if job["successful"] != nil || out.State != "unknown" || !strings.Contains(strings.Join(out.Unknown, "\n"), "selected process sequence") {
		t.Fatalf("unexpected success %v, evidence %+v", job["successful"], out)
	}
}
