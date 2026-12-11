package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func TestExportBearerAndFilename(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/library/files/2":
			fmt.Fprint(w, `{"id":2,"filename":"Test.gcode.3mf"}`)
		case "/api/v1/library/files/2/download":
			fmt.Fprint(w, "bytes")
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	mux := http.NewServeMux()
	c := bambuddy.New(upstream.URL, "key")
	mux.HandleFunc("GET /files/{id}", func(w http.ResponseWriter, r *http.Request) { serveExport(c, w, r) })
	handler := protect(mux, "test")
	for _, tc := range []struct {
		path, token string
		code        int
	}{{"/files/2", "", 401}, {"/files/02", "test", 400}, {"/files/2", "test", 200}} {
		r := httptest.NewRequest("GET", tc.path, nil)
		r.Header.Set("Authorization", "Bearer "+tc.token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Fatalf("%s: %d", tc.path, w.Code)
		}
		if tc.code == 200 && (!strings.Contains(w.Header().Get("Content-Disposition"), "Test.gcode.3mf") || w.Body.String() != "bytes") {
			t.Fatal(w.Result())
		}
	}
}

func reviewMCPSession(t *testing.T, server *mcp.Server) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "review-test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func TestMCPExportAndResourceVisibility(t *testing.T) {
	payload := bytes.Repeat([]byte("x"), resourceMax+1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/library/files/1":
			fmt.Fprint(w, `{"id":1,"filename":"exact.3mf"}`)
		case "/api/v1/library/files/2":
			fmt.Fprint(w, `{"id":2,"filename":"large.3mf"}`)
		case "/api/v1/library/files/1/download":
			w.Write(payload[:resourceMax])
		case "/api/v1/library/files/2/download":
			w.Write(payload)
		case "/api/v1/library/files/3":
			w.WriteHeader(403)
		case "/api/v1/library/files/4":
			w.WriteHeader(404)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer upstream.Close()
	server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	registerExport(server, bambuddy.New(upstream.URL, "key"))
	cs := reviewMCPSession(t, server)
	for id := 1; id <= 4; id++ {
		result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "export_3mf", Arguments: ID{ID: id}})
		if err != nil || result.IsError != (id >= 3) {
			t.Fatalf("id %d: %v %v", id, result, err)
		}
		uri := fmt.Sprintf("bambuddy://library/%d", id)
		resource, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: uri})
		if id == 1 {
			if err != nil || len(resource.Contents) != 1 || !bytes.Equal(resource.Contents[0].Blob, payload[:resourceMax]) {
				t.Fatal("resource mismatch", err)
			}
		} else if err == nil {
			t.Fatalf("unexpected readable resource %d", id)
		}
		if id >= 3 {
			continue
		}
		size := resourceMax + id - 1
		data := result.StructuredContent.(map[string]any)["data"].(map[string]any)
		if data["size"] != json.Number(strconv.Itoa(size)) || data["sha256"] != fmt.Sprintf("%x", sha256.Sum256(payload[:size])) {
			t.Fatalf("metadata mismatch: %v", data)
		}
		linked, fallback := false, false
		for _, content := range result.Content {
			if msg, ok := content.(*mcp.TextContent); ok && strings.Contains(msg.Text, data["sha256"].(string)) &&
				strings.Contains(msg.Text, data["authenticated_http_path"].(string)) {
				fallback = true
			}

			if link, ok := content.(*mcp.ResourceLink); ok && link.URI == uri {
				linked = true
			}
		}
		if !fallback || linked != (id == 1) {
			t.Fatalf("resource link mismatch for %d", id)
		}
	}
}
