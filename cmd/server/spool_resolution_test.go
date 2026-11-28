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
	catalog := `{"local":{"filament":[{"id":"42","name":"Calibrated","filament_type":"PETG","compatible_printers":["Bambu Lab A1 0.2 nozzle"]}]},"standard":{"printer":[{"id":"a1","name":"Bambu Lab A1 0.2 nozzle"}],"filament":[{"id":"generic","name":"Generic PETG @BBL A1 0.2 nozzle","filament_type":"PETG"}]}}`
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
