package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func TestExportReimportWithSourceEvidence(t *testing.T) {
	original := projectFixture(t, nil)
	var mu sync.Mutex
	var stored []byte
	uploads := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("X-API-Key") != "test" {
			t.Error("missing BamBuddy key")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/library/files/1":
			fmt.Fprint(w, `{"id":1,"filename":"original.3mf","folder_id":null}`)
		case "GET /api/v1/library/files/1/download":
			w.Write(original)
		case "GET /api/v1/library/files/2":
			fmt.Fprint(w, `{"id":2,"filename":"copy.3mf","folder_id":null}`)
		case "GET /api/v1/library/files/2/download":
			w.Write(stored)
		case "GET /api/v1/library/files":
			fmt.Fprint(w, `[]`)
		case "POST /api/v1/library/files":
			file, _, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				http.Error(w, "missing test file", 400)
				return
			}
			defer file.Close()
			stored, err = io.ReadAll(file)
			if err != nil {
				t.Error(err)
			}
			uploads++
			fmt.Fprint(w, `{"id":2,"filename":"copy.3mf"}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	server := mcp.NewServer(&mcp.Implementation{Name: "import-test", Version: "1"}, nil)
	backend := bambuddy.New(upstream.URL, "test")
	registerExport(server, backend)
	var transfer []byte
	registerImportTool(server, backend, func(_ context.Context, raw string) ([]byte, error) {
		if !allowedFileURL(raw) {
			return nil, fmt.Errorf("invalid synthetic origin")
		}
		return readFileDownload(bytes.NewReader(transfer), int64(len(transfer)), bambuddy.MaxFile)
	})
	client := reviewMCPSession(t, server)
	ctx := context.Background()
	exported, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "export_3mf", Arguments: ID{ID: 1}})
	if err != nil || exported.IsError {
		t.Fatalf("export: %+v %v", exported, err)
	}
	meta := exported.StructuredContent.(map[string]any)["data"].(map[string]any)
	resource, err := client.ReadResource(ctx, &mcp.ReadResourceParams{URI: meta["resource_uri"].(string)})
	if err != nil || len(resource.Contents) != 1 {
		t.Fatalf("resource: %+v %v", resource, err)
	}
	transfer = resource.Contents[0].Blob
	byteCount, err := meta["size"].(json.Number).Int64()
	if err != nil {
		t.Fatal(err)
	}
	size := int(byteCount)
	in := ImportInput{
		File: OpenAIFile{DownloadURL: "https://sdmntprdenmarkeast.oaiusercontent.com/synthetic", FileID: "test"},
		Name: "copy.3mf", ExpectedSize: &size,
	}
	for _, expected := range []string{strings.Repeat("0", 64), meta["sha256"].(string)} {
		in.ExpectedSHA = expected
		result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "import_3mf", Arguments: in})
		if err != nil || result.IsError != (expected != meta["sha256"]) {
			t.Fatalf("import: %+v %v", result, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if uploads != 1 || !bytes.Equal(stored, original) {
		t.Fatalf("uploads=%d; stored bytes match=%t", uploads, bytes.Equal(stored, original))
	}
}

func TestReadFileDownloadEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		length     int64
		want       string
	}{
		{"known oversized", "12345", 5, "exceeds"},
		{"unknown oversized", "12345", -1, "exceeds"},
		{"truncated", "12", 4, "length mismatch"},
		{"empty", "", 0, "empty"},
		{"valid", "1234", 4, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readFileDownload(strings.NewReader(tc.body), tc.length, 4)
			if tc.want == "" {
				if err != nil || string(got) != tc.body {
					t.Fatalf("received %q, %v", got, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("received %q, %v", got, err)
			}
		})
	}
}
