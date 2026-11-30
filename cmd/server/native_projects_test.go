package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func projectTestSession(t *testing.T, upstream string) (*mcp.ClientSession, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	t.Cleanup(cancel)
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	server, err := newMCPServer(bambuddy.New(upstream, "project-fixture")).Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	session, err := mcp.NewClient(&mcp.Implementation{Name: "project-test", Version: "1"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session, ctx
}

func callProjectTest(t *testing.T, session *mcp.ClientSession, ctx context.Context, name string, args map[string]any) map[string]any {
	t.Helper()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil || result.IsError {
		if result != nil {
			for _, item := range result.Content {
				if msg, ok := item.(*mcp.TextContent); ok {
					t.Log(msg.Text)
				}
			}
		}
		t.Fatalf("%s: %v %v", name, err, result)
	}
	encoded, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var wrapped struct {
		Data map[string]any `json:"data"`
	}
	if err = json.Unmarshal(encoded, &wrapped); err != nil || wrapped.Data == nil {
		t.Fatalf("%s response %s: %v", name, encoded, err)
	}
	return wrapped.Data
}

func requireProjectState(t *testing.T, result map[string]any, want string) {
	t.Helper()
	if result["state"] != want {
		t.Fatalf("want %s, got %v", want, result)
	}
}

func TestNativeProjectReadbackAndPagination(t *testing.T) {
	original := map[string]any{"id": 7, "name": "Möbel", "notes": "zwei\nZeilen", "status": "active", "priority": "normal", "tags": "Holz", "description": "Original", "parent_id": 4}
	created, deleted := false, false
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "project-fixture" {
			t.Error("API key missing")
		}
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/projects/":
			if r.URL.Query().Get("status") != "active" {
				t.Error("expected upstream status filter")
			}
			fmt.Fprint(w, `[{"id":9,"name":"Möbelständer","parent_id":4},{"id":6,"name":"Other","parent_id":4},{"id":7,"name":"Möbel","parent_id":4}]`)
		case "POST /api/v1/projects/":
			var input map[string]any
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input["name"] != original["name"] || input["notes"] != original["notes"] {
				t.Error("incorrect native create payload", input, err)
			}
			created = true
			fmt.Fprint(w, `{"id":7}`)
		case "GET /api/v1/projects/7":
			if !created || deleted {
				w.WriteHeader(404)
				return
			}
			json.NewEncoder(w).Encode(original)
		case "PATCH /api/v1/projects/7":
			var input map[string]any
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			if len(input) != 4 || input["parent_id"] != float64(4) || input["name"] != "Neuer Name" || input["description"] != "**Fertig**\nGröße" || input["tags"] != nil {
				t.Error("incorrect native patch payload", input)
			}
			for k, v := range input {
				original[k] = v
			}
			fmt.Fprint(w, `{}`)
		case "DELETE /api/v1/projects/7":
			deleted = true
			fmt.Fprint(w, `{}`)
		default:
			t.Errorf("unexpected call %s %s", r.Method, r.URL)
			w.WriteHeader(500)
		}
	}))
	defer server.Close()
	s, ctx := projectTestSession(t, server.URL)
	list := func(offset int) map[string]any {
		return callProjectTest(t, s, ctx, "list_projects", map[string]any{"search": "MÖBEL", "status": "active", "limit": 1, "offset": offset, "parent_id": 4})
	}
	if got := list(0); got["next_offset"] != float64(1) || len(got["items"].([]any)) != 1 {
		t.Fatal(got)
	}
	if got := list(1); got["next_offset"] != nil || len(got["items"].([]any)) != 1 {
		t.Fatal(got)
	}
	got := callProjectTest(t, s, ctx, "create_project", map[string]any{"name": "Möbel", "notes": "zwei\nZeilen"})
	requireProjectState(t, got, "verified")
	args := map[string]any{"project_id": 7, "name": "Neuer Name", "description": "**Fertig**\nGröße", "tags": nil, "parent_id": 4}
	requireProjectState(t, callProjectTest(t, s, ctx, "update_project", args), "verified")
	read := callProjectTest(t, s, ctx, "get_project", map[string]any{"project_id": 7})
	if read["notes"] != "zwei\nZeilen" || read["parent_id"] != float64(4) {
		t.Fatal(read)
	}
	requireProjectState(t, callProjectTest(t, s, ctx, "delete_project", map[string]any{"project_id": 7, "confirm": true}), "verified")
	requireProjectState(t, callProjectTest(t, s, ctx, "get_project", map[string]any{"project_id": 7}), "api_error")
	for _, bad := range []struct {
		name string
		args map[string]any
	}{
		{"create_project", map[string]any{"name": " "}},
		{"get_project", map[string]any{"project_id": 0}},
		{"delete_project", map[string]any{"project_id": 7, "confirm": false}},
		{"update_project", map[string]any{"project_id": 7, "clear_fields": []string{"name"}}},
	} {
		result, err := s.CallTool(ctx, &mcp.CallToolParams{Name: bad.name, Arguments: bad.args})
		if err == nil && !result.IsError {
			t.Fatalf("%s unexpectedly accepted invalid input", bad.name)
		}
	}
	if len(calls) != 11 {
		t.Fatal(calls)
	}
}

func TestNativeProjectRejectsUnverifiedWrites(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404, 409, 422, 429, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			calls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != "POST" {
					t.Error("unexpected request", r.Method)
				}
				w.WriteHeader(status)
			}))
			defer upstream.Close()
			s, ctx := projectTestSession(t, upstream.URL)
			got := callProjectTest(t, s, ctx, "create_project", map[string]any{"name": "Test"})
			requireProjectState(t, got, "unverified")
			if got["http_status"] != float64(status) || calls != 1 {
				t.Fatal(got, calls)
			}
		})
	}
	for _, mode := range []string{"different", "timeout", "duplicate"} {
		t.Run(mode, func(t *testing.T) {
			writes := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					writes++
					fmt.Fprint(w, `{"id":7}`)
					return
				}
				switch mode {
				case "different":
					fmt.Fprint(w, `{"id":7,"name":"Other"}`)
				case "timeout":
					<-r.Context().Done()
				case "duplicate":
					fmt.Fprint(w, `[{"id":7,"project_id":12},{"id":7,"project_id":12}]`)
				}
			}))
			defer upstream.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			c := bambuddy.New(upstream.URL, "test")
			var result any
			var err error
			if mode == "duplicate" {
				result, err = verifyBOM(ctx, c, 12, 7, map[string]any{}, nil)
			} else {
				result, err = projectCreated(ctx, c, "/projects/", map[string]any{"name": "Test"}, map[string]any{"name": "Test"})
			}
			if err != nil || result.(map[string]any)["state"] != "unverified" || writes > 1 {
				t.Fatal(result, err, writes)
			}
		})
	}
}

func testProjectPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2)))
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestNativeProjectCoverTransfer(t *testing.T) {
	cover := testProjectPNG(t)
	name := ""
	writes := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/projects/7":
			row := map[string]any{"id": 7, "cover_image_filename": nil}
			if name != "" {
				row["cover_image_filename"] = name
			}
			json.NewEncoder(w).Encode(row)
		case "POST /api/v1/projects/7/cover-image":
			file, header, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			defer file.Close()
			data, err := io.ReadAll(file)
			if err != nil || header.Filename != "foto.png" || header.Header.Get("Content-Type") != "image/png" || !bytes.Equal(data, cover) {
				t.Error("bad multipart", header, err)
			}
			writes++
			name = fmt.Sprintf("cover_%d.png", writes)
			json.NewEncoder(w).Encode(map[string]string{"filename": name})
		case "GET /api/v1/projects/7/cover-image":
			w.Write(cover)
		case "DELETE /api/v1/projects/7/cover-image":
			name = ""
			fmt.Fprint(w, `{}`)
		default:
			t.Error(r.Method, r.URL)
			w.WriteHeader(500)
		}
	}))
	defer upstream.Close()
	s, ctx := projectTestSession(t, upstream.URL)
	encoded := base64.StdEncoding.EncodeToString(cover)
	input := map[string]any{"project_id": 7, "filename": "foto.png", "base64": encoded}
	for range 2 {
		requireProjectState(t, callProjectTest(t, s, ctx, "set_project_cover", input), "verified")
	}
	if got := callProjectTest(t, s, ctx, "get_project_cover", map[string]any{"project_id": 7}); got["base64"] != encoded || got["filename"] != "cover_2.png" {
		t.Fatal(got)
	}
	requireProjectState(t, callProjectTest(t, s, ctx, "remove_project_cover", map[string]any{"project_id": 7, "filename": "cover_2.png"}), "verified")
	for _, pair := range [][2]string{{"../foto.png", encoded}, {"https://other/foto.png", encoded}, {"foto.jpg", encoded}, {"foto.png", strings.Repeat("A", projectUploadLimit*2)}} {
		input["filename"], input["base64"] = pair[0], pair[1]
		result, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "set_project_cover", Arguments: input})
		if err == nil && !result.IsError {
			t.Fatal("invalid upload accepted")
		}
	}
	result, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "set_project_cover", Arguments: map[string]any{
		"project_id": 7, "filename": "foto.png", "file": map[string]any{"file_id": "test", "download_url": "https://127.0.0.1/foto.png"},
	}})
	if err == nil && !result.IsError {
		t.Fatal("unsafe attachment origin accepted")
	}
	if writes != 2 {
		t.Fatal(writes)
	}
}

func TestNativeProjectLinksPreserveOriginals(t *testing.T) {
	memberships := map[string]any{"files/8": nil, "archives/9": nil, "folders/10": nil}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/api/v1/")
		if r.Method == "GET" && path == "projects/7" {
			fmt.Fprint(w, `{"id":7}`)
			return
		}
		if current, ok := memberships[strings.TrimPrefix(path, "library/")]; ok {
			key := strings.TrimPrefix(path, "library/")
			if r.Method == "PUT" {
				var body struct {
					ProjectID int `json:"project_id"`
				}
				json.NewDecoder(r.Body).Decode(&body)
				memberships[key] = nil
				if body.ProjectID > 0 {
					memberships[key] = body.ProjectID
				}
			} else if r.Method != "GET" {
				t.Error("original mutation", r.Method)
			}
			id := map[string]int{"files/8": 8, "archives/9": 9, "folders/10": 10}[key]
			json.NewEncoder(w).Encode(map[string]any{"id": id, "project_id": current, "filename": "original.3mf"})
			return
		}
		if r.Method == "POST" && (path == "projects/7/add-archives" || path == "projects/7/remove-archives") {
			var body struct {
				IDs []int `json:"archive_ids"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			if len(body.IDs) != 1 || body.IDs[0] != 9 {
				t.Error(body)
			}
			memberships["archives/9"] = nil
			if path == "projects/7/add-archives" {
				memberships["archives/9"] = 7
			}
			fmt.Fprint(w, `{"count":1}`)
			return
		}
		if r.Method == "GET" && path == "projects/7/archives" {
			if r.URL.Query().Get("limit") != "2" || r.URL.Query().Get("offset") != "3" {
				t.Error("incorrect native archive pagination", r.URL)
			}
			fmt.Fprint(w, `[{"id":9},{"id":11}]`)
			return
		}
		if r.Method == "GET" && path == "archives/9/runs" {
			fmt.Fprint(w, `{"items":[{"id":10,"estimate_seconds":15},{"id":8}],"total":2}`)
			return
		}
		if r.Method == "GET" && path == "library/files" && r.URL.Query().Get("include_root") == "false" {
			fmt.Fprint(w, `[{"id":8}]`)
			return
		}
		t.Error(r.Method, r.URL)
		w.WriteHeader(500)
	}))
	defer upstream.Close()
	s, ctx := projectTestSession(t, upstream.URL)
	for _, item := range []struct {
		kind, key string
		id        int
	}{{"file", "file_id", 8}, {"folder", "folder_id", 10}, {"print", "archive_id", 9}} {
		args := map[string]any{"project_id": 7, item.key: item.id}
		requireProjectState(t, callProjectTest(t, s, ctx, "add_project_"+item.kind, args), "verified")
		if item.kind == "file" {
			got := callProjectTest(t, s, ctx, "list_project_files", map[string]any{"project_id": 7, "scope": "direct"})
			if len(got["items"].([]any)) != 1 {
				t.Fatal(got)
			}
		}
		if item.kind == "print" {
			prints := callProjectTest(t, s, ctx, "list_project_prints", map[string]any{"project_id": 7, "limit": 1, "offset": 3})
			if prints["next_offset"] != float64(4) {
				t.Fatal(prints)
			}
			runs := callProjectTest(t, s, ctx, "get_project_print_runs", map[string]any{"project_id": 7, "archive_id": 9, "limit": 1})
			if runs["next_offset"] != float64(1) {
				t.Fatal(runs)
			}
		}
		got := callProjectTest(t, s, ctx, "remove_project_"+item.kind, args)
		requireProjectState(t, got, "verified")
		if observed := got["observed"].(map[string]any); observed["id"] != float64(item.id) || observed["project_id"] != nil {
			t.Fatal(got)
		}
	}
}

func zipProjectTest(t *testing.T, name, content string) []byte {
	t.Helper()
	return projectZIPFixture(t, time.Time{}, [][2]string{{name, content}})
}

func projectZIPFixture(t *testing.T, modified time.Time, files [][2]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	for _, file := range files {
		item, err := writer.CreateHeader(&zip.FileHeader{Name: file[0], Method: zip.Deflate, Modified: modified})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(item, file[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestNativeProjectExportAndTraversal(t *testing.T) {
	valid := zipProjectTest(t, "project.json", `{"name":"Fixture"}`)
	invalid := zipProjectTest(t, "files/../escape.txt", "bad")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/v1/projects/7/export" {
			t.Error(r.Method, r.URL)
			w.WriteHeader(500)
			return
		}
		if r.URL.Query().Get("format") == "zip" {
			w.Write(valid)
			return
		}
		fmt.Fprint(w, `{"name":"Fixture"}`)
	}))
	defer upstream.Close()
	s, ctx := projectTestSession(t, upstream.URL)
	got := callProjectTest(t, s, ctx, "export_project", map[string]any{"project_id": 7, "format": "zip"})
	if got["base64"] != base64.StdEncoding.EncodeToString(valid) || got["sha256"] == "" {
		t.Fatal(got)
	}
	got = callProjectTest(t, s, ctx, "export_project", map[string]any{"project_id": 7, "format": "json"})
	if got["name"] != "Fixture" {
		t.Fatal(got)
	}
	result, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "import_project_file", Arguments: map[string]any{"filename": "bad.zip", "base64": base64.StdEncoding.EncodeToString(invalid)}})
	if err == nil && !result.IsError {
		t.Fatal("unsafe archive accepted")
	}
}

func TestNativeProjectsReleaseContainer(t *testing.T) {
	upstream := os.Getenv("BAMBUDDY_LOCAL_PROJECT_TEST_URL")
	if upstream == "" {
		t.Skip("requires an isolated disposable BamBuddy 1.3.2 container")
	}
	local, err := url.Parse(upstream)
	if err != nil || local.Hostname() != "127.0.0.1" {
		t.Fatal("only an isolated loopback container is supported")
	}
	s, ctx := projectTestSession(t, upstream)
	// This fixture belongs only in a disposable container. Fail before writing
	// if the fixture is already present or if the database is populated.
	if got := callProjectTest(t, s, ctx, "list_projects", map[string]any{}); len(got["items"].([]any)) != 0 {
		t.Fatal("test database must be empty")
	}
	created := callProjectTest(t, s, ctx, "create_project", map[string]any{"name": "MCP isolated fixture", "notes": "<p>Größe</p>", "description": "erste\nzweite Zeile", "due_date": "2031-01-02T13:00:00+01:00", "budget": 10})
	requireProjectState(t, created, "verified")
	id := created["id"]
	requireProjectState(t, callProjectTest(t, s, ctx, "update_project", map[string]any{"project_id": id, "status": "archived", "clear_fields": []string{"budget", "due_date"}}), "verified")
	cover := callProjectTest(t, s, ctx, "set_project_cover", map[string]any{"project_id": id, "filename": "foto.png", "base64": base64.StdEncoding.EncodeToString(testProjectPNG(t))})
	requireProjectState(t, cover, "verified")
	requireProjectState(t, callProjectTest(t, s, ctx, "remove_project_cover", map[string]any{"project_id": id, "filename": cover["observed"].(map[string]any)["cover_image_filename"]}), "verified")
	item := callProjectTest(t, s, ctx, "add_project_bom_item", map[string]any{"project_id": id, "name": "Schraube", "quantity_needed": 3, "unit_price": 0.99, "remarks": "M3"})
	requireProjectState(t, item, "verified")
	requireProjectState(t, callProjectTest(t, s, ctx, "update_project_bom_item", map[string]any{"project_id": id, "item_id": item["id"], "quantity_acquired": 2, "unit_price": 0}), "verified")
	folder := callProjectTest(t, s, ctx, "create_project_folder", map[string]any{"project_id": id, "name": "Isolated fixture folder"})
	requireProjectState(t, folder, "verified")
	file := callProjectTest(t, s, ctx, "upload_project_file", map[string]any{"project_id": id, "folder_id": folder["id"], "filename": "Anleitung.md", "base64": base64.StdEncoding.EncodeToString([]byte("# Montage\n"))})
	requireProjectState(t, file, "verified")
	for _, spec := range []struct {
		name, key string
		count     int
	}{
		{"list_project_folders", "items", 1}, {"list_project_bom", "items", 1}, {"get_project_file_progress", "items", 0},
	} {
		got := callProjectTest(t, s, ctx, spec.name, map[string]any{"project_id": id})
		if len(got[spec.key].([]any)) != spec.count {
			t.Fatal(spec.name, got)
		}
	}
	timeline, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "get_project_timeline", Arguments: map[string]any{"project_id": id}})
	if err != nil || timeline.IsError {
		t.Fatal(timeline, err)
	}
	requireProjectState(t, callProjectTest(t, s, ctx, "update_project_file", map[string]any{"project_id": id, "file_id": file["id"], "notes": "Montagehinweise", "external_url": "https://example.org/manual"}), "verified")
	if got := callProjectTest(t, s, ctx, "download_project_file", map[string]any{"project_id": id, "file_id": file["id"]}); got["sha256"] == nil {
		t.Fatal(got)
	}
	if got := callProjectTest(t, s, ctx, "list_project_files", map[string]any{"project_id": id}); len(got["items"].([]any)) != 1 {
		t.Fatal(got)
	}
	requireProjectState(t, callProjectTest(t, s, ctx, "add_project_file", map[string]any{"project_id": id, "file_id": file["id"]}), "verified")
	requireProjectState(t, callProjectTest(t, s, ctx, "remove_project_file", map[string]any{"project_id": id, "file_id": file["id"]}), "verified")
	if got := callProjectTest(t, s, ctx, "export_project", map[string]any{"project_id": id, "format": "zip"}); got["sha256"] == nil {
		t.Fatal(got)
	}
	template := callProjectTest(t, s, ctx, "create_project_template", map[string]any{"project_id": id})
	requireProjectState(t, template, "verified")
	child := callProjectTest(t, s, ctx, "create_project_from_template", map[string]any{"template_id": template["id"], "name": "Copied fixture"})
	requireProjectState(t, child, "verified")
	requireProjectState(t, callProjectTest(t, s, ctx, "update_project", map[string]any{"project_id": child["id"], "parent_id": id}), "verified")
	requireProjectState(t, callProjectTest(t, s, ctx, "update_project", map[string]any{"project_id": child["id"], "parent_id": nil}), "verified")
	if got := callProjectTest(t, s, ctx, "list_project_templates", map[string]any{}); len(got["items"].([]any)) != 1 {
		t.Fatal(got)
	}
	imported := callProjectTest(t, s, ctx, "import_project", map[string]any{"name": "Imported fixture", "status": "completed", "bom_items": []map[string]any{{"name": "Mutter", "quantity_needed": 3, "quantity_acquired": 1}}})
	requireProjectState(t, imported, "verified")
	archive := projectZIPFixture(t, time.Time{}, [][2]string{
		{"project.json", `{"name":"ZIP fixture","status":"archived","bom_items":[{"name":"Bolt"},{"name":"Zero","quantity_needed":0}],"linked_folders":[{"name":"Version 1","files":[{"filename":"manual.txt"}]},{"name":"Imported root"}]}`},
		{"files/Version 1/manual.txt", "Assembly instructions"},
	})
	fromZIP := callProjectTest(t, s, ctx, "import_project_file", map[string]any{"filename": "fixture.zip", "base64": base64.StdEncoding.EncodeToString(archive), "folder_destinations": map[string]string{"Imported root": "", "Version 1": "Imported root"}})
	requireProjectState(t, fromZIP, "verified")
	folders := callProjectTest(t, s, ctx, "list_project_folders", map[string]any{"project_id": fromZIP["id"]})["items"].([]any)
	var root, childParent any
	for _, item := range folders {
		row := item.(map[string]any)
		switch row["name"] {
		case "Imported root":
			root = row["id"]
		case "Version 1":
			childParent = row["parent_id"]
		}
	}
	if root == nil || root != childParent {
		t.Fatal(folders)
	}
	bomRows := callProjectTest(t, s, ctx, "list_project_bom", map[string]any{"project_id": fromZIP["id"]})["items"].([]any)
	if len(bomRows) != 2 || bomRows[0].(map[string]any)["quantity_needed"] != float64(1) || bomRows[1].(map[string]any)["quantity_needed"] != float64(0) {
		t.Fatal(bomRows)
	}
	requireProjectState(t, callProjectTest(t, s, ctx, "delete_project_bom_item", map[string]any{"project_id": id, "item_id": item["id"]}), "verified")
	requireProjectState(t, callProjectTest(t, s, ctx, "remove_project_folder", map[string]any{"project_id": id, "folder_id": folder["id"]}), "verified")
	for _, project := range []any{child["id"], template["id"], imported["id"], fromZIP["id"], id} {
		requireProjectState(t, callProjectTest(t, s, ctx, "delete_project", map[string]any{"project_id": project, "confirm": true}), "verified")
	}
}

func TestNativeProjectDownloadUsesExistingBearer(t *testing.T) {
	files := [][2]string{{"project.json", `{"name":"Fixture"}`}}
	date := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	var data atomic.Pointer[[]byte]
	first := projectZIPFixture(t, date, files)
	data.Store(&first)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") == "" || r.Method != "GET" || r.URL.RequestURI() != "/api/v1/projects/7/export?format=zip" {
			t.Error(r.Method, r.URL)
			w.WriteHeader(400)
			return
		}
		w.Write(*data.Load())
	}))
	defer upstream.Close()
	mux := http.NewServeMux()
	c := bambuddy.New(upstream.URL, "existing")
	registerNativeProjectDownloads(mux, c)
	session, ctx := projectTestSession(t, upstream.URL)
	export := callProjectTest(t, session, ctx, "export_project", map[string]any{"project_id": 7, "format": "zip"})
	expected, err := base64.StdEncoding.DecodeString(export["base64"].(string))
	if err != nil {
		t.Fatal(err)
	}
	second := projectZIPFixture(t, date.Add(time.Hour), files)
	data.Store(&second)
	handler := protect(mux, "fixture-token")
	for _, tc := range []struct {
		path, token string
		status      int
	}{
		{"/projects/7/export", "", 401},
		{"/projects/07/export", "fixture-token", 400},
		{export["authenticated_http_path"].(string), "fixture-token", 200},
		{"/projects/7/export?sha256=" + strings.Repeat("0", 64), "fixture-token", 409},
	} {
		req := httptest.NewRequest("GET", tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+tc.token)
		result := httptest.NewRecorder()
		handler.ServeHTTP(result, req)
		if result.Code != tc.status {
			t.Fatalf("%s got %d", tc.path, result.Code)
		}
		if tc.status == 200 && (!bytes.Equal(expected, result.Body.Bytes()) || result.Header().Get("Cache-Control") != "private, no-store" || result.Header().Get("Content-Type") != "application/zip") {
			t.Fatal(result)
		}
	}
}

func TestNativeImportOnlyCreatesExactNewFolders(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if libraryWrites.TryLock() {
			libraryWrites.Unlock()
			t.Error("native import must hold the shared library write lock")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/library/folders", "GET /api/v1/projects/7/bom":
			fmt.Fprint(w, `[]`)
		case "POST /api/v1/projects/import":
			var body map[string]json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["linked_folders"] != nil {
				t.Errorf("name-based import must receive metadata only: %v %v", body, err)
			}
			fmt.Fprint(w, `{"id":7}`)
		case "GET /api/v1/projects/7":
			fmt.Fprint(w, `{"id":7,"name":"Fixture"}`)
		case "POST /api/v1/library/folders":
			var body projectFolderCreate
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ProjectID != 7 || body.Name != "Invisible existing name" {
				t.Errorf("unexpected folder create: %v %v", body, err)
			}
			fmt.Fprint(w, `{"id":19}`)
		case "GET /api/v1/library/folders/19":
			fmt.Fprint(w, `{"id":19,"project_id":7,"parent_id":null,"name":"Invisible existing name","is_external":false}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(500)
		}
	}))
	defer upstream.Close()
	s, ctx := projectTestSession(t, upstream.URL)
	got := callProjectTest(t, s, ctx, "import_project", map[string]any{
		"name": "Fixture", "linked_folders": []map[string]string{{"name": "Invisible existing name"}}, "folder_destinations": map[string]string{"Invisible existing name": ""},
	})
	requireProjectState(t, got, "verified")
}

func TestNativeProjectFileRenameRejectsSiblingCollision(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected write %s %s", r.Method, r.URL)
			w.WriteHeader(500)
			return
		}
		switch r.URL.Path {
		case "/api/v1/library/files/8":
			fmt.Fprint(w, `{"id":8,"project_id":7,"folder_id":9,"filename":"original.3mf"}`)
		case "/api/v1/library/files":
			if r.URL.Query().Get("folder_id") != "9" {
				t.Error("incorrect collision scope", r.URL)
			}
			fmt.Fprint(w, `[{"id":8,"folder_id":9,"filename":"original.3mf"},{"id":12,"folder_id":9,"filename":"Sibling.3mf"}]`)
		default:
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(500)
		}
	}))
	defer upstream.Close()
	s, ctx := projectTestSession(t, upstream.URL)
	result, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "update_project_file", Arguments: map[string]any{
		"project_id": 7, "file_id": 8, "filename": "sibling.3mf",
	}})
	if err != nil || !result.IsError || !strings.Contains(result.Content[0].(*mcp.TextContent).Text, "destination already contains") {
		t.Fatalf("expected collision, got %v %v", result, err)
	}
}

func TestProjectImportRejectsAmbiguousOrIncompleteInputBeforeWriting(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/api/v1/library/folders" {
			fmt.Fprint(w, `[{"id":2,"name":"Widget","parent_id":null}]`)
			return
		}
		t.Errorf("unexpected request %s %s", r.Method, r.URL)
		w.WriteHeader(500)
	}))
	defer upstream.Close()
	s, ctx := projectTestSession(t, upstream.URL)
	for _, test := range []struct {
		name, manifest, want string
		mapping              map[string]string
	}{
		{"missing mapping", `{"name":"Fixture","linked_folders":[{"name":"New"}]}`, "one folder_destinations", nil},
		{"existing root", `{"name":"Fixture","linked_folders":[{"name":"widget"}]}`, "already exists", map[string]string{"widget": ""}},
		{"duplicate source", `{"name":"Fixture","linked_folders":[{"name":"Foo"},{"name":"foo"}]}`, "duplicate import folder", map[string]string{"Foo": "", "foo": ""}},
		{"cycle", `{"name":"Fixture","linked_folders":[{"name":"A"},{"name":"B"}]}`, "cycle in folder_destinations", map[string]string{"A": "B", "B": "A"}},
		{"missing ZIP member", `{"name":"Fixture","linked_folders":[{"name":"New","files":[{"filename":"manual.txt"}]}]}`, "invalid or missing", map[string]string{"New": ""}},
	} {
		t.Run(test.name, func(t *testing.T) {
			data := zipProjectTest(t, "project.json", test.manifest)
			args := map[string]any{"filename": "fixture.zip", "base64": base64.StdEncoding.EncodeToString(data)}
			if test.mapping != nil {
				args["folder_destinations"] = test.mapping
			}
			result, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "import_project_file", Arguments: args})
			if err != nil || !result.IsError || !strings.Contains(result.Content[0].(*mcp.TextContent).Text, test.want) {
				t.Fatalf("expected %q, got %v %v", test.want, result, err)
			}
		})
	}
}

func TestProjectImportPreservesFileAndFolderIDsOnByteMismatch(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/library/folders", "GET /api/v1/projects/7/bom":
			fmt.Fprint(w, `[]`)
		case "POST /api/v1/projects/import", "GET /api/v1/projects/7":
			fmt.Fprint(w, `{"id":7,"name":"Fixture"}`)
		case "POST /api/v1/library/folders":
			fmt.Fprint(w, `{"id":19}`)
		case "GET /api/v1/library/folders/19":
			fmt.Fprint(w, `{"id":19,"project_id":7,"parent_id":null,"name":"New","is_external":false}`)
		case "POST /api/v1/library/files":
			fmt.Fprint(w, `{"id":23}`)
		case "GET /api/v1/library/files/23":
			fmt.Fprint(w, `{"id":23,"project_id":null,"folder_id":19,"filename":"manual.txt"}`)
		case "GET /api/v1/library/files/23/download":
			fmt.Fprint(w, "bad")
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(500)
		}
	}))
	defer upstream.Close()
	s, ctx := projectTestSession(t, upstream.URL)
	data := projectZIPFixture(t, time.Time{}, [][2]string{{"project.json", `{"name":"Fixture","linked_folders":[{"name":"New","files":[{"filename":"manual.txt"}]}]}`}, {"files/New/manual.txt", "good"}})
	got := callProjectTest(t, s, ctx, "import_project_file", map[string]any{"filename": "fixture.zip", "base64": base64.StdEncoding.EncodeToString(data), "folder_destinations": map[string]string{"New": ""}})
	requireProjectState(t, got, "unverified")
	folder := got["imported_folders"].([]any)[0].(map[string]any)
	if folder["folder_id"] != float64(19) || folder["file_ids"].(map[string]any)["manual.txt"] != float64(23) {
		t.Fatal(got)
	}
}

func TestCreateProjectFolderRejectsExternalParentAndCaseCollision(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/projects/7":
			fmt.Fprint(w, `{"id":7}`)
		case "GET /api/v1/library/folders":
			fmt.Fprint(w, `[{"id":2,"name":"Widget","parent_id":null}]`)
		case "GET /api/v1/library/folders/2":
			fmt.Fprint(w, `{"id":2,"name":"External","parent_id":null,"is_external":true,"can_write":true}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(500)
		}
	}))
	defer upstream.Close()
	s, ctx := projectTestSession(t, upstream.URL)
	for _, test := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"project_id": 7, "name": "widget"}, "differently cased"},
		{map[string]any{"project_id": 7, "name": "Version 1", "parent_id": 2}, "writable managed storage"},
	} {
		result, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "create_project_folder", Arguments: test.args})
		if err != nil || !result.IsError || !strings.Contains(result.Content[0].(*mcp.TextContent).Text, test.want) {
			t.Fatalf("expected %q, got %v %v", test.want, result, err)
		}
	}
}
