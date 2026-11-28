package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func TestReadAMSSlotsSeparatesTelemetryAndInventory(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected mutation %s", r.Method)
		}
		switch r.URL.Path {
		case "/api/v1/printers/1/status":
			fmt.Fprint(w, `{"id":1,"connected":true,"ams":[{"id":0,"module_type":"AMS Lite","tray":[{"id":0,"tray_type":"PETG","cali_idx":601}]}],"vt_tray":[{"id":254,"tray_type":"PLA"}]}`)
		case "/api/v1/inventory/assignments":
			if r.URL.Query().Get("printer_id") != "1" {
				t.Errorf("missing printer scope")
			}
			fmt.Fprint(w, `[{"printer_id":1,"ams_id":0,"tray_id":0,"spool_id":3,"spool":{"brand":"Example"}},{"printer_id":1,"ams_id":255,"tray_id":0,"spool_id":4},{"printer_id":1,"ams_id":2,"tray_id":2,"spool_id":5}]`)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	got, err := readAMSSlots(context.Background(), bambuddy.New(s.URL, "test"), 1)
	if err != nil || len(got.Slots) != 3 {
		t.Fatalf("%+v %v", got, err)
	}
	if got.Slots[0].Module != "AMS Lite" || got.Slots[0].SpoolID != 3 || got.Slots[1].SpoolID != 4 || got.Slots[1].Module != "external" ||
		got.Slots[2].SpoolID != 5 || got.Slots[2].Telemetry.ID != nil {
		t.Fatalf("%+v", got.Slots)
	}
}

func TestCompareSlotK(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected mutation %s", r.Method)
		}
		switch r.URL.Path {
		case "/api/v1/inventory/spools/3/k-profiles":
			fmt.Fprint(w, `[{"printer_id":1,"extruder":0,"nozzle_diameter":"0.2","cali_idx":601,"name":"Test","k_value":0.025}]`)
		case "/api/v1/printers/1/kprofiles/":
			if r.URL.Query().Get("nozzle_diameter") != "0.2" {
				t.Errorf("wrong nozzle")
			}
			fmt.Fprint(w, `{"profiles":[{"slot_id":601,"extruder_id":0,"nozzle_diameter":"0.2","name":"Test","k_value":"0.025"}]}`)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	c := bambuddy.New(s.URL, "test")
	idx, k := 601, 0.025
	for _, tt := range []struct {
		tray amsTray
		want string
	}{
		{amsTray{}, "slot_telemetry_unverified"},
		{amsTray{CalibrationIndex: &idx, K: &k}, "matches_reported_slot"},
		{amsTray{CalibrationIndex: new(int), K: &k}, "stored_assignment_and_slot_differ"},
	} {
		got, err := compareSlotK(context.Background(), c, 1, 3, "0.2", tt.tray)
		if err != nil || got["state"] != tt.want {
			t.Fatalf("want %s got %v %v", tt.want, got, err)
		}
	}
}

func TestValidateAMSMappingWithSlicedProject(t *testing.T) {
	const cfg = `{"filament_settings_id":["Calibrated PETG"],"filament_type":["PETG"],"nozzle_diameter":["0.2"]}`
	output := zipPreset(t, "Metadata/project_settings.config", cfg)
	responses := map[string]string{
		"/api/v1/printers/1":                          `{"model":"A1"}`,
		"/api/v1/printers/1/status":                   `{"id":1,"connected":true,"nozzles":[{"nozzle_diameter":"0.2"}],"ams":[{"id":0,"module_type":"AMS Lite","tray":[{"id":1,"tray_type":"PETG","tray_color":"6599CCFF","tray_sub_brands":"Calibrated PETG","exists":true,"cali_idx":601,"k":0.025}]}]}`,
		"/api/v1/inventory/assignments":               `[{"printer_id":1,"ams_id":0,"tray_id":1,"spool_id":3,"spool":{"rgba":"#6599CC"}}]`,
		"/api/v1/inventory/spools/3":                  `{"material":"PETG"}`,
		"/api/v1/inventory/spools/3/filament-presets": `[{"printer_model":"A1","nozzle_diameter":"0.2","slicer_filament":"42","slicer_filament_name":"Calibrated PETG"}]`,
		"/api/v1/inventory/spools/3/k-profiles":       `[{"printer_id":1,"extruder":0,"nozzle_diameter":"0.2","cali_idx":601,"name":"K preset","k_value":0.025}]`,
		"/api/v1/printers/1/kprofiles/":               `{"profiles":[{"slot_id":601,"extruder_id":0,"nozzle_diameter":"0.2","name":"K preset","k_value":"0.025"}]}`,
		"/api/v1/slicer/presets":                      `{"local":{"filament":[{"id":"42","name":"Calibrated PETG","filament_type":"PETG","compatible_printers":["Bambu Lab A1 0.2 nozzle"]}]},"standard":{"printer":[{"id":"a1","name":"Bambu Lab A1 0.2 nozzle"}]}}`,
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected mutation %s", r.Method)
		}
		if r.URL.Path == "/api/v1/library/files/8/download" {
			w.Write(output)
			return
		}
		body, ok := responses[r.URL.Path]
		if !ok {
			t.Errorf("unexpected %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, body)
	}))
	defer s.Close()
	c := bambuddy.New(s.URL, "test")
	ams, tray := 0, 1
	in := AMSMapping{
		AMSPrinter:   AMSPrinter{PrinterID: 1},
		SpoolPreview: SpoolPreview{Printer: Preset{Source: "standard", ID: "a1"}, Resolution: SpoolResolution{PrinterModel: "A1", Nozzle: "0.2", Spools: []SpoolSelection{{ID: 3}}}},
		ID:           8,
		Slots:        []explicitSlot{{AMS: &ams, Tray: &tray}},
	}
	got, err := validateAMSMapping(context.Background(), c, in)
	if err != nil || got.(map[string]any)["checks_match"] != true {
		t.Fatalf("expected match, got %v %v", got, err)
	}
	in.Slots[0].Tray = nil
	if _, err = validateAMSMapping(context.Background(), c, in); err == nil {
		t.Fatal("accepted omitted tray")
	}
}
