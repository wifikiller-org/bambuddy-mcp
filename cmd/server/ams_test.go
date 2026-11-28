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
