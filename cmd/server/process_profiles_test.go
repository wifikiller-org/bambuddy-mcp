package main

import (
	"context"
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func processMock(t *testing.T, writeStatus int, writes *[]string) profileClientFunc {
	saved := map[string]any{}
	return func(_ context.Context, method, path string, input any) (any, error) {
		if method != "GET" {
			*writes = append(*writes, method+" "+path)
		}
		switch {
		case method == "GET" && path == "/slicer/presets":
			local := []any{}
			if len(saved) > 0 {
				local = append(local, map[string]any{"id": "12", "name": saved["name"], "compatible_printers": []any{"Bambu Lab A1 0.4 nozzle"}})
			}
			return map[string]any{
				"standard": map[string]any{"process": []any{
					map[string]any{"id": "GP004", "name": "0.20mm Standard @BBL A1", "compatible_printers": []any{"Bambu Lab A1 0.4 nozzle"}},
					map[string]any{"id": "GP010", "name": "0.10mm Standard @BBL A1 0.2 nozzle", "compatible_printers": []any{"Bambu Lab A1 0.2 nozzle"}},
				}},
				"local": map[string]any{"process": local},
			}, nil
		case method == "GET" && strings.HasPrefix(path, "/slicer/preset-values?"):
			values := map[string]any{"layer_height": "0.2", "sparse_infill_pattern": "grid", "outer_wall_speed": []any{"200"}, "name": "0.20mm Standard @BBL A1"}
			if strings.Contains(path, "GP010") {
				values["layer_height"] = "0.1"
			}
			if strings.Contains(path, "source=local") {
				values = saved["setting"].(map[string]any)
			}
			return map[string]any{"resolved": true, "values": values}, nil
		case method == "POST" && path == "/local-presets/":
			if writeStatus != 0 {
				return nil, &bambuddy.HTTPError{Method: method, Path: path, Status: writeStatus}
			}
			saved = input.(map[string]any)
			return map[string]any{"id": float64(12)}, nil
		}
		t.Errorf("unexpected %s %s", method, path)
		return nil, &bambuddy.HTTPError{Status: 404}
	}
}

func TestProcessProfilesListCompareAndCompatibility(t *testing.T) {
	var writes []string
	c := processMock(t, 0, &writes)
	ctx := context.Background()
	list, err := listProcessProfiles(ctx, c, ProcessListInput{Nozzle: "0.2"})
	if err != nil || list.(map[string]any)["count"] != 1 {
		t.Fatalf("%v %v", list, err)
	}
	row, values, err := resolveProcess(ctx, c, ProcessRef{"standard", "GP004"})
	if err != nil {
		t.Fatal(err)
	}
	compat := processCompatibility(row, values, "Bambu Lab A1 0.2 nozzle", "", "PETG")
	if compat["printer"] != "incompatible" || !strings.HasPrefix(compat["nozzle_layer_height"].(string), "incompatible") || !strings.HasPrefix(compat["material"].(string), "not named") {
		t.Fatalf("%v", compat)
	}
	_, other, _ := resolveProcess(ctx, c, ProcessRef{"standard", "GP010"})
	if d := diffValues(values, other); len(d) != 1 || d["layer_height"] == nil {
		t.Fatalf("diff %v", d)
	}
	if len(writes) != 0 {
		t.Fatalf("writes %v", writes)
	}
}

func TestSaveLocalProcessProfile(t *testing.T) {
	ctx := context.Background()
	in := ProcessSaveInput{Base: ProcessRef{"standard", "GP004"}, Name: "0.20mm Standard PETG @BBL A1 0.4", Changes: map[string]any{"sparse_infill_pattern": "gyroid", "outer_wall_speed": 150}, DryRun: true}
	var writes []string
	v, err := saveLocalProcess(ctx, processMock(t, 0, &writes), in)
	if err != nil || len(v.(map[string]any)["changes"].(map[string]any)) != 2 || len(writes) != 0 {
		t.Fatalf("%v %v %v", v, err, writes)
	}
	in.DryRun = false
	v, err = saveLocalProcess(ctx, processMock(t, 0, &writes), in)
	if err != nil || v.(map[string]any)["saved"].(map[string]any)["verified"] != true || len(writes) != 1 {
		t.Fatalf("%v %v %v", v, err, writes)
	}
	writes = nil
	if _, err = saveLocalProcess(ctx, processMock(t, 403, &writes), in); err == nil || !strings.Contains(err.Error(), "settings:update") || len(writes) != 1 {
		t.Fatalf("403: %v %v", err, writes)
	}
	for name, bad := range map[string]ProcessSaveInput{
		"existing name":  {Base: ProcessRef{"standard", "GP004"}, Name: "0.20mm standard @BBL A1"},
		"filament key":   {Base: ProcessRef{"standard", "GP004"}, Name: "X", Changes: map[string]any{"fan_max_speed": 50}},
		"nozzle":         {Base: ProcessRef{"standard", "GP004"}, Name: "X", Changes: map[string]any{"layer_height": 0.36}, CompatiblePrinter: "Bambu Lab A1 0.4 nozzle"},
		"update mixture": {Base: ProcessRef{"standard", "GP004"}, Name: "X", LocalID: 12},
	} {
		writes = nil
		if _, err := saveLocalProcess(ctx, processMock(t, 0, &writes), bad); err == nil || len(writes) != 0 {
			t.Errorf("%s accepted: %v", name, writes)
		}
	}
}
