package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func TestFilamentResolution(t *testing.T) {
	for _, tc := range []struct {
		name, catalog, resolution, wantErr string
	}{
		{"resolved", `[{"id":"a","name":"PETG @A1"}]`, `{"resolved":true,"values":{"filament_flow_ratio":["0.96"],"textured_plate_temp":["60"]},"inheritance":["Base","Root"],"origins":{"filament_flow_ratio":"Root"},"version":"2"}`, ""},
		{"ambiguous", `[{"id":"a","name":"PETG @A1"},{"id":"PETG @A1","name":"Other"}]`, "", "ambiguous"},
		{"missing parent", `[{"id":"a","name":"PETG @A1"}]`, `{"resolved":false,"values":{},"reason":"missing_parent"}`, "missing_parent"},
		{"cycle", `[{"id":"a","name":"PETG @A1"}]`, `{"resolved":true,"values":{"type":"filament"},"inheritance":["Base","Root","Base"]}`, "cyclic"},
		{"unflattened", `[{"id":"a","name":"PETG @A1"}]`, `{"resolved":true,"values":{"inherits":"Base"}}`, "unflattened"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-API-Key") != "test" {
					t.Error("API key missing")
				}
				switch r.URL.Path {
				case "/api/v1/slicer/presets":
					fmt.Fprintf(w, `{"standard":{"filament":%s}}`, tc.catalog)
				case "/api/v1/slicer/preset-values":
					if r.URL.Query().Get("id") != "a" || r.URL.Query().Get("slot") != "filament" {
						t.Errorf("unexpected query %s", r.URL.RawQuery)
					}
					fmt.Fprint(w, tc.resolution)
				default:
					t.Errorf("unexpected endpoint %s", r.URL)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			got, err := getFilament(context.Background(), bambuddy.New(server.URL, "test"), "standard", "PETG @A1", true)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("wanted %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil || len(got.Inheritance) != 2 || got.Origins["filament_flow_ratio"] != "Root" || got.Version != "2" {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}

func TestFilamentCloneAndPatch(t *testing.T) {
	for _, tc := range []struct {
		name, source, wantErr       string
		patch, dry, drift, conflict bool
		status                      int
	}{
		{name: "standard clone", source: "standard"},
		{name: "local clone", source: "local"},
		{name: "preview", source: "standard", dry: true},
		{name: "patch", patch: true},
		{name: "effective drift", source: "standard", drift: true, wantErr: "effective readback differs"},
		{name: "name conflict", source: "standard", conflict: true, wantErr: "preset exists"},
		{name: "401", source: "standard", status: 401, wantErr: "401"},
		{name: "403", source: "standard", status: 403, wantErr: "settings:update"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writes := 0
			base := map[string]any{"name": "Source", "type": "filament", "textured_plate_temp": []any{"60"}, "textured_plate_temp_initial_layer": []any{"60"}, "filament_flow_ratio": []any{"0.96"}, "hot_plate_temp": []any{"60"}}
			var saved map[string]any
			client := profileClientFunc(func(_ context.Context, method, path string, input any) (any, error) {
				if method == "POST" || method == "PUT" {
					writes++
					if tc.status != 0 {
						return nil, &bambuddy.HTTPError{Status: tc.status}
					}
					data := input.(map[string]any)
					saved = map[string]any{"id": float64(7), "name": data["name"], "preset_type": "filament", "setting": data["setting"]}
					return saved, nil
				}
				switch {
				case path == "/local-presets/":
					rows := []any{}
					if tc.conflict {
						rows = append(rows, map[string]any{"name": "copy"})
					}
					return map[string]any{"filament": rows}, nil
				case path == "/local-presets/7":
					if saved != nil {
						return saved, nil
					}
					stored := maps.Clone(base)
					stored["inherits"], stored["version"], stored["setting_id"] = "", "2", "P7"
					return map[string]any{"id": float64(7), "name": "Source", "preset_type": "filament", "setting": stored}, nil
				case path == "/slicer/presets":
					return map[string]any{tc.source: map[string]any{"filament": []any{map[string]any{"id": "4", "name": "Source"}}}}, nil
				case strings.HasPrefix(path, "/slicer/preset-values?"):
					effective := base
					if saved != nil && !tc.drift {
						effective = saved["setting"].(map[string]any)
					}
					return map[string]any{"resolved": true, "values": effective}, nil
				}
				t.Fatalf("unexpected request %s %s", method, path)
				return nil, nil
			})
			changes := map[string]any{"textured_plate_temp": []any{"70"}, "textured_plate_temp_initial_layer": []any{"75"}}
			var got any
			var err error
			if tc.patch {
				got, err = patchFilament(context.Background(), client, PatchFilamentInput{ID: 7, Changes: changes})
			} else {
				got, err = cloneFilament(context.Background(), client, CloneFilamentInput{Source: tc.source, ID: "4", Name: "Copy", Changes: changes, DryRun: tc.dry})
			}
			if (tc.wantErr == "" && err != nil) || (tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr))) {
				t.Fatalf("result=%v error=%v", got, err)
			}
			if (tc.dry || tc.conflict) && writes != 0 || (!tc.dry && !tc.conflict && writes != 1) {
				t.Fatalf("writes=%d", writes)
			}
			if tc.dry {
				setting := got.(map[string]any)["setting"].(map[string]any)
				if setting["from"] != "system" {
					t.Errorf("preview from = %v, want system", setting["from"])
				}
			}
			if saved != nil {
				setting := saved["setting"].(map[string]any)
				if !tc.patch && setting["from"] != "system" {
					t.Errorf("saved clone from = %v, want system", setting["from"])
				}
				if tc.patch && (setting["inherits"] != "" || setting["version"] != "2" || setting["setting_id"] != "P7") {
					t.Errorf("patch must preserve stored inheritance and identity: %v", setting)
				}
				for key, want := range map[string]string{"filament_flow_ratio": "0.96", "hot_plate_temp": "60", "textured_plate_temp": "70", "textured_plate_temp_initial_layer": "75"} {
					if setting[key].([]any)[0] != want {
						t.Errorf("%s=%v", key, setting[key])
					}
				}
			}
		})
	}
}

func TestFilamentPatchRejectsInvalidValues(t *testing.T) {
	base := map[string]any{"textured_plate_temp": []any{"60"}}
	for _, encoded := range []string{`{"textured_plate_temp":["75","75"]}`, `{"textured_plate_temp":["NaN"]}`, `{"textured_plate_temp":["151"]}`, `{"textured_plate_temp":["75.5"]}`, `{"textured_plate_temp":true}`, `{"name":"replacement"}`} {
		var changes map[string]any
		if err := json.Unmarshal([]byte(encoded), &changes); err != nil {
			t.Fatal(err)
		}
		if _, _, err := changedFilament(base, changes); err == nil {
			t.Errorf("accepted %s", encoded)
		}
	}
}

func TestPatchLocalFilamentUsesStoredSettingsWithoutSlicerResolution(t *testing.T) {
	stored := map[string]any{
		"id": float64(3), "name": "SUNLU PETG", "preset_type": "filament",
		"setting": map[string]any{
			"overhang_fan_speed": []any{"90"}, "filament_flow_ratio": []any{"0.96"},
			"textured_plate_temp": []any{"70"}, "textured_plate_temp_initial_layer": []any{"75"},
			"setting_id": "PETG3", "inherits": "",
		},
	}
	writes := 0
	client := profileClientFunc(func(_ context.Context, method, path string, input any) (any, error) {
		if strings.HasPrefix(path, "/slicer/preset-values") {
			t.Fatal("local patch attempted unsupported filament resolution")
		}
		if method == "GET" && path == "/local-presets/3" {
			return stored, nil
		}
		if method == "PUT" && path == "/local-presets/3" {
			writes++
			payload := input.(map[string]any)
			setting := payload["setting"].(map[string]any)
			stored["setting"] = setting
			return stored, nil
		}
		t.Fatalf("unexpected %s %s", method, path)
		return nil, nil
	})
	preview, err := patchFilament(context.Background(), client, PatchFilamentInput{ID: 3, Changes: map[string]any{"overhang_fan_speed": 60}, DryRun: true})
	if err != nil || writes != 0 || preview.(map[string]any)["settings_source"] != "stored_local_preset" {
		t.Fatalf("preview=%v err=%v writes=%d", preview, err, writes)
	}
	got, err := patchFilament(context.Background(), client, PatchFilamentInput{ID: 3, Changes: map[string]any{"overhang_fan_speed": 60}})
	if err != nil || writes != 1 {
		t.Fatalf("patch=%v err=%v writes=%d", got, err, writes)
	}
	setting := stored["setting"].(map[string]any)
	if !reflect.DeepEqual(setting["overhang_fan_speed"], []any{"60"}) ||
		!reflect.DeepEqual(setting["filament_flow_ratio"], []any{"0.96"}) ||
		!reflect.DeepEqual(setting["textured_plate_temp"], []any{"70"}) ||
		setting["setting_id"] != "PETG3" || setting["inherits"] != "" {
		t.Fatalf("stored settings not preserved: %v", setting)
	}
}

func TestPatchLocalFilamentRejectsInheritedSnapshot(t *testing.T) {
	writes := 0
	client := profileClientFunc(func(_ context.Context, method, _ string, _ any) (any, error) {
		if method != "GET" {
			writes++
		}
		return map[string]any{
			"id": float64(3), "name": "Inherited PETG", "preset_type": "filament",
			"setting": map[string]any{"inherits": "Bambu PETG", "overhang_fan_speed": []any{"90"}},
		}, nil
	})
	for _, dry := range []bool{true, false} {
		_, err := patchFilament(context.Background(), client, PatchFilamentInput{ID: 3, Changes: map[string]any{"overhang_fan_speed": 60}, DryRun: dry})
		if err == nil || !strings.Contains(err.Error(), "exact-replacement") || writes != 0 {
			t.Fatalf("dry=%v err=%v writes=%d", dry, err, writes)
		}
	}
}

func TestChangedFilamentRetainsLegacyProfileKeys(t *testing.T) {
	base := map[string]any{
		"pressure_advance": []any{"0.03"}, "nozzle_temperature_range_low": []any{"230"},
		"additional_cooling_fan_speed": []any{"20"}, "filament_retraction_length": []any{"0.8"},
	}
	next, diff, err := changedFilament(base, map[string]any{
		"pressure_advance": 0.04, "nozzle_temperature_range_low": 235,
		"additional_cooling_fan_speed": 25, "filament_retraction_length": 0.9,
	})
	if err != nil || len(diff) != 4 || !reflect.DeepEqual(next["pressure_advance"], []any{"0.04"}) ||
		!reflect.DeepEqual(next["filament_retraction_length"], []any{"0.9"}) {
		t.Fatalf("next=%v diff=%v err=%v", next, diff, err)
	}
}

func TestDeleteFilamentInventoryReferences(t *testing.T) {
	for _, approve := range []bool{false, true} {
		writes := 0
		client := profileClientFunc(func(_ context.Context, method, path string, _ any) (any, error) {
			switch path {
			case "/local-presets/7":
				if method == "DELETE" {
					writes++
					return map[string]any{"success": true}, nil
				}
				if writes > 0 {
					return nil, &bambuddy.HTTPError{Status: 404}
				}
				return map[string]any{"id": float64(7), "preset_type": "filament", "name": " PETG copy "}, nil
			case "/inventory/spools?include_archived=true":
				return []any{map[string]any{"id": float64(3), "archived_at": "yesterday"}}, nil
			case "/inventory/spools/3/filament-presets":
				return []any{map[string]any{"slicer_filament": " 7 ", "printer_model": "A1", "nozzle_diameter": "0.2"}}, nil
			case "/inventory/profile-defaults":
				return []any{map[string]any{"id": float64(12), "presets": []any{map[string]any{"slicer_filament_name": " PETG copy "}}}}, nil
			}
			t.Fatalf("unexpected request %s %s", method, path)
			return nil, nil
		})
		preview, err := deleteFilament(context.Background(), client, DeleteFilamentInput{ID: 7, DryRun: true})
		if err != nil || len(preview.(map[string]any)["references"].([]string)) != 2 || writes != 0 {
			t.Fatalf("preview=%v err=%v writes=%d", preview, err, writes)
		}
		_, err = deleteFilament(context.Background(), client, DeleteFilamentInput{ID: 7, AllowReferenced: approve})
		if (approve && (err != nil || writes != 1)) || (!approve && (err == nil || writes != 0)) {
			t.Fatalf("approve=%v err=%v writes=%d", approve, err, writes)
		}
	}
}

func TestSpoolFilamentBatchStopsOnFirstReadbackFailure(t *testing.T) {
	for _, tc := range []struct {
		name          string
		readbackDrift bool
		spoolDrift    string
	}{
		{name: "verified"},
		{name: "association drift", readbackDrift: true},
		{name: "spool vendor drift", spoolDrift: "vendor"},
		{name: "spool material drift", spoolDrift: "material"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writes := 0
			rows := map[string][]map[string]any{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch path := r.URL.Path; path {
				case "/api/v1/slicer/presets":
					fmt.Fprint(w, `{"standard":{"printer":[{"id":"printer","name":"Bambu Lab A1 0.2 nozzle"}]},"local":{"filament":[{"id":"7","name":"SUNLU copy","filament_type":"PETG","compatible_printers":["Bambu Lab A1 0.2 nozzle"]}]}}`)
				case "/api/v1/slicer/preset-values":
					fmt.Fprint(w, `{"resolved":true,"values":{"filament_vendor":["SUNLU"]}}`)
				case "/api/v1/inventory/spools/1", "/api/v1/inventory/spools/2":
					if tc.spoolDrift != "" && path == "/api/v1/inventory/spools/2" && writes == 1 {
						if tc.spoolDrift == "material" {
							fmt.Fprint(w, `{"brand":"SUNLU","material":"PLA"}`)
						} else {
							fmt.Fprint(w, `{"brand":"Other","material":"PETG"}`)
						}
						return
					}
					fmt.Fprint(w, `{"brand":"SUNLU","material":"PETG"}`)
				case "/api/v1/inventory/spools/1/filament-presets", "/api/v1/inventory/spools/2/filament-presets":
					if rows[path] == nil {
						rows[path] = []map[string]any{{"slicer_filament": "existing", "slicer_filament_name": "Existing", "printer_model": "A1", "nozzle_diameter": "0.4"}}
					}
					if r.Method == "PUT" {
						writes++
						var payload []map[string]any
						if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
							t.Error(err)
						}
						if !tc.readbackDrift {
							rows[path] = payload
						}
					}
					json.NewEncoder(w).Encode(rows[path])
				default:
					t.Errorf("unexpected request %s %s", r.Method, path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			in := BatchFilamentInput{IDs: []int{1, 2}, Printer: Preset{Source: "standard", ID: "printer"}, PrinterModel: "A1", Nozzle: "0.2", Filament: Preset{Source: "local", ID: "7"}}
			got, err := setSpoolFilamentBatch(context.Background(), bambuddy.New(server.URL, "test"), in)
			if err != nil {
				t.Fatal(err)
			}
			out := got.(map[string]any)
			spools := out["spools"].([]spoolFilamentChange)
			if tc.readbackDrift && (writes != 1 || out["stopped_at_spool_id"] != 1 || spools[0].Verified || spools[1].Verified) {
				t.Fatalf("did not stop safely: %v, writes=%d", out, writes)
			}
			if tc.spoolDrift != "" && (writes != 1 || out["stopped_at_spool_id"] != 2 || !spools[0].Verified || spools[1].Verified) {
				t.Fatalf("did not stop after spool drift: %v, writes=%d", out, writes)
			}
			if !tc.readbackDrift && tc.spoolDrift == "" && (writes != 2 || !spools[0].Verified || !spools[1].Verified || len(spools[0].After) != 2 || spools[0].After[0]["nozzle_diameter"] != "0.4") {
				t.Fatalf("did not verify or preserve other nozzle: %v, writes=%d", out, writes)
			}
		})
	}
}

func TestBatchAssignmentNativeInventoryID(t *testing.T) {
	ref := Preset{Source: "standard", ID: "SUNLU PETG @BBL A1"}
	for _, tc := range []struct {
		values map[string]any
		want   string
	}{
		{map[string]any{"filament_id": "GFSNL08", "setting_id": "GFSNL08_01"}, "GFSNL08"},
		{map[string]any{"setting_id": "GFSL05_07"}, "GFSL05_07"},
		{map[string]any{"filament_id": ref.ID}, ""},
	} {
		got, err := inventoryFilamentID(ref, tc.values)
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("inventoryFilamentID(%v) = %q, %v; want %q", tc.values, got, err, tc.want)
		}
	}
}

func TestBatchAssignmentNormalizesExistingOverride(t *testing.T) {
	other := map[string]any{"printer_model": "A1", "nozzle_diameter": "0.4", "slicer_filament": "3"}
	current := map[string]any{"printer_model": "a1", "nozzle_diameter": "0.2", "slicer_filament": "4"}
	entry := map[string]any{"printer_model": "A1", "nozzle_diameter": "0.2", "slicer_filament": "7"}
	rows, err := mergeSpoolFilament([]map[string]any{other, current}, entry)
	if err != nil || len(rows) != 2 || rows[1]["printer_model"] != "a1" || rows[1]["slicer_filament"] != "7" || rows[0]["slicer_filament"] != "3" {
		t.Fatalf("merge result = %v, %v", rows, err)
	}
	duplicate := map[string]any{"printer_model": " A1 ", "nozzle_diameter": "0.2"}
	if _, err := mergeSpoolFilament([]map[string]any{other, current, duplicate}, entry); err == nil {
		t.Fatal("accepted duplicate model/nozzle association")
	}
}
