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
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func TestReleaseToolContractsAndVerifiedProjectWrite(t *testing.T) {
	original := projectFixture(t, map[string]string{analysis.ModelSettingsMember: `<config><object id="1"><metadata key="wall_loops" value="2"/></object></config>`})
	var mu sync.Mutex
	var stored []byte
	posts := 0
	failReadback := false
	collision := false
	handler := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "test" {
			t.Error("missing key")
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/updates/version":
			fmt.Fprint(w, `{"version":"1.3.2"}`)
		case "/api/v1/printers/", "/api/v1/projects/":
			fmt.Fprint(w, `[]`)
		case "/api/v1/library/folders":
			if r.Method != "GET" || r.Header.Get("Authorization") != "" {
				t.Error("library capability probe must use API-key read only")
			}
			fmt.Fprint(w, `[]`)
		case "/api/v1/slicer/presets":
			fmt.Fprint(w, `{}`)
		case "/api/v1/local-presets/":
			if r.Method != "GET" || r.Header.Get("Authorization") != "" {
				t.Error("preset capability probe must use API-key read only")
			}
			fmt.Fprint(w, `{"process":[],"filament":[],"printer":[]}`)
		case "/api/v1/library/files/1":
			fmt.Fprint(w, `{"id":1,"filename":"original.3mf"}`)
		case "/api/v1/library/files/1/download":
			w.Write(original)
		case "/api/v1/library/files/2":
			fmt.Fprint(w, `{"id":2,"filename":"edited.3mf","folder_id":7}`)
		case "/api/v1/library/folders/7":
			fmt.Fprint(w, `{"id":7,"name":"V1","parent_id":4,"can_write":true,"is_external":false}`)
		case "/api/v1/library/files/2/download":
			if failReadback {
				w.WriteHeader(503)
				return
			}
			w.Write(stored)
		case "/api/v1/library/files":
			if r.Method == "GET" {
				if collision {
					fmt.Fprint(w, `[{"id":2,"filename":"edited.3mf","folder_id":7}]`)
					return
				}
				fmt.Fprint(w, `[]`)
				return
			}
			if r.Method != "POST" {
				t.Error("expected upload")
				w.WriteHeader(405)
				return
			}
			if r.URL.Query().Get("folder_id") != "7" {
				t.Error("upload ignored version folder")
			}
			file, header, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			defer file.Close()
			if header.Filename != "edited.3mf" {
				t.Errorf("unexpected name %q", header.Filename)
			}
			stored, err = io.ReadAll(file)
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			posts++
			fmt.Fprint(w, `{"id":2,"filename":"edited.3mf"}`)
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer handler.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, ct := mcp.NewInMemoryTransports()
	server := newMCPServer(bambuddy.New(handler.URL, "test"))
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "release-test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	call := func(name string, in map[string]any, wantError bool) *mcp.CallToolResult {
		t.Helper()
		v, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: in})
		if err != nil || v.IsError != wantError {
			if v != nil {
				for _, content := range v.Content {
					if msg, ok := content.(*mcp.TextContent); ok {
						t.Log(msg.Text)
					}
				}
			}
			t.Fatalf("%s: %v %v", name, v, err)
		}
		return v
	}
	info := call("get_server_info", nil, false)
	serverInfo := info.StructuredContent.(map[string]any)["data"].(map[string]any)
	capabilities := serverInfo["library_management"].(map[string]any)
	if serverInfo["tool_count"] != json.Number("148") || capabilities["empty_folder_delete"] != "unsupported" ||
		capabilities["empty_folder_cleanup_preview"] != "available" || capabilities["file_rename"] != "unverified" ||
		capabilities["custom_slice_output_filename"] != "unavailable" {
		t.Fatalf("unexpected library capability evidence: %v (tools %v)", capabilities, serverInfo["tool_count"])
	}
	presets := serverInfo["local_preset_management"].(map[string]any)
	for _, group := range []string{"process_profiles", "filament_profiles"} {
		ops := presets[group].(map[string]any)
		if ops["read"] != "available" || ops["create"] != "unverified" || ops["update"] != "unverified" || ops["delete"] != "unverified" {
			t.Fatalf("unexpected %s capability evidence: %v", group, ops)
		}
	}
	auth := presets["write_authentication"].(map[string]any)
	if auth["mode"] != "api_key" || auth["configured"] != false {
		t.Fatalf("unexpected preset auth evidence: %v", auth)
	}
	ref, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: "bambuddy://library/1"})
	if err != nil || len(ref.Contents) != 1 || !bytes.Equal(ref.Contents[0].Blob, original) {
		t.Fatalf("resource: %v %v", ref, err)
	}
	args := map[string]any{"id": 1, "changes": map[string]any{"wall_loops": 3, "raft_layers": 3, "raft_expansion": 3, "raft_contact_distance": 0.1, "raft_first_layer_density": 90, "raft_first_layer_expansion": -1, "support_remove_small_overhang": false, "support_expansion": 1}}
	call("preview_3mf_changes", args, false)
	call("preview_model_settings_changes", map[string]any{"id": 1, "target": map[string]string{"object_id": "1"}, "key": "wall_loops", "value": 3}, false)
	args["filename"] = "edited.3mf"
	args["folder_id"] = 7
	args["expected_source_sha256"] = "stale"
	call("patch_3mf_settings", args, true)
	args["expected_source_sha256"] = digest(original)
	call("patch_3mf_settings", args, false)
	mu.Lock()
	readback := append([]byte(nil), stored...)
	collision = true
	mu.Unlock()
	cfgBytes, err := analysis.Member(readback, analysis.ProjectSettingsMember, 4096)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(cfgBytes, &cfg); err != nil {
		t.Fatal(err)
	}
	for key, value := range args["changes"].(map[string]any) {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		want, err := analysis.EncodeProcessSetting(key, raw)
		if err != nil || !analysis.SameProcessConfigValue(key, string(cfg[key]), want) {
			t.Errorf("stored %s=%s want %s: %v", key, cfg[key], want, err)
		}
	}
	call("patch_3mf_settings", args, true)
	mu.Lock()
	if posts != 1 {
		t.Errorf("collision wrote: %d", posts)
	}
	collision = false
	failReadback = true
	mu.Unlock()
	call("patch_3mf_settings", args, true)
	mu.Lock()
	defer mu.Unlock()
	if posts != 2 || bytes.Equal(stored, original) {
		t.Fatalf("expected one POST per attempted write and distinct bytes; got %d", posts)
	}
}
