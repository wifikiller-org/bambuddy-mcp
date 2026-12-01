package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

// archiveMock simulates the BamBuddy 1.3.2 archive and library routes used by
// the archive and reconstruction tools. Every write other than a library
// upload, and every printer or queue route, fails the test.
type archiveMock struct {
	t           *testing.T
	mu          sync.Mutex
	sliced      []byte
	uploads     map[int][]byte
	names       map[int]string
	failUpload  bool
	corruptRead bool
	// afterUpload runs once a library upload has been stored.
	afterUpload func(m *archiveMock)
	sourceGone  bool
	writes      []string
}

func newArchiveMock(t *testing.T) (*archiveMock, *httptest.Server) {
	m := &archiveMock{t: t, sliced: testfixtures.Zip(testfixtures.SlicedProject()), uploads: map[int][]byte{}, names: map[int]string{}}
	srv := httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(srv.Close)
	return m, srv
}

func (m *archiveMock) archive(id int) map[string]any {
	a := map[string]any{"id": id, "filename": "Zwift Laptop Stand.gcode.3mf", "print_name": "Zwift Laptop Stand", "printer_id": 1, "project_id": 3,
		"project_name": "Zwift", "status": "completed", "plate_id": 1, "created_at": "2026-11-20T10:00:00Z", "file_size": len(m.sliced),
		"content_hash": digest(m.sliced), "print_time_seconds": 7200, "filament_used_grams": 80.5, "filament_type": "PETG", "filament_color": "#1E90FF",
		"layer_height": 0.2, "nozzle_diameter": 0.4, "nozzle_temperature": 245, "bed_temperature": 60, "bed_type": "Textured PEI Plate",
		"actual_time_seconds": 7500, "run_count": 1, "latest_run_id": 900, "photos": []string{"finish.jpg"}, "notes": "Grid infill", "thumbnail_path": "t.png",
		"source_3mf_path": nil, "extra_data": map[string]any{"printable_objects": map[string]any{"1": "a"}}}
	if id == 16 {
		a["content_hash"], a["filename"], a["project_id"] = nil, "Orphan.gcode.3mf", nil
	}
	return a
}

func (m *archiveMock) serve(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/api/v1")
	if r.Method != "GET" {
		m.writes = append(m.writes, r.Method+" "+path)
	}
	if strings.HasPrefix(path, "/printers") && r.Method != "GET" || strings.Contains(path, "queue") || strings.HasSuffix(path, "/reprint") || strings.HasSuffix(path, "/slice") {
		m.t.Errorf("forbidden printer, queue or slice route %s %s", r.Method, path)
		http.Error(w, "forbidden", 500)
		return
	}
	write := func(v any) { json.NewEncoder(w).Encode(v) }
	switch {
	case r.Method == "GET" && path == "/archives/":
		offset := r.URL.Query().Get("offset")
		if offset == "0" {
			a, b := m.archive(14), m.archive(16)
			b["status"], b["filament_type"], b["created_at"] = "failed", "PLA", "2026-11-25T10:00:00Z"
			write([]any{a, b})
		} else {
			write([]any{m.archive(17)})
		}
	case r.Method == "GET" && path == "/archives/search":
		if r.URL.Query().Get("q") != "Zwift" || r.URL.Query().Get("status") != "completed" {
			m.t.Errorf("search query %s", r.URL.RawQuery)
		}
		write([]any{m.archive(14)})
	case r.Method == "GET" && (path == "/archives/14" || path == "/archives/16"):
		var id int
		fmt.Sscanf(path, "/archives/%d", &id)
		write(m.archive(id))
	case r.Method == "GET" && path == "/archives/99":
		http.Error(w, "missing", 404)
	case r.Method == "GET" && path == "/archives/15":
		write(m.archive(14))
	case r.Method == "GET" && path == "/archives/14/runs":
		write(map[string]any{"items": []any{map[string]any{"id": 900, "archive_id": 14, "status": "completed", "duration_seconds": 7500, "filament_used_grams": 81.2, "estimate_seconds": 7200}}, "total": 1})
	case r.Method == "GET" && path == "/archives/14/plates":
		write(map[string]any{"plates": []any{map[string]any{"index": 1}}})
	case r.Method == "GET" && path == "/archives/14/filament-requirements":
		write(map[string]any{"filaments": []any{map[string]any{"slot_id": 1, "type": "PETG"}}})
	case r.Method == "GET" && path == "/archives/14/download":
		if m.sourceGone {
			http.Error(w, "unavailable", 503)
			return
		}
		w.Write(m.sliced)
	case r.Method == "GET" && strings.HasPrefix(path, "/archives/16/"):
		http.Error(w, "missing", 404)
	case r.Method == "GET" && path == "/library/folders/by-archive/14":
		write([]any{})
	case r.Method == "GET" && path == "/library/folders":
		write([]any{map[string]any{"id": 3, "name": "Zwift", "parent_id": nil, "can_write": true, "is_external": false,
			"children": []any{map[string]any{"id": 40, "name": "V02_Waterbottle_Holder_PETG_Gyroid", "parent_id": 3, "can_write": true, "is_external": false}}}})
	case r.Method == "GET" && (path == "/library/folders/40" || path == "/library/folders/3"):
		id := 40
		if path == "/library/folders/3" {
			id = 3
		}
		write(map[string]any{"id": id, "name": "folder", "parent_id": nil, "can_write": true, "is_external": false})
	case r.Method == "GET" && path == "/library/files":
		q := r.URL.Query()
		switch {
		case q.Get("project_id") == "3" || q.Get("folder_id") == "3":
			write([]any{map[string]any{"id": 56, "filename": "Zwift Laptop Stand.gcode.3mf", "folder_id": 3}, map[string]any{"id": 31, "filename": "Zwift Laptop Stand.3mf", "folder_id": 3}})
		case q.Get("folder_id") == "40":
			rows := []any{map[string]any{"id": 61, "filename": "Existing.3mf", "folder_id": 40}}
			for id, name := range m.names {
				rows = append(rows, map[string]any{"id": id, "filename": name, "folder_id": 40})
			}
			write(rows)
		default:
			write([]any{})
		}
	case r.Method == "GET" && path == "/library/files/56":
		write(map[string]any{"id": 56, "filename": "Zwift Laptop Stand.gcode.3mf", "folder_id": 3, "file_size": len(m.sliced), "file_hash": digest(m.sliced)})
	case r.Method == "GET" && path == "/library/files/31":
		write(map[string]any{"id": 31, "filename": "Zwift Laptop Stand.3mf", "folder_id": 3, "file_size": 10, "file_hash": "other"})
	case r.Method == "GET" && path == "/library/files/56/download":
		w.Write(m.sliced)
	case r.Method == "POST" && path == "/library/files":
		if m.failUpload {
			http.Error(w, "disk full", 500)
			return
		}
		_, params, _ := strings.Cut(r.Header.Get("Content-Type"), "boundary=")
		part, err := multipart.NewReader(r.Body, params).NextPart()
		if err != nil {
			m.t.Fatal(err)
		}
		data, _ := io.ReadAll(part)
		id := 70 + len(m.uploads)
		m.uploads[id], m.names[id] = data, part.FileName()
		if m.afterUpload != nil {
			m.afterUpload(m)
		}
		write(map[string]any{"id": id, "filename": part.FileName()})
	case r.Method == "GET" && strings.HasPrefix(path, "/library/files/7"):
		var id int
		suffix := ""
		fmt.Sscanf(path, "/library/files/%d", &id)
		if strings.HasSuffix(path, "/download") {
			suffix = "download"
		}
		data, ok := m.uploads[id]
		if !ok {
			http.Error(w, "missing", 404)
			return
		}
		if suffix == "download" {
			if m.corruptRead {
				data = append([]byte(nil), data...)
				data[len(data)-1] ^= 1
			}
			w.Write(data)
			return
		}
		write(map[string]any{"id": id, "filename": m.names[id], "folder_id": 40, "file_size": len(data), "file_hash": digest(data)})
	default:
		m.t.Errorf("unexpected request %s %s", r.Method, r.URL)
		http.Error(w, "unexpected", 404)
	}
}

func callToolError(t *testing.T, session *mcp.ClientSession, ctx context.Context, name string, args map[string]any) string {
	t.Helper()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return err.Error()
	}
	if !result.IsError {
		t.Fatalf("%s unexpectedly succeeded", name)
	}
	text := ""
	for _, c := range result.Content {
		if msg, ok := c.(*mcp.TextContent); ok {
			text += msg.Text
		}
	}
	return text
}

func TestArchiveListingFiltersAndPagination(t *testing.T) {
	_, srv := newArchiveMock(t)
	session, ctx := projectTestSession(t, srv.URL)
	page := callProjectTest(t, session, ctx, "list_archives", map[string]any{"limit": 2, "material": "petg", "status": "completed"})
	items := page["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != float64(14) || page["next_offset"] != float64(2) || page["upstream_page_size"] != float64(2) {
		t.Fatalf("page %+v", page)
	}
	page = callProjectTest(t, session, ctx, "list_archives", map[string]any{"limit": 2, "offset": 2})
	if page["next_offset"] != nil || len(page["items"].([]any)) != 1 {
		t.Fatalf("last page %+v", page)
	}
	page = callProjectTest(t, session, ctx, "list_archives", map[string]any{"limit": 2, "sort": "oldest"})
	if page["items"].([]any)[0].(map[string]any)["id"] != float64(14) {
		t.Fatalf("sort %+v", page)
	}
	search := callProjectTest(t, session, ctx, "list_archives", map[string]any{"query": "Zwift", "status": "completed"})
	if len(search["items"].([]any)) != 1 || search["sort"] != "relevance" {
		t.Fatalf("search %+v", search)
	}
	for _, args := range []map[string]any{{"query": "Z"}, {"query": "Zwift", "date_from": "2026-01-01"}, {"date_from": "01.01.2026"}, {"limit": 500}, {"sort": "random"}} {
		callToolError(t, session, ctx, "list_archives", args)
	}
}

func TestGetArchiveSeparatesPlannedRecordedAndLibraryEvidence(t *testing.T) {
	_, srv := newArchiveMock(t)
	session, ctx := projectTestSession(t, srv.URL)
	a := callProjectTest(t, session, ctx, "get_archive", map[string]any{"archive_id": 14})
	planned := a["planned_slicer_values"].(map[string]any)
	recorded := a["recorded_print_values"].(map[string]any)
	if planned["bed_temperature"] != float64(60) || recorded["latest_run"].(map[string]any)["actual_time_seconds"] != float64(7500) ||
		recorded["all_runs_aggregate"].(map[string]any)["run_count"] != float64(1) || recorded["first_run"].(map[string]any)["energy_kwh"].(map[string]any)["available"] != false || recorded["temperatures"].(map[string]any)["available"] != false {
		t.Fatalf("planned/recorded %+v %+v", planned, recorded)
	}
	library := a["library_files"].(map[string]any)
	matches := library["matches"].([]any)
	if library["state"] != "verified" || len(matches) != 1 || matches[0].(map[string]any)["library_file_id"] != float64(56) {
		t.Fatalf("library %+v", library)
	}
	if a["rating"].(map[string]any)["available"] != false || a["plates"] == nil {
		t.Fatalf("archive %+v", a)
	}
	orphan := callProjectTest(t, session, ctx, "get_archive", map[string]any{"archive_id": 16})
	if orphan["library_files"].(map[string]any)["state"] != "unknown: archive has no content hash" || orphan["plates"].(map[string]any)["available"] != false {
		t.Fatalf("orphan %+v", orphan)
	}
	if msg := callToolError(t, session, ctx, "get_archive", map[string]any{"archive_id": 15}); !strings.Contains(msg, "merged into archive 14") {
		t.Fatalf("alias: %s", msg)
	}
	if msg := callToolError(t, session, ctx, "get_archive", map[string]any{"archive_id": 99}); !strings.Contains(msg, "404") {
		t.Fatalf("missing: %s", msg)
	}
	runs := callProjectTest(t, session, ctx, "get_archive_print_runs", map[string]any{"archive_id": 14})
	if runs["total"] != float64(1) {
		t.Fatalf("runs %+v", runs)
	}
}

func TestInspectArchive3MFUsesExplicitNamespaces(t *testing.T) {
	_, srv := newArchiveMock(t)
	session, ctx := projectTestSession(t, srv.URL)
	for _, ref := range []map[string]any{{"source_type": "archive", "source_id": 14}, {"source_type": "library", "source_id": 56}} {
		v := callProjectTest(t, session, ctx, "inspect_archive_3mf", ref)
		pkg := v["package"].(map[string]any)
		instances := v["instances"].([]any)
		settings := v["settings"].(map[string]any)
		if pkg["contains_slicing_artifacts"] != true || len(instances) != 4 || settings["strength"].(map[string]any)["sparse_infill_pattern"] != "grid" ||
			v["slice_report"].(map[string]any)["total_seconds"] != float64(10800) || len(v["painting"].([]any)) != 1 || !strings.Contains(v["id_scope"].(string), fmt.Sprint(ref["source_type"])) {
			t.Fatalf("%v: %+v", ref, v)
		}
	}
	if msg := callToolError(t, session, ctx, "inspect_archive_3mf", map[string]any{"source_type": "job", "source_id": 14}); !strings.Contains(msg, "source_type") {
		t.Fatal(msg)
	}
	if msg := callToolError(t, session, ctx, "inspect_archive_3mf", map[string]any{"source_type": "archive", "source_id": 16}); !strings.Contains(msg, "no downloadable 3MF") {
		t.Fatal(msg)
	}
	if msg := callToolError(t, session, ctx, "inspect_archive_3mf", map[string]any{"source_type": "archive_source", "source_id": 14}); !strings.Contains(msg, "no attached source") {
		t.Fatal(msg)
	}
}

func acceptanceArgs() map[string]any {
	return map[string]any{"source_type": "archive", "source_id": 14,
		"selection":        map[string]any{"instances": []any{map[string]any{"object_id": 4, "instance_id": 0}}, "layout": "single_plate"},
		"changes":          map[string]any{"sparse_infill_pattern": "gyroid"},
		"filament_changes": []any{map[string]any{"position": 1, "key": "overhang_fan_speed", "value": 60}},
		"filename":         "Zwift_Waterbottle_Holder_PETG_Gyroid_V02.3mf", "folder_id": 40}
}

func TestEditableProjectFromArchiveEndToEnd(t *testing.T) {
	mock, srv := newArchiveMock(t)
	session, ctx := projectTestSession(t, srv.URL)
	args := acceptanceArgs()
	preview := callProjectTest(t, session, ctx, "preview_editable_project", args)
	if preview["destination"].(map[string]any)["state"] != "available" || preview["slice_preflight"].(map[string]any)["state"] != "passed" {
		t.Fatalf("preview %+v", preview)
	}
	changed := preview["settings_comparison"].(map[string]any)["changed_keys"].([]any)
	if fmt.Sprint(changed) != "[different_settings_to_system overhang_fan_speed sparse_infill_pattern wipe_tower_x wipe_tower_y]" {
		t.Fatalf("changed keys %v", changed)
	}
	if len(mock.writes) != 0 {
		t.Fatalf("preview wrote: %v", mock.writes)
	}
	args["expected_source_sha256"] = preview["source_sha256"]
	args["expected_result_sha256"] = preview["result_sha256"]
	created := callProjectTest(t, session, ctx, "create_editable_project", args)
	copyResult := created["copy"].(map[string]any)
	if copyResult["verified"] != true || copyResult["file_id"] != float64(70) || created["original"].(map[string]any)["state"] != "unchanged" {
		t.Fatalf("created %+v", created)
	}
	stored := mock.uploads[70]
	p, err := analysis.OpenProjectArchive(stored)
	if err != nil || p.Sliced {
		t.Fatalf("stored project sliced=%v err=%v", p != nil && p.Sliced, err)
	}
	cfg, _ := analysis.ReadProjectConfig(p)
	for key, want := range map[string]string{"sparse_infill_pattern": `"gyroid"`, "overhang_fan_speed": `["60"]`, "wall_loops": `"5"`, "sparse_infill_density": `"20%"`,
		"nozzle_temperature": `["245"]`, "fan_min_speed": `["10"]`, "filament_max_volumetric_speed": `["9"]`, "support_interface_speed": `["80"]`} {
		if got := strings.Join(strings.Fields(string(cfg[key])), ""); got != want {
			t.Errorf("%s = %s, want %s", key, got, want)
		}
	}
	if got := strings.Join(strings.Fields(string(cfg["different_settings_to_system"])), ""); got != `["wall_loops;sparse_infill_density;sparse_infill_pattern","overhang_fan_speed",""]` {
		t.Errorf("override groups %s", cfg["different_settings_to_system"])
	}
	layout, _ := analysis.InspectProjectInstances(stored, p)
	if len(layout.Instances) != 1 || layout.Instances[0].Dimensions != (analysis.XYZ{X: 140, Y: 80, Z: 40}) || layout.Instances[0].Rotation.Z != 90 {
		t.Fatalf("layout %+v", layout)
	}
	if len(mock.writes) != 1 || mock.writes[0] != "POST /library/files" {
		t.Fatalf("writes %v", mock.writes)
	}
	// The same filename now collides; nothing is written again.
	msg := callToolError(t, session, ctx, "create_editable_project", args)
	if !strings.Contains(msg, "already contains filename") || len(mock.writes) != 1 {
		t.Fatalf("collision: %s %v", msg, mock.writes)
	}
}

func TestEditableProjectRefusesUnsafeWrites(t *testing.T) {
	mock, srv := newArchiveMock(t)
	session, ctx := projectTestSession(t, srv.URL)
	args := acceptanceArgs()
	args["expected_source_sha256"] = strings.Repeat("0", 64)
	if msg := callToolError(t, session, ctx, "create_editable_project", args); !strings.Contains(msg, "source hash differs") {
		t.Fatal(msg)
	}
	args["expected_source_sha256"] = digest(mock.sliced)
	args["expected_result_sha256"] = strings.Repeat("1", 64)
	if msg := callToolError(t, session, ctx, "create_editable_project", args); !strings.Contains(msg, "differs from the preview") {
		t.Fatal(msg)
	}
	delete(args, "expected_result_sha256")
	for name, mutate := range map[string]func(map[string]any){
		"gcode name":  func(a map[string]any) { a["filename"] = "Copy.gcode.3mf" },
		"source name": func(a map[string]any) { a["filename"] = "Zwift Laptop Stand.gcode.3mf" },
		"collision":   func(a map[string]any) { a["filename"] = "existing.3MF" },
		"no folder":   func(a map[string]any) { delete(a, "folder_id") },
		"bad instance": func(a map[string]any) {
			a["selection"] = map[string]any{"instances": []any{map[string]any{"object_id": 6, "instance_id": 3}}}
		},
		"bad value": func(a map[string]any) {
			a["filament_changes"] = []any{map[string]any{"position": 1, "key": "overhang_fan_speed", "value": 160}}
		},
		"wrong scope": func(a map[string]any) { a["changes"] = map[string]any{"overhang_fan_speed": 60} },
		"bad position": func(a map[string]any) {
			a["filament_changes"] = []any{map[string]any{"position": 2, "key": "fan_max_speed", "value": 60}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := acceptanceArgs()
			a["expected_source_sha256"] = digest(mock.sliced)
			mutate(a)
			callToolError(t, session, ctx, "create_editable_project", a)
		})
	}
	if len(mock.writes) != 0 {
		t.Fatalf("writes %v", mock.writes)
	}
	mock.failUpload = true
	if msg := callToolError(t, session, ctx, "create_editable_project", args); !strings.Contains(msg, "outcome unconfirmed") {
		t.Fatal(msg)
	}
	mock.failUpload, mock.corruptRead = false, true
	if msg := callToolError(t, session, ctx, "create_editable_project", args); !strings.Contains(msg, "byte readback unconfirmed") {
		t.Fatal(msg)
	}
}

func TestEditableProjectFailsWithoutUnchangedSourceReadback(t *testing.T) {
	for name, after := range map[string]func(m *archiveMock){
		"source changed": func(m *archiveMock) {
			members := testfixtures.SlicedProject()
			members["Metadata/vendor_extension.bin"] = "changed by another writer"
			m.sliced = testfixtures.Zip(members)
		},
		"readback failed": func(m *archiveMock) { m.sourceGone = true },
	} {
		t.Run(name, func(t *testing.T) {
			mock, srv := newArchiveMock(t)
			session, ctx := projectTestSession(t, srv.URL)
			args := acceptanceArgs()
			args["expected_source_sha256"] = digest(mock.sliced)
			mock.afterUpload = after
			msg := callToolError(t, session, ctx, "create_editable_project", args)
			if !strings.Contains(msg, "copy saved as library file 70") || !strings.Contains(msg, "do not repeat the upload") || len(mock.uploads) != 1 {
				t.Fatalf("%s: %s", name, msg)
			}
		})
	}
}
