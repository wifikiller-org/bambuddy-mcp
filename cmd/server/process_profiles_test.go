package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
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
		case method == "GET" && path == "/local-presets/":
			return map[string]any{"filament": []any{}, "printer": []any{}, "process": []any{}}, nil
		case method == "GET" && path == "/local-presets/12" && len(saved) > 0:
			return map[string]any{"id": float64(12), "name": saved["name"], "preset_type": "process", "setting": saved["setting"]}, nil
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

func TestSaveLocalProcessRejectsInvalidStoredReadback(t *testing.T) {
	failure := errors.New("preset readback unavailable")
	for _, tc := range []struct {
		name, field string
		value       any
	}{
		{name: "GET failure"},
		{name: "wrong ID", field: "id", value: float64(13)},
		{name: "wrong name", field: "name", value: "Different process"},
		{name: "wrong type", field: "preset_type", value: "filament"},
		{name: "wrong settings", field: "setting", value: map[string]any{"sparse_infill_pattern": "grid"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var writes []string
			storedReads, effectiveReads := 0, 0
			mock := processMock(t, 0, &writes)
			client := profileClientFunc(func(ctx context.Context, method, path string, in any) (any, error) {
				if method == "GET" && path == "/local-presets/12" {
					storedReads++
					if tc.field == "" {
						return nil, failure
					}
					v, err := mock(ctx, method, path, in)
					if err != nil {
						return nil, err
					}
					row := v.(map[string]any)
					row[tc.field] = tc.value
					return row, nil
				}
				if method == "GET" && strings.HasPrefix(path, "/slicer/preset-values?") && strings.Contains(path, "source=local") {
					effectiveReads++
				}
				return mock(ctx, method, path, in)
			})
			got, err := saveLocalProcess(context.Background(), client, ProcessSaveInput{
				Base: ProcessRef{"standard", "GP004"}, Name: "Local PETG",
				Changes: map[string]any{"sparse_infill_pattern": "gyroid"},
			})
			want := "local process 12 write sent; stored readback differs"
			if tc.field == "" {
				want = "local process 12 write sent; stored readback failed"
				if !errors.Is(err, failure) {
					t.Errorf("lost readback error: %v", err)
				}
			}
			if got != nil || err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("result=%v error=%v; want %q", got, err, want)
			}
			if len(writes) != 1 || writes[0] != "POST /local-presets/" || storedReads != 1 || effectiveReads != 0 {
				t.Fatalf("writes=%v stored reads=%d effective reads=%d", writes, storedReads, effectiveReads)
			}
		})
	}
}

func TestProcessCatalogUsesDirectLocalReadback(t *testing.T) {
	client := profileClientFunc(func(_ context.Context, method, path string, _ any) (any, error) {
		switch path {
		case "/slicer/presets":
			return map[string]any{
				"standard": map[string]any{"process": []any{
					map[string]any{"id": "0.20mm Standard @BBL A1", "name": "0.20mm Standard @BBL A1"},
					map[string]any{"id": "0.16mm High Quality @BBL A1", "name": "0.16mm High Quality @BBL A1"},
					map[string]any{"id": "0.12mm Draft @BBL A1 0.2 nozzle", "name": "0.12mm Draft @BBL A1 0.2 nozzle"},
				}},
				"local": map[string]any{"process": []any{
					map[string]any{"id": "14", "name": "0.20mm Standard PETG @BBL A1 0.4"},
				}},
			}, nil
		case "/local-presets/":
			return map[string]any{"process": []any{
				map[string]any{"id": float64(14), "name": "0.20mm Standard PETG @BBL A1 0.4", "preset_type": "process",
					"compatible_printers": `["Bambu Lab A1 0.4 nozzle"]`},
			}}, nil
		}
		t.Fatalf("unexpected %s %s", method, path)
		return nil, nil
	})
	got, err := listProcessProfiles(context.Background(), client, ProcessListInput{Source: "local"})
	if err != nil {
		t.Fatal(err)
	}
	items := got.(map[string]any)["items"].([]map[string]any)
	if len(items) != 1 || items[0]["id"] != "14" || items[0]["name"] != "0.20mm Standard PETG @BBL A1 0.4" ||
		!reflect.DeepEqual(items[0]["compatible_printers"], []string{"Bambu Lab A1 0.4 nozzle"}) {
		t.Fatalf("local process readback = %v", items)
	}
}

func TestDeleteLocalProcessPermissionAndDryRun(t *testing.T) {
	for _, status := range []int{0, 403} {
		t.Run(fmt.Sprintf("status %d", status), func(t *testing.T) {
			deletes := 0
			client := profileClientFunc(func(_ context.Context, method, path string, _ any) (any, error) {
				if path != "/local-presets/12" {
					t.Fatalf("unexpected path %s", path)
				}
				switch method {
				case "GET":
					if deletes > 0 {
						return nil, &bambuddy.HTTPError{Status: 404}
					}
					return map[string]any{"id": float64(12), "name": "PETG process", "preset_type": "process"}, nil
				case "DELETE":
					deletes++
					if status != 0 {
						return nil, &bambuddy.HTTPError{Status: status}
					}
					return map[string]any{"success": true}, nil
				}
				t.Fatalf("unexpected method %s", method)
				return nil, nil
			})
			preview, err := deleteLocalProcess(context.Background(), client, ProcessDeleteInput{ID: 12, DryRun: true})
			if err != nil || preview.(map[string]any)["deleted"] != nil || deletes != 0 {
				t.Fatalf("preview=%v err=%v deletes=%d", preview, err, deletes)
			}
			_, err = deleteLocalProcess(context.Background(), client, ProcessDeleteInput{ID: 12})
			if status == 403 && (err == nil || !strings.Contains(err.Error(), "settings:update") || deletes != 1) {
				t.Fatalf("permission error=%v deletes=%d", err, deletes)
			}
			if status == 0 && (err != nil || deletes != 1) {
				t.Fatalf("delete error=%v deletes=%d", err, deletes)
			}
		})
	}
}

func TestUpdateLocalProcessProfilePreservesBaseAndNozzleCompatibility(t *testing.T) {
	base := map[string]any{
		"name": "0.12mm Draft PETG @BBL A1 0.2", "type": "process", "from": "User", "inherits": "",
		"layer_height": "0.12", "sparse_infill_pattern": "grid",
		"compatible_printers": []any{"Bambu Lab A1 0.2 nozzle"},
		"outer_wall_speed":    []any{"80"},
	}
	saved := maps.Clone(base)
	writes := 0
	client := profileClientFunc(func(_ context.Context, method, path string, input any) (any, error) {
		switch {
		case method == "GET" && path == "/slicer/presets":
			return map[string]any{"local": map[string]any{"process": []any{
				map[string]any{"id": "12", "name": base["name"], "compatible_printers": base["compatible_printers"]},
			}}}, nil
		case method == "GET" && path == "/local-presets/":
			return map[string]any{"process": []any{}}, nil
		case method == "GET" && strings.HasPrefix(path, "/slicer/preset-values?"):
			return map[string]any{"resolved": true, "values": saved}, nil
		case method == "GET" && path == "/local-presets/12":
			return map[string]any{"id": float64(12), "name": base["name"], "preset_type": "process", "setting": saved}, nil
		case method == "PUT" && path == "/local-presets/12":
			writes++
			payload := input.(map[string]any)
			saved = payload["setting"].(map[string]any)
			return map[string]any{"id": float64(12), "name": payload["name"], "preset_type": "process", "setting": saved}, nil
		}
		t.Fatalf("unexpected %s %s", method, path)
		return nil, nil
	})
	in := ProcessSaveInput{
		Base: ProcessRef{"local", "12"}, LocalID: 12, Name: base["name"].(string),
		Changes: map[string]any{"sparse_infill_pattern": "gyroid"}, DryRun: false,
		CompatiblePrinter: "Bambu Lab A1 0.2 nozzle",
	}
	got, err := saveLocalProcess(context.Background(), client, in)
	if err != nil || writes != 1 || got.(map[string]any)["saved"].(map[string]any)["verified"] != true {
		t.Fatalf("update=%v err=%v writes=%d", got, err, writes)
	}
	if saved["sparse_infill_pattern"] != "gyroid" || saved["layer_height"] != "0.12" ||
		!reflect.DeepEqual(saved["outer_wall_speed"], []any{"80"}) || !reflect.DeepEqual(saved["compatible_printers"], []any{"Bambu Lab A1 0.2 nozzle"}) {
		t.Fatalf("update changed unrelated settings: %v", saved)
	}
}
