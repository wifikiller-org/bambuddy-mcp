package main

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
	"github.com/wifikiller-org/bambuddy-mcp/internal/printerstorage"
)

type PrinterStorageAnalysisInput struct {
	PrinterID  int    `json:"printer_id" jsonschema:"Exact positive BamBuddy printer ID"`
	Directory  string `json:"directory,omitempty" jsonschema:"Absolute canonical external-storage directory; default /"`
	Recursive  bool   `json:"recursive,omitempty" jsonschema:"Include discovered subdirectories within strict scan bounds"`
	MaxDepth   int    `json:"max_depth,omitempty" jsonschema:"Maximum recursion depth 0 through 3; recursive default 1"`
	MinAgeDays *int   `json:"min_age_days,omitempty" jsonschema:"Minimum age in days, 1 through 3650; default 7; cumulative with keep_latest"`
	KeepLatest *int   `json:"keep_latest,omitempty" jsonschema:"Retain at least 1 through 1000 newest print files; default 5; timestamp ties all retained"`
}

func (in PrinterStorageAnalysisInput) options() printerstorage.ListOptions {
	return printerstorage.ListOptions{PrinterID: in.PrinterID, Directory: in.Directory, Recursive: in.Recursive, MaxDepth: in.MaxDepth}
}

type PrinterStorageCleanupInput struct {
	PrinterStorageAnalysisInput
	Execute       bool   `json:"execute,omitempty" jsonschema:"Default false creates a read-only blocked plan. True requires cleanup_plan_id but is always refused until safe upstream cleanup exists"`
	CleanupPlanID string `json:"cleanup_plan_id,omitempty" jsonschema:"Exact printer-bound dry-run plan ID; expires after 15 minutes; single authorization attempt; lost on server restart"`
}

func printerStorageResult(value any, err error) (*mcp.CallToolResult, Output, error) {
	if err == nil {
		return nil, Output{value}, nil
	}
	var storageErr *printerstorage.Error
	if !errors.As(err, &storageErr) {
		storageErr = &printerstorage.Error{Code: "internal_storage_error"}
	}
	return structuredToolResult(&mcp.CallToolResult{
		IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: storageErr.Error()}},
	}, map[string]any{"error": storageErr})
}

func registerPrinterStorage(s *mcp.Server, c *bambuddy.Client) {
	storage := printerstorage.New(c)
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	mcp.AddTool(s, &mcp.Tool{Name: "get_printer_storage", Annotations: readOnly,
		Description: "Read external printer storage via BamBuddy's existing FTPS adapter. Reports cached SD presence, parsed AVBL free bytes if available, and separately the upstream file-size sum. Total/used filesystem capacity and utilization remain null. Never connects directly to the printer or changes settings."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in AMSPrinter) (*mcp.CallToolResult, Output, error) {
			out, err := storage.Storage(ctx, in.PrinterID)
			return printerStorageResult(out, err)
		})
	mcp.AddTool(s, &mcp.Tool{Name: "list_printer_files", Annotations: readOnly,
		Description: "Read a bounded external-storage directory scan via BamBuddy. Local extension filtering, sorting and offset pagination; recursive maximum depth 3, 32 directories, 2000 entries. Categories are hints, all files protected. Timestamps are not verified retention evidence. Listing errors never become empty success."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in printerstorage.ListOptions) (*mcp.CallToolResult, Output, error) {
			out, err := storage.List(ctx, in)
			return printerStorageResult(out, err)
		})
	mcp.AddTool(s, &mcp.Tool{Name: "analyze_printer_storage", Annotations: readOnly,
		Description: "Analyze listed file sizes by direct-parent directory and category, largest files, best-effort oldest print-file hints and protection reasons. Retention defaults to age >7 days AND outside the latest 5 (ties retained). Unverified provenance, timestamps, fresh status and pending jobs block every deletion; zero eligible bytes is not filesystem free space."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in PrinterStorageAnalysisInput) (*mcp.CallToolResult, Output, error) {
			policy, err := printerstorage.NewPolicy(in.MinAgeDays, in.KeepLatest)
			if err != nil {
				return printerStorageResult(nil, err)
			}
			out, err := storage.Analyze(ctx, in.options(), policy)
			return printerStorageResult(out, err)
		})
	mcp.AddTool(s, &mcp.Tool{Name: "cleanup_printer_storage",
		Description: "Default dry-run creates an expiring printer-bound blocked plan with an exact EMPTY deletion list and all exclusions. No execution capability exists: execute=true validates a plan, consumes one authorization attempt and explicitly refuses deletion for every model/firmware. No DELETE, print control, queue access, library/archive changes, formatting or retry. Plans are server-local, max 32, valid 15 minutes."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in PrinterStorageCleanupInput) (*mcp.CallToolResult, Output, error) {
			if in.Execute {
				if in.Directory != "" || in.Recursive || in.MaxDepth != 0 || in.MinAgeDays != nil || in.KeepLatest != nil {
					return printerStorageResult(nil, &printerstorage.Error{Code: "execute_cannot_change_plan"})
				}
				err := storage.Execute(ctx, in.PrinterID, in.CleanupPlanID)
				if err == nil {
					err = &printerstorage.Error{Code: "cleanup_execution_unsupported"}
				}
				return printerStorageResult(nil, err)
			}
			if in.CleanupPlanID != "" {
				return printerStorageResult(nil, &printerstorage.Error{Code: "plan_id_requires_execute"})
			}
			policy, err := printerstorage.NewPolicy(in.MinAgeDays, in.KeepLatest)
			if err != nil {
				return printerStorageResult(nil, err)
			}
			out, err := storage.DryRun(ctx, in.options(), policy)
			return printerStorageResult(out, err)
		})
}
