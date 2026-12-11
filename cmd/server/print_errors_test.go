package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func TestPrintErrors(t *testing.T) {
	logStatus := 200
	printerStatus := 200
	statusBody := `{"id":1,"connected":true,"hms_errors":[{"code":"0x4000","full_code":"03004000","severity":1,"description":null},{"code":"0x1","full_code":"0300010000000001","severity":2,"description":"****** at https://private.example"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("X-API-Key") != "test-key" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		switch r.URL.Path {
		case "/api/v1/archives/14":
			fmt.Fprint(w, `{"id":14}`)
		case "/api/v1/archives/14/runs":
			fmt.Fprint(w, `{"items":[{"id":90,"archive_id":14,"printer_id":1,"status":"failed","started_at":"2026-12-10T10:00:00","completed_at":"2026-12-10T10:01:00.123456"},{"id":91,"archive_id":14,"printer_id":1,"status":"failed","started_at":"2026-12-10T11:00:00Z","failure_reason":null}],"total":2}`)
		case "/api/v1/printers/1/status":
			if printerStatus != 200 {
				http.Error(w, "sensitive details", printerStatus)
				return
			}
			fmt.Fprint(w, statusBody)
		case "/api/v1/notifications/logs":
			q := r.URL.Query()
			if q.Get("event_type") != "printer_error" || q.Get("limit") != "2" || q.Get("days") != "7" {
				t.Errorf("unexpected query %s", r.URL.RawQuery)
			}
			if logStatus != 200 {
				http.Error(w, "******", logStatus)
			} else if q.Get("offset") == "0" {
				fmt.Fprint(w, `[{"id":1,"event_type":"printer_error","printer_id":1,"created_at":"2026-12-10T10:01:00.123456","message":"token=secret"},{"id":2,"event_type":"printer_error","printer_id":2,"created_at":"2026-12-10T10:02:00"}]`)
			} else {
				fmt.Fprint(w, `[{"id":3,"event_type":"printer_error","printer_id":1,"created_at":"2026-12-10T11:01:00Z"}]`)
			}
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := bambuddy.New(srv.URL, "test-key")
	in := PrintErrorsInput{PrinterID: 1, ArchiveID: 14, Limit: 2}
	result, err := getPrintErrors(context.Background(), c, in)
	if err != nil {
		t.Fatal(err)
	}
	out := result.(map[string]any)
	if len(out["runs"].([]any)) != 2 {
		t.Fatalf("runs: %v", out["runs"])
	}
	run := out["runs"].([]any)[0].(map[string]any)
	if run["started_at"] != "2026-12-10T10:00:00Z" || run["completed_at"] != "2026-12-10T10:01:00.123456Z" {
		t.Fatalf("run timestamps: %v", run)
	}
	active := out["active"].(map[string]any)
	faults := active["errors"].([]any)
	first := faults[0].(map[string]any)
	if first["full_code"] != "03004000" || first["description"] != nil || first["print_error"] != "03004000" {
		t.Fatalf("fault: %v", first)
	}
	history := out["notification_history"].(map[string]any)
	if history["state"] != "available" || len(history["events"].([]any)) != 1 || history["next_offset"] != 2 {
		t.Fatalf("history: %v", history)
	}
	if event := history["events"].([]any)[0].(map[string]any); event["timestamp"] != "2026-12-10T10:01:00.123456Z" {
		t.Fatalf("notification timestamp: %v", event)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "private.example") {
		t.Fatalf("sensitive content leaked: %s", raw)
	}
	in.Offset, in.RunID = 2, 91
	result, err = getPrintErrors(context.Background(), c, in)
	if err != nil {
		t.Fatal(err)
	}
	out = result.(map[string]any)
	history = out["notification_history"].(map[string]any)
	if len(out["runs"].([]any)) != 1 || len(history["events"].([]any)) != 1 || history["next_offset"] != nil {
		t.Fatalf("second page: %v", out)
	}
	in.RunID = 92
	if _, err := getPrintErrors(context.Background(), c, in); err == nil {
		t.Fatal("missing run accepted")
	}
	in.RunID = 0
	for code, want := range map[int]string{403: "denied", 404: "unavailable", 500: "unverified"} {
		logStatus = code
		result, err = getPrintErrors(context.Background(), c, in)
		if err != nil || result.(map[string]any)["notification_history"].(map[string]any)["state"] != want {
			t.Fatalf("status %d: %v %v", code, result, err)
		}
	}
	logStatus = 200
	statusBody = `{"id":1,"connected":false,"hms_errors":[]}`
	result, err = getPrintErrors(context.Background(), c, in)
	if err != nil || result.(map[string]any)["active"].(map[string]any)["state"] != "unavailable" {
		t.Fatalf("offline: %v %v", result, err)
	}
	statusBody = `{"id":1,"connected":true}`
	result, err = getPrintErrors(context.Background(), c, in)
	if err != nil || result.(map[string]any)["active"].(map[string]any)["state"] != "unavailable" {
		t.Fatalf("missing field: %v %v", result, err)
	}
	statusBody = `{"id":1,"connected":true,"hms_errors":[]}`
	result, err = getPrintErrors(context.Background(), c, in)
	if err != nil || len(result.(map[string]any)["active"].(map[string]any)["errors"].([]any)) != 0 {
		t.Fatalf("empty current errors: %v %v", result, err)
	}
	printerStatus = 403
	_, err = getPrintErrors(context.Background(), c, in)
	if err == nil || !strings.Contains(err.Error(), "denied") || strings.Contains(err.Error(), "sensitive") {
		t.Fatalf("permission error: %v", err)
	}
}

func TestDiagnosticTime(t *testing.T) {
	for _, tt := range []struct {
		input string
		want  any
	}{
		{input: "2026-12-10T10:01:00", want: "2026-12-10T10:01:00Z"},
		{input: "2026-12-10T10:01:00.123456", want: "2026-12-10T10:01:00.123456Z"},
		{input: "2026-12-10T10:01:00Z", want: "2026-12-10T10:01:00Z"},
		{input: "2026-12-10T10:01:00.123456789Z", want: "2026-12-10T10:01:00.123456789Z"},
		{input: "2026-12-10T10:01:00.123456+02:00", want: "2026-12-10T10:01:00.123456+02:00"},
		{input: ""},
		{input: "not a timestamp"},
		{input: "2026-12-10"},
		{input: "2026-13-10T10:01:00"},
	} {
		t.Run(tt.input, func(t *testing.T) {
			if got := diagnosticTime(tt.input); got != tt.want {
				t.Fatalf("diagnosticTime(%q) = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}

func TestPrintErrorsMCP(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/printers/1/status":
			fmt.Fprint(w, `{"id":1,"connected":true,"hms_errors":[{"code":"0x4000","full_code":"03004000","severity":1,"description":"Z axis homing failed."}]}`)
		case "/api/v1/notifications/logs":
			fmt.Fprint(w, `[]`)
		default:
			t.Errorf("unexpected route %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()
	ctx := context.Background()
	server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	registerPrintErrors(server, bambuddy.New(backend.URL, "test"))
	st, ct := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	result, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "get_print_errors", Arguments: map[string]any{"printer_id": 1}})
	if err != nil || result.IsError {
		t.Fatalf("tool call: %v %v", result, err)
	}
	raw, err := json.Marshal(result.StructuredContent)
	if err != nil || !strings.Contains(string(raw), "03004000") || !strings.Contains(string(raw), "Z axis homing failed.") || !strings.Contains(string(raw), "historical_hms") {
		t.Fatalf("tool output: %s %v", raw, err)
	}
}

func TestPrintErrorsValidation(t *testing.T) {
	c := bambuddy.New("http://localhost", "test")
	for _, in := range []PrintErrorsInput{{}, {PrinterID: 1, RunID: 2}, {PrinterID: 1, Days: 91}, {PrinterID: 1, Limit: 101}, {PrinterID: 1, Offset: -1}} {
		if _, err := getPrintErrors(context.Background(), c, in); err == nil {
			t.Fatalf("accepted invalid input: %+v", in)
		}
	}
}
