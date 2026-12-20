package analysis

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestOrcaFilamentChamberLegacyConversion(t *testing.T) {
	provider := legacyFixtureProvider{
		identity: ProfileBundleIdentity{SlicerVersion: "2.5.4", BundleDigest: "367bec5992beb1f5c1b663c5743a7ec0ff5b7ef4e1822c595097d4f17fd66a13"},
		records: map[string]string{
			"child": `{"name":"child","type":"filament","chamber_temperatures":["45"]}`,
		},
	}
	result, err := ResolveProvidedProfile(context.Background(), provider, "filament", "child")
	if err != nil || string(result.Values["chamber_temperature"]) != `["45"]` || result.Values["chamber_temperatures"] != nil || len(result.LegacyConversions) != 1 {
		t.Fatalf("unexpected legacy result: %+v, %v", result, err)
	}
	provider.records["child"] = `{"name":"child","type":"filament","chamber_temperatures":["45"],"chamber_temperature":["40"]}`
	if _, err := ResolveProvidedProfile(context.Background(), provider, "filament", "child"); err == nil {
		t.Fatal("conflicting chamber keys accepted")
	}
}

func TestRetargetIgnoredOrcaTargetKeysPreserveOriginal(t *testing.T) {
	source, req := retargetFixture(t)
	req.Provenance.BundleDigest = "367bec5992beb1f5c1b663c5743a7ec0ff5b7ef4e1822c595097d4f17fd66a13"
	req.Machine.Values["extruder_height_gap"] = json.RawMessage(`"0"`)
	req.Machine.Values["print_in_clockwise"] = json.RawMessage(`"0"`)
	archive, err := OpenProjectArchive(source)
	if err != nil {
		t.Fatal(err)
	}
	settings, err := ReadProjectConfig(archive)
	if err != nil {
		t.Fatal(err)
	}
	settings["extruder_height_gap"] = json.RawMessage(`"original"`)
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	source, err = archive.ReplaceSettings(map[string][]byte{ProjectSettingsMember: raw})
	if err != nil {
		t.Fatal(err)
	}
	result, output, err := RetargetProject(context.Background(), source, req)
	if err != nil {
		t.Fatal(err)
	}
	archive, err = OpenProjectArchive(output)
	if err != nil {
		t.Fatal(err)
	}
	settings, err = ReadProjectConfig(archive)
	if err != nil {
		t.Fatal(err)
	}
	if string(settings["extruder_height_gap"]) != `"original"` || settings["print_in_clockwise"] != nil || len(result.IgnoredTargetKeys) != 2 {
		t.Fatalf("ignored key preservation failed: %s %+v", settings["extruder_height_gap"], result.IgnoredTargetKeys)
	}
	req.Provenance.BundleDigest = strings.Repeat("0", 64)
	if _, _, err := RetargetProject(context.Background(), source, req); err == nil {
		t.Fatal("unmatched bundle unexpectedly accepted ignored target keys")
	}
}
