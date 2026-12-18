package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func TestSlicePlacementSurvivesRestartWithoutRepeatingUncertainMove(t *testing.T) {
	for _, tc := range []struct {
		name                                           string
		movedBeforeRestart, uncertain, reused, success bool
		moves                                          int
	}{
		{"accepted job", false, false, false, true, 1},
		{"move reply lost after commit", true, true, false, true, 0},
		{"move outcome unresolved", false, true, false, false, 0},
		{"upstream reused the job ID", false, false, true, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var submissions, moves atomic.Int32
			var moved, reused, failPreflight atomic.Bool
			moved.Store(tc.movedBeforeRestart)
			mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /api/v1/library/files/1":
					fmt.Fprint(w, `{"id":1,"filename":"source.3mf","folder_id":4}`)
				case "GET /api/v1/library/folders/4":
					fmt.Fprint(w, `{"id":4,"name":"source","parent_id":null,"is_external":false}`)
				case "GET /api/v1/library/folders/7":
					fmt.Fprint(w, `{"id":7,"name":"target","parent_id":4,"is_external":false}`)
				case "POST /api/v1/library/files/1/slice":
					submissions.Add(1)
					fmt.Fprint(w, `{"job_id":9}`)
				case "GET /api/v1/slice-jobs/9":
					created := "2026-11-29T16:19:44.833937+00:00"
					if reused.Load() {
						created = "2026-11-29T16:20:00.000000+00:00"
					}
					fmt.Fprintf(w, `{"job_id":9,"source_id":1,"kind":"library_file","created_at":%q,"status":"completed","result":{"library_file_id":2,"name":"source.gcode.3mf"}}`, created)
				case "GET /api/v1/library/files/2/download":
					http.NotFound(w, r)
				case "GET /api/v1/library/files/2":
					folder := 4
					if moved.Load() {
						folder = 7
					}
					fmt.Fprintf(w, `{"id":2,"folder_id":%d,"filename":"source.gcode.3mf","metadata":{"sliced_from_library_file_id":1}}`, folder)
				case "GET /api/v1/library/files":
					if failPreflight.Load() {
						http.Error(w, "temporary listing failure", 503)
						return
					}
					fmt.Fprint(w, `[]`)
				case "POST /api/v1/library/files/move":
					moves.Add(1)
					moved.Store(true)
					fmt.Fprint(w, `{"status":"success","moved":1,"skipped":0}`)
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer mock.Close()
			path := filepath.Join(t.TempDir(), "state.json")
			ctx := context.Background()
			client := bambuddy.New(mock.URL, "test")
			g, err := loadSliceGate(path)
			if err != nil {
				t.Fatal(err)
			}
			target := 7
			if _, err = g.submit(ctx, client, 1, struct{}{}, &target); err != nil {
				t.Fatal(err)
			}
			if tc.uncertain {
				g.placement.started = true
				if err = g.persist(); err != nil {
					t.Fatal(err)
				}
			}
			reused.Store(tc.reused)
			g, err = loadSliceGate(path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = g.submit(ctx, client, 1, struct{}{}, &target); err == nil {
				t.Fatal("duplicate submission accepted while a job awaits placement")
			}
			if tc.moves == 1 {
				failPreflight.Store(true)
				if _, err := g.status(ctx, client, 9); err == nil || g.placement.started || moves.Load() != 0 {
					t.Fatal("read failure armed the move")
				}
				failPreflight.Store(false)
				g.statePath = filepath.Join(t.TempDir(), "missing", "state.json")
				if _, err := g.status(ctx, client, 9); err == nil || g.placement.started || moves.Load() != 0 {
					t.Fatal("journal failure armed the move")
				}
				g, err = loadSliceGate(path)
				if err != nil {
					t.Fatal(err)
				}
			}
			job, err := g.status(ctx, client, 9)
			if (err == nil) != tc.success {
				t.Fatalf("status=%v err=%v", job, err)
			}
			if submissions.Load() != 1 || moves.Load() != int32(tc.moves) {
				t.Fatalf("submissions=%d moves=%d", submissions.Load(), moves.Load())
			}
			if tc.success {
				g, err = loadSliceGate(path)
				if err != nil {
					t.Fatal(err)
				}
				job, err = g.status(ctx, client, 9)
				if err != nil || moves.Load() != int32(tc.moves) {
					t.Fatalf("completed restart: %v %v", job, err)
				}
				result := job.(map[string]any)["placement"].(map[string]any)
				if result["file_id"] != 2 || result["folder_id"] != 7 || result["verified"] != true {
					t.Fatalf("unexpected placement %v", result)
				}
			}
		})
	}
}

func TestUncertainSliceSubmissionStaysBlockedAfterRestart(t *testing.T) {
	var posts atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		fmt.Fprint(w, `{"unexpected":"response"}`)
	}))
	defer mock.Close()
	path := filepath.Join(t.TempDir(), "state.json")
	ctx := context.Background()
	client := bambuddy.New(mock.URL, "test")
	g, err := loadSliceGate(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = g.submit(ctx, client, 1, struct{}{}, nil); err == nil {
		t.Fatal("ambiguous submit was accepted")
	}
	g, err = loadSliceGate(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = g.submit(ctx, client, 1, struct{}{}, nil); err == nil || !strings.Contains(err.Error(), "slice_submission_uncertain") {
		t.Fatalf("unexpected error %v", err)
	}
	if posts.Load() != 1 {
		t.Fatalf("uncertain write retried, posts=%d", posts.Load())
	}
}

func TestSliceStateDirectoryMustBeWritableAtStartup(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permissions")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	if _, err := loadSliceGate(filepath.Join(dir, "slice-jobs.json")); err == nil || !strings.Contains(err.Error(), "not writable") {
		t.Fatalf("read-only state directory accepted: %v", err)
	}
	os.Chmod(dir, 0o700)
	if _, err := loadSliceGate(filepath.Join(dir, "slice-jobs.json")); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("probe left %d entries", len(entries))
	}
}
