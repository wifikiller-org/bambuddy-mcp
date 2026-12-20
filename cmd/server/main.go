package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
	"github.com/wifikiller-org/bambuddy-mcp/internal/camera"
	"github.com/wifikiller-org/bambuddy-mcp/internal/limits"
)

type ID struct {
	ID int `json:"id" jsonschema:"positive library file or job ID"`
}
type Empty struct{}
type ProfileFilter struct {
	Printer string `json:"printer,omitempty"`
}
type Preset struct {
	Source string `json:"source"`
	ID     string `json:"id"`
}
type Slice struct {
	FolderTarget
	ID                      int              `json:"id"`
	Plate                   int              `json:"plate" jsonschema:"0 for all plates or 1-based plate index"`
	OutputFilename          string           `json:"output_filename,omitempty" jsonschema:"Exact .gcode.3mf result basename; requires a persistent slice journal"`
	OutputNaming            string           `json:"output_naming,omitempty" jsonschema:"Optional strategy plate: source stem followed by _P and the plate index; requires a positive plate and a persistent journal"`
	Printer                 Preset           `json:"printer"`
	Process                 *Preset          `json:"process,omitempty" jsonschema:"Required for normal slicing; forbidden when preserve_process_settings is true."`
	Filaments               []Preset         `json:"filaments,omitempty"`
	Resolution              *SpoolResolution `json:"resolution,omitempty"`
	BedType                 string           `json:"bed_type,omitempty" jsonschema:"Explicit desired BamBuddy build-plate type; never infers the physically installed plate"`
	PreserveProcessSettings bool             `json:"preserve_process_settings,omitempty" jsonschema:"Request full embedded process preservation when changing presets. Currently performs only a partial read-only preflight and rejects before submission."`
	ProcessOverrides        map[string]any   `json:"process_overrides,omitempty" jsonschema:"Typed allowlisted process settings over selected presets in spool-resolution mode. print_sequence: by layer or by object; timelapse_type: 0 (instant) or 1 (smooth); wall_generator: classic or arachne. Use get_process_profile for definitions and ranges. Sequential collision safety is not verified by configuration readback. Object overrides are preserved and reported if shadowing. tree_support_wall_count=-1 is auto; support_filament/support_interface_filament=0 is automatic, positive integers are one-based project positions, never AMS IDs."`
}
type Compare struct {
	Original int `json:"original"`
	Result   int `json:"result"`
}
type Preview struct {
	ID    int `json:"id"`
	Plate int `json:"plate"`
}
type Output struct {
	Data any `json:"data"`
}

func structuredToolResult(result *mcp.CallToolResult, value any) (*mcp.CallToolResult, Output, error) {
	output := Output{value}
	// The SDK skips typed output marshaling for error results.
	if result.IsError {
		raw, err := json.Marshal(output)
		if err != nil {
			return nil, Output{}, fmt.Errorf("marshal structured tool error: %w", err)
		}
		result.StructuredContent = json.RawMessage(raw)
		if len(result.Content) == 0 {
			result.Content = []mcp.Content{&mcp.TextContent{Text: string(raw)}}
		}
	}
	return result, output, nil
}

func validPreset(p Preset) bool { return (p.Source == "standard" || p.Source == "local") && p.ID != "" }
func main() {
	if len(os.Args) == 6 && os.Args[1] == "--profile-bundle-digest" {
		provider, err := analysis.LoadLocalProfileBundle(context.Background(), os.Args[2], os.Args[3], os.Args[4], "", os.Args[5])
		if err != nil {
			log.Fatal(err)
		}
		if err := json.NewEncoder(os.Stdout).Encode(provider.Identity()); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "--geometry-worker" {
		if err := runGeometryWorker(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if err := limits.Validate(); err != nil {
		log.Fatal(err)
	}
	base, key, token := os.Getenv("BAMBUDDY_URL"), os.Getenv("BAMBUDDY_API_KEY"), os.Getenv("MCP_TOKEN")
	u, e := url.Parse(base)
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") || len(key) == 0 || len(token) < 32 {
		log.Fatal("configure BAMBUDDY_URL, BAMBUDDY_API_KEY and MCP_TOKEN (at least 32 characters)")
	}
	c := bambuddy.New(base, key)
	if err := c.ConfigurePresetWriteAuth(os.Getenv("BAMBUDDY_PRESET_WRITE_AUTH_ENABLED"), os.Getenv("BAMBUDDY_PRESET_WRITE_USERNAME"), os.Getenv("BAMBUDDY_PRESET_WRITE_PASSWORD_FILE")); err != nil {
		log.Fatal(err)
	}
	gate, e := loadSliceGate(os.Getenv("MCP_SLICE_STATE_FILE"))
	if e != nil {
		log.Fatal(e)
	}
	cameras, err := camera.LoadConfig(os.Getenv("MCP_CAMERAS_FILE"))
	if err != nil {
		log.Fatal(err)
	}
	profiles, err := configuredProfileProvider(context.Background())
	if err != nil {
		log.Fatal(err)
	}
	s := newMCPServerWithProfileProvider(c, gate, cameras, profiles)
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	mux := http.NewServeMux()
	mux.Handle("/mcp", cameraResponseContext(handler))
	// Explicit authenticated binary transfer, independent of MCP tool result size.
	mux.HandleFunc("POST /files", func(w http.ResponseWriter, r *http.Request) { serveUpload(c, w, r) })
	mux.HandleFunc("GET /files/{id}", func(w http.ResponseWriter, r *http.Request) { serveExport(c, w, r) })
	registerNativeProjectDownloads(mux, c)
	limit, e := concurrencyLimit(os.Getenv("MCP_MAX_CONCURRENT_REQUESTS"))
	if e != nil {
		log.Fatal(e)
	}
	outer := protectWithLimit(mux, token, limit)
	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	srv := &http.Server{Addr: addr, Handler: outer, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 105 * time.Second, WriteTimeout: 105 * time.Second, IdleTimeout: 60 * time.Second}
	log.Fatal(srv.ListenAndServe())
}
func newMCPServer(c *bambuddy.Client) *mcp.Server {
	return newMCPServerWithGate(c, &sliceGate{})
}

func newMCPServerWithGate(c *bambuddy.Client, gate *sliceGate) *mcp.Server {
	return newMCPServerWithCameras(c, gate, nil)
}

func newMCPServerWithCameras(c *bambuddy.Client, gate *sliceGate, cameras []camera.Config) *mcp.Server {
	return newMCPServerWithProfileProvider(c, gate, cameras, nil)
}

func newMCPServerWithProfileProvider(c *bambuddy.Client, gate *sliceGate, cameras []camera.Config, profiles analysis.ProfileProvider) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "bambuddy-mcp", Version: serverVersion()}, nil)
	registerCameras(s, newCameraService(c, cameras))
	registerLibrary(s, c)
	mcp.AddTool(s, &mcp.Tool{Name: "list_profiles", Description: "List available slicer presets; optional exact printer ID filter; use local or standard references for slice_model"}, func(ctx context.Context, _ *mcp.CallToolRequest, in ProfileFilter) (*mcp.CallToolResult, Output, error) {
		v, e := c.JSON(ctx, "GET", "/slicer/presets", nil)
		if e == nil && in.Printer != "" {
			v = filterProfiles(v, in.Printer)
		}
		return nil, Output{v}, e
	})
	mcp.AddTool(s, &mcp.Tool{Name: "slice_model", Description: "Slice a library 3MF. Supply explicit references (filaments, no resolution) for embedded-settings mode, which slices with the project's own process and per-position filament values and verifies them against the G-code config block afterwards; or resolution with ordered spool IDs and optional explicit per-spool references to apply the selected machine, process and resolved filament presets. In preset mode, process_overrides supplies explicit allowlisted values and available spool colors retain their position. preserve_process_settings currently provides only a partial read-only preflight and always blocks submission. Returns a job ID for supported modes. Optional folder_id selects the exact destination; get_slice_status verifies or places the result. Inspect the completed output with validate_slice_filament_profiles. Slicing only."}, func(ctx context.Context, _ *mcp.CallToolRequest, in Slice) (*mcp.CallToolResult, Output, error) {
		if in.PreserveProcessSettings {
			return preservationPreflight(ctx, c, profiles, in)
		}
		if in.ID < 1 || in.Plate < 0 || !validPreset(in.Printer) || in.Process == nil || !validPreset(*in.Process) || len(in.Filaments) > 32 || (in.Resolution == nil && len(in.Filaments) == 0) || (in.Resolution != nil && len(in.Filaments) != 0) {
			return nil, Output{}, fmt.Errorf("invalid slice parameters")
		}
		for _, p := range in.Filaments {
			if !validPreset(p) {
				return nil, Output{}, fmt.Errorf("invalid filament preset")
			}
		}
		data, e := c.Download(ctx, in.ID)
		if e != nil {
			return nil, Output{}, e
		}
		settings, e := analysis.Member(data, analysis.ProjectSettingsMember, 8<<20)
		if e != nil {
			return nil, Output{}, fmt.Errorf("embedded project settings required: %w", e)
		}
		expectation, e := analysis.PrepareSlice(data, in.Plate)
		if e != nil {
			return nil, Output{}, fmt.Errorf("pre-slice layout verification failed: %w", e)
		}
		embedded := in.Resolution == nil
		if embedded && len(in.ProcessOverrides) != 0 {
			return nil, Output{}, fmt.Errorf("process_overrides require spool resolution and explicit printer/process presets")
		}
		overrides, err := sliceProcessOverrides(in.ProcessOverrides)
		if err != nil {
			return nil, Output{}, err
		}
		if embedded && in.Printer.Source == "standard" {
			var source struct {
				Printer string `json:"printer_settings_id"`
			}
			if json.Unmarshal(settings, &source) == nil && source.Printer != "" && source.Printer != in.Printer.ID {
				return nil, Output{}, fmt.Errorf("embedded printer profile %q differs from requested %q; use spool resolution to apply the selected printer preset", source.Printer, in.Printer.ID)
			}
		}
		expectation.EmbeddedSettings = embedded
		if embedded {
			if err := analysis.ValidateProjectSupportAssignments(expectation.Model, expectation.Settings); err != nil {
				return nil, Output{}, err
			}
		}
		payload := map[string]any{"plate": in.Plate, "printer_preset": in.Printer, "process_preset": in.Process, "use_embedded_settings": embedded, "export_3mf": true, "auto_arrange": false, "auto_orient": false}
		embeddedBedType, err := projectSliceBedType(settings)
		if err != nil {
			return nil, Output{}, err
		}
		desiredBedType := embeddedBedType
		warnings := []string{}
		if in.BedType != "" {
			desiredBedType, err = normalizeSliceBedType(in.BedType)
			if err != nil {
				return nil, Output{}, err
			}
			if desiredBedType != embeddedBedType {
				warnings = append(warnings, fmt.Sprintf("desired bed type %q differs from embedded project bed type %q", desiredBedType, embeddedBedType))
			}
		}
		if !embedded {
			if desiredBedType != "" {
				payload["bed_type"] = desiredBedType
			}
		} else if in.BedType != "" {
			warnings = append(warnings, "embedded-settings historical slices retain the project's bed type; bed_type does not override it")
		}
		var resolved []resolvedSpool
		if in.Resolution != nil {
			var err error
			resolved, err = resolveSpools(ctx, c, *in.Resolution, in.Printer)
			if err != nil {
				return nil, Output{}, err
			}
			for _, r := range resolved {
				in.Filaments = append(in.Filaments, r.Reference)
			}
		}
		payload["filament_presets"] = in.Filaments
		if len(overrides) != 0 {
			payload["process_overrides"] = overrides
		}
		if len(resolved) > 0 {
			colours := make([]string, len(resolved))
			hasColour := false
			for i, r := range resolved {
				colours[i] = r.Colour
				hasColour = hasColour || r.Colour != ""
			}
			if hasColour {
				payload["filament_colours"] = colours
			}
		}
		plan := &sliceValidationPlan{Source: in.ID, SourceSHA: digest(data), Filaments: resolved, Expectation: expectation, DesiredBedType: desiredBedType, Warnings: warnings, ProcessOverrides: overrides,
			ProcessProfile: sliceProfileEvidence{State: "unavailable", Reference: *in.Process}}
		if embedded {
			plan.ProcessProfile.State = "embedded_mode"
		}
		if !embedded {
			plan.Warnings = append(plan.Warnings, "preset mode uses the selected process preset, not all embedded project values; only explicitly supplied process_overrides are verified as overrides")
			plan.ProcessProfile = readSliceProcessProfile(ctx, c, *in.Process)
			if err := validateSliceProcessOverrides(overrides, in.Resolution.Nozzle, plan.ProcessProfile.Values); err != nil {
				return nil, Output{}, err
			}
			plan.FilamentProfiles = readSliceFilamentProfiles(ctx, c, resolved)
		}
		plan.Warnings = append(plan.Warnings, analysis.ModelOverrideWarningsForPlate(expectation.Model, overrides, expectation.RequestedPlate)...)
		if !embedded {
			if err := validateSliceSupportFilaments(expectation, plan.ProcessProfile.Values, overrides, len(in.Filaments)); err != nil {
				return nil, Output{}, err
			}
		}
		v, e := gate.submitWithNaming(ctx, c, in.ID, payload, in.FolderID, sliceNaming{in.OutputFilename, in.OutputNaming, in.Plate}, plan)
		if job, ok := v.(map[string]any); e == nil && ok && resolved != nil {
			job["resolved_filaments"] = resolved
			job["process_profile"] = plan.ProcessProfile
			job["filament_profiles"] = plan.FilamentProfiles
		}
		if job, ok := v.(map[string]any); e == nil && ok && len(plan.Warnings) > 0 {
			job["warnings"] = plan.Warnings
		}
		var blocked *sliceBlockedError
		if errors.As(e, &blocked) {
			return structuredToolResult(&mcp.CallToolResult{
				IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: blocked.Error()}},
			}, map[string]any{"error": blocked})
		}
		return nil, Output{v}, e
	})
	mcp.AddTool(s, &mcp.Tool{Name: "get_slice_status", Description: "Poll a slice job by exact job ID. With folder_id supplied at submission, verify and if necessary move only the completed result to that folder. Technical completion, archive validation and filament totals have separate evidence. Sequential slices report per-plate OBJECT_ID marker-block order when identities are unambiguous; markers do not prove actual extrusion or collision clearance."}, func(ctx context.Context, _ *mcp.CallToolRequest, in ID) (*mcp.CallToolResult, Output, error) {
		if in.ID < 1 {
			return nil, Output{}, fmt.Errorf("invalid job ID")
		}
		v, e := gate.status(ctx, c, in.ID)
		return nil, Output{v}, e
	})
	registerSliceJournalRecovery(s, c, gate)
	registerSequentialValidation(s, c)
	mcp.AddTool(s, &mcp.Tool{Name: "get_slice_report", Description: "Extract per-plate estimates, filament, recorded warnings and G-code path evidence from a sliced library file. Reports first model extrusion height and explicit raft evidence; Support labels alone cannot distinguish raft."}, func(ctx context.Context, _ *mcp.CallToolRequest, in ID) (*mcp.CallToolResult, analysis.Report, error) {
		b, e := c.Download(ctx, in.ID)
		if e != nil {
			return nil, analysis.Report{}, e
		}
		v, e := analysis.Parse(b)
		if e == nil {
			v.AddLayerEvidence(ctx, b)
		}
		return nil, v, e
	})
	mcp.AddTool(s, &mcp.Tool{Name: "inspect_3mf", Description: "Read embedded project settings"}, func(ctx context.Context, _ *mcp.CallToolRequest, in ID) (*mcp.CallToolResult, Output, error) {
		v, e := settings(ctx, c, in.ID)
		return nil, Output{v}, e
	})
	mcp.AddTool(s, &mcp.Tool{Name: "compare_settings", Description: "Compare embedded project setting values, not geometry or object overrides"}, func(ctx context.Context, _ *mcp.CallToolRequest, in Compare) (*mcp.CallToolResult, Output, error) {
		a, e := settings(ctx, c, in.Original)
		if e != nil {
			return nil, Output{}, e
		}
		b, e := settings(ctx, c, in.Result)
		if e != nil {
			return nil, Output{}, e
		}
		d := map[string]any{}
		for k, v := range a {
			w, ok := b[k]
			if !ok || string(v) != string(w) {
				d[k] = map[string]any{"original": v, "result": w}
			}
		}
		for k, w := range b {
			if _, ok := a[k]; !ok {
				d[k] = map[string]any{"original": nil, "result": w}
			}
		}
		return nil, Output{d}, nil
	})
	registerInspection(s, c)
	registerGcode(s, c)
	registerJobCheck(s, c)
	registerImport(s, c)
	var inventoryWrites sync.Mutex
	registerInventory(s, c, &inventoryWrites)
	registerProfileManagement(s, c, &inventoryWrites)
	registerPresetImportValidation(s, c)
	registerSpoolResolution(s, c)
	registerAMS(s, c)
	registerStatus(s, c, gate.statePath != "")
	registerPrinterStorage(s, c)
	registerExport(s, c)
	registerProjectSettings(s, c)
	registerNativeProjects(s, c)
	registerModelPatch(s, c)
	registerAMSPreview(s, c)
	registerFilamentAttachment(s, c)
	registerArchives(s, c)
	registerPrintErrors(s, c)
	registerEditableProjects(s, c)
	registerMergeProjects(s, c)
	registerReconstructProjects(s, c)
	registerArrange(s, c)
	registerProcessProfiles(s, c, &inventoryWrites)
	return s
}

func settings(ctx context.Context, c *bambuddy.Client, id int) (map[string]json.RawMessage, error) {
	b, e := c.Download(ctx, id)
	if e != nil {
		return nil, e
	}
	return projectSettings(b)
}

func projectSettings(b []byte) (map[string]json.RawMessage, error) {
	p, e := analysis.Member(b, "Metadata/project_settings.config", 8<<20)
	if e != nil {
		return nil, e
	}
	var v map[string]json.RawMessage
	e = json.Unmarshal(p, &v)
	return v, e
}
