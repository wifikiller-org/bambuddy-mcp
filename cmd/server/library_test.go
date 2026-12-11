package main

import (
	"context"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAllLibraryFiles(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "test" {
			t.Error("missing API key")
		}
		switch r.URL.Path {
		case "/api/v1/library/folders":
			w.Write([]byte(`[{"id":1,"children":[{"id":2,"children":[]}]}]`))
		case "/api/v1/library/files":
			switch r.URL.Query().Get("folder_id") {
			case "1":
				w.Write([]byte(`[{"id":2}]`))
			case "2":
				w.Write([]byte(`[{"id":2},{"id":3}]`))
			default:
				w.Write([]byte(`[{"id":1}]`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	v, e := allLibraryFiles(context.Background(), bambuddy.New(server.URL, "test"), FolderFilter{})
	if e != nil {
		t.Fatal(e)
	}
	if len(v.([]any)) != 3 {
		t.Fatalf("unexpected files %v", v)
	}
}
