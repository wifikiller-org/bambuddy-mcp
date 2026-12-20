package analysis

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalProfileProviderRejectsExcessDirectoryEntries(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < profileBundleMaxFiles*2; i++ {
		if err := os.Mkdir(filepath.Join(root, fmt.Sprintf("%05d", i)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	_, err := LoadLocalProfileBundle(context.Background(), root, "BBL", "v1", "", "fixture")
	if err == nil || !strings.Contains(err.Error(), "directory limit") {
		t.Fatalf("expected directory limit error, got %v", err)
	}
}

func writeProfileFixture(t *testing.T, root, name, content string) {
	t.Helper()
	filename := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func profileFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"BBL.json": `{"machine_list":[{"name":"Bambu Lab A1 0.4 nozzle","sub_path":"machine/Bambu Lab A1 0.4 nozzle.json"}],"filament_list":[{"name":"SUNLU PETG @BBL A1","sub_path":"filament/SUNLU/SUNLU PETG @BBL A1.json"}]}`,
		"BBL/machine/Bambu Lab A1 0.4 nozzle.json":                   `{"name":"Bambu Lab A1 0.4 nozzle","type":"machine","inherits":"machine_base","nozzle_diameter":["0.4"]}`,
		"BBL/machine/machine_base.json":                              `{"name":"machine_base","type":"machine","printable_height":"256"}`,
		"BBL/machine/machine_base template machine_start_gcode.json": `{"type":"machine","machine_start_gcode":"model start"}`,
		"BBL/filament/SUNLU/SUNLU PETG @BBL A1.json":                 `{"name":"SUNLU PETG @BBL A1","type":"filament","inherits":"library_base","unknown_filament_setting":["child"]}`,
		"BBL/filament/same.json":                                     `{"name":"same","type":"filament","value":"vendor"}`,
		"OrcaFilamentLibrary.json":                                   `{"filament_list":[{"name":"library_base","sub_path":"filament/library_base.json"}]}`,
		"OrcaFilamentLibrary/filament/library_base.json":             `{"name":"library_base","type":"filament","inherits":"same"}`,
		"OrcaFilamentLibrary/filament/same.json":                     `{"name":"same","type":"filament","value":"library"}`,
	}
	for name, content := range files {
		writeProfileFixture(t, root, name, content)
	}
	return root
}

func TestLocalProfileProviderResolvesScopedProfiles(t *testing.T) {
	ctx := context.Background()
	root := profileFixture(t)
	provider, err := LoadLocalProfileBundle(ctx, root, "BBL", "2.5.3", "", "operator export")
	if err != nil {
		t.Fatal(err)
	}
	identity := provider.Identity()
	if identity.Integrity != "unverified" || identity.RunningSlicerIdentity != "administrator_attested_not_independently_verified" {
		t.Fatalf("unexpected identity: %+v", identity)
	}
	provider, err = LoadLocalProfileBundle(ctx, root, "BBL", "2.5.3", identity.BundleDigest, "operator export")
	if err != nil || provider.Identity().Integrity != "verified_against_configured_digest" {
		t.Fatalf("verified load: %v", err)
	}
	machine, err := ResolveProvidedProfile(ctx, provider, "machine", "Bambu Lab A1 0.4 nozzle")
	if err != nil {
		t.Fatal(err)
	}
	if string(machine.Values["machine_start_gcode"]) != `"model start"` || string(machine.Values["nozzle_diameter"]) != `["0.4"]` {
		t.Fatalf("unexpected machine settings: %v", machine.Values)
	}
	filament, err := ResolveProvidedProfile(ctx, provider, "filament", "SUNLU PETG @BBL A1")
	if err != nil {
		t.Fatal(err)
	}
	if string(filament.Values["value"]) != `"library"` || string(filament.Values["unknown_filament_setting"]) != `["child"]` {
		t.Fatalf("unexpected filament settings: %v", filament.Values)
	}
	if strings.Join(filament.Chain, ",") != "library:same,library:library_base,vendor:SUNLU PETG @BBL A1" {
		t.Fatalf("wrong scoped chain: %v", filament.Chain)
	}
	writeProfileFixture(t, root, "BBL/filament/same.json", `{"name":"same","value":"modified"}`)
	if _, err := LoadLocalProfileBundle(ctx, root, "BBL", "2.5.3", identity.BundleDigest, "operator export"); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
		t.Fatalf("expected digest mismatch: %v", err)
	}
}

func TestLocalProfileProviderDeclaredCompanions(t *testing.T) {
	root := profileFixture(t)
	profile := "BBL/machine/Bambu Lab A1 0.4 nozzle.json"
	writeProfileFixture(t, root, profile, `{"name":"Bambu Lab A1 0.4 nozzle","type":"machine","inherits":"machine_base","instantiation":"true","include":["Bambu Lab A1 0.4 nozzle template layer_change_gcode"]}`)
	writeProfileFixture(t, root, "BBL/machine/nested/Bambu Lab A1 0.4 nozzle template layer_change_gcode.json", `{"type":"machine","layer_change_gcode":"included"}`)
	writeProfileFixture(t, root, "BBL/machine/Bambu Lab A1 0.4 nozzle template unused.json", `{"type":"machine","unused":"not included"}`)
	writeProfileFixture(t, root, "BBL/machine/machine_base.json", `{"name":"machine_base","type":"machine","instantiation":"false","printable_height":"256"}`)
	provider, err := LoadLocalProfileBundle(context.Background(), root, "BBL", "v1", "", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := ResolveProvidedProfile(context.Background(), provider, "machine", "Bambu Lab A1 0.4 nozzle")
	if err != nil || string(resolved.Values["layer_change_gcode"]) != `"included"` || resolved.Values["unused"] != nil {
		t.Fatalf("declared includes: %+v, %v", resolved, err)
	}
	writeProfileFixture(t, root, profile, `{"name":"Bambu Lab A1 0.4 nozzle","type":"machine","include":["missing template"]}`)
	provider, err = LoadLocalProfileBundle(context.Background(), root, "BBL", "v1", "", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveProvidedProfile(context.Background(), provider, "machine", "Bambu Lab A1 0.4 nozzle"); err == nil || !strings.Contains(err.Error(), "missing template") {
		t.Fatalf("missing declared companion accepted: %v", err)
	}
	writeProfileFixture(t, root, profile, `{"name":"Bambu Lab A1 0.4 nozzle","instantiation":"false"}`)
	provider, err = LoadLocalProfileBundle(context.Background(), root, "BBL", "v1", "", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveProvidedProfile(context.Background(), provider, "machine", "Bambu Lab A1 0.4 nozzle"); err == nil || !strings.Contains(err.Error(), "not an instantiable target") {
		t.Fatalf("abstract target accepted: %v", err)
	}
}

func TestLocalProfileProviderRejectsUnsafeBundles(t *testing.T) {
	tests := []struct {
		name string
		edit func(*testing.T, string)
		want string
	}{
		{"traversal", func(t *testing.T, root string) {
			writeProfileFixture(t, root, "BBL.json", `{"machine_list":[{"name":"x","sub_path":"../x.json"}]}`)
		}, "invalid"},
		{"missing file", func(t *testing.T, root string) {
			writeProfileFixture(t, root, "BBL.json", `{"machine_list":[{"name":"x","sub_path":"machine/missing.json"}]}`)
		}, "missing"},
		{"ambiguous name", func(t *testing.T, root string) {
			writeProfileFixture(t, root, "BBL.json", `{"machine_list":[{"name":"same","sub_path":"machine/one.json"},{"name":"same","sub_path":"machine/two.json"}]}`)
			writeProfileFixture(t, root, "BBL/machine/one.json", `{}`)
			writeProfileFixture(t, root, "BBL/machine/two.json", `{}`)
		}, "duplicate"},
		{"symlink", func(t *testing.T, root string) {
			if err := os.Symlink("/etc/passwd", filepath.Join(root, "bad")); err != nil {
				t.Fatal(err)
			}
		}, "symlink"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := profileFixture(t)
			tt.edit(t, root)
			_, err := LoadLocalProfileBundle(context.Background(), root, "BBL", "2.5.3", "", "fixture")
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("expected %q error, got %v", tt.want, err)
			}
		})
	}
}
