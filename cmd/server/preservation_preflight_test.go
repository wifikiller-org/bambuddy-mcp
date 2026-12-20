package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type fixtureProfileProvider struct{}

func (fixtureProfileProvider) Identity() analysis.ProfileBundleIdentity {
	return analysis.ProfileBundleIdentity{SlicerVersion: "2.5.3", BundleDigest: "fixture", Integrity: "verified_against_configured_digest", Provenance: "test", RunningSlicerIdentity: "administrator_attested_not_independently_verified"}
}

func TestConfiguredProfileProviderRequiresVerifiedBundle(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "BBL.json"), []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MCP_PROFILE_BUNDLE_DIR", dir)
	t.Setenv("MCP_PROFILE_SLICER_VERSION", "2.5.3")
	t.Setenv("MCP_PROFILE_PROVENANCE", "test export")
	t.Setenv("MCP_PROFILE_VENDOR", "")
	t.Setenv("MCP_PROFILE_BUNDLE_SHA256", "")
	if _, err := configuredProfileProvider(context.Background()); err == nil {
		t.Fatal("incomplete configuration accepted")
	}
	initial, err := analysis.LoadLocalProfileBundle(context.Background(), dir, "BBL", "2.5.3", "", "test export")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MCP_PROFILE_BUNDLE_SHA256", initial.Identity().BundleDigest)
	loaded, err := configuredProfileProvider(context.Background())
	if err != nil || loaded.Identity().Integrity != "verified_against_configured_digest" {
		t.Fatalf("verified configuration failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "BBL.json"), []byte(`{"version":"changed"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := configuredProfileProvider(context.Background()); err == nil {
		t.Fatal("changed bundle accepted")
	}
}

func (fixtureProfileProvider) Lookup(_ context.Context, category, scope, name string) (analysis.ProfileRecord, error) {
	if scope != "vendor" || !((category == "machine" && name == "Bambu Lab A1 0.4 nozzle") || (category == "filament" && name == "SUNLU PETG @BBL A1")) {
		return analysis.ProfileRecord{}, fmt.Errorf("missing test profile %s", name)
	}
	data, _ := json.Marshal(map[string]string{"name": name, "type": category})
	return analysis.ProfileRecord{Scope: scope, Name: name, Data: data}, nil
}

func TestPreservationPreflightReadsProfilesAndSourceWithoutSubmitting(t *testing.T) {
	project := projectFixture(t, map[string]string{
		"3D/3dmodel.model":             cliCubeModel(),
		analysis.ModelSettingsMember:   `<config><object id="1"><metadata key="name" value="Cube"/></object><plate><metadata key="plater_id" value="1"/><model_instance><metadata key="object_id" value="1"/><metadata key="instance_id" value="0"/></model_instance></plate></config>`,
		analysis.ProjectSettingsMember: `{"curr_bed_type":"Textured PEI Plate","textured_plate_temp":["70"]}`,
	})
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/library/files/354/download" {
			t.Errorf("unexpected upstream action: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected request", http.StatusInternalServerError)
			return
		}
		calls++
		w.Write(project)
	}))
	defer upstream.Close()
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	server := newMCPServerWithProfileProvider(bambuddy.New(upstream.URL, "test"), &sliceGate{}, nil, fixtureProfileProvider{})
	session, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	client, err := mcp.NewClient(&mcp.Implementation{Name: "preservation-preflight", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	found := false
	for tool, err := range client.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		if tool.Name != "slice_model" {
			continue
		}
		found = true
		schema := tool.InputSchema.(map[string]any)
		for _, required := range schema["required"].([]any) {
			if required == "process" {
				t.Fatalf("process is still required by the MCP schema: %v", schema)
			}
		}
	}
	if !found {
		t.Fatal("slice_model not registered")
	}
	result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "slice_model", Arguments: map[string]any{
		"id": 354, "plate": 1, "printer": Preset{"standard", "Bambu Lab A1 0.4 nozzle"},
		"filaments": []Preset{{"standard", "SUNLU PETG @BBL A1"}}, "preserve_process_settings": true,
	}})
	if err != nil || result == nil || !result.IsError {
		t.Fatalf("expected blocked preflight: %+v %v", result, err)
	}
	raw, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Content) != 1 {
		t.Fatalf("missing JSON text evidence: %+v", result.Content)
	}
	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected text content: %+v", result.Content)
	}
	var structured, textValue any
	if err := json.Unmarshal(raw, &structured); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(text.Text), &textValue); err != nil || !reflect.DeepEqual(structured, textValue) {
		t.Fatalf("text and structured evidence differ: %s vs %s (%v)", raw, text.Text, err)
	}
	for _, expected := range []string{"administrator_attested_not_independently_verified", "Bambu Lab A1 0.4 nozzle", "SUNLU PETG @BBL A1", digest(project), `"job_submitted":false`, "post-slice verification"} {
		if !strings.Contains(string(raw), expected) {
			t.Errorf("preflight missing %q: %s", expected, raw)
		}
	}
	if calls != 1 {
		t.Fatalf("expected one read, got %d", calls)
	}
	for _, args := range []map[string]any{
		{"id": 354, "plate": 1, "printer": Preset{"standard", "Bambu Lab A1 0.4 nozzle"}, "filaments": []Preset{{"standard", "SUNLU PETG @BBL A1"}}, "preserve_process_settings": true, "process": Preset{"standard", "other process"}},
		{"id": 354, "plate": 1, "printer": Preset{"standard", "Bambu Lab A1 0.4 nozzle"}, "filaments": []Preset{{"standard", "SUNLU PETG @BBL A1"}}},
		{"id": 354, "plate": 1, "printer": Preset{"standard", "Bambu Lab A1 0.4 nozzle"}, "resolution": SpoolResolution{PrinterModel: "A1", Nozzle: "0.4", Spools: []SpoolSelection{{ID: 11}}}},
		{"id": 354, "plate": 1, "printer": Preset{"standard", "Bambu Lab A1 0.4 nozzle"}, "filaments": []Preset{{"standard", "SUNLU PETG @BBL A1"}}, "process": Preset{"invalid", "process"}},
	} {
		blocked, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "slice_model", Arguments: args})
		if err != nil || blocked == nil || !blocked.IsError {
			t.Fatalf("invalid process must fail: %+v %v", blocked, err)
		}
	}
	if calls != 1 {
		t.Fatalf("invalid process requests accessed upstream: %d calls", calls)
	}
}
