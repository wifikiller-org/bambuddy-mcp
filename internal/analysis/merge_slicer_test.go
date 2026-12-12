package analysis

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

func TestMergeBambuStudioSlicer(t *testing.T) {
	studio := os.Getenv("BAMBU_STUDIO_CLI")
	if studio == "" {
		t.Skip("set BAMBU_STUDIO_CLI to the Bambu Studio binary")
	}
	dir := t.TempDir()
	datadir := filepath.Join(dir, "studio")
	if err := os.Mkdir(datadir, 0700); err != nil {
		t.Fatal(err)
	}
	slice := func(name string, data []byte, plates int) [][]byte {
		t.Helper()
		outDir := filepath.Join(dir, name)
		if err := os.Mkdir(outDir, 0700); err != nil {
			t.Fatal(err)
		}
		input := filepath.Join(outDir, name+".3mf")
		if err := os.WriteFile(input, data, 0600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, studio, "--debug", "3", "--datadir", datadir, "--outputdir", outDir, "--arrange", "0", "--orient", "0", "--slice", "0", input)
		cmd.Dir = outDir
		if log, err := cmd.CombinedOutput(); err != nil {
			if len(log) > 8000 {
				log = log[len(log)-8000:]
			}
			status, _ := os.ReadFile(filepath.Join(outDir, "result.json"))
			t.Fatalf("Bambu Studio %s: %v\n%s\n%s", name, err, bytes.TrimSpace(status), log)
		}
		result := make([][]byte, plates)
		for i := range result {
			gcode, err := os.ReadFile(filepath.Join(outDir, fmt.Sprintf("plate_%d.gcode", i+1)))
			if err != nil {
				t.Fatal(err)
			}
			result[i] = gcode
		}
		return result
	}
	m := mergeFixture(false)
	for _, member := range []string{mergeRoot, ModelSettingsMember} {
		m[member] = strings.ReplaceAll(m[member], `507.2 200 0`, `437.2 200 0`)
	}
	mergeTestSettings(t, m, map[string]any{
		"filament_settings_id": []string{"Bambu PLA Basic @BBL A1"}, "filament_type": []string{"PLA"},
		"filament_minimal_purge_on_wipe_tower": []string{"15"}, "flush_volumes_matrix": []string{"0"}, "flush_volumes_vector": []string{"0", "0"},
		"brim_type": "outer_only", "brim_width": "4",
	})
	src := testfixtures.Zip(m)
	expected := slice("original", src, 2)
	plan, combined := requireMerged(t, []MergeInput{{Data: src}, {Data: src}}, nil, nil)
	actual := slice("merged", combined, 4)
	base, err := PrepareSlice(src, 0)
	if err != nil {
		t.Fatal(err)
	}
	merged, err := PrepareSlice(combined, 0)
	if err != nil {
		t.Fatal(err)
	}
	counts := func(layout InstanceLayout, plate int) int {
		n := 0
		for _, item := range layout.Instances {
			if *item.PlateID == plate {
				n++
			}
		}
		return n
	}
	for i, gcode := range actual {
		from := i%2 + 1
		want, _, err := ParseLayers(t.Context(), expected[from-1], 0)
		if err != nil {
			t.Fatal(err)
		}
		got, _, err := ParseLayers(t.Context(), gcode, 0)
		if err != nil {
			t.Fatal(err)
		}
		settings := GCodeConfigBlock(gcode)
		old := GCodeConfigBlock(expected[from-1])
		for _, key := range []string{"layer_height", "filament_settings_id", "filament_type", "sparse_infill_density", "wall_loops"} {
			if old[key] == "" || old[key] != settings[key] {
				t.Errorf("target plate %d differs for %s: %q versus %q", i+1, key, old[key], settings[key])
			}
		}
		if counts(base.Layout, from) != counts(merged.Layout, i+1) {
			t.Errorf("target plate %d has changed object count", i+1)
		}
		if got.ModelLayers != want.ModelLayers || got.SupportLayers != want.SupportLayers || len(got.Layers) != len(want.Layers) {
			t.Errorf("target plate %d layers (model/support/markers): %d/%d/%d versus %d/%d/%d", i+1, got.ModelLayers, got.SupportLayers, len(got.Layers), want.ModelLayers, want.SupportLayers, len(want.Layers))
		}
		for _, pair := range [][2]float64{{want.ModelTotalMM, got.ModelTotalMM}, {want.SupportTotalMM, got.SupportTotalMM}, {want.BrimTotalMM, got.BrimTotalMM}} {
			if math.Abs(pair[0]-pair[1]) > math.Max(0.01, pair[0]*0.00001) {
				t.Errorf("target plate %d feature length: %.3f versus %.3f mm", i+1, pair[1], pair[0])
			}
		}
		t.Logf("plate %d <- %d: %d model layers, path mm (source -> merge) model %.3f -> %.3f, support %.3f -> %.3f, brim %.3f -> %.3f", i+1, from, got.ModelLayers, want.ModelTotalMM, got.ModelTotalMM, want.SupportTotalMM, got.SupportTotalMM, want.BrimTotalMM, got.BrimTotalMM)
		var usage [2][]string
		for j, data := range [][]byte{expected[from-1], gcode} {
			for _, line := range strings.Split(string(data), "\n") {
				if strings.HasPrefix(line, "; model printing time:") || strings.HasPrefix(line, "; filament used") || strings.HasPrefix(line, "; total filament used") {
					t.Logf("plate %d %s: %s", i+1, []string{"source", "merged"}[j], line)
					if !strings.HasPrefix(line, "; model printing time:") {
						usage[j] = append(usage[j], line)
					}
				}
			}
		}
		if len(usage[0]) == 0 || len(usage[1]) == 0 {
			t.Logf("plate %d: direct G-code did not report filament usage for both slices", i+1)
		}
	}
	t.Logf("geometry and plate preflight: %s; no identical-toolpath assertion", plan.SlicePreflight)
}
