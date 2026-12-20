package analysis

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

type legacyFixtureProvider struct {
	identity ProfileBundleIdentity
	records  map[string]string
}

func (p legacyFixtureProvider) Identity() ProfileBundleIdentity { return p.identity }

func (p legacyFixtureProvider) Lookup(_ context.Context, _, scope, name string) (ProfileRecord, error) {
	return ProfileRecord{Scope: scope, Name: name, Data: json.RawMessage(p.records[name])}, nil
}

func TestOrcaLegacyNormalizationIsScopedAndPreservesInheritance(t *testing.T) {
	provider := legacyFixtureProvider{
		identity: ProfileBundleIdentity{SlicerVersion: "2.5.4", BundleDigest: "367bec5992beb1f5c1b663c5743a7ec0ff5b7ef4e1822c595097d4f17fd66a13"},
		records: map[string]string{
			"child":  `{"name":"child","type":"machine","inherits":"parent","extruder_clearance_max_radius":"10"}`,
			"parent": `{"name":"parent","type":"machine","extruder_clearance_max_radius":"20"}`,
		},
	}

	resolve := func() (ResolvedProfileBundle, error) {
		return ResolveProvidedProfile(context.Background(), provider, "machine", "child")
	}
	result, err := resolve()
	if err != nil || string(result.Values["extruder_clearance_radius"]) != `"10"` || len(result.LegacyConversions) != 2 {
		t.Fatalf("unexpected legacy result: %+v, %v", result, err)
	}
	provider.records["child"] = `{"name":"child","type":"machine","extruder_clearance_max_radius":"10","extruder_clearance_radius":"11"}`
	if _, err := resolve(); err == nil || !strings.Contains(err.Error(), "contains both legacy") {
		t.Fatalf("conflicting aliases accepted: %v", err)
	}
	provider.identity.BundleDigest = strings.Repeat("0", 64)
	result, err = resolve()
	if err != nil || len(result.LegacyConversions) != 0 || result.Values["extruder_clearance_max_radius"] == nil {
		t.Fatalf("unmatched bundle was converted: %+v, %v", result, err)
	}
}
