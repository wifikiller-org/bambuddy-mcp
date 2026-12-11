package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func TestModelPatchTargetsAndCorruption(t *testing.T) {
	data := projectFixture(t, map[string]string{analysis.ModelSettingsMember: `<config>
 <object id="1"><metadata key="wall_loops" value="2"/><part id="2" subtype="normal_part"><metadata key="matrix" value="unchanged"/></part></object>
 <plate><metadata key="plater_id" value="1"/><metadata key="bed_type" value="Cool Plate"/></plate>
 <plate><metadata key="plater_id" value="2"/><metadata key="bed_type" value="Cool Plate"/></plate>
 </config>`})
	for _, in := range []ModelPatch{
		{Target: analysis.ModelTarget{ObjectID: "1"}, Key: "wall_loops", Remove: true},
		{Target: analysis.ModelTarget{ObjectID: "1", PartID: "2"}, Key: "wall_loops", Value: json.RawMessage("4")},
		{Target: analysis.ModelTarget{PlateID: "2"}, Key: "bed_type", Value: json.RawMessage(`"Textured PEI Plate"`)},
	} {
		plan, edited, err := prepareModelPatch(data, in)
		if err != nil || len(edited) == 0 {
			t.Fatalf("%v %v", plan, err)
		}
	}
	for _, in := range []ModelPatch{
		{Target: analysis.ModelTarget{ObjectID: "2"}, Key: "wall_loops", Remove: true},
		{Target: analysis.ModelTarget{ObjectID: "1", PartID: "2"}, Key: "matrix", Remove: true},
		{Target: analysis.ModelTarget{PlateID: "2"}, Key: "wall_loops", Value: json.RawMessage("4")},
	} {
		if _, _, err := prepareModelPatch(data, in); err == nil {
			t.Fatalf("accepted %+v", in)
		}
	}
}

func TestModelPatchSerializedScopes(t *testing.T) {
	data := projectFixture(t, map[string]string{
		analysis.ProjectSettingsMember: `{"curr_bed_type":"Cool Plate"}`,
		analysis.ModelSettingsMember:   `<config><object id="1"><part id="2" subtype="modifier_part"><metadata key="wall_loops" value="2"/></part><part id="3" subtype="normal_part"/></object><plate><metadata key="plater_id" value="1"/></plate></config>`,
	})
	part := ModelPatch{Target: analysis.ModelTarget{ObjectID: "1", PartID: "3"}, Key: "wall_loops", Value: 4}
	if _, _, err := prepareModelPatch(data, part); err == nil {
		t.Fatal("synthetic closing token accepted")
	}
	part.Target.PartID = "2"
	if _, _, err := prepareModelPatch(data, part); err != nil {
		t.Fatal(err)
	}
	part.Remove, part.Value = true, nil
	if _, _, err := prepareModelPatch(data, part); err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"Smooth PEI Plate", "High Temp Plate"} {
		plan, _, err := prepareModelPatch(data, ModelPatch{Target: analysis.ModelTarget{PlateID: "1"}, Key: "bed_type", Value: label})
		if err != nil || *plan["new_override"].(*string) != "High Temp Plate" || string(plan["global_value"].(json.RawMessage)) != `"Cool Plate"` {
			t.Fatalf("%v %v", plan, err)
		}
	}
}

func TestModelPatchRejectsAmbiguousPlateIdentity(t *testing.T) {
	data := projectFixture(t, map[string]string{analysis.ModelSettingsMember: `<config><object id="1"/><plate><metadata key="plater_id" value="1"/><metadata key="plater_id" value="2"/></plate></config>`})
	in := ModelPatch{Target: analysis.ModelTarget{PlateID: "1"}, Key: "bed_type", Value: "Cool Plate"}
	if _, _, err := prepareModelPatch(data, in); err == nil {
		t.Fatal("ambiguous plate identity accepted")
	}
}

func TestModelPatchPreservesUnknownAttributesAndRequiresObjectScopeForSinglePart(t *testing.T) {
	data := projectFixture(t, map[string]string{
		analysis.ProjectSettingsMember: `{"filament_settings_id":["PETG"]}`,
		analysis.ModelSettingsMember:   `<config><object id="1"><metadata key="wall_loops" vendor="keep"/><part id="2" subtype="normal_part"><metadata value="1" key="extruder"/></part></object></config>`,
	})
	for _, in := range []ModelPatch{
		{Target: analysis.ModelTarget{ObjectID: "1"}, Key: "wall_loops", Value: 3},
		{Target: analysis.ModelTarget{ObjectID: "1"}, Key: "wall_loops", Remove: true},
		{Target: analysis.ModelTarget{ObjectID: "1", PartID: "2"}, Key: "extruder", Value: 1},
	} {
		if _, _, err := prepareModelPatch(data, in); err == nil {
			t.Fatalf("unexpected edit: %+v", in)
		}
	}
	if _, _, err := prepareModelPatch(data, ModelPatch{Target: analysis.ModelTarget{ObjectID: "1"}, Key: "extruder", Value: 1}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := prepareModelPatch(data, ModelPatch{Target: analysis.ModelTarget{ObjectID: "1", PartID: "2"}, Key: "extruder", Remove: true}); err != nil {
		t.Fatal(err)
	}
}

func TestModelPatchMCPVerifiedCopyAndWriteGuards(t *testing.T) {
	original := projectFixture(t, map[string]string{
		analysis.ModelSettingsMember: `<config><object id="1"><metadata key="wall_loops" value="2"/></object></config>`,
	})
	for _, tc := range []struct {
		name, failure            string
		wantPosts, wantReadbacks int32
	}{
		{name: "verified copy", wantPosts: 1, wantReadbacks: 1},
		{name: "stale hash", failure: "source hash differs"},
		{name: "library denied", failure: "HTTP 403", wantPosts: 1},
		{name: "readback differs", failure: "upload byte readback unconfirmed", wantPosts: 1, wantReadbacks: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts, readbacks atomic.Int32
			var uploaded atomic.Value
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == "GET" && r.URL.Path == "/api/v1/library/files/1/download":
					w.Write(original)
				case r.Method == "GET" && r.URL.Path == "/api/v1/library/files/1":
					fmt.Fprint(w, `{"id":1,"filename":"source.3mf"}`)
				case r.Method == "GET" && r.URL.Path == "/api/v1/library/files":
					fmt.Fprint(w, `[]`)
				case r.Method == "POST" && r.URL.Path == "/api/v1/library/files":
					posts.Add(1)
					if tc.name == "library denied" {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					f, header, err := r.FormFile("file")
					if err != nil {
						t.Error(err)
						w.WriteHeader(400)
						return
					}
					defer f.Close()
					data, err := io.ReadAll(f)
					if err != nil || header.Filename != "copy.3mf" || digest(data) == digest(original) {
						t.Errorf("invalid copy upload, filename=%q error=%v", header.Filename, err)
						w.WriteHeader(400)
						return
					}
					uploaded.Store(data)
					fmt.Fprint(w, `{"id":2}`)
				case r.Method == "GET" && r.URL.Path == "/api/v1/library/files/2/download":
					readbacks.Add(1)
					if tc.name == "readback differs" {
						w.Write(original)
						return
					}
					w.Write(uploaded.Load().([]byte))
				case r.Method == "GET" && r.URL.Path == "/api/v1/library/files/2":
					fmt.Fprint(w, `{"id":2,"filename":"copy.3mf","folder_id":null}`)
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
					w.WriteHeader(500)
				}
			}))
			defer server.Close()
			s := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
			registerModelPatch(s, bambuddy.New(server.URL, "test"))
			client := reviewMCPSession(t, s)
			in := ModelPatch{ID: 1, Target: analysis.ModelTarget{ObjectID: "1"}, Key: "wall_loops", Value: 3}
			preview, err := client.CallTool(context.Background(), &mcp.CallToolParams{Name: "preview_model_settings_changes", Arguments: in})
			if err != nil || preview.IsError || posts.Load() != 0 || readbacks.Load() != 0 {
				t.Fatalf("preview was not read-only or failed: %v %v", preview, err)
			}
			plan := preview.StructuredContent.(map[string]any)["data"].(map[string]any)
			hash := plan["source_sha256"].(string)
			if hash != digest(original) {
				t.Fatalf("unexpected preview hash %q", hash)
			}
			if tc.name == "stale hash" {
				hash = "stale"
			}
			result, err := client.CallTool(context.Background(), &mcp.CallToolParams{Name: "patch_model_settings", Arguments: ModelPatchWrite{ModelPatch: in, Name: "copy.3mf", SourceSHA: hash}})
			if err != nil || result.IsError != (tc.failure != "") {
				t.Fatalf("unexpected patch response: %v %v", result, err)
			}
			if posts.Load() != tc.wantPosts || readbacks.Load() != tc.wantReadbacks {
				t.Fatalf("unexpected writes/readbacks: %d/%d", posts.Load(), readbacks.Load())
			}
			if tc.failure != "" {
				var message string
				for _, c := range result.Content {
					if content, ok := c.(*mcp.TextContent); ok {
						message += content.Text
					}
				}
				if !strings.Contains(message, tc.failure) {
					t.Fatalf("unexpected error %q", message)
				}
				return
			}
			copy := result.StructuredContent.(map[string]any)["data"].(map[string]any)
			if copy["file_id"] != json.Number("2") || copy["source_id"] != json.Number("1") || copy["verified"] != true || copy["sha256"] != digest(uploaded.Load().([]byte)) {
				t.Fatalf("invalid verified result: %v", copy)
			}
		})
	}
}
