package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func TestPresetDependenciesSeparatesDeclaredEvidence(t *testing.T) {
	originals := []originalPreset{
		{Name: "Child", JSON: []byte(`{"inherits":"Parent","compatible_printers":["Bambu Lab A1 0.2 nozzle"]}`)},
		{Name: "Parent", JSON: []byte(`{"inherits":"Bundled profile","compatible_printers":"Bambu Lab A1 0.4 nozzle"}`)},
	}
	groups := map[string]any{"filament": []any{map[string]any{"name": "Parent"}}}
	got, err := presetDependencies(originals, groups)
	if err != nil || got[0]["parent_evidence"] != "archive_and_local_candidates" || got[1]["parent_evidence"] != "unverified_base" || string(got[1]["declared_compatible_printers"].(json.RawMessage)) != `"Bambu Lab A1 0.4 nozzle"` {
		t.Fatalf("%v %v", got, err)
	}
}

func TestFilamentAttachmentOverMCP(t *testing.T) {
	for _, tc := range []struct {
		name, filename                          string
		id                                      int
		invalidURL, oversized, mismatch, denied bool
	}{
		{name: "JSON preview", filename: "test.json"},
		{name: "ZIP preview", filename: "test.zip"},
		{name: "invalid filename", filename: "../test.json"},
		{name: "invalid URL", filename: "test.json", invalidURL: true},
		{name: "oversized", filename: "test.zip", oversized: true},
		{name: "matching readback", filename: "test.zip", id: 42},
		{name: "mismatching readback", filename: "test.json", id: 42, mismatch: true},
		{name: "denied read access", filename: "test.json", denied: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gets, fetches atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gets.Add(1)
				if r.Method != "GET" {
					t.Errorf("expected only GET, got %s", r.Method)
				}
				if tc.denied {
					w.WriteHeader(403)
					return
				}
				if tc.id == 0 && r.URL.Path == "/api/v1/local-presets/" {
					fmt.Fprint(w, `{"filament":[],"printer":[],"process":[]}`)
					return
				}
				if tc.id == 42 && r.URL.Path == "/api/v1/local-presets/42" {
					setting := samplePreset
					if tc.mismatch {
						setting = strings.Replace(setting, "0.95", "0.90", 1)
					}
					fmt.Fprintf(w, `{"name":"Test PETG","preset_type":"filament","setting":%s}`, setting)
					return
				}
				t.Errorf("unexpected endpoint %s", r.URL.Path)
				w.WriteHeader(500)
			}))
			defer srv.Close()
			payload := []byte(samplePreset)
			if strings.HasSuffix(tc.filename, ".zip") {
				payload = zipPreset(t, "filament/test.json", samplePreset)
			}
			if tc.oversized {
				payload = make([]byte, maxPresetFile+1)
			}
			const goodURL = "https://files.oaiusercontent.com/test"
			addr := goodURL
			if tc.invalidURL {
				addr = "https://example.invalid/test"
			}
			server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
			addFilamentAttachmentTool(server, bambuddy.New(srv.URL, "key"), func(_ context.Context, url string, limit int64) ([]byte, error) {
				fetches.Add(1)
				if url != goodURL || limit != 512<<10 {
					t.Errorf("unexpected download request %q %d", url, limit)
				}
				return payload, nil
			})
			cs := reviewMCPSession(t, server)
			result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "preview_filament_profile_attachment", Arguments: FilamentAttachment{File: OpenAIFile{DownloadURL: addr, FileID: "test", FileName: tc.filename}, VerifyID: tc.id}})
			invalid := tc.invalidURL || tc.filename == "../test.json"
			if err != nil || result.IsError != (invalid || tc.oversized || tc.denied) {
				t.Fatalf("%v %v", result, err)
			}
			if invalid {
				if fetches.Load() != 0 || gets.Load() != 0 {
					t.Fatal("invalid attachment reached the downloader or upstream")
				}
				return
			}
			var expectedGets int32 = 1
			if tc.oversized {
				expectedGets = 0
			}
			if fetches.Load() != 1 || gets.Load() != expectedGets {
				t.Fatalf("fetches %d GETs %d", fetches.Load(), gets.Load())
			}
			if result.IsError {
				return
			}
			data := result.StructuredContent.(map[string]any)["data"].(map[string]any)
			if tc.id > 0 {
				if data["original_parameters_match"] != !tc.mismatch {
					t.Fatalf("%v", data)
				}
			} else if data["valid"] != true || !reflect.DeepEqual(data["profile_names"], []any{"Test PETG"}) {
				t.Fatalf("%v", data)
			}
		})
	}
}
