package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

func TestPreviewRejectsActualChangedTransformationInputs(t *testing.T) {
	raw := func(s string) map[string]json.RawMessage {
		t.Helper()
		var v map[string]json.RawMessage
		if err := json.Unmarshal([]byte(s), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	schemaBytes, err := os.ReadFile("../../internal/analysis/orca-2.5.4-ownership.json")
	if err != nil {
		t.Fatal(err)
	}
	schema, err := analysis.LoadOrcaOwnership(schemaBytes)
	if err != nil {
		t.Fatal(err)
	}
	members := testfixtures.ArrangeProject(
		[]testfixtures.ArrangeObject{{Name: "object", Parts: []testfixtures.Prism{testfixtures.Box(-5, -5, 5, 5, 5)}}},
		[]testfixtures.ArrangeInstance{{Object: 0, X: 80, Y: 80, Plate: 1}}, 1,
		map[string]string{"printer_model": `"A1 mini"`, "nozzle_diameter": `["0.4"]`,
			"printable_area": `["0x0","180x0","180x180","0x180"]`, "printable_height": `"180"`,
			"print_settings_id": `"process"`, "filament_settings_id": `["source"]`,
			"filament_type": `["PETG"]`, "filament_vendor": `["old"]`, "curr_bed_type": `"Supertack Plate"`})
	source := testfixtures.Zip(members)
	path := filepath.Join(t.TempDir(), "source.3mf")
	if err := os.WriteFile(path, source, 0600); err != nil {
		t.Fatal(err)
	}
	request := analysis.RetargetRequest{
		Machine: analysis.ResolvedProfileBundle{Category: "machine", Name: "A1", SlicerVersion: "2.5.4",
			Values: raw(`{"printer_model":"A1","nozzle_diameter":["0.4"],"printable_area":["0x0","256x0","256x256","0x256"],"printable_height":"256","bed_exclude_area":["0x0"]}`)},
		Filaments: []analysis.ResolvedProfileBundle{{Category: "filament", Name: "PETG", SlicerVersion: "2.5.4",
			Values: raw(`{"compatible_printers":["A1"],"filament_type":["PETG"],"filament_vendor":["new"]}`)}},
		Colors: []string{"#FF0000"}, BedType: "Textured PEI Plate",
		SourceProcess: analysis.ResolvedProfileBundle{Category: "process", Name: "process", SlicerVersion: "2.5.4", Values: raw(`{"wall_loops":"2"}`)},
		Provenance:    analysis.ProfileBundleIdentity{SlicerVersion: "2.5.4", BundleDigest: strings.Repeat("0", 64), Provenance: "synthetic"},
		Ownership:     schema,
	}
	preview, _, err := analysis.RetargetProject(context.Background(), source, request)
	if err != nil {
		t.Fatal(err)
	}
	recalculated, _, err := analysis.RetargetProject(context.Background(), source, request)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyPreview(path, preview.SourceSHA256, preview.OutputSHA256, recalculated, analysis.ArchiveLimit()); err != nil {
		t.Fatalf("unchanged preview rejected: %v", err)
	}
	for _, tc := range []struct {
		name string
		edit func(*analysis.RetargetRequest)
	}{
		{"color", func(r *analysis.RetargetRequest) { r.Colors[0] = "#00FF00" }},
		{"machine profile", func(r *analysis.RetargetRequest) {
			r.Machine.Values["printer_model"] = json.RawMessage(`"different model"`)
		}},
		{"filament profile", func(r *analysis.RetargetRequest) {
			r.Filaments[0].Values["filament_vendor"] = json.RawMessage(`["different vendor"]`)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Restore each mutable field after the case.
			defer func() {
				request.Colors[0] = "#FF0000"
				request.Machine.Values["printer_model"] = json.RawMessage(`"A1"`)
				request.Filaments[0].Values["filament_vendor"] = json.RawMessage(`["new"]`)
			}()
			tc.edit(&request)
			current, _, err := analysis.RetargetProject(context.Background(), source, request)
			if err != nil {
				t.Fatal(err)
			}
			if err := verifyPreview(path, preview.SourceSHA256, preview.OutputSHA256, current, analysis.ArchiveLimit()); err == nil {
				t.Fatal("changed transformation accepted against old preview")
			}
		})
	}
}
