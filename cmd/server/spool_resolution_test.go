package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func TestResolveSpools(t *testing.T) {
	catalog := `{"cloud_status":"connected","orca_cloud_status":"disconnected","local":{"filament":[{"id":"42","name":"Calibrated","filament_type":"PETG","compatible_printers":["Bambu Lab A1 0.2 nozzle"]}]},"standard":{"printer":[{"id":"a1","name":"Bambu Lab A1 0.2 nozzle"}],"filament":[{"id":"generic","name":"Generic PETG @BBL A1 0.2 nozzle","filament_type":"PETG"}]}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected mutation %s", r.Method)
		}
		switch r.URL.Path {
		case "/api/v1/slicer/presets":
			fmt.Fprint(w, catalog)
		case "/api/v1/inventory/spools/3":
			fmt.Fprint(w, `{"material":"PETG","slicer_filament":"GFG99","slicer_filament_name":"Generic PETG"}`)
		case "/api/v1/inventory/spools/3/filament-presets":
			fmt.Fprint(w, `[{"printer_model":"A1","nozzle_diameter":"0.2","slicer_filament":"42","slicer_filament_name":"Calibrated"},{"printer_model":"A1","nozzle_diameter":"0.4","slicer_filament":"99"}]`)
		case "/api/v1/inventory/spools/4":
			fmt.Fprint(w, `{"brand":"Example","material":"PETG","subtype":"Pro","color_name":"Blue"}`)
		case "/api/v1/inventory/spools/4/filament-presets":
			fmt.Fprint(w, `[]`)
		case "/api/v1/inventory/profile-defaults":
			fmt.Fprint(w, `[{"brand":"Example","material":"PETG","subtype":"Pro","color_name":"Blue","slicer_filament":"GFG99","slicer_filament_name":"Generic PETG","presets":[]}]`)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c := bambuddy.New(server.URL, "test")
	target := SpoolResolution{PrinterModel: "A1", Nozzle: "0.2", Spools: []SpoolSelection{{ID: 3}, {ID: 4}, {ID: 3, Preset: &Preset{Source: "standard", ID: "generic"}}}}
	printer := Preset{Source: "standard", ID: "a1"}
	got, err := resolveSpools(context.Background(), c, target, printer)
	if err != nil || len(got) != 3 {
		t.Fatalf("%v %v", got, err)
	}
	if got[0].Assignment != "spool_nozzle" || got[0].Reference.ID != "42" || got[0].LocalPresetID != 42 || got[0].StoredSpoolReference != "42" || got[1].Assignment != "product_default" || got[1].StoredSpoolReference != "GFG99" || got[1].LocalPresetID != 0 || got[2].Assignment != "explicit" {
		t.Fatalf("%+v", got)
	}
	target.Nozzle = "0.4"
	if _, err = resolveSpools(context.Background(), c, target, printer); err == nil || !strings.Contains(err.Error(), "nozzle") {
		t.Fatalf("%v", err)
	}
	target.Nozzle = "0.2"
	target.PrinterModel = "A1 mini"
	if _, err = resolveSpools(context.Background(), c, target, printer); err == nil {
		t.Fatal("accepted wrong model")
	}
}

func TestMatchingOverridePrecedence(t *testing.T) {
	exact := map[string]any{"printer_model": "A1", "nozzle_diameter": "0.2", "slicer_filament": "exact"}
	model := map[string]any{"printer_model": "A1", "nozzle_diameter": "", "slicer_filament": "model"}
	other := map[string]any{"printer_model": "A1 mini", "nozzle_diameter": ""}
	wrongNozzle := map[string]any{"printer_model": "A1", "nozzle_diameter": "0.4"}
	for _, tc := range []struct {
		name    string
		rows    []map[string]any
		want    string
		wantErr bool
	}{
		{"exact wins", []map[string]any{model, exact}, "exact", false},
		{"whole model", []map[string]any{other, wrongNozzle, model}, "model", false},
		{"no match", []map[string]any{other, wrongNozzle}, "", false},
		{"ambiguous exact", []map[string]any{exact, model, exact}, "", true},
		{"ambiguous model", []map[string]any{model, model}, "", true},
		{"lower-level ambiguity ignored", []map[string]any{model, model, exact}, "exact", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := matchingOverride(tc.rows, SpoolResolution{PrinterModel: "A1", Nozzle: "0.2"})
			if (err != nil) != tc.wantErr || (!tc.wantErr && textField(got, "slicer_filament") != tc.want) {
				t.Fatalf("match=%v error=%v", got, err)
			}
		})
	}
}

func TestResolveWholeModelOverrides(t *testing.T) {
	for _, productDefault := range []bool{false, true} {
		for _, blank := range []bool{false, true} {
			t.Run(fmt.Sprintf("productDefault=%t/blank=%t", productDefault, blank), func(t *testing.T) {
				assignment := `"slicer_filament":"42","slicer_filament_name":"Calibrated"`
				if blank {
					assignment = `"slicer_filament":"","slicer_filament_name":""`
				}
				override := `[{"printer_model":"A1","nozzle_diameter":"",` + assignment + `}]`
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != "GET" {
						t.Errorf("unexpected mutation %s", r.Method)
					}
					switch r.URL.Path {
					case "/api/v1/slicer/presets":
						fmt.Fprint(w, `{"local":{"filament":[{"id":"42","name":"Calibrated","filament_type":"PETG","compatible_printers":["Bambu Lab A1 0.2 nozzle"]}]},"standard":{"printer":[{"id":"a1","name":"Bambu Lab A1 0.2 nozzle"}],"filament":[{"id":"generic","name":"Generic PETG @BBL A1 0.2 nozzle","filament_type":"PETG"}]}}`)
					case "/api/v1/inventory/spools/3":
						if productDefault {
							fmt.Fprint(w, `{"brand":"Example","material":"PETG","color_name":"Blue"}`)
						} else {
							fmt.Fprint(w, `{"material":"PETG","slicer_filament_name":"Generic PETG"}`)
						}
					case "/api/v1/inventory/spools/3/filament-presets":
						if productDefault {
							fmt.Fprint(w, `[]`)
						} else {
							fmt.Fprint(w, override)
						}
					case "/api/v1/inventory/profile-defaults":
						if !productDefault {
							t.Error("fell through spool override")
						}
						fmt.Fprintf(w, `[{"brand":"Example","material":"PETG","color_name":"Blue","slicer_filament_name":"Generic PETG","presets":%s}]`, override)
					default:
						t.Errorf("unexpected %s", r.URL.Path)
						http.NotFound(w, r)
					}
				}))
				defer server.Close()
				target := SpoolResolution{PrinterModel: "A1", Nozzle: "0.2", Spools: []SpoolSelection{{ID: 3}}, AllowGeneric: true}
				got, err := resolveSpools(context.Background(), bambuddy.New(server.URL, "test"), target, Preset{Source: "standard", ID: "a1"})
				if blank {
					if err == nil || !strings.Contains(err.Error(), "assignment lacks") {
						t.Fatalf("blank override fell through: result=%v error=%v", got, err)
					}
					return
				}
				source := "spool_model"
				if productDefault {
					source = "product_default"
				}
				if err != nil || len(got) != 1 || got[0].Reference.ID != "42" || got[0].Assignment != source {
					t.Fatalf("result=%v error=%v", got, err)
				}
			})
		}
	}
}

func TestResolveX1CSpools(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected mutation %s", r.Method)
		}
		switch r.URL.Path {
		case "/api/v1/slicer/presets":
			fmt.Fprint(w, `{"standard":{"printer":[{"id":"x1c","name":"Bambu Lab X1 Carbon 0.4 nozzle"}],"filament":[{"id":"petg","name":"Generic PETG @BBL X1C 0.4 nozzle","filament_type":"PETG"}]}}`)
		case "/api/v1/inventory/spools/3":
			fmt.Fprint(w, `{"material":"PETG"}`)
		case "/api/v1/inventory/spools/3/filament-presets":
			fmt.Fprint(w, `[{"printer_model":"X1C","nozzle_diameter":"0.4","slicer_filament_name":"Generic PETG"}]`)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	target := SpoolResolution{PrinterModel: "X1C", Nozzle: "0.4", Spools: []SpoolSelection{{ID: 3}}}
	client := bambuddy.New(server.URL, "test")
	printer := Preset{Source: "standard", ID: "x1c"}
	got, err := resolveSpools(context.Background(), client, target, printer)
	if err != nil || len(got) != 1 || got[0].Reference.ID != "petg" || got[0].Assignment != "spool_nozzle" {
		t.Fatalf("result=%v error=%v", got, err)
	}
	for _, wrong := range []SpoolResolution{
		{PrinterModel: "X1C", Nozzle: "0.2", Spools: target.Spools},
		{PrinterModel: "X1", Nozzle: "0.4", Spools: target.Spools},
	} {
		if _, err := resolveSpools(context.Background(), client, wrong, printer); err == nil {
			t.Fatalf("accepted mismatched printer: %+v", wrong)
		}
	}
}

func TestSliceFilamentEvidence(t *testing.T) {
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`{"filament_settings_id":["PETG custom","PETG stock"],"nozzle_diameter":[0.2],"filament_flow_ratio":["0.97","0.98"],"pressure_advance":["0.02","0.03"]}`), &cfg); err != nil {
		t.Fatal(err)
	}
	got := sliceFilamentEvidence(cfg, SliceFilamentCheck{ExpectedNames: []string{"PETG custom", "PETG stock"}, Nozzle: "0.2"})
	if got["embedded_names_match"] != true || got["embedded_nozzle_matches"] != true {
		t.Fatalf("%v", got)
	}
	if !strings.Contains(got["printer_k_status"].(string), "unverified") {
		t.Fatalf("%v", got)
	}
}
