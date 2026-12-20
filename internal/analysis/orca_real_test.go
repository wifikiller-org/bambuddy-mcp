package analysis

import (
	"context"
	"os"
	"testing"
)

func TestOrca254RealProfileGraph(t *testing.T) {
	dir := os.Getenv("ORCA254_PROFILE_DIR")
	if dir == "" {
		t.Skip("set ORCA254_PROFILE_DIR to the pinned OrcaSlicer v2.5.4 profile bundle")
	}
	ctx := context.Background()
	provider, err := LoadLocalProfileBundle(ctx, dir, "BBL", "2.5.4", "367bec5992beb1f5c1b663c5743a7ec0ff5b7ef4e1822c595097d4f17fd66a13", "OrcaSlicer v2.5.4 74449c731fb5ebcbb13dd950aa2016feef83a76c")
	if err != nil {
		t.Fatal(err)
	}
	for _, profile := range []struct{ category, name string }{
		{"machine", "Bambu Lab A1 mini 0.4 nozzle"},
		{"machine", "Bambu Lab A1 0.4 nozzle"},
		{"filament", "Bambu PETG HF @BBL A1M"},
		{"filament", "SUNLU PETG @BBL A1"},
		{"process", "0.20mm Standard @BBL A1M"},
	} {
		t.Run(profile.name, func(t *testing.T) {
			resolved, err := ResolveProvidedProfile(ctx, provider, profile.category, profile.name)
			if err != nil {
				t.Fatal(err)
			}
			if profile.category == "machine" {
				if len(resolved.LegacyConversions) != 4 || resolved.Values["extruder_clearance_max_radius"] != nil || resolved.Values["machine_switch_extruder_time"] != nil {
					t.Fatalf("legacy machine settings were not normalized: %+v", resolved.LegacyConversions)
				}
			}
			t.Logf("%s: %d resolved settings, chain %v", resolved.Name, len(resolved.Values), resolved.Chain)
		})
	}
}

func TestOrca254RealProfileTransformation(t *testing.T) {
	dir := os.Getenv("ORCA254_PROFILE_DIR")
	ownershipPath := os.Getenv("ORCA254_OWNERSHIP")
	if dir == "" || ownershipPath == "" {
		t.Skip("set ORCA254_PROFILE_DIR and ORCA254_OWNERSHIP to the pinned bundle and schema")
	}
	ctx := context.Background()
	provider, err := LoadLocalProfileBundle(ctx, dir, "BBL", "2.5.4", "367bec5992beb1f5c1b663c5743a7ec0ff5b7ef4e1822c595097d4f17fd66a13", "OrcaSlicer v2.5.4 74449c731fb5ebcbb13dd950aa2016feef83a76c")
	if err != nil {
		t.Fatal(err)
	}
	source, req := retargetFixture(t)
	req.Machine, err = ResolveProvidedProfile(ctx, provider, "machine", "Bambu Lab A1 0.4 nozzle")
	if err != nil {
		t.Fatal(err)
	}
	req.Filaments[0], err = ResolveProvidedProfile(ctx, provider, "filament", "SUNLU PETG @BBL A1")
	if err != nil {
		t.Fatal(err)
	}
	req.SourceProcess, err = ResolveProvidedProfile(ctx, provider, "process", "0.20mm Standard @BBL A1M")
	if err != nil {
		t.Fatal(err)
	}
	req.Provenance = provider.Identity()
	ownershipData, err := os.ReadFile(ownershipPath)
	if err != nil {
		t.Fatal(err)
	}
	req.Ownership, err = LoadOrcaOwnership(ownershipData)
	if err != nil {
		t.Fatal(err)
	}
	for _, profile := range append([]ResolvedProfileBundle{req.Machine}, req.Filaments...) {
		for key := range profile.Values {
			if !retargetMetadataKey(key) && req.Ownership.Keys[key] == "" {
				t.Logf("%s unclassified: %s", profile.Name, key)
			}
		}
	}
	result, output, err := RetargetProject(ctx, source, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(output) == 0 || result.SourceSHA256 == result.OutputSHA256 {
		t.Fatal("expected transformed 3MF output")
	}
	if _, err := PrepareSlice(output, 0); err != nil {
		t.Fatalf("reopen transformed project: %v", err)
	}
}
