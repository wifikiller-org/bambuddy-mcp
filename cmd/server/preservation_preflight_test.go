package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "slice_model", Arguments: map[string]any{
		"id": 354, "plate": 1, "printer": Preset{"standard", "Bambu Lab A1 0.4 nozzle"},
		"process":   Preset{"standard", "0.20mm Standard @BBL A1"},
		"filaments": []Preset{{"standard", "SUNLU PETG @BBL A1"}}, "preserve_process_settings": true,
	}})
	if err != nil || result == nil || !result.IsError {
		t.Fatalf("expected blocked preflight: %+v %v", result, err)
	}
	raw, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"administrator_attested_not_independently_verified", "Bambu Lab A1 0.4 nozzle", "SUNLU PETG @BBL A1", digest(project), `"job_submitted":false`, "post-slice verification"} {
		if !strings.Contains(string(raw), expected) {
			t.Errorf("preflight missing %q: %s", expected, raw)
		}
	}
	if calls != 1 {
		t.Fatalf("expected one read, got %d", calls)
	}
}
