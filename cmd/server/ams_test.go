package main

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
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
		{amsTray{}, "slot_status_unverified"},
		{amsTray{CalibrationIndex: &idx, K: &k}, "slot_k_source_unverified"},
		{amsTray{CalibrationIndex: new(int), K: &k}, "stored_assignment_and_slot_status_differ"},
	} {
		got, err := compareSlotK(context.Background(), c, 1, 3, "0.2", tt.tray)
		if err != nil || got["state"] != tt.want {
			t.Fatalf("want %s got %v %v", tt.want, got, err)
		}
	}
}

func TestTrayPresence(t *testing.T) {
	id, empty, loaded := 1, 9, 3
	yes, no := true, false
	for _, tt := range []struct {
		tray amsTray
		want bool
	}{
		{amsTray{ID: &id, Exists: &yes, State: &empty}, true},
		{amsTray{ID: &id, Exists: &no, State: &loaded, Material: "PETG"}, false},
		{amsTray{ID: &id, State: &empty, Material: "PETG"}, false},
		{amsTray{ID: &id, State: &loaded, Material: "PETG"}, true},
		{amsTray{}, false},
	} {
		if got := trayPresent(tt.tray); got != tt.want {
			t.Errorf("tray %+v: presence = %v, want %v", tt.tray, got, tt.want)
		}
	}
}

func ams3MF(t *testing.T, cfg, gcodePath, gcode string) []byte {
	t.Helper()
	const sliceInfo = `<config><plate><metadata key="index" value="1"/><metadata key="prediction" value="60"/><metadata key="weight" value="1"/></plate></config>`
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for path, content := range map[string]string{
		"Metadata/project_settings.config": cfg,
		"Metadata/slice_info.config":       sliceInfo,
		gcodePath:                          gcode,
	} {
		w, err := z.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fmt.Fprint(w, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestValidateAMSMappingWithSlicedProject(t *testing.T) {
	const cfg = `{"filament_settings_id":["Generic PETG @BBL A1 0.2 nozzle","Generic PETG @BBL A1 0.2 nozzle"],"filament_type":["PETG","PETG"],"nozzle_diameter":["0.2"]}`
	const gcode = "; CHANGE_LAYER\nG1 X10 Y10 E0.5\n"
	const status = `{"id":1,"connected":true,"nozzles":[{"nozzle_diameter":"0.2"}],"ams":[{"id":0,"module_type":"AMS Lite","tray":[{"id":1,"tray_type":"PETG","tray_color":"6599CCFF","tray_sub_brands":"Generic PETG","exists":true,"state":9,"cali_idx":601,"k":0.025}]}]}`
	const kPath = "/api/v1/inventory/spools/3/k-profiles"
	const storedK = `[{"printer_id":1,"extruder":0,"nozzle_diameter":"0.2","cali_idx":601,"name":"K preset","k_value":0.025}]`
	archives := map[string][]byte{
		"/api/v1/library/files/8/download":  ams3MF(t, cfg, "Metadata/plate_1.gcode", gcode),
		"/api/v1/library/files/9/download":  zipPreset(t, "Metadata/project_settings.config", cfg),
		"/api/v1/library/files/10/download": ams3MF(t, cfg, "Metadata/plate_2.gcode", gcode),
		"/api/v1/library/files/11/download": ams3MF(t, cfg, "Metadata/plate_1.gcode", " \n"),
		"/api/v1/library/files/12/download": ams3MF(t, strings.ReplaceAll(cfg, "Generic PETG @BBL A1 0.2 nozzle", "Generic PETG"), "Metadata/plate_1.gcode", gcode),
	}
	responses := map[string]string{
		"/api/v1/printers/1":                          `{"model":"A1"}`,
		"/api/v1/printers/1/status":                   status,
		"/api/v1/inventory/assignments":               `[{"printer_id":1,"ams_id":0,"tray_id":1,"spool_id":3,"spool":{"rgba":"#6599CC"}}]`,
		"/api/v1/inventory/spools/3":                  `{"material":"PETG"}`,
		"/api/v1/inventory/spools/3/filament-presets": `[{"printer_model":"A1","nozzle_diameter":"0.2","slicer_filament_name":"Generic PETG"}]`,
		kPath:                           `[]`,
		"/api/v1/printers/1/kprofiles/": `{"profiles":[{"slot_id":601,"extruder_id":0,"nozzle_diameter":"0.2","name":"K preset","k_value":"0.025"}]}`,
		"/api/v1/slicer/presets":        `{"standard":{"printer":[{"id":"a1","name":"Bambu Lab A1 0.2 nozzle"}],"filament":[{"id":"petg","name":"Generic PETG @BBL A1 0.2 nozzle","filament_type":"PETG"}]}}`,
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected mutation %s", r.Method)
		}
		if output, ok := archives[r.URL.Path]; ok {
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
		SpoolPreview: SpoolPreview{Printer: Preset{Source: "standard", ID: "a1"}, Resolution: SpoolResolution{PrinterModel: "A1", Nozzle: "0.2", Spools: []SpoolSelection{{ID: 3}, {ID: 3}}}},
		ID:           8,
		Slots:        []explicitSlot{{AMS: &ams, Tray: &tray}, {AMS: &ams, Tray: &tray}},
	}
	got, err := validateAMSMapping(context.Background(), c, in)
	if err != nil || got.(map[string]any)["checks_match"] != true {
		t.Fatalf("expected match, got %v %v", got, err)
	}
	slots := got.(map[string]any)["slots"].([]map[string]any)
	if len(slots) != 2 || slots[0]["position"] != 1 || slots[1]["position"] != 2 {
		t.Fatalf("expected two ordered reports, got %v", slots)
	}
	for _, tt := range []struct {
		id   int
		want string
	}{{9, "no valid sliced-plate metadata"}, {10, "missing archive member: Metadata/plate_1.gcode"}, {11, "empty G-code"}} {
		bad := in
		bad.ID = tt.id
		if _, err := validateAMSMapping(context.Background(), c, bad); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("file %d: want %q, got %v", tt.id, tt.want, err)
		}
	}
	shortName := in
	shortName.ID = 12
	got, err = validateAMSMapping(context.Background(), c, shortName)
	if err != nil || got.(map[string]any)["checks_match"] != false {
		t.Fatalf("embedded name must match the full catalog name: %v %v", got, err)
	}

	// Use a separate server for the stored-K case so fixtures stay immutable during requests.
	withK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == kPath && r.Method == "GET" {
			fmt.Fprint(w, storedK)
			return
		}
		s.Config.Handler.ServeHTTP(w, r)
	}))
	defer withK.Close()
	got, err = validateAMSMapping(context.Background(), bambuddy.New(withK.URL, "test"), in)
	if err != nil || got.(map[string]any)["checks_match"] != false {
		t.Fatalf("matching K of unknown provenance must not pass: %v %v", got, err)
	}

	in.Resolution.Spools[1].ID = 4
	if _, err := validateAMSMapping(context.Background(), c, in); err == nil || !strings.Contains(err.Error(), "different spool") {
		t.Fatalf("expected conflicting spool error, got %v", err)
	}
	in.Slots[0].Tray = nil
	if _, err = validateAMSMapping(context.Background(), c, in); err == nil {
		t.Fatal("accepted omitted tray")
	}
}
