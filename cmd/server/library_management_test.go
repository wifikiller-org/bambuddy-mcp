package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func TestLibraryFilenameMutation(t *testing.T) {
	for _, tc := range []struct {
		name, state string
		dry, move   bool
		puts        int32
	}{
		{"rename", "updated", false, false, 1},
		{"combined", "updated", false, true, 1},
		{"preview", "validated", true, true, 0},
		{"collision", "name_conflict", true, false, 0},
		{"denied", "permission_denied", false, false, 1},
		{"stale", "precondition_failed", false, false, 0},
		{"stale_combined_name_already_applied", "precondition_failed", false, true, 0},
		{"stale_move_preview_without_new_name", "precondition_failed", true, true, 0},
		{"changed_bytes", "readback_unverified", false, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old, desired := "old.gcode.3mf", "Plate_05.gcode.3mf"
			filename, folder := old, 1
			if tc.name == "stale_combined_name_already_applied" {
				filename = desired
			}
			content := "test archive"
			var puts atomic.Int32
			client := bambuddy.New(httptestServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-API-Key") != "test" {
					t.Error("expected the shared API key")
				}
				switch {
				case r.Method == "GET" && strings.Contains(r.URL.Path, "/folders/"):
					fmt.Fprintf(w, `{"id":%s,"name":"folder","parent_id":null,"is_external":false,"can_write":true}`, filepath.Base(r.URL.Path))
				case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/files/7/download"):
					fmt.Fprint(w, content)
				case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/files/7"):
					fmt.Fprintf(w, `{"id":7,"filename":%q,"folder_id":%d,"file_size":12,"file_type":"gcode.3mf","file_path":"opaque","project_id":12,"metadata":{"slice":3}}`, filename, folder)
				case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/files"):
					if r.URL.Query().Get("folder_id") != fmt.Sprint(folder) {
						fmt.Fprint(w, `[]`)
					} else if tc.name == "collision" {
						fmt.Fprintf(w, `[{"id":7,"filename":%q,"folder_id":%d,"is_external":false},{"id":8,"filename":"plate_05.gcode.3mf","folder_id":%d}]`, filename, folder, folder)
					} else {
						fmt.Fprintf(w, `[{"id":7,"filename":%q,"folder_id":%d,"is_external":false}]`, filename, folder)
					}
				case r.Method == "PUT" && strings.HasSuffix(r.URL.Path, "/files/7"):
					puts.Add(1)
					var body struct {
						Name   string `json:"filename"`
						Folder *int   `json:"folder_id"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Name != desired || (body.Folder != nil) != tc.move {
						t.Errorf("unexpected mutation: %+v, %v", body, err)
					}
					if tc.name == "denied" {
						w.WriteHeader(403)
						return
					}
					filename = body.Name
					if body.Folder != nil {
						folder = *body.Folder
					}
					if tc.name == "changed_bytes" {
						content = "test Archive"
					}
					fmt.Fprint(w, `{}`)
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL)
					w.WriteHeader(404)
				}
			}), "test")
			target := (*int)(nil)
			if tc.move {
				destination := 2
				target = &destination
			}
			if tc.name == "stale" {
				old = "another.gcode.3mf"
			}
			in := FileRename{7, old, desired, tc.dry}
			if tc.name == "stale_move_preview_without_new_name" {
				in.ExpectedFilename = "another.gcode.3mf"
				in.NewFilename = ""
			}
			out, err := updateLibraryFilename(t.Context(), client, in, target, nil)
			if err != nil || out["state"] != tc.state || puts.Load() != tc.puts {
				t.Fatalf("unexpected result %v, %v; writes %d", out, err, puts.Load())
			}
			if tc.state == "updated" {
				if out["file_id"] != 7 || out["content_verification"] != "downloaded_sha256_unchanged" || out["moved"] != tc.move || out["verified"] != true {
					t.Fatalf("incomplete verified evidence: %v", out)
				}
				out, err = updateLibraryFilename(t.Context(), client, in, target, nil)
				if err != nil || out["state"] != "already_applied" || puts.Load() != 1 {
					t.Fatalf("repeat wrote or failed: %v %v", out, err)
				}
			}
		})
	}
	for _, name := range []string{"../file.3mf", `/file.3mf`, `C:\file.3mf`, "new.gcode.3mf", ".3mf", "bad\x7f.3mf", strings.Repeat("é", 128) + ".3mf"} {
		if validLibraryName(name, ".3mf") {
			t.Errorf("accepted invalid name %q", name)
		}
	}
}

func httptestServer(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server.URL
}

func TestFolderCleanupNeverCallsNativeDelete(t *testing.T) {
	client := bambuddy.New(httptestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/v1/library/folders" {
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			w.WriteHeader(500)
			return
		}
		fmt.Fprint(w, `[{"id":1,"name":"Root","parent_id":null,"is_external":false,"file_count":0,"children":[
			{"id":2,"name":"Branch","parent_id":1,"file_count":0,"is_external":false,"children":[{"id":3,"name":"Leaf","parent_id":2,"is_external":false,"file_count":0,"can_delete":true}]},
			{"id":4,"name":"Occupied","parent_id":1,"is_external":false,"file_count":2},
			{"id":5,"name":"External","parent_id":1,"is_external":true,"file_count":0},
			{"id":6,"name":"Linked","parent_id":1,"project_id":3,"is_external":false,"file_count":0}
		]}]`)
	}), "test")
	for _, tc := range []struct {
		id          int
		name, state string
	}{{2, "Branch", "not_empty"}, {3, "Leaf", "unsupported"}, {4, "Occupied", "not_empty"}, {5, "External", "not_deletable"}, {6, "Linked", "not_deletable"}, {3, "Stale", "precondition_failed"}} {
		out, err := deleteEmptyFolder(t.Context(), client, FolderDelete{ID: tc.id, ExpectedName: tc.name})
		if err != nil || out.(map[string]any)["state"] != tc.state {
			t.Errorf("unexpected result: %v, %v", out, err)
		}
	}
	out, err := previewFolderCleanup(t.Context(), client, FolderCleanup{1, true})
	if err != nil {
		t.Fatal(err)
	}
	rows := out.(map[string]any)["folders"].([]map[string]any)
	if len(rows) != 5 || rows[0]["could_be_visibly_empty_after_children_removed"] != true ||
		rows[1]["path"] != "Root/Branch/Leaf" || rows[1]["occupancy"] != "visibly_empty" || rows[1]["deletable"] != false {
		t.Fatalf("incorrect preview: %v", rows)
	}
}

func TestFolderRenamePreservesVisibleLinksAndContents(t *testing.T) {
	name := "Old"
	var writes atomic.Int32
	client := bambuddy.New(httptestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/library/folders":
			fmt.Fprintf(w, `[{"id":1,"name":%q,"parent_id":null,"is_external":false,"project_id":6,"archive_id":8,"can_rename":true,"children":[{"id":2,"name":"child","parent_id":1}]}]`, name)
		case "GET /api/v1/library/files":
			if r.URL.Query().Get("folder_id") != "1" || r.URL.Query().Get("recursive") != "true" {
				t.Errorf("unexpected folder scope %s", r.URL)
			}
			fmt.Fprint(w, `[{"id":13,"filename":"model.3mf","folder_id":2}]`)
		case "PUT /api/v1/library/folders/1":
			writes.Add(1)
			var payload map[string]string
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload) != 1 || payload["name"] != "New" {
				t.Errorf("unexpected folder rename payload %v %v", payload, err)
			}
			name = payload["name"]
			fmt.Fprint(w, `{}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(404)
		}
	}), "test")
	preview, err := renameFolder(t.Context(), client, FolderRename{1, "Old", "New", true})
	if err != nil || preview.(map[string]any)["state"] != "validated" || writes.Load() != 0 {
		t.Fatalf("preview: %v, %v", preview, err)
	}
	result, err := renameFolder(t.Context(), client, FolderRename{1, "Old", "New", false})
	if err != nil || result.(map[string]any)["verified"] != true || writes.Load() != 1 {
		t.Fatalf("rename: %v, %v", result, err)
	}
}

func TestNamedSlicePlacementThroughRestart(t *testing.T) {
	for _, fault := range []string{"", "conflict", "uncertain"} {
		t.Run("fault="+fault, func(t *testing.T) {
			filename, folder := "source.gcode.3mf", 1
			desired := "source_P05.gcode.3mf"
			var submitted, collision atomic.Bool
			var writes atomic.Int32
			client := bambuddy.New(httptestServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch path := r.URL.Path; {
				case r.Method == "POST" && strings.HasSuffix(path, "/files/1/slice"):
					submitted.Store(true)
					fmt.Fprint(w, `{"job_id":31}`)
				case r.Method == "GET" && strings.HasSuffix(path, "/slice-jobs/31"):
					fmt.Fprint(w, `{"job_id":31,"kind":"library_file","source_id":1,"created_at":"2026-01-01T00:00:00Z","status":"completed","result":{"library_file_id":2,"name":"source.gcode.3mf"}}`)
				case r.Method == "GET" && strings.Contains(path, "/folders/"):
					fmt.Fprintf(w, `{"id":%s,"name":"folder","parent_id":null,"is_external":false}`, filepath.Base(path))
				case r.Method == "GET" && strings.HasSuffix(path, "/files/1"):
					fmt.Fprint(w, `{"id":1,"filename":"source.3mf","folder_id":1}`)
				case r.Method == "GET" && strings.HasSuffix(path, "/files/2"):
					fmt.Fprintf(w, `{"id":2,"filename":%q,"folder_id":%d,"file_size":12,"file_hash":%q,"file_type":"gcode.3mf","file_path":"opaque","project_id":null,"metadata":{"sliced_from_library_file_id":1}}`, filename, folder, digest([]byte("test archive")))
				case r.Method == "GET" && strings.HasSuffix(path, "/files/2/download"):
					fmt.Fprint(w, "test archive")
				case r.Method == "GET" && strings.HasSuffix(path, "/files"):
					switch requested := r.URL.Query().Get("folder_id"); {
					case requested == "2" && collision.Load():
						fmt.Fprintf(w, `[{"id":10,"filename":%q,"folder_id":2,"is_external":false}]`, desired)
					case requested == fmt.Sprint(folder) && submitted.Load():
						fmt.Fprintf(w, `[{"id":2,"filename":%q,"folder_id":%d,"is_external":false}]`, filename, folder)
					default:
						fmt.Fprint(w, `[]`)
					}
				case r.Method == "PUT" && strings.HasSuffix(path, "/files/2"):
					writes.Add(1)
					if fault == "uncertain" {
						w.WriteHeader(500)
						return
					}
					filename, folder = desired, 2
					fmt.Fprint(w, `{}`)
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL)
					w.WriteHeader(404)
				}
			}), "test")
			ctx := context.Background()
			journal := filepath.Join(t.TempDir(), "slice.json")
			g, err := loadSliceGate(journal)
			if err != nil {
				t.Fatal(err)
			}
			collision.Store(true)
			destination := 2
			if _, err := g.submitWithNaming(ctx, client, 1, struct{}{}, &destination, sliceNaming{strategy: "plate", plate: 5}); err == nil || submitted.Load() {
				t.Fatalf("submission ignored preflight collision: %v", err)
			}
			collision.Store(false)
			v, err := g.submitWithNaming(ctx, client, 1, struct{}{}, &destination, sliceNaming{strategy: "plate", plate: 5})
			if err != nil || v.(map[string]any)["requested_filename"] != desired {
				t.Fatalf("submission: %v, %v", v, err)
			}
			collision.Store(fault == "conflict")
			for i := range 2 {
				g, err = loadSliceGate(journal)
				if err != nil {
					t.Fatal(err)
				}
				v, err := g.status(ctx, client, 31)
				if err != nil {
					t.Fatal(err)
				}
				job := v.(map[string]any)
				placed := job["placement"].(map[string]any)
				if job["technical_status"] != "completed" || placed["requested_filename"] != desired {
					t.Fatalf("job outcome: %v", job)
				}
				switch fault {
				case "":
					if placed["verified"] != true || placed["filename"] != desired || placed["original_filename"] != "source.gcode.3mf" || writes.Load() != 1 {
						t.Fatalf("placement was not verified exactly once: %v, writes=%d", placed, writes.Load())
					}
				case "conflict":
					if placed["state"] != "name_conflict" || writes.Load() != 0 {
						t.Fatalf("collision not blocked: %v", placed)
					}
				case "uncertain":
					if placed["verified"] != false || writes.Load() != 1 || (i == 1 && placed["state"] != "readback_unverified") {
						t.Fatalf("uncertain placement was not blocked: %v, writes=%d", placed, writes.Load())
					}
				}
			}
		})
	}
	for _, tc := range []struct {
		n    sliceNaming
		want string
	}{{sliceNaming{strategy: "plate", plate: 3}, "source_P03.gcode.3mf"}, {sliceNaming{filename: "whole.gcode.3mf", strategy: "plate"}, "whole.gcode.3mf"}} {
		if got, err := tc.n.resolve("source.3mf"); err != nil || got != tc.want {
			t.Errorf("resolved %q, %v; want %q", got, err, tc.want)
		}
	}
	if _, err := (sliceNaming{strategy: "plate"}).resolve("source.3mf"); err == nil {
		t.Error("accepted plate strategy for a multi-plate result")
	}
}
