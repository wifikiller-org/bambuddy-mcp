package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
