package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

func TestMergeMCPReadOnlyPreviewAndVerifiedWrite(t *testing.T) {
	for _, mode := range []string{"success", "source changed", "changed before post", "wrong result hash", "collision", "corrupt readback", "uncertain upload", "source changed during upload", "association"} {
		t.Run(mode, func(t *testing.T) {
			src := testfixtures.SlicedProject()
			delete(src, "Metadata/vendor_extension.bin")
			testfixtures.UseUniqueMeshIDs(src)
			source := testfixtures.Zip(src)
			mock := &archiveMock{t: t, sliced: source, uploads: map[int][]byte{}, names: map[int]string{}}
			attached := 0
			projectID, fileProject, archiveProject := 3, 0, 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path := strings.TrimPrefix(r.URL.Path, "/api/v1")
				switch {
				case r.Method == "GET" && path == "/archives/17":
					row := mock.archive(17)
					row["source_3mf_path"], row["project_id"] = "folder/attached.3mf", nil
					if archiveProject != 0 {
						row["project_id"] = archiveProject
					}
					_ = json.NewEncoder(w).Encode(row)
				case r.Method == "GET" && path == "/archives/17/source":
					attached++
					if mode == "changed before post" && attached >= 3 {
						_, _ = w.Write([]byte("changed"))
					} else {
						_, _ = w.Write(source)
					}
				case r.Method == "GET" && path == "/projects/3":
					_ = json.NewEncoder(w).Encode(map[string]any{"id": projectID, "name": "Fixture project"})
				case r.Method == "GET" && path == "/library/files/70" && mode == "association":
					if mock.uploads[70] == nil {
						t.Error("file metadata requested before upload")
					}
					row := map[string]any{"id": 70, "filename": mock.names[70], "folder_id": 40, "project_id": nil}
					if fileProject != 0 {
						row["project_id"] = fileProject
					}
					_ = json.NewEncoder(w).Encode(row)
				case r.Method == "PUT" && path == "/library/files/70" && mode == "association":
					mock.writes = append(mock.writes, "PUT "+path)
					var body map[string]int
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["project_id"] != projectID {
						t.Errorf("invalid capture: %v (%v)", body, err)
					}
					fileProject = projectID
					_, _ = fmt.Fprint(w, `{}`)
				case r.Method == "POST" && path == "/projects/3/add-archives" && mode == "association":
					mock.writes = append(mock.writes, "POST "+path)
					var body map[string][]int
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body["archive_ids"]) != 1 || body["archive_ids"][0] != 17 {
						t.Errorf("invalid archive capture: %v (%v)", body, err)
					}
					archiveProject = projectID
					_, _ = fmt.Fprint(w, `{"count":1}`)
				default:
					mock.serve(w, r)
				}
			}))
			t.Cleanup(srv.Close)
			session, ctx := projectTestSession(t, srv.URL)
			input := map[string]any{
				"sources": []map[string]any{
					{"source_type": "library", "source_id": 56, "selection": map[string]any{"plates": []int{1}}},
					{"source_type": "archive", "source_id": 14, "selection": map[string]any{"objects": []int{6}}},
					{"source_type": "archive_source", "source_id": 17, "selection": map[string]any{"plates": []int{2}}},
				},
				"folder_id": 40, "filename": "Merged.3mf",
			}
			if mode == "association" {
				input["project_id"], input["link_archive_ids"] = projectID, []int{14, 17}
			}
			preview := callProjectTest(t, session, ctx, "preview_merge_3mf_projects", input)
			if preview["state"] != "ready" || len(mock.writes) != 0 {
				t.Fatalf("preview was not ready or wrote data: %+v; %v", preview, mock.writes)
			}
			hashes := []string{}
			for _, s := range preview["sources"].([]any) {
				hashes = append(hashes, s.(map[string]any)["sha256"].(string))
			}
			input["expected_source_sha256"], input["expected_result_sha256"] = hashes, preview["result_sha256"]
			switch mode {
			case "source changed":
				mock.sliced = []byte("changed")
				if got := callToolError(t, session, ctx, "merge_3mf_projects", input); !strings.Contains(got, "SHA-256 differs") {
					t.Fatal(got)
				}
			case "changed before post":
				if got := callToolError(t, session, ctx, "merge_3mf_projects", input); !strings.Contains(got, "changed since planning") {
					t.Fatal(got)
				}
			case "wrong result hash":
				input["expected_result_sha256"] = "invalid"
				if got := callToolError(t, session, ctx, "merge_3mf_projects", input); !strings.Contains(got, "result SHA-256 differs") {
					t.Fatal(got)
				}
			case "collision":
				input["filename"] = "existing.3mf"
				out := callProjectTest(t, session, ctx, "merge_3mf_projects", input)
				if out["state"] != "blocked" {
					t.Fatal(out)
				}
			case "corrupt readback", "uncertain upload", "source changed during upload":
				mock.corruptRead = mode == "corrupt readback"
				mock.failUpload = mode == "uncertain upload"
				if mode == "source changed during upload" {
					mock.afterUpload = func(m *archiveMock) { m.sliced = []byte("changed") }
				}
				if got := callToolError(t, session, ctx, "merge_3mf_projects", input); !strings.Contains(got, "unconfirmed") && !strings.Contains(got, "do not repeat") {
					t.Fatal(got)
				}
				if len(mock.writes) != 1 {
					t.Fatalf("unexpected retry or dependent write: %v", mock.writes)
				}
				return
			default:
				out := callProjectTest(t, session, ctx, "merge_3mf_projects", input)
				copy := out["copy"].(map[string]any)
				if out["state"] != "verified" || out["originals"] != "unchanged" || copy["sha256"] != preview["result_sha256"] ||
					copy["filename"] != "Merged.3mf" || copy["folder_id"] != float64(40) || digest(mock.uploads[70]) != copy["sha256"] {
					t.Fatalf("bad independent readback: %+v", out)
				}
				archive, err := analysis.OpenProjectArchive(mock.uploads[70])
				if err != nil || archive.Sliced || !bytes.Equal(mock.sliced, source) {
					t.Fatalf("source changed or result not editable: %v", err)
				}
				if mode == "association" {
					if len(mock.writes) != 3 || fileProject != 3 || archiveProject != 3 {
						t.Fatalf("bad verified links: %v", mock.writes)
					}
				} else if len(mock.writes) != 1 {
					t.Fatalf("unexpected writes: %v", mock.writes)
				}
				return
			}
			if len(mock.writes) != 0 {
				t.Fatalf("a rejected merge wrote to upstream: %v", mock.writes)
			}
		})
	}
}
