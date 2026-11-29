package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
)

// This opt-in test uses the local Bambu Studio CLI and bundled profiles.
// It slices a synthetic cube and only inspects local output.
func TestBambuStudioPlateCompatibility(t *testing.T) {
	cli, profiles := os.Getenv("BAMBU_STUDIO_CLI"), os.Getenv("BAMBU_STUDIO_BBL_PROFILES")
	if cli == "" || profiles == "" {
		t.Skip("set BAMBU_STUDIO_CLI and BAMBU_STUDIO_BBL_PROFILES to run the real slicer regression")
	}
	printer := loadCLITestProfile(t, profiles, "machine", "Bambu Lab A1 0.4 nozzle")
	process := loadCLITestProfile(t, profiles, "process", "0.16mm High Quality @BBL A1")
	filament := loadCLITestProfile(t, profiles, "filament", "SUNLU PETG @BBL A1")

	dir := t.TempDir()
	writeProfile := func(filename string, data map[string]any) string {
		t.Helper()
		b, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Join(dir, filename)
		if err = os.WriteFile(name, b, 0600); err != nil {
			t.Fatal(err)
		}
		return name
	}
	printerPath := writeProfile("printer.json", printer)
	presetPath := writeProfile("process.json", process)
	filaments := make([]string, 5)
	for i := range filaments {
		filaments[i] = writeProfile(fmt.Sprintf("petg-%d.json", i), filament)
	}
	project := map[string]any{}
	for _, cfg := range []map[string]any{printer, process, filament} {
		for key, value := range cfg {
			if values, ok := value.([]any); ok && len(values) == 1 && cfg["type"] == "filament" {
				value = []any{values[0], values[0], values[0], values[0], values[0]}
			}
			project[key] = value
		}
	}
	project["version"], project["type"], project["name"], project["from"] = "02.08.00.00", "project", "project_settings", "project"
	project["printer_settings_id"], project["print_settings_id"] = printer["name"], process["name"]
	project["curr_bed_type"] = "Textured PEI Plate"
	project["filament_colour"] = []string{"#00AE42", "#00AE42", "#00AE42", "#00AE42", "#00AE42"}
	project["filament_settings_id"] = []string{"SUNLU PETG @BBL A1", "SUNLU PETG @BBL A1", "SUNLU PETG @BBL A1", "SUNLU PETG @BBL A1", "SUNLU PETG @BBL A1"}
	project["textured_plate_temp"] = []string{"70", "70", "70", "70", "70"}
	project["textured_plate_temp_initial_layer"] = project["textured_plate_temp"]
	cfg, err := json.Marshal(project)
	if err != nil {
		t.Fatal(err)
	}
	archive := projectFixture(t, map[string]string{
		analysis.ProjectSettingsMember: string(cfg),
		"3D/3dmodel.model":             cliCubeModel(),
		"[Content_Types].xml":          `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="model" ContentType="application/vnd.ms-package.3dmanufacturing-3dmodel+xml"/><Default Extension="config" ContentType="text/xml"/></Types>`,
		"_rels/.rels":                  `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Target="/3D/3dmodel.model" Id="rel0" Type="http://schemas.microsoft.com/3dmanufacturing/2013/01/3dmodel"/></Relationships>`,
	})
	src := filepath.Join(dir, "cube.3mf")
	if err := os.WriteFile(src, archive, 0600); err != nil {
		t.Fatal(err)
	}

	run := func(scenario, process string) ([]byte, error) {
		t.Helper()
		output := filepath.Join(dir, scenario)
		if err := os.Mkdir(output, 0700); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, cli, "--datadir", filepath.Join(dir, "settings"),
			"--debug", "1", "--outputdir", output, "--slice", "0", "--arrange", "0", "--orient", "0",
			"--load-settings", printerPath+";"+process, "--load-filaments", strings.Join(filaments, ";"), src)
		cmd.Dir = dir
		return cmd.CombinedOutput()
	}
	old, err := run("default", presetPath)
	if err == nil || !strings.Contains(string(old), "Cool Plate does not support filament") {
		t.Fatalf("missing bed type did not reproduce the Cool Plate rejection: %v\n%s", err, old)
	}
	process["curr_bed_type"] = "Textured PEI Plate"
	fixed, err := run("textured", writeProfile("process-textured.json", process))
	if err != nil {
		t.Fatalf("Textured PEI slice failed: %v\n%s", err, fixed)
	}
	gcode, err := os.Stat(filepath.Join(dir, "textured", "plate_1.gcode"))
	if err != nil || gcode.Size() == 0 {
		t.Fatalf("successful CLI run produced no local slicing result: %v", err)
	}
}

func loadCLITestProfile(t *testing.T, root, category, name string) map[string]any {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(filepath.Join(root, category), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(d.Name(), ".json") {
			if files[d.Name()] != "" {
				files[d.Name()] = "ambiguous"
			} else {
				files[d.Name()] = path
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	var load func(string) map[string]any
	load = func(name string) map[string]any {
		path := files[name+".json"]
		if seen[name] || path == "" || path == "ambiguous" {
			t.Fatalf("unknown, ambiguous or cyclic stock profile %q", name)
		}
		seen[name] = true
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var profile map[string]any
		if err = json.Unmarshal(raw, &profile); err != nil {
			t.Fatal(err)
		}
		parent, _ := profile["inherits"].(string)
		delete(profile, "inherits")
		if parent == "" {
			return profile
		}
		full := load(parent)
		for key, value := range profile {
			full[key] = value
		}
		return full
	}
	return load(name)
}

func cliCubeModel() string {
	var out strings.Builder
	out.WriteString(`<model unit="millimeter" xmlns="http://schemas.microsoft.com/3dmanufacturing/core/2015/02"><resources><object id="1" type="model"><mesh><vertices>`)
	for _, v := range [][3]int{{0, 0, 0}, {10, 0, 0}, {10, 10, 0}, {0, 10, 0}, {0, 0, 5}, {10, 0, 5}, {10, 10, 5}, {0, 10, 5}} {
		fmt.Fprintf(&out, `<vertex x="%d" y="%d" z="%d"/>`, v[0], v[1], v[2])
	}
	out.WriteString(`</vertices><triangles>`)
	for _, tr := range [][3]int{{0, 2, 1}, {0, 3, 2}, {4, 5, 6}, {4, 6, 7}, {0, 1, 5}, {0, 5, 4}, {1, 2, 6}, {1, 6, 5}, {2, 3, 7}, {2, 7, 6}, {3, 0, 4}, {3, 4, 7}} {
		fmt.Fprintf(&out, `<triangle v1="%d" v2="%d" v3="%d"/>`, tr[0], tr[1], tr[2])
	}
	out.WriteString(`</triangles></mesh></object></resources><build><item objectid="1" transform="1 0 0 0 1 0 0 0 1 20 20 0"/></build></model>`)
	return out.String()
}

// The exact slicer and sidecar CLI can be run independently (e.g. in Linux
// using the release AppImage). Test their output with the same validation
// code that get_slice_status uses. Repository fixtures do not need that CLI.
func TestBambuStudioExportReadback(t *testing.T) {
	sourcePath := os.Getenv("BAMBU_STUDIO_REGRESSION_SOURCE")
	resultPath := os.Getenv("BAMBU_STUDIO_REGRESSION_RESULT")
	if sourcePath == "" || resultPath == "" {
		t.Skip("set BAMBU_STUDIO_REGRESSION_SOURCE and BAMBU_STUDIO_REGRESSION_RESULT to compare local archive exports")
	}
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	source := read(sourcePath)
	archive, err := analysis.OpenProjectArchive(source)
	if err != nil {
		t.Fatal(err)
	}
	_, normalized, err := preparePlateChange(source, archive, analysis.PlateChange{Operation: "normalize_bambu_layout"})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := analysis.PrepareSlice(normalized, 0)
	if err != nil || !snapshot.BambuLayout || len(snapshot.Layout.Plates) < 2 {
		t.Fatalf("normalized source: %+v, %v", snapshot, err)
	}
	data := read(resultPath)
	report, err := analysis.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	check := analysis.ValidateSlice(snapshot, data, report)
	if check.State != "validated" || len(check.ReportedSliced) < 2 || report.Usage.Grams == nil || report.Usage.Millimeters == nil {
		t.Fatalf("native archive validation: %+v, usage: %+v", check, report.Usage)
	}
	if selected := os.Getenv("BAMBU_STUDIO_REGRESSION_SINGLE"); selected != "" {
		snapshot.RequestedPlate = 2
		single := read(selected)
		report, err := analysis.Parse(single)
		if err != nil {
			t.Fatal(err)
		}
		check := analysis.ValidateSlice(snapshot, single, report)
		if check.State != "validated" || len(check.ReportedSliced) != 1 || check.ReportedSliced[0] != 2 {
			t.Fatalf("selected native export: %+v", check)
		}
	}
	if native := os.Getenv("BAMBU_STUDIO_REGRESSION_NATIVE"); native != "" {
		snapshot, err := analysis.SnapshotSlice(read(native), 0)
		if err != nil || !snapshot.BambuLayout || len(snapshot.Layout.Plates) != len(check.ExpectedPlates) {
			t.Fatalf("native Bambu Studio control: %+v, %v", snapshot, err)
		}
		check := analysis.ValidateSlice(snapshot, data, report)
		if check.State != "validated" {
			t.Fatalf("output versus native Bambu Studio control: %+v", check)
		}
	}
}
