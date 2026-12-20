package analysis

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"regexp"
	"sort"
	"testing"
)

func requireOrcaFixture(t *testing.T, requireOwnership bool) (string, string) {
	t.Helper()
	dir, ownership := os.Getenv("ORCA254_PROFILE_DIR"), os.Getenv("ORCA254_OWNERSHIP")
	if dir == "" || (requireOwnership && ownership == "") {
		run := flag.Lookup("test.run")
		selected := false
		if run != nil && run.Value.String() != "" {
			selected, _ = regexp.MatchString(run.Value.String(), t.Name())
		}
		if os.Getenv("ORCA254_REQUIRED") == "1" || dir != "" || (requireOwnership && ownership != "") || selected {
			t.Fatal("requested Orca fixture requires ORCA254_PROFILE_DIR and, for transformation, ORCA254_OWNERSHIP")
		}
		t.Skip("set ORCA254_REQUIRED=1 and the pinned fixture paths to run")
	}
	return dir, ownership
}

func TestOrca254RealProfileGraph(t *testing.T) {
	dir, _ := requireOrcaFixture(t, false)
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

func TestOrca254ProfileInventory(t *testing.T) {
	dir, _ := requireOrcaFixture(t, false)
	ctx := context.Background()
	provider, err := LoadLocalProfileBundle(ctx, dir, "BBL", "2.5.4", "367bec5992beb1f5c1b663c5743a7ec0ff5b7ef4e1822c595097d4f17fd66a13", "pinned upstream archive")
	if err != nil {
		t.Fatal(err)
	}
	options, err := verifiedOrcaOptions()
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range []struct{ category, source, target string }{
		{"machine", "Bambu Lab A1 mini 0.4 nozzle", "Bambu Lab A1 0.4 nozzle"},
		{"filament", "Bambu PETG HF @BBL A1M", "SUNLU PETG @BBL A1"},
	} {
		source, err := ResolveProvidedProfile(ctx, provider, pair.category, pair.source)
		if err != nil {
			t.Fatal(err)
		}
		target, err := ResolveProvidedProfile(ctx, provider, pair.category, pair.target)
		if err != nil {
			t.Fatal(err)
		}
		for _, conversion := range append(append([]ProfileLegacyConversion(nil), source.LegacyConversions...), target.LegacyConversions...) {
			data, err := json.Marshal(conversion)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("legacy conversion: %s", data)
		}
		keys := map[string]bool{}
		for key := range source.Values {
			keys[key] = true
		}
		for key := range target.Values {
			keys[key] = true
		}
		ordered := make([]string, 0, len(keys))
		for key := range keys {
			ordered = append(ordered, key)
		}
		sort.Strings(ordered)
		for _, key := range ordered {
			option, known := options[key]
			_, sourcePresent := source.Values[key]
			_, targetPresent := target.Values[key]
			if known && len(option.Owners) == 1 && sourcePresent && targetPresent && !retargetMetadataKey(key) {
				continue
			}
			action := "unresolved: reject a target change"
			if retargetMetadataKey(key) {
				action = "profile metadata: do not copy as configuration"
			} else if !targetPresent {
				action = "resolve target default or reject if present in project"
			} else if known && len(option.Owners) > 1 {
				action = "shared: preserve or reject a change"
			}
			entry := struct {
				Category, Key, Status, Action string
				Source, Target                json.RawMessage
				SourceChain, TargetChain      []string
				Ownership                     ownershipOption
				References                    []string
			}{pair.category, key, "requires review", action, source.Values[key], target.Values[key], source.Chain, target.Chain, option, []string{
				"src/libslic3r/Config.cpp:600-613",
				"src/libslic3r/PrintConfig.cpp:9769-10062",
			}}
			data, err := json.Marshal(entry)
			if err != nil {
				t.Fatal(err)
			}
			t.Log(string(data))
		}
	}
}

func TestOrca254RealProfileTransformation(t *testing.T) {
	dir, ownershipPath := requireOrcaFixture(t, true)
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
