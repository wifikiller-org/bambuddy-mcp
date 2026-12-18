package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

// Process profiles use the unified Slicer catalog (GET /slicer/presets), the
// process value resolver (GET /slicer/preset-values?slot=process) and local
// presets (/local-presets). BamBuddy 1.3.2 gates local preset writes behind
// settings:update, which API keys cannot hold.

type ProcessListInput struct {
	Printer  string `json:"printer,omitempty" jsonschema:"Exact Slicer printer preset name, e.g. Bambu Lab A1 0.4 nozzle"`
	Nozzle   string `json:"nozzle_diameter,omitempty" jsonschema:"0.2, 0.4, 0.6 or 0.8"`
	Material string `json:"material,omitempty" jsonschema:"Material named in the profile name, e.g. PETG"`
	Source   string `json:"source,omitempty" jsonschema:"standard, local, cloud or orca_cloud"`
}

type ProcessRef struct {
	Source string `json:"source" jsonschema:"standard, local, cloud or orca_cloud"`
	ID     string `json:"id" jsonschema:"Exact process preset ID in that tier"`
}

type ProcessGetInput struct {
	ProcessRef
	Printer  string `json:"printer,omitempty" jsonschema:"Optional printer preset name to check compatibility"`
	Nozzle   string `json:"nozzle_diameter,omitempty"`
	Material string `json:"material,omitempty" jsonschema:"Optional material to check against the profile name and filament compatibility"`
}

type ProcessCompareInput struct {
	A ProcessRef `json:"a"`
	B ProcessRef `json:"b"`
}

type ProcessSaveInput struct {
	Base              ProcessRef     `json:"base" jsonschema:"Existing process preset to copy, or the local preset to update when local_id is set"`
	LocalID           int            `json:"local_id,omitempty" jsonschema:"Update this existing local process preset instead of creating one"`
	Name              string         `json:"name" jsonschema:"Unique name, e.g. 0.20mm Standard PETG @BBL A1 0.4"`
	Changes           map[string]any `json:"changes,omitempty" jsonschema:"Allowlisted process settings with typed values"`
	CompatiblePrinter string         `json:"compatible_printer,omitempty" jsonschema:"Restrict the new profile to this exact printer preset"`
	DryRun            bool           `json:"dry_run,omitempty"`
}

type ProcessDeleteInput struct {
	ID     int  `json:"id" jsonschema:"Local process preset ID"`
	DryRun bool `json:"dry_run,omitempty"`
}

func processCatalog(ctx context.Context, c inventoryClient) (map[string][]map[string]any, error) {
	raw, err := c.JSON(ctx, "GET", "/slicer/presets", nil)
	if err != nil {
		return nil, err
	}
	obj, err := profileObject(raw)
	if err != nil {
		return nil, err
	}
	out := map[string][]map[string]any{}
	for _, tier := range []string{"standard", "local", "cloud", "orca_cloud"} {
		t, err := profileObject(obj[tier])
		if err != nil {
			continue
		}
		rows, err := profileRows(t["process"])
		if err == nil {
			out[tier] = rows
		}
	}
	local, err := c.JSON(ctx, "GET", "/local-presets/", nil)
	if err != nil {
		return nil, fmt.Errorf("local process catalog unavailable: %w", err)
	}
	localObject, err := profileObject(local)
	if err != nil {
		return nil, err
	}
	localRows, err := profileRows(localObject["process"])
	if err != nil {
		return nil, fmt.Errorf("local process catalog unavailable: %w", err)
	}
	byID := make(map[string]int, len(out["local"]))
	normalized := make([]map[string]any, 0, len(out["local"])+len(localRows))
	for _, row := range out["local"] {
		id, ok := row["id"].(string)
		if !ok || id == "" {
			return nil, fmt.Errorf("invalid local process catalog ID")
		}
		normalized = append(normalized, row)
		byID[id] = len(normalized) - 1
	}
	for _, row := range localRows {
		copy := maps.Clone(row)
		if err := decodeLocalCompatiblePrinters(copy); err != nil {
			return nil, fmt.Errorf("local process %v: %w", row["id"], err)
		}
		switch id := row["id"].(type) {
		case float64:
			if id < 1 || id != float64(int(id)) {
				return nil, fmt.Errorf("invalid local process ID")
			}
			copy["id"] = strconv.Itoa(int(id))
		case string:
			if id == "" {
				return nil, fmt.Errorf("invalid local process ID")
			}
		default:
			return nil, fmt.Errorf("invalid local process ID")
		}
		id := copy["id"].(string)
		if index, found := byID[id]; found {
			if _, ok := copy["compatible_printers"]; ok {
				normalized[index]["compatible_printers"] = copy["compatible_printers"]
			}
			continue
		}
		normalized = append(normalized, copy)
		byID[id] = len(normalized) - 1
	}
	out["local"] = normalized
	return out, nil
}

func stringList(v any) []string {
	items, _ := v.([]any)
	var out []string
	for _, item := range items {
		if s, ok := item.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

func decodeLocalCompatiblePrinters(row map[string]any) error {
	raw, ok := row["compatible_printers"]
	if !ok || raw == nil {
		return nil
	}
	if _, ok := raw.([]any); ok {
		return nil
	}
	encoded, ok := raw.(string)
	if !ok {
		return fmt.Errorf("invalid compatible_printers representation")
	}
	var values []any
	if err := json.Unmarshal([]byte(encoded), &values); err != nil {
		return fmt.Errorf("invalid compatible_printers JSON: %w", err)
	}
	for _, value := range values {
		if _, ok := value.(string); !ok {
			return fmt.Errorf("invalid compatible_printers entry")
		}
	}
	row["compatible_printers"] = values
	return nil
}

func nozzleOf(printer string) string {
	for _, n := range []string{"0.2", "0.4", "0.6", "0.8"} {
		if strings.HasSuffix(printer, " "+n+" nozzle") {
			return n
		}
	}
	return ""
}

func listProcessProfiles(ctx context.Context, c inventoryClient, in ProcessListInput) (any, error) {
	if in.Nozzle != "" && !validNozzle(in.Nozzle) {
		return nil, fmt.Errorf("nozzle_diameter must be 0.2, 0.4, 0.6 or 0.8")
	}
	catalog, err := processCatalog(ctx, c)
	if err != nil {
		return nil, err
	}
	items := []map[string]any{}
	for tier, rows := range catalog {
		if in.Source != "" && tier != in.Source {
			continue
		}
		for _, row := range rows {
			name := textField(row, "name")
			printers := stringList(row["compatible_printers"])
			compat := "unknown: catalog lists no compatible printers"
			if len(printers) > 0 {
				compat = "listed"
			}
			if in.Printer != "" && len(printers) > 0 && !containsFold(printers, in.Printer) {
				continue
			}
			if in.Nozzle != "" {
				match := false
				for _, p := range printers {
					match = match || nozzleOf(p) == in.Nozzle
				}
				if len(printers) > 0 && !match {
					continue
				}
			}
			if in.Material != "" && !strings.Contains(strings.ToLower(name), strings.ToLower(in.Material)) {
				continue
			}
			items = append(items, map[string]any{"source": tier, "id": row["id"], "name": name, "compatible_printers": printers, "compatibility": compat, "stock": row["stock"]})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		return fmt.Sprint(items[i]["source"], items[i]["name"]) < fmt.Sprint(items[j]["source"], items[j]["name"])
	})
	return map[string]any{"items": items, "count": len(items),
		"material_note": "Bambu process profiles have no material field; material filtering matches the profile name. Filament presets carry the material."}, nil
}

func resolveProcess(ctx context.Context, c inventoryClient, ref ProcessRef) (map[string]any, map[string]any, error) {
	catalog, err := processCatalog(ctx, c)
	if err != nil {
		return nil, nil, err
	}
	var row map[string]any
	for _, r := range catalog[ref.Source] {
		if r["id"] == ref.ID {
			if row != nil {
				return nil, nil, fmt.Errorf("ambiguous %s process %q", ref.Source, ref.ID)
			}
			row = r
		}
	}
	if row == nil {
		return nil, nil, fmt.Errorf("%s process preset %q is not in the Slicer catalog", ref.Source, ref.ID)
	}
	q := url.Values{"source": {ref.Source}, "id": {ref.ID}, "slot": {"process"}}
	raw, err := c.JSON(ctx, "GET", "/slicer/preset-values?"+q.Encode(), nil)
	if err != nil {
		return row, nil, err
	}
	reply, err := profileObject(raw)
	if err != nil {
		return row, nil, err
	}
	values, err := profileObject(reply["values"])
	if reply["resolved"] != true || err != nil || len(values) == 0 {
		return row, nil, fmt.Errorf("Slicer could not resolve process %s:%s (reason: %v)", ref.Source, ref.ID, reply["reason"])
	}
	return row, values, nil
}

func containsFold(list []string, want string) bool {
	for _, s := range list {
		if equalLabel(s, want) {
			return true
		}
	}
	return false
}

func processCompatibility(row, values map[string]any, printer, nozzle, material string) map[string]any {
	out := map[string]any{}
	printers := stringList(row["compatible_printers"])
	if len(printers) == 0 {
		printers = stringList(values["compatible_printers"])
	}
	if printer != "" {
		switch {
		case len(printers) == 0:
			out["printer"] = "unknown: no compatible printer list"
		case containsFold(printers, printer):
			out["printer"] = "compatible"
		default:
			out["printer"] = "incompatible"
		}
		if nozzle == "" {
			nozzle = nozzleOf(printer)
		}
	}
	if nozzle != "" {
		height, err := strconv.ParseFloat(fmt.Sprint(values["layer_height"]), 64)
		d, _ := strconv.ParseFloat(nozzle, 64)
		switch {
		case err != nil || d == 0:
			out["nozzle_layer_height"] = "unknown"
		case height <= d*0.8+1e-9:
			out["nozzle_layer_height"] = fmt.Sprintf("compatible: %g mm layer ≤ 80%% of %s mm nozzle", height, nozzle)
		default:
			out["nozzle_layer_height"] = fmt.Sprintf("incompatible: %g mm layer exceeds 80%% of %s mm nozzle", height, nozzle)
		}
	}
	if material != "" {
		if strings.Contains(strings.ToLower(textField(row, "name")), strings.ToLower(material)) {
			out["material"] = "named in profile"
		} else {
			out["material"] = "not named; Bambu process profiles are not material-bound, check the filament preset's compatible_prints"
		}
	}
	return out
}

func diffValues(a, b map[string]any) map[string]any {
	out := map[string]any{}
	for k := range a {
		if !reflect.DeepEqual(a[k], b[k]) {
			out[k] = map[string]any{"a": a[k], "b": b[k]}
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			out[k] = map[string]any{"a": nil, "b": b[k]}
		}
	}
	return out
}

func applyProcessChanges(values map[string]any, changes map[string]any) (map[string]any, map[string]any, error) {
	next := maps.Clone(values)
	diff := map[string]any{}
	for key, value := range changes {
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, nil, err
		}
		encoded, err := analysis.EncodeProcessSetting(key, raw)
		if err != nil {
			return nil, nil, err
		}
		var before json.RawMessage
		if v, ok := values[key]; ok {
			before, _ = json.Marshal(v)
		}
		updated, err := analysis.ProjectSettingValue(key, encoded, before)
		if err != nil {
			return nil, nil, err
		}
		var after any
		json.Unmarshal(updated, &after)
		if !reflect.DeepEqual(values[key], after) {
			diff[key] = map[string]any{"before": values[key], "after": after}
		}
		next[key] = after
	}
	if changes["print_sequence"] != nil || changes["timelapse_type"] != nil {
		settings := map[string]json.RawMessage{}
		for _, key := range []string{"print_sequence", "timelapse_type"} {
			if value, ok := next[key]; ok {
				settings[key], _ = json.Marshal(value)
			}
		}
		if err := analysis.ValidateSequentialConfiguration(settings); err != nil {
			return nil, nil, err
		}
	}
	return next, diff, nil
}

var processIdentityKeys = []string{"name", "inherits", "from", "instantiation", "version", "setting_id", "print_settings_id", "type"}

func saveLocalProcess(ctx context.Context, c inventoryClient, in ProcessSaveInput) (any, error) {
	if strings.TrimSpace(in.Name) != in.Name || in.Name == "" || len(in.Name) > 200 {
		return nil, fmt.Errorf("enter a non-empty profile name without surrounding whitespace")
	}
	if in.LocalID > 0 && (in.Base.Source != "local" || in.Base.ID != strconv.Itoa(in.LocalID)) {
		return nil, fmt.Errorf("to update, set base to the same local preset as local_id")
	}
	catalog, err := processCatalog(ctx, c)
	if err != nil {
		return nil, err
	}
	for tier, rows := range catalog {
		for _, row := range rows {
			if equalLabel(textField(row, "name"), in.Name) && !(in.LocalID > 0 && tier == "local" && row["id"] == in.Base.ID) {
				return nil, fmt.Errorf("a %s process profile named %q already exists; choose a distinct name", tier, in.Name)
			}
		}
	}
	row, values, err := resolveProcess(ctx, c, in.Base)
	if err != nil {
		return nil, err
	}
	next, diff, err := applyProcessChanges(values, in.Changes)
	if err != nil {
		return nil, err
	}
	if in.CompatiblePrinter != "" {
		printers := stringList(row["compatible_printers"])
		if len(printers) > 0 && !containsFold(printers, in.CompatiblePrinter) {
			return nil, fmt.Errorf("base profile does not list %q as compatible", in.CompatiblePrinter)
		}
		next["compatible_printers"] = []any{in.CompatiblePrinter}
	}
	if printers := stringList(next["compatible_printers"]); len(printers) > 0 {
		height := fmt.Sprint(next["layer_height"])
		for _, p := range printers {
			if n := nozzleOf(p); n != "" && !analysis.LayerHeightCompatible(map[string]json.RawMessage{"nozzle_diameter": json.RawMessage(`["` + n + `"]`)}, height) {
				return nil, fmt.Errorf("layer height %v is not compatible with %s", next["layer_height"], p)
			}
		}
	}
	setting := maps.Clone(next)
	for _, k := range processIdentityKeys {
		delete(setting, k)
	}
	setting["name"], setting["type"], setting["from"], setting["inherits"] = in.Name, "process", "User", ""
	result := map[string]any{"base": map[string]any{"source": in.Base.Source, "id": in.Base.ID, "name": row["name"]}, "name": in.Name,
		"changes": diff, "dry_run": in.DryRun, "base_unchanged": "the base profile is only read"}
	result["support_filament_scope"] = "0 is automatic; positive values are project positions, validated against the project at patch/slice time, never AMS or spool IDs"
	if in.DryRun {
		result["setting_keys"] = len(setting)
		return result, nil
	}
	method, path := "POST", "/local-presets/"
	payload := map[string]any{"name": in.Name, "setting": setting, "preset_type": "process"}
	if in.LocalID > 0 {
		existing, err := c.JSON(ctx, "GET", fmt.Sprintf("/local-presets/%d", in.LocalID), nil)
		if err != nil {
			return nil, err
		}
		if r, err := profileObject(existing); err != nil || r["preset_type"] != "process" || r["id"] != float64(in.LocalID) {
			return nil, fmt.Errorf("local preset %d is not a process preset", in.LocalID)
		}
		method, path = "PUT", fmt.Sprintf("/local-presets/%d", in.LocalID)
		delete(payload, "preset_type")
	}
	saved, err := writeLocalPreset(ctx, c, method, path, payload)
	if err != nil {
		var rejected *bambuddy.PresetWriteRejected
		if errors.As(err, &rejected) {
			return nil, err
		}
		var status *bambuddy.HTTPError
		if errors.As(err, &status) && status.Status == 403 {
			return nil, fmt.Errorf("local process write requires settings:update: %w", err)
		}
		return nil, fmt.Errorf("local process write outcome uncertain; list_process_profiles before retrying: %w", err)
	}
	r, err := profileObject(saved)
	id, ok := r["id"].(float64)
	if err != nil || !ok || id < 1 || id != float64(int(id)) || (in.LocalID > 0 && int(id) != in.LocalID) {
		return nil, fmt.Errorf("local process write returned no valid ID; list_process_profiles before retrying")
	}
	ref := ProcessRef{"local", strconv.Itoa(int(id))}
	raw, err := c.JSON(ctx, "GET", "/local-presets/"+ref.ID, nil)
	if err != nil {
		return nil, fmt.Errorf("local process %s write sent; stored readback failed: %w", ref.ID, err)
	}
	stored, err := profileObject(raw)
	if err != nil || stored["id"] != id || stored["name"] != in.Name || stored["preset_type"] != "process" ||
		!reflect.DeepEqual(stored["setting"], setting) {
		return nil, fmt.Errorf("local process %s write sent; stored readback differs", ref.ID)
	}
	_, effective, err := resolveProcess(ctx, c, ref)
	if err != nil {
		return nil, fmt.Errorf("local process %s saved; effective readback failed: %w", ref.ID, err)
	}
	for key := range in.Changes {
		if !reflect.DeepEqual(effective[key], next[key]) {
			return nil, fmt.Errorf("local process %s saved; effective %s readback differs", ref.ID, key)
		}
	}
	result["saved"] = map[string]any{"source": "local", "id": ref.ID, "name": in.Name, "verified": true, "stored_verified": true, "effective_changes_verified": true}
	return result, nil
}

func deleteLocalProcess(ctx context.Context, c inventoryClient, in ProcessDeleteInput) (any, error) {
	if in.ID < 1 {
		return nil, fmt.Errorf("positive local process ID required")
	}
	path := fmt.Sprintf("/local-presets/%d", in.ID)
	raw, err := c.JSON(ctx, "GET", path, nil)
	if err != nil {
		return nil, err
	}
	r, err := profileObject(raw)
	if err != nil || r["preset_type"] != "process" || r["id"] != float64(in.ID) {
		return nil, fmt.Errorf("local preset %d is not a process preset", in.ID)
	}
	out := map[string]any{"id": in.ID, "name": r["name"], "dry_run": in.DryRun,
		"references": "BamBuddy 1.3.2 has no reference listing for process presets; slicer pipelines or saved jobs may still name it"}
	if in.DryRun {
		return out, nil
	}
	if _, err := writeLocalPreset(ctx, c, "DELETE", path, nil); err != nil {
		var rejected *bambuddy.PresetWriteRejected
		if errors.As(err, &rejected) {
			return nil, err
		}
		var status *bambuddy.HTTPError
		if errors.As(err, &status) && status.Status == 403 {
			return nil, fmt.Errorf("local process delete requires settings:update: %w", err)
		}
		return nil, fmt.Errorf("delete outcome uncertain; read the preset before retrying: %w", err)
	}
	_, err = c.JSON(ctx, "GET", path, nil)
	var status *bambuddy.HTTPError
	if !errors.As(err, &status) || status.Status != 404 {
		return nil, fmt.Errorf("delete sent; absence of local process %d could not be verified", in.ID)
	}
	out["deleted"] = true
	return out, nil
}

func registerProcessProfiles(s *mcp.Server, c *bambuddy.Client, mu *sync.Mutex) {
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true}
	mcp.AddTool(s, &mcp.Tool{Name: "list_process_profiles", Annotations: ro, Description: "List Slicer process profiles (standard, local, cloud) with compatible printers; filter by exact printer preset, nozzle and a material named in the profile."}, func(ctx context.Context, _ *mcp.CallToolRequest, in ProcessListInput) (*mcp.CallToolResult, Output, error) {
		v, err := listProcessProfiles(ctx, c, in)
		return nil, Output{v}, err
	})
	mcp.AddTool(s, &mcp.Tool{Name: "get_process_profile", Annotations: ro, Description: "Read one process profile by exact source and ID with Slicer-resolved values, and optionally check printer, nozzle and material compatibility. Use the reference in slice_model."}, func(ctx context.Context, _ *mcp.CallToolRequest, in ProcessGetInput) (*mcp.CallToolResult, Output, error) {
		row, values, err := resolveProcess(ctx, c, in.ProcessRef)
		if err != nil {
			return nil, Output{}, err
		}
		return nil, Output{map[string]any{"catalog": row, "values": values, "compatibility": processCompatibility(row, values, in.Printer, in.Nozzle, in.Material),
			"parameter_definitions": analysis.ProcessParameterDefinitions(), "definition_version": analysis.SupportDefinitionVersion,
			"value_evidence": "Slicer-resolved process profile; object/part/project overrides and geometry-dependent effective settings are not included"}}, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "compare_process_profiles", Annotations: ro, Description: "Compare the Slicer-resolved values of two process profiles and list every differing key."}, func(ctx context.Context, _ *mcp.CallToolRequest, in ProcessCompareInput) (*mcp.CallToolResult, Output, error) {
		rowA, a, err := resolveProcess(ctx, c, in.A)
		if err != nil {
			return nil, Output{}, err
		}
		rowB, b, err := resolveProcess(ctx, c, in.B)
		if err != nil {
			return nil, Output{}, err
		}
		d := diffValues(a, b)
		return nil, Output{map[string]any{"a": rowA["name"], "b": rowB["name"], "differences": d, "difference_count": len(d)}}, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "save_local_process_profile", Annotations: &mcp.ToolAnnotations{DestructiveHint: new(bool)}, Description: "Preview (dry_run) or create a uniquely named local process profile from an existing profile with typed changes, or update an existing local one by local_id. Standard and cloud profiles are never modified. Verifies stored settings and effective changed values. BamBuddy 1.3.2 needs optional user authentication with settings:update for writes."}, func(ctx context.Context, _ *mcp.CallToolRequest, in ProcessSaveInput) (*mcp.CallToolResult, Output, error) {
		mu.Lock()
		defer mu.Unlock()
		v, err := saveLocalProcess(ctx, c, in)
		return nil, Output{v}, err
	})
	destructive := true
	mcp.AddTool(s, &mcp.Tool{Name: "delete_local_process_profile", Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive}, Description: "Preview or delete one local process preset by ID and verify its absence. Only local process presets are accepted."}, func(ctx context.Context, _ *mcp.CallToolRequest, in ProcessDeleteInput) (*mcp.CallToolResult, Output, error) {
		mu.Lock()
		defer mu.Unlock()
		v, err := deleteLocalProcess(ctx, c, in)
		return nil, Output{v}, err
	})
}
