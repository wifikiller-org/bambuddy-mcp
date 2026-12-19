package analysis

import (
	"archive/zip"
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestLargeEntryLimit(t *testing.T) {
	const entrySize = 195084215
	t.Setenv("MCP_3MF_ENTRY_BYTES", "")
	if err := os.Unsetenv("MCP_3MF_ENTRY_BYTES"); err != nil {
		t.Fatal(err)
	}
	// Fix the other relevant limits so the test is independent of the host.
	t.Setenv("MCP_3MF_ARCHIVE_BYTES", "67108864")
	t.Setenv("MCP_3MF_EXPANDED_BYTES", "268435456")
	t.Setenv("MCP_3MF_MODEL_BYTES", "100663296")
	t.Setenv("MCP_3MF_MODELS_TOTAL_BYTES", "268435456")

	var data bytes.Buffer
	writer := zip.NewWriter(&data)
	for name, contents := range map[string]string{
		"[Content_Types].xml": "<Types/>",
		"3D/3dmodel.model":    "<model/>",
		ProjectSettingsMember: "{}",
	} {
		member, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := member.Write([]byte(contents)); err != nil {
			t.Fatal(err)
		}
	}
	member, err := writer.Create("3D/Objects/large.model")
	if err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 1<<20)
	for remaining := entrySize; remaining > 0; {
		n := min(remaining, len(chunk))
		if _, err := member.Write(chunk[:n]); err != nil {
			t.Fatal(err)
		}
		remaining -= n
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := OpenProjectArchive(data.Bytes()); err == nil || !strings.Contains(err.Error(), "MCP_3MF_ENTRY_BYTES") {
		t.Fatalf("default entry limit should reject the archive: %v", err)
	}
	t.Setenv("MCP_3MF_ENTRY_BYTES", "268435456")
	archive, err := OpenProjectArchive(data.Bytes())
	if err != nil {
		t.Fatalf("configured entry limit should accept the archive: %v", err)
	}
	if err := archive.Verify(); err != nil {
		t.Fatalf("entry size and CRC verification failed: %v", err)
	}
	oversized := rawZip(t, map[string]string{
		"[Content_Types].xml": "x", "3D/3dmodel.model": "x",
		ProjectSettingsMember: "{}", "large": "x",
	}, map[string]uint64{"large": 268435457})
	if _, err := OpenProjectArchive(oversized); err == nil || !strings.Contains(err.Error(), "MCP_3MF_ENTRY_BYTES") {
		t.Fatalf("configured entry limit should reject a larger entry: %v", err)
	}
	corrupt := rawZip(t, map[string]string{
		"[Content_Types].xml": "x", "3D/3dmodel.model": "x",
		ProjectSettingsMember: "{}", "corrupt": "longer than declared",
	}, map[string]uint64{"corrupt": 2})
	corruptArchive, err := OpenProjectArchive(corrupt)
	if err != nil {
		t.Fatal(err)
	}
	if err := corruptArchive.Verify(); err == nil {
		t.Fatal("configured entry limit must not bypass integrity verification")
	}
	var modelTotal uint64
	if err := checkModelSize(archive.members["3D/Objects/large.model"], &modelTotal); err == nil || !strings.Contains(err.Error(), "MCP_3MF_MODEL_BYTES") {
		t.Fatalf("independent model limit should reject the model: %v", err)
	}
	t.Setenv("MCP_3MF_MODEL_BYTES", "268435456")
	modelTotal = 0
	if err := checkModelSize(archive.members["3D/Objects/large.model"], &modelTotal); err != nil {
		t.Fatalf("configured model limit should accept the model size: %v", err)
	}
	t.Setenv("MCP_3MF_EXPANDED_BYTES", "195084215")
	if _, err := OpenProjectArchive(data.Bytes()); err == nil || !strings.Contains(err.Error(), "MCP_3MF_EXPANDED_BYTES") {
		t.Fatalf("independent expanded limit should reject the archive: %v", err)
	}
}
