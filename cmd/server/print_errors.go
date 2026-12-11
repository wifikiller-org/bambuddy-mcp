package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type PrintErrorsInput struct {
	PrinterID int `json:"printer_id" jsonschema:"Exact printer ID"`
	ArchiveID int `json:"archive_id,omitempty" jsonschema:"Optional exact archive ID"`
	RunID     int `json:"run_id,omitempty" jsonschema:"Optional exact run ID; requires archive_id"`
	Days      int `json:"days,omitempty" jsonschema:"Notification lookback 1-90 days, default 7"`
	Limit     int `json:"limit,omitempty" jsonschema:"Notification page size 1-100, default 25"`
	Offset    int `json:"offset,omitempty" jsonschema:"Global notification page offset, not a printer-specific offset"`
}

var diagnosticCode = regexp.MustCompile(`^[0-9a-fA-F]{1,16}$`)
var diagnosticShortCode = regexp.MustCompile(`^(0[xX])?[0-9a-fA-F]{1,16}$`)
var diagnosticText = regexp.MustCompile(`^[A-Za-z0-9 ,.!?()'_-]{1,256}$`)
var diagnosticSensitive = regexp.MustCompile(`(?i)(token|secret|password|credential|api.?key|bearer|authorization|[a-z0-9_-]{32,})`)

func safeDiagnosticText(s string) any {
	if !diagnosticText.MatchString(s) || diagnosticSensitive.MatchString(s) {
		return nil
	}
	return s
}

func diagnosticTime(s string) any {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Format(time.RFC3339Nano)
		}
	}
	return nil
}

func diagnosticState(err error) string {
	var response *bambuddy.HTTPError
	if errors.As(err, &response) {
		switch response.Status {
		case 401, 403:
			return "denied"
		case 404, 405:
			return "unavailable"
		}
	}
	return "unverified"
}

func diagnosticReadError(source string, err error) error {
	var response *bambuddy.HTTPError
	if errors.As(err, &response) {
		return fmt.Errorf("%s read %s (HTTP %d)", source, diagnosticState(err), response.Status)
	}
	return fmt.Errorf("%s read unverified", source)
}

func getPrintErrors(ctx context.Context, c *bambuddy.Client, in PrintErrorsInput) (any, error) {
	if in.Days == 0 {
		in.Days = 7
	}
	if in.Limit == 0 {
		in.Limit = 25
	}
	if in.PrinterID < 1 || in.ArchiveID < 0 || in.RunID < 0 || (in.RunID > 0 && in.ArchiveID == 0) || in.Days < 1 || in.Days > 90 || in.Limit < 1 || in.Limit > 100 || in.Offset < 0 || in.Offset > 100000 {
		return nil, fmt.Errorf("invalid printer, archive, run or pagination parameters")
	}
	out := map[string]any{"printer_id": in.PrinterID, "archive_id": nil, "run_id": nil,
		"correlation":    "Current faults and notification events are not linked to archive runs; timestamps alone do not prove a cause.",
		"historical_hms": "unavailable: BamBuddy does not expose structured historical HMS events; notification history is incomplete."}
	if in.ArchiveID > 0 {
		if _, err := readArchive(ctx, c, in.ArchiveID); err != nil {
			return nil, diagnosticReadError("archive", err)
		}
		var runs struct {
			Items []struct {
				ID          int    `json:"id"`
				ArchiveID   *int   `json:"archive_id"`
				PrinterID   *int   `json:"printer_id"`
				Status      string `json:"status"`
				StartedAt   string `json:"started_at"`
				CompletedAt string `json:"completed_at"`
			} `json:"items"`
			Total int `json:"total"`
		}
		if err := c.DecodeJSON(ctx, "GET", archivePath(in.ArchiveID)+"/runs", nil, &runs); err != nil {
			return nil, diagnosticReadError("archive runs", err)
		}
		if runs.Items == nil || runs.Total != len(runs.Items) {
			return nil, fmt.Errorf("unexpected archive runs response")
		}
		selected := []any{}
		for _, run := range runs.Items {
			if run.ID < 1 || run.ArchiveID == nil || *run.ArchiveID != in.ArchiveID {
				return nil, fmt.Errorf("unexpected archive run identity")
			}
			if in.RunID != 0 && run.ID != in.RunID {
				continue
			}
			if run.PrinterID == nil || *run.PrinterID != in.PrinterID {
				if in.RunID != 0 {
					return nil, fmt.Errorf("run printer identity does not match")
				}
				continue
			}
			if len(selected) >= 100 {
				return nil, fmt.Errorf("too many matching runs; select an exact run_id")
			}
			status := any(nil)
			switch run.Status {
			case "completed", "failed", "stopped", "cancelled", "skipped", "printing":
				status = run.Status
			}
			selected = append(selected, map[string]any{"run_id": run.ID, "status": status, "started_at": diagnosticTime(run.StartedAt), "completed_at": diagnosticTime(run.CompletedAt)})
		}
		if in.RunID != 0 && len(selected) != 1 {
			return nil, fmt.Errorf("run not found in archive for printer")
		}
		out["archive_id"], out["runs"] = in.ArchiveID, selected
		if in.RunID != 0 {
			out["run_id"] = in.RunID
		}
	}

	var status struct {
		ID        int   `json:"id"`
		Connected *bool `json:"connected"`
		Errors    *[]struct {
			Code        string  `json:"code"`
			FullCode    string  `json:"full_code"`
			Severity    *int    `json:"severity"`
			Description *string `json:"description"`
		} `json:"hms_errors"`
	}
	if err := c.DecodeJSON(ctx, "GET", fmt.Sprintf("/printers/%d/status", in.PrinterID), nil, &status); err != nil {
		return nil, diagnosticReadError("printer status", err)
	}
	if status.ID != in.PrinterID || status.Connected == nil {
		return nil, fmt.Errorf("printer status identity or connection state is missing")
	}
	active := map[string]any{"state": "unavailable", "source": "printer_status", "errors": nil}
	if *status.Connected && status.Errors != nil {
		if len(*status.Errors) > 100 {
			return nil, fmt.Errorf("too many active HMS errors")
		}
		rows := []any{}
		for _, fault := range *status.Errors {
			if !diagnosticShortCode.MatchString(fault.Code) {
				return nil, fmt.Errorf("unexpected HMS code")
			}
			var full, description, severity, printError any
			if diagnosticCode.MatchString(fault.FullCode) {
				full = fault.FullCode
				if len(fault.FullCode) == 8 {
					printError = fault.FullCode
				}
			}
			if fault.Description != nil {
				description = safeDiagnosticText(*fault.Description)
			}
			if fault.Severity != nil && *fault.Severity >= 0 && *fault.Severity <= 3 {
				severity = *fault.Severity
			}
			rows = append(rows, map[string]any{"code": fault.Code, "full_code": full, "severity": severity, "description": description, "timestamp": nil, "print_error": printError})
		}
		active["state"], active["errors"] = "available", rows
	}
	out["active"] = active

	query := url.Values{"event_type": {"printer_error"}, "days": {fmt.Sprint(in.Days)}, "limit": {fmt.Sprint(in.Limit)}, "offset": {fmt.Sprint(in.Offset)}}
	var logs []struct {
		ID        int    `json:"id"`
		PrinterID *int   `json:"printer_id"`
		EventType string `json:"event_type"`
		CreatedAt string `json:"created_at"`
	}
	history := map[string]any{"state": "available", "source": "notification_log", "days": in.Days, "limit": in.Limit, "offset": in.Offset, "events": nil,
		"limitations": "Incomplete, provider-dependent notifications; duplicates possible. Page offset applies before printer filtering. No structured HMS code or run association."}
	if err := c.DecodeJSON(ctx, "GET", "/notifications/logs?"+query.Encode(), nil, &logs); err != nil {
		history["state"] = diagnosticState(err)
	} else if logs == nil || len(logs) > in.Limit {
		history["state"] = "unverified"
	} else {
		events := []any{}
		for _, row := range logs {
			if row.ID < 1 || row.EventType != "printer_error" || diagnosticTime(row.CreatedAt) == nil {
				history["state"] = "unverified"
				events = nil
				break
			}
			if row.PrinterID != nil && *row.PrinterID == in.PrinterID {
				events = append(events, map[string]any{"timestamp": diagnosticTime(row.CreatedAt), "source": "notification_log"})
			}
		}
		history["events"] = events
		history["next_offset"] = nil
		if len(logs) == in.Limit {
			if in.Offset+len(logs) <= 100000 {
				history["next_offset"] = in.Offset + len(logs)
			} else {
				history["pagination_limit_reached"] = true
			}
		}
	}
	out["notification_history"] = history
	return out, nil
}

func registerPrintErrors(s *mcp.Server, c *bambuddy.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "get_print_errors", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}, Description: "Read current HMS faults and incomplete paginated printer-error notification evidence. Optional exact archive and run IDs provide context, not causal correlation. Historical HMS codes are not exposed by BamBuddy."}, func(ctx context.Context, _ *mcp.CallToolRequest, in PrintErrorsInput) (*mcp.CallToolResult, Output, error) {
		v, err := getPrintErrors(ctx, c, in)
		return nil, Output{v}, err
	})
}
