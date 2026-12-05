package main

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
)

func TestLargeLibraryProjectReadOnly(t *testing.T) {
	path := os.Getenv("BAMBUDDY_TEST_LARGE_3MF")
	if path == "" {
		t.Skip("set BAMBUDDY_TEST_LARGE_3MF to a local copy of the large regression project")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sourceHash := digest(data)
	model, err := analysis.ReadModelSettings(data)
	if err != nil || len(model.Objects) == 0 {
		t.Fatalf("model settings: %v", err)
	}
	plan, _, err := prepareSettingsChanges(data, map[string]any{"layer_height": 0.16}, nil, true)
	if err != nil || len(plan.Process) == 0 {
		t.Fatalf("settings dry run: %v", err)
	}
	preview, edited, err := buildEditableProject(data, EditableProjectInput{})
	if err != nil {
		t.Fatal(err)
	}
	if preview["result_sha256"] != digest(edited) || digest(data) != sourceHash {
		t.Fatal("invalid result hash or mutated source")
	}
	t.Logf("source=%s bytes=%d result=%s preflight=%v", sourceHash, len(data), digest(edited), preview["slice_preflight"])
	if preflight, _ := preview["slice_preflight"].(map[string]any); preflight["state"] != "passed" {
		t.Fatalf("slice preflight did not pass: %v", preview["slice_preflight"])
	}
	if sourceHash != digest(edited) {
		t.Log("reconstruction removed previous slice artifacts")
	}
}

func TestSettingsPreviewForLargeStoredArchive(t *testing.T) {
	var data bytes.Buffer
	archive := zip.NewWriter(&data)
	for name, contents := range map[string]string{
		"[Content_Types].xml":          "<Types/>",
		"3D/3dmodel.model":             "<model/>",
		analysis.ProjectSettingsMember: `{"wall_loops":"2"}`,
	} {
		entry, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(entry, contents); err != nil {
			t.Fatal(err)
		}
	}
	entry, err := archive.CreateHeader(&zip.FileHeader{Name: "Auxiliaries/large.bin", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 1<<20)
	for range 33 {
		if _, err := entry.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	plan, edited, err := prepareSettingsChanges(data.Bytes(), map[string]any{"wall_loops": 3}, nil, true)
	if err != nil || len(plan.Process) != 1 || edited != nil {
		t.Fatalf("large preview should return one change with no result archive: %v %v", plan, err)
	}
	t.Setenv("MCP_3MF_ARCHIVE_BYTES", "33554432")
	_, _, err = prepareSettingsChanges(data.Bytes(), map[string]any{"wall_loops": 3}, nil, true)
	if err == nil || !strings.Contains(err.Error(), "MCP_3MF_ARCHIVE_BYTES") {
		t.Fatalf("expected operator-facing limit error, got %v", err)
	}
}
