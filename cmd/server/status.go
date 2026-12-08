package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"runtime/debug"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

// Set from VERSION by the image build.
var buildVersion string

func serverVersion() string {
	if buildVersion != "" {
		return buildVersion
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "development"
}

func probe(ctx context.Context, c *bambuddy.Client, path string, out any) map[string]any {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	err := c.DecodeJSON(ctx, "GET", path, nil, out)
	result := map[string]any{"state": "available"}
	if err == nil {
		return result
	}
	var response *bambuddy.HTTPError
	if errors.As(err, &response) {
		result["http_status"] = response.Status
		result["state"] = "http_error"
		if response.Status == 401 || response.Status == 403 {
			result["state"] = "denied"
		}
		if response.Status == 404 {
			result["state"] = "unavailable"
		}
	} else {
		result["state"] = "unverified"
	}
	return result
}

func serverToolNames(ctx context.Context, s *mcp.Server) ([]string, error) {
	st, ct := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, st, nil)
	if err != nil {
		return nil, err
	}
	defer ss.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "internal-tool-catalog", Version: serverVersion()}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		return nil, err
	}
	defer cs.Close()
	result := []string{}
	for t, err := range cs.Tools(ctx, nil) {
		if err != nil {
			return nil, err
		}
		result = append(result, t.Name)
	}
	return result, nil
}

func readPrinterStatus(ctx context.Context, c *bambuddy.Client, id int) (any, error) {
	if id < 1 {
		return nil, fmt.Errorf("positive printer ID required")
	}
	var status map[string]json.RawMessage
	if err := c.DecodeJSON(ctx, "GET", fmt.Sprintf("/printers/%d/status", id), nil, &status); err != nil {
		return nil, err
	}
	var returnedID int
	var connected *bool
	json.Unmarshal(status["id"], &returnedID)
	json.Unmarshal(status["connected"], &connected)
	if returnedID != id || connected == nil {
		return nil, fmt.Errorf("printer status identity or connection state is missing")
	}
	out := map[string]any{"printer_id": id, "connected": *connected, "live": nil, "snapshot_source": "BamBuddy printer status"}
	if !*connected {
		return out, nil
	}
	live := map[string]json.RawMessage{}
	for _, k := range []string{"state", "current_print", "progress", "remaining_time", "layer_num", "total_layers", "temperatures", "nozzles", "ams", "vt_tray", "last_ams_update", "awaiting_plate_clear", "current_plate_id", "nozzle_rack"} {
		if v, ok := status[k]; ok {
			live[k] = v
		}
	}
	out["live"] = live
	return out, nil
}

type statusCatalog struct {
	Standard map[string][]slicerPreset `json:"standard"`
	Local    map[string][]slicerPreset `json:"local"`
}

func probeSlicer(ctx context.Context, c *bambuddy.Client, catalog statusCatalog) map[string]any {
	result := map[string]any{
		"standard_presets_listed": len(catalog.Standard["printer"]) > 0,
		"availability":            "unverified", "version": nil,
	}
	for _, group := range []struct {
		source  string
		presets map[string][]slicerPreset
	}{{"standard", catalog.Standard}, {"local", catalog.Local}} {
		for _, p := range group.presets["process"] {
			if p.ID == "" {
				continue
			}
			var values struct {
				Resolved bool   `json:"resolved"`
				Reason   string `json:"reason"`
			}
			query := url.Values{"source": {group.source}, "id": {p.ID}, "slot": {"process"}}
			evidence := probe(ctx, c, "/slicer/preset-values?"+query.Encode(), &values)
			result["profile_resolution_probe"] = evidence
			if evidence["state"] != "available" {
				return result
			}
			switch {
			case values.Resolved:
				result["availability"] = "reachable_for_profile_resolution"
			case values.Reason == "not_configured":
				result["availability"] = "not_configured"
			case values.Reason == "sidecar_unavailable":
				result["availability"] = "unavailable"
			}
			return result
		}
	}
	return result
}

func probeLocalPresetManagement(ctx context.Context, c *bambuddy.Client) map[string]any {
	var catalog struct {
		Process  []json.RawMessage `json:"process"`
		Filament []json.RawMessage `json:"filament"`
	}
	read := probe(ctx, c, "/local-presets/", &catalog)
	operations := func(listed bool) map[string]any {
		state := read["state"]
		if state == "http_error" || (state == "available" && !listed) {
			state = "unverified"
		}
		return map[string]any{"read": state, "create": "unverified", "update": "unverified", "delete": "unverified"}
	}
	mode := "api_key"
	if c.PresetWriteAuthEnabled() {
		mode = "user_login"
	}
	return map[string]any{
		"process_profiles": operations(catalog.Process != nil), "filament_profiles": operations(catalog.Filament != nil),
		"read_probe": read, "write_authentication": map[string]any{"mode": mode, "configured": c.PresetWriteAuthEnabled(),
			"permission_evidence": "No write or login was attempted. BamBuddy 1.3.2 requires settings:update, which API keys cannot hold."},
	}
}

func libraryCapabilities(ctx context.Context, c *bambuddy.Client, version string, versionProbe map[string]any, journalEnabled bool) map[string]any {
	var tree []libraryFolder
	read := probe(ctx, c, "/library/folders", &tree)
	state := "unverified"
	switch read["http_status"] {
	case 401:
		state = "not_authenticated"
	case 403:
		state = "permission_denied"
	case 404:
		state = "unavailable"
	}
	preview := state
	if read["state"] == "available" && tree != nil {
		preview = "available"
	}
	naming := state
	if !journalEnabled {
		naming = "unavailable"
	}
	native := "unverified"
	if versionProbe["state"] == "available" && (version == "1.3.2" || version == "v1.3.2") {
		native = "verified_in_upstream_source"
	}
	return map[string]any{
		"file_rename": state, "file_move": state, "combined_move_rename": state, "folder_rename": state,
		"empty_folder_delete": "unsupported", "empty_folder_cleanup_preview": preview, "custom_slice_output_filename": naming,
		"native_api_evidence": native, "slice_journal_configured": journalEnabled,
		"read_probe": read, "permission_evidence": "Read probes only; write permissions and visibility of other owners' rows are not verified.",
	}
}

func registerStatus(s *mcp.Server, c *bambuddy.Client, journalEnabled bool) {
	mcp.AddTool(s, &mcp.Tool{Name: "get_server_info", Description: "Read MCP build version and registered tools. Probe BamBuddy version and selected read permissions, including local presets. Reports configured preset write authentication without signing in or testing writes. Checks Slicer profile resolution when a process preset is available.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, _ *mcp.CallToolRequest, _ Empty) (*mcp.CallToolResult, Output, error) {
		names, err := serverToolNames(ctx, s)
		if err != nil {
			return nil, Output{}, err
		}
		var version struct {
			Version string `json:"version"`
		}
		var printers json.RawMessage
		var catalog statusCatalog
		var projects []projectRecord
		api := probe(ctx, c, "/updates/version", &version)
		printerRead := probe(ctx, c, "/printers/", &printers)
		presets := probe(ctx, c, "/slicer/presets", &catalog)
		projectList := probe(ctx, c, projectsPath+"/", &projects)
		projectState := projectList["state"]
		projectProbes := map[string]any{"list": projectList, "detail": map[string]any{"state": "not_sampled"}}
		if projectState == "available" {
			if projects == nil {
				projectList["state"] = "unverified"
				projectState = "unverified"
			} else if len(projects) > 0 {
				if id := projectValue[int](projects[0], "id"); id > 0 {
					var sample projectRecord
					detail := probe(ctx, c, nativePath(id), &sample)
					if detail["state"] == "available" && projectValue[int](sample, "id") != id {
						detail["state"] = "unverified"
					}
					projectProbes["detail"] = detail
					if detail["state"] != "available" {
						projectState = "partially_available"
					}
				} else {
					projectProbes["detail"] = map[string]any{"state": "unverified"}
					projectState = "partially_available"
				}
			}
		}
		return nil, Output{map[string]any{"mcp_version": serverVersion(), "tool_count": len(names), "tools": names,
			"bambuddy_version": version.Version, "version_endpoint": api,
			"project_management":      map[string]any{"availability": projectState, "read_probes": projectProbes, "write_permissions": "unverified"},
			"read_probes":             map[string]any{"printers": printerRead, "slicer_catalog": presets},
			"local_preset_management": probeLocalPresetManagement(ctx, c),
			"library_management":      libraryCapabilities(ctx, c, version.Version, api, journalEnabled),
			"printer_storage": map[string]any{
				"inspection": "per_printer_read_probe_required", "filesystem_capacity": "unavailable",
				"cleanup_execution": "unsupported", "direct_printer_connection": false,
				"reason": "No verified file provenance, reliable retention timestamps, fresh status or atomic active/pending-job deletion guard.",
			},
			"slicer":              probeSlicer(ctx, c, catalog),
			"permission_evidence": "Read probes only; write permissions are unverified"}}, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "get_printer_status", Description: "Read current job, progress, temperatures, nozzle, AMS and external tray from BamBuddy for a printer ID. Offline responses omit live values. Missing hardware values are unknown.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, _ *mcp.CallToolRequest, in AMSPrinter) (*mcp.CallToolResult, Output, error) {
		v, err := readPrinterStatus(ctx, c, in.PrinterID)
		return nil, Output{v}, err
	})
	mcp.AddTool(s, &mcp.Tool{Name: "get_printer_configuration", Description: "Read allowlisted registered hardware configuration for a printer ID. Values are stored configuration, separate from installed hardware telemetry.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, _ *mcp.CallToolRequest, in AMSPrinter) (*mcp.CallToolResult, Output, error) {
		if in.PrinterID < 1 {
			return nil, Output{}, fmt.Errorf("positive printer ID required")
		}
		v, err := c.JSON(ctx, "GET", fmt.Sprintf("/printers/%d", in.PrinterID), nil)
		if err != nil {
			return nil, Output{}, err
		}
		row, err := profileObject(v)
		if err != nil || row["id"] != float64(in.PrinterID) {
			return nil, Output{}, fmt.Errorf("unexpected printer configuration identity")
		}
		return nil, Output{map[string]any{"source": "stored", "configuration": pickProfile(row, []string{"id", "name", "model", "nozzle_count", "is_active", "location"})}}, nil
	})
}
