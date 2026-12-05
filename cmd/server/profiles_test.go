package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type profileMock struct {
	rows   []map[string]any
	writes int
	stale  bool
}

func (m *profileMock) JSON(_ context.Context, method, path string, input any) (any, error) {
	if method == "PUT" {
		m.writes++
		if !m.stale {
			m.rows = input.([]map[string]any)
		}
	}
	out := make([]any, 0, len(m.rows))
	for _, r := range m.rows {
		out = append(out, r)
	}
	return out, nil
}
func TestProfileWritePreservesOtherNozzles(t *testing.T) {
	old := map[string]any{"printer_model": "A1", "nozzle_diameter": "0.4", "slicer_filament": "old", "slicer_filament_name": "old"}
	newRow := map[string]any{"printer_model": "A1", "nozzle_diameter": "0.2", "slicer_filament": "new", "slicer_filament_name": "new"}
	m := &profileMock{rows: []map[string]any{old}}
	_, e := writeProfile(context.Background(), m, "/inventory/spools/3/filament-presets", newRow, []string{"printer_model", "nozzle_diameter"}, presetFields)
	if e != nil || m.writes != 1 || len(m.rows) != 2 || !reflect.DeepEqual(m.rows[0], old) {
		t.Fatalf("preservation failed: %v %v", m.rows, e)
	}
	m.stale = true
	newRow["slicer_filament"] = "changed"
	newRow = pickProfile(newRow, presetFields)
	newRow["slicer_filament"] = "another"
	_, e = writeProfile(context.Background(), m, "/inventory/spools/3/filament-presets", newRow, []string{"printer_model", "nozzle_diameter"}, presetFields)
	if e == nil {
		t.Fatal("stale readback accepted")
	}
}
func TestProfileRejectDuplicate(t *testing.T) {
	row := map[string]any{"printer_model": "A1", "nozzle_diameter": "0.2"}
	_, e := mergeProfile([]map[string]any{row, row}, row, []string{"printer_model", "nozzle_diameter"}, presetFields)
	if e == nil {
		t.Fatal("duplicate accepted")
	}
}
func TestPrinterKPath(t *testing.T) {
	if _, e := printerKPath(PrinterKInput{PrinterID: 1, Nozzle: "0.2"}); e != nil {
		t.Fatal(e)
	}
	if _, e := printerKPath(PrinterKInput{PrinterID: 1, Nozzle: "../"}); e == nil {
		t.Fatal("invalid nozzle accepted")
	}
}

type profileClientFunc func(context.Context, string, string, any) (any, error)

func (f profileClientFunc) JSON(ctx context.Context, method, path string, input any) (any, error) {
	return f(ctx, method, path, input)
}

func TestSaveLocalFilamentDryRunWithWriteAuthentication(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("X-API-Key") != "test-key" || r.Header.Get("Authorization") != "" {
			t.Errorf("dry run sent a non-API-key read: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/api/v1/local-presets/":
			fmt.Fprint(w, `{"filament":[{"id":7,"name":"My PLA"},{"id":8,"name":"Other PLA"}]}`)
		case "/api/v1/local-presets/7":
			fmt.Fprint(w, `{"id":7,"name":"My PLA","preset_type":"filament"}`)
		case "/api/v1/local-presets/9":
			fmt.Fprint(w, `{"id":9,"name":"Draft","preset_type":"process"}`)
		default:
			t.Errorf("unexpected dry-run endpoint %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	client := bambuddy.New(upstream.URL, "test-key")
	client.HTTP = upstream.Client()
	password := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(password, []byte("test-password"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := client.ConfigurePresetWriteAuth("true", "test-user", password); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		test, name, wantErr string
		id                  int
	}{
		{test: "create", name: "New PLA"},
		{test: "create collision", name: "my PLA", wantErr: "preset exists"},
		{test: "update", id: 7, name: "Renamed PLA"},
		{test: "same ID excluded from collision", id: 7, name: "My pla"},
		{test: "rename collision", id: 7, name: "other PLA", wantErr: "another local filament preset"},
		{test: "wrong type", id: 9, name: "Draft", wantErr: "unexpected local filament record"},
	} {
		t.Run(tc.test, func(t *testing.T) {
			got, err := saveLocalFilament(context.Background(), client, LocalFilamentInput{
				ID: tc.id, Name: tc.name, Setting: map[string]any{"type": "filament"}, DryRun: true,
			})
			if tc.wantErr != "" {
				if got != nil || err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("result=%v error=%v; want %q", got, err, tc.wantErr)
				}
				return
			}
			want := map[string]any{"id": tc.id, "name": tc.name, "dry_run": true, "setting_keys": 1}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("result=%v error=%v; want %v", got, err, want)
			}
		})
	}
}

func TestLocalFilamentPostWriteErrors(t *testing.T) {
	failure := errors.New("response unavailable")
	for _, id := range []int{0, 7} {
		for _, stage := range []string{"write", "write object", "write ID", "verification", "verification object", "verification metadata", "verification settings", "verification mismatch", "success"} {
			t.Run(fmt.Sprintf("ID=%d/%s", id, stage), func(t *testing.T) {
				writes := 0
				preset := map[string]any{"id": float64(7), "name": "My PLA", "preset_type": "filament", "setting": map[string]any{"type": "filament", "temperature": float64(210)}}
				client := profileClientFunc(func(_ context.Context, method, path string, input any) (any, error) {
					if method == "POST" || method == "PUT" {
						writes++
						switch stage {
						case "write":
							return nil, failure
						case "write object":
							return []any{}, nil
						case "write ID":
							return map[string]any{}, nil
						}
						return preset, nil
					}
					if method != "GET" {
						t.Fatalf("unexpected method %s", method)
					}
					if writes == 0 {
						if id == 0 {
							return map[string]any{"filament": []any{}}, nil
						}
						return preset, nil
					}
					if path != "/local-presets/7" {
						t.Fatalf("unexpected readback path %s", path)
					}
					switch stage {
					case "verification":
						return nil, failure
					case "verification object":
						return []any{}, nil
					case "verification metadata":
						return map[string]any{"name": "other"}, nil
					case "verification settings":
						return map[string]any{"name": "My PLA", "preset_type": "filament", "setting": []any{}}, nil
					case "verification mismatch":
						return map[string]any{"name": "My PLA", "preset_type": "filament", "setting": map[string]any{"type": "filament", "temperature": float64(200)}}, nil
					}
					return preset, nil
				})
				got, e := saveLocalFilament(context.Background(), client, LocalFilamentInput{ID: id, Name: "My PLA", Setting: map[string]any{"type": "filament", "temperature": float64(210)}})
				if writes != 1 {
					t.Fatalf("writes=%d", writes)
				}
				if stage == "success" {
					if e != nil || !reflect.DeepEqual(got, preset) {
						t.Fatalf("result=%v error=%v", got, e)
					}
					return
				}
				state := "write outcome uncertain"
				if strings.HasPrefix(stage, "verification") {
					state = "write sent; verification failed"
				}
				if e == nil || got != nil {
					t.Fatalf("result=%v error=%v", got, e)
				}
				for _, text := range []string{state, "My PLA", "read local presets before retrying"} {
					if !strings.Contains(e.Error(), text) {
						t.Fatalf("missing %q in %v", text, e)
					}
				}
				if id > 0 || strings.HasPrefix(stage, "verification") {
					if !strings.Contains(e.Error(), "ID 7") {
						t.Fatalf("missing ID in %v", e)
					}
				}
				if stage == "write" || stage == "verification" {
					if !errors.Is(e, failure) {
						t.Fatalf("cause lost: %v", e)
					}
				}
			})
		}
	}
}

func TestDefaultProductScopeAndReplacement(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		existing                   bool
		color                      string
		allColors, replace, wantOK bool
	}{
		{"case and whitespace match", true, " Red ", false, false, false},
		{"explicit replacement", true, " Red ", false, true, true},
		{"whitespace color", false, " \t ", false, false, false},
		{"explicit all colors", false, " \t ", true, false, true},
		{"existing all colors", true, " \t ", true, false, false},
		{"new color", false, " Red ", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writes := 0
			var saved map[string]any
			existing := map[string]any{"brand": " bambu ", "material": "pla", "subtype": "basic", "color_name": strings.ToLower(strings.TrimSpace(tc.color)), "k_profiles": []any{}, "presets": []any{}}
			client := profileClientFunc(func(_ context.Context, method, path string, input any) (any, error) {
				switch path {
				case "/inventory/spools/3":
					return map[string]any{"brand": " BAMBU ", "material": " PLA ", "subtype": " Basic ", "color_name": tc.color, "slicer_filament": "preset", "slicer_filament_name": "PLA"}, nil
				case "/inventory/spools/3/filament-presets", "/inventory/spools/3/k-profiles":
					return []any{}, nil
				case "/inventory/profile-defaults":
					if method == "PUT" {
						writes++
						saved = input.(map[string]any)
						for key, want := range map[string]string{"brand": "BAMBU", "material": "PLA", "subtype": "Basic", "color_name": strings.TrimSpace(tc.color)} {
							if tc.allColors && key == "color_name" {
								want = ""
							}
							if saved[key] != want {
								t.Errorf("%s=%v want %q", key, saved[key], want)
							}
						}
						return saved, nil
					}
					if writes > 0 {
						row := pickProfile(saved, []string{"slicer_filament", "slicer_filament_name"})
						for _, key := range defaultProductFields {
							row[key] = " " + strings.ToLower(saved[key].(string)) + " "
						}
						row["presets"] = []any{}
						row["k_profiles"] = []any{}
						return []any{row}, nil
					}
					if tc.existing {
						return []any{existing}, nil
					}
					return []any{}, nil
				}
				t.Fatalf("unexpected request %s %s", method, path)
				return nil, nil
			})
			got, e := saveDefault(context.Background(), client, DefaultFromSpool{ID: 3, AllColors: tc.allColors, Replace: tc.replace})
			if tc.wantOK {
				if e != nil || got == nil || writes != 1 {
					t.Fatalf("result=%v error=%v writes=%d", got, e, writes)
				}
			} else {
				if e == nil || got != nil || writes != 0 {
					t.Fatalf("result=%v error=%v writes=%d", got, e, writes)
				}
				guidance := "explicit replace"
				if !tc.allColors && strings.TrimSpace(tc.color) == "" {
					guidance = "explicit all_colors"
				}
				if !strings.Contains(e.Error(), guidance) {
					t.Fatalf("missing %q in %v", guidance, e)
				}
			}
		})
	}
}

func TestDefaultPostWriteErrors(t *testing.T) {
	failure := errors.New("response unavailable")
	for _, stage := range []string{"write", "verification", "verification list", "verification product", "verification presets", "verification K profiles", "verification mismatch"} {
		t.Run(stage, func(t *testing.T) {
			writes := 0
			client := profileClientFunc(func(_ context.Context, method, path string, input any) (any, error) {
				switch path {
				case "/inventory/spools/3":
					return map[string]any{"brand": "Bambu", "material": "PLA", "color_name": "Red"}, nil
				case "/inventory/spools/3/filament-presets", "/inventory/spools/3/k-profiles":
					return []any{}, nil
				case "/inventory/profile-defaults":
					if method == "PUT" {
						writes++
						if stage == "write" {
							return nil, failure
						}
						return map[string]any{}, nil
					}
					if writes == 0 {
						return []any{}, nil
					}
					row := map[string]any{"brand": "Bambu", "material": "PLA", "subtype": nil, "color_name": "Red", "presets": []any{}, "k_profiles": []any{}}
					switch stage {
					case "verification":
						return nil, failure
					case "verification list":
						return map[string]any{}, nil
					case "verification product":
						row["brand"] = float64(1)
					case "verification presets":
						row["presets"] = nil
					case "verification K profiles":
						row["k_profiles"] = nil
					case "verification mismatch":
						row["presets"] = []any{map[string]any{"printer_model": "A1"}}
					}
					return []any{row}, nil
				}
				t.Fatalf("unexpected request %s %s", method, path)
				return nil, nil
			})
			got, e := saveDefault(context.Background(), client, DefaultFromSpool{ID: 3})
			if e == nil || got != nil || writes != 1 {
				t.Fatalf("result=%v error=%v writes=%d", got, e, writes)
			}
			state := "write sent; verification failed"
			if stage == "write" {
				state = "write outcome uncertain"
			}
			for _, text := range []string{state, "read profile defaults before retrying"} {
				if !strings.Contains(e.Error(), text) {
					t.Fatalf("missing %q in %v", text, e)
				}
			}
			if stage == "write" || stage == "verification" {
				if !errors.Is(e, failure) {
					t.Fatalf("cause lost: %v", e)
				}
			}
		})
	}
}

func TestDefaultPreservesTargetCalibrationAndOtherNozzles(t *testing.T) {
	const defaultPath = "/inventory/profile-defaults"
	product := map[string]any{"brand": "SUNLU", "material": "PETG", "subtype": "Basic", "color_name": ""}
	otherNozzle := map[string]any{
		"printer_model": "A1", "nozzle_diameter": "0.4", "slicer_filament": "4", "slicer_filament_name": "Existing 0.4",
	}
	newNozzle := map[string]any{
		"printer_model": "A1", "nozzle_diameter": "0.2", "slicer_filament": "7", "slicer_filament_name": "Local 0.2",
	}
	calibration := map[string]any{"printer_id": float64(1), "nozzle_diameter": "0.4", "k_value": 0.03}
	product["presets"] = []any{otherNozzle}
	product["k_profiles"] = []any{calibration}
	writes := 0
	client := profileClientFunc(func(_ context.Context, method, path string, input any) (any, error) {
		switch path {
		case "/inventory/spools/3":
			return map[string]any{"brand": "SUNLU", "material": "PETG", "subtype": "Basic", "color_name": "White"}, nil
		case "/inventory/spools/3/filament-presets":
			return []any{newNozzle}, nil
		case defaultPath:
			if method == "PUT" {
				writes++
				payload := input.(map[string]any)
				if !verifyProfiles(payload["presets"].([]map[string]any), []map[string]any{newNozzle, otherNozzle}, presetFields) {
					t.Errorf("unexpected preset rows: %v", payload["presets"])
				}
				if !verifyProfiles(payload["k_profiles"].([]map[string]any), []map[string]any{calibration}, kFields) {
					t.Errorf("unexpected K rows: %v", payload["k_profiles"])
				}
				product["presets"] = []any{newNozzle, otherNozzle}
			}
			return []any{product}, nil
		default:
			t.Fatalf("unexpected request %s %s", method, path)
			return nil, nil
		}
	})
	if _, err := saveDefault(context.Background(), client, DefaultFromSpool{ID: 3, AllColors: true, Replace: true}); err != nil || writes != 1 {
		t.Fatalf("writes=%d err=%v", writes, err)
	}
}

func TestSaveLocalRejectsPaddedNameCollision(t *testing.T) {
	client := profileClientFunc(func(_ context.Context, method, path string, _ any) (any, error) {
		if method != "GET" || path != "/local-presets/" {
			t.Fatalf("unexpected request %s %s", method, path)
		}
		return map[string]any{"filament": []any{map[string]any{"name": " Copy "}}}, nil
	})
	_, err := saveLocalFilament(context.Background(), client, LocalFilamentInput{Name: " Copy ", Setting: map[string]any{"type": "filament"}})
	if err == nil || !strings.Contains(err.Error(), "preset exists") {
		t.Fatalf("expected name collision, got %v", err)
	}
}

func TestSaveDefaultRejectsAmbiguousExistingNozzleKeys(t *testing.T) {
	client := profileClientFunc(func(_ context.Context, method, path string, _ any) (any, error) {
		if method != "GET" {
			t.Fatalf("unexpected write %s %s", method, path)
		}
		switch path {
		case "/inventory/spools/3":
			return map[string]any{"brand": "SUNLU", "material": "PETG", "subtype": "Basic", "color_name": "White"}, nil
		case "/inventory/spools/3/filament-presets":
			return []any{map[string]any{"printer_model": "A1", "nozzle_diameter": "0.2"}}, nil
		case "/inventory/profile-defaults":
			return []any{map[string]any{
				"brand": "SUNLU", "material": "PETG", "subtype": "Basic", "color_name": "",
				"presets": []any{
					map[string]any{"printer_model": "A1", "nozzle_diameter": "0.4"},
					map[string]any{"printer_model": "a1", "nozzle_diameter": "0.4"},
				},
			}}, nil
		default:
			t.Fatalf("unexpected request %s %s", method, path)
			return nil, nil
		}
	})
	_, err := saveDefault(context.Background(), client, DefaultFromSpool{ID: 3, AllColors: true, Replace: true})
	if err == nil || !strings.Contains(err.Error(), "ambiguous model/nozzle association") {
		t.Fatalf("expected normalized key conflict, got %v", err)
	}
}
