package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func TestOfflineNeverReportsCachedTelemetry(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/v1/printers/3/status" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		fmt.Fprint(w, `{"id":3,"connected":false,"current_print":"stale","progress":80,"nozzles":[{"nozzle_diameter":"0.2"}]}`)
	}))
	defer s.Close()
	v, err := readPrinterStatus(context.Background(), bambuddy.New(s.URL, "test"), 3)
	if err != nil || v.(map[string]any)["live"] != nil {
		t.Fatalf("%v %v", v, err)
	}
}

func TestProbeDistinguishesPermissionAndMissingEndpoint(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/denied" {
			w.WriteHeader(403)
			return
		}
		w.WriteHeader(404)
	}))
	defer s.Close()
	c := bambuddy.New(s.URL, "test")
	for path, want := range map[string]string{"/denied": "denied", "/missing": "unavailable"} {
		if got := probe(context.Background(), c, path, nil)["state"]; got != want {
			t.Fatalf("%s: %v", path, got)
		}
	}
}

func TestSlicerProbeUsesReadOnlyProfileResolution(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/v1/slicer/preset-values" || r.URL.Query().Get("id") != "0.2 #A1" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
		}
		fmt.Fprint(w, `{"resolved":true,"reason":"ok"}`)
	}))
	defer s.Close()
	catalog := statusCatalog{Standard: map[string][]slicerPreset{"process": {{ID: "0.2 #A1"}}}}
	got := probeSlicer(context.Background(), bambuddy.New(s.URL, "key"), catalog)
	if got["availability"] != "reachable_for_profile_resolution" || got["version"] != nil {
		t.Fatalf("%v", got)
	}
}
func TestStatusCatalogIgnoresStatusStrings(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"standard":{"printer":[{"id":"A1"}]},"cloud_status":"not_logged_in","orca_cloud_status":"disabled"}`)
	}))
	defer s.Close()
	var catalog statusCatalog
	got := probe(context.Background(), bambuddy.New(s.URL, "key"), "/slicer/presets", &catalog)
	if got["state"] != "available" || len(catalog.Standard["printer"]) != 1 {
		t.Fatalf("%v %+v", got, catalog)
	}
}
