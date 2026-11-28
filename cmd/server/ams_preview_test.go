package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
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
			fmt.Fprint(w, `{"id":1,"connected":false,"state":"IDLE","last_ams_update":100,"ams":[{"id":0,"tray":[{"id":0}]}]}`)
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
	if result["write_supported"] != false || len(result["observed_conflicts"].([]string)) != 4 {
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
