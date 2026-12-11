package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func TestPrinterStorageMCPWorkflow(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("storage tool attempted write: %s %s", r.Method, r.URL.Path)
			http.Error(w, "forbidden", 500)
			return
		}
		switch r.URL.Path {
		case "/api/v1/printers/1":
			fmt.Fprint(w, `{"id":1,"model":"A1","access_code":"redacted-secret"}`)
		case "/api/v1/printers/1/status":
			fmt.Fprint(w, `{"id":1,"connected":true,"state":"IDLE","sdcard":true}`)
		case "/api/v1/printers/1/storage":
			fmt.Fprint(w, `{"used_bytes":100,"free_bytes":null}`)
		case "/api/v1/printers/1/files":
			if r.URL.Query().Get("path") != "/" {
				t.Errorf("unexpected path: %s", r.URL.RawQuery)
			}
			fmt.Fprint(w, `{"path":"/","files":[{"name":"old.gcode.3mf","path":"/old.gcode.3mf","size":100,"mtime":"2020-01-01T00:00:00","is_directory":false}],"warnings":[]}`)
		default:
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	ctx := context.Background()
	server := mcp.NewServer(&mcp.Implementation{Name: "storage-test", Version: "test"}, nil)
	registerPrinterStorage(server, bambuddy.New(upstream.URL, "private-key"))
	st, ct := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "storage-client", Version: "test"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	call := func(name string, args map[string]any, wantError bool) map[string]any {
		t.Helper()
		out, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || out.IsError != wantError {
			t.Fatalf("%s: %+v %v", name, out, err)
		}
		if wantError && !strings.Contains(errorText(out), "printer storage:") {
			t.Fatalf("%s missing text error: %+v", name, out)
		}
		data, ok := out.StructuredContent.(map[string]any)
		if !ok {
			t.Fatalf("%s missing structured result: %+v", name, out)
		}
		return data["data"].(map[string]any)
	}
	for _, name := range []string{"get_printer_storage", "list_printer_files", "analyze_printer_storage"} {
		out := call(name, map[string]any{"printer_id": 1}, false)
		if strings.Contains(fmt.Sprint(out), "redacted-secret") {
			t.Fatalf("credentials leaked by %s", name)
		}
	}
	plan := call("cleanup_printer_storage", map[string]any{"printer_id": 1}, false)
	if plan["execution_supported"] != false || len(plan["files"].([]any)) != 0 || plan["status"] != "blocked_unsupported" {
		t.Fatalf("unsafe plan: %v", plan)
	}
	for _, tc := range []struct {
		args map[string]any
		code string
	}{
		{map[string]any{"printer_id": 1, "execute": true}, "invalid_cleanup_plan"},
		{map[string]any{"printer_id": 2, "execute": true, "cleanup_plan_id": plan["cleanup_plan_id"]}, "cleanup_plan_printer_mismatch"},
		{map[string]any{"printer_id": 1, "execute": true, "cleanup_plan_id": plan["cleanup_plan_id"], "keep_latest": 1}, "execute_cannot_change_plan"},
		{map[string]any{"printer_id": 1, "execute": true, "cleanup_plan_id": plan["cleanup_plan_id"]}, "cleanup_execution_unsupported"},
		{map[string]any{"printer_id": 1, "execute": true, "cleanup_plan_id": plan["cleanup_plan_id"]}, "cleanup_plan_already_used"},
		{map[string]any{"printer_id": 1, "min_age_days": 0}, "invalid_retention_parameters"},
	} {
		out := call("cleanup_printer_storage", tc.args, true)
		if out["error"].(map[string]any)["code"] != tc.code {
			t.Fatalf("expected %s, got %v", tc.code, out)
		}
	}
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		schema := tool.InputSchema.(map[string]any)
		required := fmt.Sprint(schema["required"])
		if !strings.Contains(required, "printer_id") {
			t.Fatalf("%s lacks required printer identity: %v", tool.Name, schema)
		}
		if tool.Name != "cleanup_printer_storage" && (tool.Annotations == nil || !tool.Annotations.ReadOnlyHint) {
			t.Fatalf("%s lacks read-only annotation", tool.Name)
		}
	}
}
