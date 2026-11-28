package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func TestAMSPreviewOfflineAndConflict(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected mutation %s", r.Method)
		}
		switch r.URL.Path {
		case "/api/v1/printers/1/status":
			fmt.Fprint(w, `{"id":1,"connected":false,"state":"IDLE","last_ams_update":100,"ams":[{"id":0,"tray":[{"id":0,"tray_type":"PLA"}]}],"vt_tray":[{"id":254,"tray_type":"PETG"}]}`)
		case "/api/v1/inventory/assignments":
			fmt.Fprint(w, `[{"printer_id":1,"ams_id":0,"tray_id":0,"spool_id":4}]`)
		case "/api/v1/inventory/spools/3":
			fmt.Fprint(w, `{"material":"PETG"}`)
		case "/api/v1/inventory/spools/3/k-profiles":
			fmt.Fprint(w, `[]`)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	zero := 0
	got, err := previewAMSAssignment(context.Background(), bambuddy.New(srv.URL, "key"), AMSAssignmentPreview{
		AMSPrinter: AMSPrinter{1}, Slot: explicitSlot{AMS: &zero, Tray: &zero}, SpoolID: 3, Operation: "assign",
	})
	if err != nil {
		t.Fatal(err)
	}
	result := got.(map[string]any)
	slot := result["current_slot"].(*amsSlot)
	if slot.SpoolID != 4 || slot.Telemetry.ID != nil || slot.Telemetry.Material != "" {
		t.Fatalf("offline assignment or telemetry mismatch: %+v", slot)
	}
	snapshot, err := readAMSSlots(context.Background(), bambuddy.New(srv.URL, "key"), 1)
	if err != nil || len(snapshot.Slots) != 1 || snapshot.Slots[0].SpoolID != 4 {
		t.Fatalf("offline snapshot exposed cached external tray or lost inventory: %+v %v", snapshot, err)
	}
	if result["write_supported"] != false || !slices.Contains(result["observed_conflicts"].([]string), "target slot has no reported telemetry") {
		t.Fatalf("%v", result)
	}
}

func TestAMSPreviewReportsMissingUnassignmentAndUnverifiedFreshness(t *testing.T) {
	for _, connected := range []bool{false, true} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/printers/1/status":
				fmt.Fprintf(w, `{"id":1,"connected":%t,"state":"IDLE","last_ams_update":%d,"vt_tray":[{"id":254}]}`, connected, time.Now().Unix())
			case "/api/v1/inventory/assignments", "/api/v1/inventory/spools/3/k-profiles":
				fmt.Fprint(w, `[]`)
			case "/api/v1/inventory/spools/3":
				fmt.Fprint(w, `{"material":"PETG"}`)
			default:
				t.Errorf("unexpected %s", r.URL.Path)
				w.WriteHeader(500)
			}
		}))
		t.Cleanup(srv.Close)
		ext, zero := 255, 0
		v, err := previewAMSAssignment(context.Background(), bambuddy.New(srv.URL, "key"), AMSAssignmentPreview{AMSPrinter: AMSPrinter{1}, Slot: explicitSlot{AMS: &ext, Tray: &zero}, SpoolID: 3, Operation: "unassign"})
		if err != nil {
			t.Fatal(err)
		}
		result := v.(map[string]any)
		conflicts := result["observed_conflicts"].([]string)
		if result["target_telemetry_freshness"] != "unverified" || !slices.Contains(conflicts, "target does not contain the requested inventory assignment") ||
			(connected && !slices.Contains(conflicts, "target slot freshness cannot be verified from BamBuddy telemetry")) {
			t.Fatalf("connected=%v: %v", connected, result)
		}
	}
}

func TestAMSPreviewProfileReadsAndTargetGates(t *testing.T) {
	for _, tc := range []struct {
		name, model, nozzle string
		spool               int
		age                 int64
		denied, resolve     bool
	}{
		{"matching", "A1", "0.2", 3, 0, false, true},
		{"wrong spool", "A1", "0.2", 4, 0, false, false},
		{"wrong model", "P1S", "0.2", 3, 0, false, false},
		{"wrong nozzle", "A1", "0.4", 3, 0, false, false},
		{"stale printer-wide updates", "A1", "0.2", 3, 60, false, true},
		{"denied catalog", "A1", "0.2", 3, 0, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var catalogReads atomic.Int32
			responses := map[string]string{
				"/api/v1/printers/1/status":                   fmt.Sprintf(`{"id":1,"connected":true,"state":"IDLE","last_ams_update":%d,"nozzles":[{"nozzle_diameter":%q}],"ams":[{"id":0,"tray":[{"id":0}]}]}`, time.Now().Unix()-tc.age, tc.nozzle),
				"/api/v1/printers/1":                          fmt.Sprintf(`{"model":%q}`, tc.model),
				"/api/v1/inventory/assignments":               `[]`,
				"/api/v1/inventory/spools/3/k-profiles":       `[]`,
				"/api/v1/inventory/spools/3":                  `{"material":"PETG","slicer_filament_name":"Generic PETG @BBL A1 0.2 nozzle"}`,
				"/api/v1/inventory/spools/3/filament-presets": `[]`,
				"/api/v1/slicer/presets":                      `{"standard":{"printer":[{"id":"a1","name":"Bambu Lab A1 0.2 nozzle"}],"filament":[{"id":"petg","name":"Generic PETG @BBL A1 0.2 nozzle","filament_type":"PETG"}]}}`,
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Errorf("unexpected mutation %s", r.Method)
				}
				if r.URL.Path == "/api/v1/slicer/presets" {
					catalogReads.Add(1)
					if tc.denied {
						w.WriteHeader(403)
						return
					}
				}
				body, ok := responses[r.URL.Path]
				if !ok {
					t.Errorf("unexpected read %s", r.URL.Path)
					w.WriteHeader(500)
					return
				}
				fmt.Fprint(w, body)
			}))
			defer srv.Close()
			zero := 0
			in := AMSAssignmentPreview{AMSPrinter: AMSPrinter{1}, Slot: explicitSlot{AMS: &zero, Tray: &zero}, SpoolID: 3, Operation: "assign",
				Profile: &SpoolPreview{Printer: Preset{Source: "standard", ID: "a1"}, Resolution: SpoolResolution{PrinterModel: "A1", Nozzle: "0.2", Spools: []SpoolSelection{{ID: tc.spool}}}}}
			got, err := previewAMSAssignment(context.Background(), bambuddy.New(srv.URL, "test"), in)
			var wantCalls int32
			if tc.resolve || tc.denied {
				wantCalls = 1
			}
			if catalogReads.Load() != wantCalls {
				t.Fatalf("catalog calls: %d", catalogReads.Load())
			}
			if tc.denied || tc.spool != 3 {
				if err == nil {
					t.Fatal("expected rejection")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			output := got.(map[string]any)
			if (output["resolved_filament"] != nil) != tc.resolve || output["target_telemetry_freshness"] != "unverified" {
				t.Fatal(output)
			}
			if tc.age > 45 && !slices.Contains(output["observed_conflicts"].([]string), "printer-wide AMS update missing or older than 45 seconds") {
				t.Fatal(output)
			}
		})
	}
}

func TestAMSPreviewKeepsStoredKSeparateFromTrayTelemetry(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected mutation %s", r.Method)
		}
		switch r.URL.Path {
		case "/api/v1/printers/1/status":
			fmt.Fprint(w, `{"id":1,"connected":true,"state":"IDLE","ams":[{"id":0,"tray":[{"id":0,"cali_idx":12,"k":0.019}]}]}`)
		case "/api/v1/inventory/assignments":
			fmt.Fprint(w, `[{"printer_id":1,"ams_id":0,"tray_id":0,"spool_id":3}]`)
		case "/api/v1/inventory/spools/3":
			fmt.Fprint(w, `{"material":"PETG"}`)
		case "/api/v1/inventory/spools/3/k-profiles":
			fmt.Fprint(w, `[{"printer_id":2,"cali_idx":77,"k_value":0.030},{"printer_id":1,"cali_idx":601,"k_value":0.025}]`)
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer server.Close()
	zero := 0
	result, err := previewAMSAssignment(context.Background(), bambuddy.New(server.URL, "test"), AMSAssignmentPreview{
		AMSPrinter: AMSPrinter{1}, Slot: explicitSlot{AMS: &zero, Tray: &zero}, SpoolID: 3, Operation: "assign",
	})
	if err != nil {
		t.Fatal(err)
	}
	preview := result.(map[string]any)
	stored := preview["stored_k_assignments"].([]map[string]any)
	if len(stored) != 1 || stored[0]["printer_id"] != float64(1) || stored[0]["cali_idx"] != float64(601) || stored[0]["k_value"] != 0.025 {
		t.Fatalf("incorrect stored assignments: %v", stored)
	}
	tray := preview["current_slot"].(*amsSlot).Telemetry
	if tray.CalibrationIndex == nil || *tray.CalibrationIndex != 12 || tray.K == nil || *tray.K != 0.019 {
		t.Fatalf("incorrect independent tray evidence: %+v", tray)
	}
}
