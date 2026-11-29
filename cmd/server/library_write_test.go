package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func TestCreateFolderReusesExactSibling(t *testing.T) {
	const root = `{"id":4,"name":"Model","parent_id":null,"can_write":true,"is_external":false}`
	const child = `{"id":7,"name":"V1","parent_id":4,"can_write":true,"is_external":false}`
	posts := 0
	parent := 4
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/library/folders/4":
			fmt.Fprint(w, root)
		case "GET /api/v1/library/folders/7":
			fmt.Fprint(w, child)
		case "GET /api/v1/library/folders":
			node := strings.TrimSuffix(root, "}")
			// A directory with the same name under a different parent is unrelated.
			children := ""
			if posts > 0 {
				children = child
			}
			fmt.Fprintf(w, `[%s,"children":[%s]},{"id":9,"name":"V1","parent_id":null}]`, node, children)
		case "POST /api/v1/library/folders":
			posts++
			var body FolderCreate
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Name != "V1" || body.ParentID == nil || *body.ParentID != parent {
				t.Errorf("unexpected create request: %+v %v", body, err)
			}
			fmt.Fprint(w, child)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
	}))
	defer srv.Close()
	c := bambuddy.New(srv.URL, "key")
	for _, reuse := range []bool{false, true} {
		got, err := ensureFolder(context.Background(), c, FolderCreate{Name: "V1", ParentID: &parent})
		if err != nil || got.(map[string]any)["folder_id"] != 7 || got.(map[string]any)["reused"] != reuse {
			t.Fatalf("reuse %t: %v, %v", reuse, got, err)
		}
	}
	if posts != 1 {
		t.Fatalf("create requests: %d", posts)
	}
	if _, err := ensureFolder(context.Background(), c, FolderCreate{Name: "v1", ParentID: &parent}); err == nil {
		t.Fatal("accepted differently-cased sibling")
	}
	if posts != 1 {
		t.Fatalf("unexpected create request: %d", posts)
	}
}

func TestFolderUploadChecksDestinationAndBytes(t *testing.T) {
	for _, tc := range []struct {
		name, listing, stored   string
		actualFolder, wantPosts int
		wantError               string
	}{
		{"success", `[]`, "test", 7, 1, ""},
		{"collision", `[{"id":5,"filename":"MODEL.3mf","folder_id":7}]`, "test", 7, 0, "already contains"},
		{"wrong folder", `[]`, "test", 8, 1, "metadata readback unconfirmed"},
		{"different bytes", `[]`, "tEst", 7, 1, "byte readback unconfirmed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			posts := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /api/v1/library/folders/7":
					fmt.Fprint(w, `{"id":7,"name":"V1","parent_id":4,"can_write":true,"is_external":false}`)
				case "GET /api/v1/library/files":
					if r.URL.Query().Get("folder_id") != "7" || r.URL.Query().Get("recursive") != "false" {
						t.Errorf("wrong listing query %s", r.URL)
					}
					fmt.Fprint(w, tc.listing)
				case "POST /api/v1/library/files":
					posts++
					if r.URL.Query().Get("folder_id") != "7" {
						t.Errorf("wrong multipart upload query %s", r.URL)
					}
					part, h, err := r.FormFile("file")
					if err != nil {
						t.Error(err)
						return
					}
					defer part.Close()
					b, err := io.ReadAll(part)
					if err != nil || h.Filename != "Model.3mf" || string(b) != "test" {
						t.Errorf("wrong part %q %q %v", h.Filename, b, err)
					}
					fmt.Fprint(w, `{"id":8,"filename":"Model.3mf"}`)
				case "GET /api/v1/library/files/8":
					fmt.Fprintf(w, `{"id":8,"filename":"Model.3mf","folder_id":%d}`, tc.actualFolder)
				case "GET /api/v1/library/files/8/download":
					fmt.Fprint(w, tc.stored)
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL)
				}
			}))
			defer srv.Close()
			folder := 7
			got, err := uploadVerified(context.Background(), bambuddy.New(srv.URL, "key"), 1, "Model.3mf", []byte("test"), &folder)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("want %q, got %v", tc.wantError, err)
				}
			} else if err != nil || got["verified"] != true || got["sha256"] != digest([]byte("test")) {
				t.Fatalf("wrong upload readback: %v %v", got, err)
			}
			if posts != tc.wantPosts {
				t.Fatalf("POST count %d, want %d", posts, tc.wantPosts)
			}
		})
	}
}

func TestSlicePlacementMovesOnlyExactResultOnce(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		source, target, resultSource int
		fail                         bool
		wantPosts                    int
	}{
		{"different folder", 4, 7, 1, false, 1},
		{"same folder", 7, 7, 1, false, 0},
		{"same folder collision", 7, 7, 1, true, 0},
		{"wrong provenance", 4, 7, 99, true, 0},
		{"move readback failure", 4, 7, 1, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			posts := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /api/v1/slice-jobs/9":
					fmt.Fprint(w, `{"job_id":9,"source_id":1,"kind":"library_file","status":"completed","result":{"library_file_id":2,"name":"Model.gcode.3mf"}}`)
				case "GET /api/v1/library/files/2/download":
					http.NotFound(w, r)
				case "GET /api/v1/library/files/2":
					folder := tc.source
					if posts > 0 && !tc.fail {
						folder = tc.target
					}
					fmt.Fprintf(w, `{"id":2,"folder_id":%d,"filename":"Model.gcode.3mf","metadata":{"sliced_from_library_file_id":%d}}`, folder, tc.resultSource)
				case "GET /api/v1/library/folders/7":
					fmt.Fprint(w, `{"id":7,"name":"V1","parent_id":4,"can_write":true,"is_external":false}`)
				case "GET /api/v1/library/files":
					if tc.name == "same folder collision" {
						fmt.Fprint(w, `[{"id":2,"filename":"Model.gcode.3mf","folder_id":7},{"id":3,"filename":"model.gcode.3mf","folder_id":7}]`)
					} else if tc.source == tc.target {
						fmt.Fprint(w, `[{"id":2,"filename":"Model.gcode.3mf","folder_id":7}]`)
					} else {
						fmt.Fprint(w, `[]`)
					}
				case "POST /api/v1/library/files/move":
					posts++
					var req struct {
						IDs    []int `json:"file_ids"`
						Folder int   `json:"folder_id"`
					}
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !reflect.DeepEqual(req.IDs, []int{2}) || req.Folder != 7 {
						t.Errorf("wrong move request %+v, %v", req, err)
					}
					fmt.Fprint(w, `{"status":"success","moved":1,"skipped":0,"skipped_reasons":[]}`)
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL)
				}
			}))
			defer srv.Close()
			g := sliceGate{active: 9, placement: &slicePlacement{job: 9, source: 1, target: tc.target, sourceFolder: &tc.source}}
			for range 2 {
				v, err := g.status(context.Background(), bambuddy.New(srv.URL, "key"), 9)
				if (err != nil) != tc.fail {
					t.Fatalf("unexpected status: %v %v", v, err)
				}
				if !tc.fail && v.(map[string]any)["placement"].(map[string]any)["folder_id"] != 7 {
					t.Fatalf("invalid result: %v", v)
				}
			}
			if posts != tc.wantPosts {
				t.Fatalf("move POST count %d, want %d", posts, tc.wantPosts)
			}
		})
	}
}

func TestTargetedSliceSubmissionLocksLibraryFromReadThroughPost(t *testing.T) {
	gate := &sliceGate{}
	folder := 7
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if libraryWrites.TryLock() {
			libraryWrites.Unlock()
			t.Errorf("library writes could interleave with %s %s", r.Method, r.URL.Path)
		}
		if gate.mu.TryLock() {
			gate.mu.Unlock()
			t.Errorf("slice submission gate not held during %s %s", r.Method, r.URL.Path)
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/library/files/1":
			fmt.Fprint(w, `{"id":1,"filename":"Model.3mf","folder_id":null}`)
		case "GET /api/v1/library/folders/7":
			fmt.Fprint(w, `{"id":7,"name":"V1","parent_id":4,"is_external":false}`)
		case "POST /api/v1/library/files/1/slice":
			fmt.Fprint(w, `{"job_id":9}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	if _, err := gate.submit(context.Background(), bambuddy.New(srv.URL, "key"), 1, nil, &folder); err != nil {
		t.Fatal(err)
	}
}
