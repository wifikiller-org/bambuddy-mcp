package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
	"github.com/wifikiller-org/bambuddy-mcp/internal/geometry"
	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

func TestPreviewGeometryEditUsesIsolatedWorkerAndLeavesSourceUnchanged(t *testing.T) {
	archive := testfixtures.Zip(testfixtures.Unsliced())
	originalHash := sha256.Sum256(archive)
	downloads := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/library/files/337/download" {
			http.NotFound(w, r)
			return
		}
		downloads++
		w.Header().Set("Content-Type", "application/vnd.ms-package.3dmanufacturing-3dmodel+xml")
		_, _ = w.Write(archive)
	}))
	defer upstream.Close()

	buildCtx, cancelBuild := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancelBuild()
	executable := filepath.Join(t.TempDir(), "bambuddy-mcp")
	build := exec.CommandContext(buildCtx, "go", "build", "-o", executable, ".")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build isolated geometry worker executable: %v\n%s", err, output)
	}

	objectID, instanceID := 4, 0
	plan := geometry.EditPlan{
		Sources: []geometry.PlanSource{{Ref: "wallholder", LibraryID: 337}},
		Operations: []geometry.EditOperation{{
			Op: "import_body", Source: "wallholder", ObjectID: &objectID,
			InstanceID: &instanceID, Output: "arm",
		}},
		Result: "arm",
	}
	result, err := previewGeometryEditWithExecutable(
		context.Background(),
		bambuddy.New(upstream.URL, "test"),
		plan,
		executable,
	)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "completed" || result.ResultBodyID != "arm" ||
		result.ResultGeometrySHA256 == "" || result.SourceSHA256["wallholder"] != hex.EncodeToString(originalHash[:]) ||
		downloads != 1 {
		t.Fatalf("unexpected worker preview: result=%+v downloads=%d", result, downloads)
	}
	after := sha256.Sum256(archive)
	if after != originalHash {
		t.Fatal("preview modified its source archive")
	}
}
