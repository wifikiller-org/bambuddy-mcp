package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func TestMCPPlateCopyVerifiesBytesAndSerializesDestination(t *testing.T) {
	original := layoutFixture(t, nil)
	sourceDigest := digest(original)
	var mu sync.Mutex
	source := original
	var uploaded []byte
	posts, metadataReads, downloads := 0, 0, 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("X-API-Key") != "test" {
			t.Error("missing BamBuddy API key")
		}
		route := r.Method + " " + r.URL.Path
		switch route {
		case "GET /api/v1/library/folders/7", "GET /api/v1/library/files", "POST /api/v1/library/files",
			"GET /api/v1/library/files/2", "GET /api/v1/library/files/2/download":
			if libraryWrites.TryLock() {
				libraryWrites.Unlock()
				t.Errorf("library write lock not held during %s", route)
			}
		}
		switch route {
		case "GET /api/v1/library/files/1":
			fmt.Fprint(w, `{"id":1,"filename":"original.3mf","folder_id":4}`)
		case "GET /api/v1/library/files/1/download":
			w.Write(source)
		case "GET /api/v1/library/folders/7":
			fmt.Fprint(w, `{"id":7,"name":"V02","parent_id":5,"is_external":false}`)
		case "GET /api/v1/library/files":
			if posts == 0 {
				fmt.Fprint(w, `[]`)
			} else {
				fmt.Fprint(w, `[{"id":2,"filename":"version.3mf","folder_id":7}]`)
			}
		case "POST /api/v1/library/files":
			posts++
			file, header, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				http.Error(w, "invalid fixture", 400)
				return
			}
			defer file.Close()
			if header.Filename != "version.3mf" || r.URL.Query().Get("folder_id") != "7" {
				t.Errorf("unexpected upload %s %s", header.Filename, r.URL)
			}
			uploaded, err = io.ReadAll(file)
			if err != nil {
				t.Error(err)
			}
			fmt.Fprint(w, `{"id":2,"filename":"version.3mf"}`)
		case "GET /api/v1/library/files/2":
			metadataReads++
			fmt.Fprint(w, `{"id":2,"filename":"version.3mf","folder_id":7}`)
		case "GET /api/v1/library/files/2/download":
			downloads++
			w.Write(uploaded)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	client := reviewMCPSession(t, newMCPServer(bambuddy.New(upstream.URL, "test")))
	ctx := context.Background()
	in := PlateChangeInput{ID: 1, Change: analysis.PlateChange{Operation: "add", Name: "Third"}}
	preview, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "preview_project_plate_change", Arguments: in})
	if err != nil || preview.IsError {
		t.Fatalf("preview %+v %v", preview, err)
	}
	plan := preview.StructuredContent.(map[string]any)["data"].(map[string]any)
	if plan["source_sha256"] != sourceDigest {
		t.Fatalf("unexpected SHA-256 %v", plan["source_sha256"])
	}
	write := PlateChangeWrite{PlateChangeInput: in, Folder: 7, Name: "version.3mf", SourceSHA: plan["source_sha256"].(string)}
	changedSource := layoutFixture(t, map[string]string{"Metadata/unknown.bin": "changed after preview"})
	mu.Lock()
	source = changedSource
	mu.Unlock()
	stale, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "patch_project_plate", Arguments: write})
	if err != nil || !stale.IsError {
		t.Fatalf("stale write %+v %v", stale, err)
	}

	mu.Lock()
	staleUploads := posts
	source = original
	mu.Unlock()
	if staleUploads != 0 {
		t.Fatalf("stale write attempted %d uploads", staleUploads)
	}
	outcomes := make(chan *mcp.CallToolResult, 2)
	for range 2 {
		go func() {
			result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "patch_project_plate", Arguments: write})
			if err != nil {
				t.Error(err)
			}
			outcomes <- result
		}()
	}
	var verified map[string]any
	for range 2 {
		result := <-outcomes
		if result == nil || result.IsError {
			continue
		}
		if verified != nil {
			t.Fatal("both writes succeeded")
		}
		verified = result.StructuredContent.(map[string]any)["data"].(map[string]any)["copy"].(map[string]any)
	}
	mu.Lock()
	defer mu.Unlock()
	if posts != 1 || metadataReads != 1 || downloads != 1 {
		t.Fatalf("uploads=%d, metadata readbacks=%d, downloads=%d", posts, metadataReads, downloads)
	}
	if verified["file_id"] != json.Number("2") || verified["folder_id"] != json.Number("7") ||
		verified["sha256"] != digest(uploaded) || verified["verified"] != true {
		t.Fatalf("invalid verified copy: %v", verified)
	}
	if bytes.Equal(original, uploaded) || digest(original) != sourceDigest {
		t.Fatal("source or copy bytes unexpected")
	}
	pkg, err := analysis.OpenProjectArchive(uploaded)
	if err != nil {
		t.Fatal(err)
	}
	layout, err := analysis.InspectProjectInstances(uploaded, pkg)
	if err != nil || len(layout.Plates) != 3 || layout.Plates[2].Name != "Third" {
		t.Fatalf("stored layout=%+v err=%v", layout, err)
	}
}
