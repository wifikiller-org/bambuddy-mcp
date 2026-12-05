package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type StandardFilamentInput struct {
	ID string `json:"id" jsonschema:"Exact standard filament profile ID or name"`
}

type CloneFilamentInput struct {
	Source            string         `json:"source" jsonschema:"standard, local, cloud, or orca_cloud"`
	ID                string         `json:"id" jsonschema:"Exact source profile ID"`
	Name              string         `json:"name"`
	Changes           map[string]any `json:"changes,omitempty"`
	DryRun            bool           `json:"dry_run,omitempty"`
	CompatiblePrinter string         `json:"compatible_printer,omitempty" jsonschema:"Exact compatible Slicer printer preset name; restricts the clone to this preset"`
	Nozzle            string         `json:"nozzle_diameter,omitempty" jsonschema:"Optional nozzle to confirm against compatible_printer"`
}

type PatchFilamentInput struct {
	ID      int            `json:"id"`
	Changes map[string]any `json:"changes"`
	DryRun  bool           `json:"dry_run,omitempty"`
}

type filamentProfile struct {
	Source      string         `json:"source"`
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Vendor      string         `json:"vendor,omitempty"`
	Material    string         `json:"material,omitempty"`
	Printers    []string       `json:"compatible_printers,omitempty"`
	Nozzles     []string       `json:"compatible_nozzle_diameters,omitempty"`
	Catalog     map[string]any `json:"catalog"`
	Explicit    map[string]any `json:"explicit_parameters,omitempty"`
	Effective   map[string]any `json:"effective_parameters"`
	Origins     map[string]any `json:"parameter_origins,omitempty"`
	Inheritance []string       `json:"inheritance,omitempty"`
	Version     string         `json:"version,omitempty"`
}

func findFilament(ctx context.Context, c inventoryClient, source, selector string, byName bool) (map[string]any, error) {
	switch source {
	case "standard", "local", "cloud", "orca_cloud":
	default:
		return nil, fmt.Errorf("unknown filament source %q", source)
	}
	if strings.TrimSpace(selector) == "" {
		return nil, fmt.Errorf("exact filament ID required")
	}
	catalog, err := c.JSON(ctx, "GET", "/slicer/presets", nil)
	if err != nil {
		return nil, err
	}
	obj, err := profileObject(catalog)
	if err != nil {
		return nil, err
	}
	tier, err := profileObject(obj[source])
	if err != nil {
		return nil, fmt.Errorf("filament catalog tier %q unavailable", source)
	}
	rows, err := profileRows(tier["filament"])
	if err != nil {
		return nil, err
	}
	var match map[string]any
	for _, row := range rows {
		if row["id"] != selector && (!byName || row["name"] != selector) {
			continue
		}
		if match != nil {
			return nil, fmt.Errorf("ambiguous %s filament profile %q", source, selector)
		}
		match = row
	}
	if match == nil {
		return nil, fmt.Errorf("%s filament profile %q missing from the Slicer catalog", source, selector)
	}
	return match, nil
}

func effectiveFilament(ctx context.Context, c inventoryClient, source, id string) (map[string]any, error) {
	query := url.Values{"source": {source}, "id": {id}, "slot": {"filament"}}
	raw, err := c.JSON(ctx, "GET", "/slicer/preset-values?"+query.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("effective filament settings unavailable for %s:%s: %w", source, id, err)
	}
	result, err := profileObject(raw)
	if err != nil {
		return nil, err
	}
	values, err := profileObject(result["values"])
	if result["resolved"] != true || err != nil || len(values) == 0 {
		return nil, fmt.Errorf("Slicer could not resolve filament %s:%s (reason: %v)", source, id, result["reason"])
	}
	if values["inherits"] != nil && values["inherits"] != "" {
		return nil, fmt.Errorf("Slicer returned unflattened filament settings for %s:%s", source, id)
	}
	return result, nil
}

func filamentVendor(values map[string]any) string {
	if vendors, ok := values["filament_vendor"].([]any); ok && len(vendors) == 1 {
		vendor, _ := vendors[0].(string)
		return strings.TrimSpace(vendor)
	}
	return textField(values, "filament_vendor")
}

func getFilament(ctx context.Context, c inventoryClient, source, selector string, byName bool) (filamentProfile, error) {
	row, err := findFilament(ctx, c, source, selector, byName)
	if err != nil {
		return filamentProfile{}, err
	}
	id, _ := row["id"].(string)
	name, _ := row["name"].(string)
	if id == "" || name == "" {
		return filamentProfile{}, fmt.Errorf("missing filament catalog identity")
	}
	resolved, err := effectiveFilament(ctx, c, source, id)
	if err != nil {
		return filamentProfile{}, err
	}
	result := filamentProfile{Source: source, ID: id, Name: name, Catalog: row}
	result.Effective, _ = profileObject(resolved["values"])
	result.Explicit, _ = profileObject(resolved["explicit"])
	result.Origins, _ = profileObject(resolved["origins"])
	result.Version = textField(resolved, "version")
	if result.Version == "" {
		result.Version = textField(result.Effective, "version")
	}
	result.Vendor = filamentVendor(result.Effective)
	result.Material = textField(row, "filament_type")
	printers, _ := row["compatible_printers"].([]any)
	if len(printers) == 0 {
		printers, _ = result.Effective["compatible_printers"].([]any)
	}
	for _, raw := range printers {
		if printer, ok := raw.(string); ok && printer != "" {
			result.Printers = append(result.Printers, printer)
			for _, nozzle := range []string{"0.2", "0.4", "0.6", "0.8"} {
				if strings.HasSuffix(printer, " "+nozzle+" nozzle") && !slices.Contains(result.Nozzles, nozzle) {
					result.Nozzles = append(result.Nozzles, nozzle)
				}
			}
		}
	}
	slices.Sort(result.Nozzles)
	if chain, ok := resolved["inheritance"].([]any); ok {
		seen := map[string]bool{}
		for _, raw := range chain {
			parent, ok := raw.(string)
			if !ok || parent == "" || seen[parent] {
				return filamentProfile{}, fmt.Errorf("invalid or cyclic filament inheritance for %s:%s", source, id)
			}
			seen[parent] = true
			result.Inheritance = append(result.Inheritance, parent)
		}
	}
	return result, nil
}

func changedFilament(base, changes map[string]any) (map[string]any, map[string][2]any, error) {
	next := maps.Clone(base)
	diff := make(map[string][2]any, len(changes))
	for key, value := range changes {
		prev, exists := base[key]
		if !exists {
			return nil, nil, fmt.Errorf("no supported validation rule or source value for filament parameter %q", key)
		}
		updated, err := filamentSettingValue(key, prev, value)
		if err != nil {
			return nil, nil, err
		}
		next[key] = updated
		if !reflect.DeepEqual(prev, updated) {
			diff[key] = [2]any{prev, updated}
		}
	}
	return next, diff, nil
}

type profileFilamentBounds struct {
	min, max float64
	integer  bool
}

var profileFilamentNumerics = map[string]profileFilamentBounds{
	"nozzle_temperature_range_low":       {0, 500, true},
	"nozzle_temperature_range_high":      {0, 500, true},
	"pressure_advance":                   {0, 2, false},
	"additional_cooling_fan_speed":       {0, 100, true},
	"filament_retraction_length":         {0, 30, false},
	"filament_retraction_speed":          {0, 200, false},
	"filament_deretraction_speed":        {0, 200, false},
	"filament_retract_restart_extra":     {-10, 10, false},
	"filament_retraction_minimum_travel": {0, 100, false},
	"filament_retract_lift_above":        {0, 1000, false},
	"filament_retract_lift_below":        {0, 1000, false},
	"filament_z_hop":                     {0, 20, false},
}

func filamentSettingValue(key string, previous, input any) (any, error) {
	encode := func(value any) (string, error) {
		raw, err := json.Marshal(value)
		if err != nil {
			return "", err
		}
		encoded, err := analysis.EncodeFilamentSetting(key, raw)
		if err == nil {
			return encoded, nil
		}
		sharedErr := err
		if bounds, ok := profileFilamentNumerics[key]; ok {
			numberValue := func() (*float64, error) {
				var number *float64
				if json.Unmarshal(raw, &number) == nil && number != nil {
					return number, nil
				}
				var text string
				if json.Unmarshal(raw, &text) != nil {
					return nil, sharedErr
				}
				parsed, parseErr := strconv.ParseFloat(text, 64)
				if parseErr != nil {
					return nil, sharedErr
				}
				return &parsed, nil
			}
			number, numberErr := numberValue()
			if numberErr != nil {
				return "", numberErr
			}
			if !finite(*number) || *number < bounds.min || *number > bounds.max || bounds.integer && *number != float64(int(*number)) {
				return "", fmt.Errorf("invalid value for %q: expected a numeric value in [%g, %g]", key, bounds.min, bounds.max)
			}
			return strconv.FormatFloat(*number, 'f', -1, 64), nil
		}
		text, ok := value.(string)
		if !ok {
			return "", sharedErr
		}
		number, numberErr := strconv.ParseFloat(text, 64)
		if numberErr != nil {
			return "", sharedErr
		}
		raw, marshalErr := json.Marshal(number)
		if marshalErr != nil {
			return "", marshalErr
		}
		return analysis.EncodeFilamentSetting(key, raw)
	}
	switch current := previous.(type) {
	case []any:
		if len(current) == 0 {
			return nil, fmt.Errorf("filament parameter %q has an empty source array", key)
		}
		if values, ok := input.([]any); ok {
			if len(values) != len(current) {
				return nil, fmt.Errorf("filament parameter %q must contain %d array entries", key, len(current))
			}
			out := make([]any, len(values))
			for i, value := range values {
				encoded, err := encode(value)
				if err != nil {
					return nil, err
				}
				out[i] = encoded
			}
			return out, nil
		}
		if len(current) != 1 {
			return nil, fmt.Errorf("filament parameter %q has multiple stored entries; provide the complete typed array", key)
		}
		encoded, err := encode(input)
		return []any{encoded}, err
	case string:
		encoded, err := encode(input)
		return encoded, err
	default:
		return nil, fmt.Errorf("filament parameter %q has unsupported stored representation %T", key, previous)
	}
}

func filamentMaterialValues(values map[string]any) map[string]any {
	out := maps.Clone(values)
	for _, key := range []string{"name", "inherits", "from", "instantiation", "version", "setting_id", "filament_settings_id"} {
		delete(out, key)
	}
	return out
}

func verifyEffectiveFilament(ctx context.Context, c inventoryClient, id string, want map[string]any) error {
	resolved, err := effectiveFilament(ctx, c, "local", id)
	if err != nil {
		return fmt.Errorf("local filament %s saved; effective readback failed: %w", id, err)
	}
	got, _ := profileObject(resolved["values"])
	gotMaterial, wantMaterial := filamentMaterialValues(got), filamentMaterialValues(want)
	if !maps.EqualFunc(gotMaterial, wantMaterial, reflect.DeepEqual) {
		return fmt.Errorf("local filament %s saved; effective readback differs", id)
	}
	return nil
}

func restrictFilamentCompatibility(source filamentProfile, values map[string]any, printer, nozzle string) error {
	if printer == "" && nozzle == "" {
		if _, exists := values["compatible_printers"]; !exists && len(source.Printers) != 0 {
			choices := make([]any, 0, len(source.Printers))
			for _, name := range source.Printers {
				choices = append(choices, name)
			}
			values["compatible_printers"] = choices
		}
		return nil
	}
	if printer == "" || (nozzle != "" && (!validNozzle(nozzle) || !strings.HasSuffix(printer, " "+nozzle+" nozzle"))) {
		return fmt.Errorf("provide an exact compatible printer preset matching the selected nozzle")
	}
	catalog, _ := source.Catalog["compatible_printers"].([]any)
	explicit, _ := values["compatible_printers"].([]any)
	for _, choices := range [][]any{catalog, explicit} {
		if len(choices) == 0 {
			continue
		}
		matches := false
		for _, raw := range choices {
			if raw == printer {
				matches = true
			}
		}
		if !matches {
			return fmt.Errorf("source does not list %q as compatible", printer)
		}
	}
	if len(catalog) == 0 && len(explicit) == 0 {
		return fmt.Errorf("source printer compatibility is unavailable")
	}
	values["compatible_printers"] = []any{printer}
	return nil
}

func cloneFilament(ctx context.Context, c inventoryClient, in CloneFilamentInput) (any, error) {
	if strings.TrimSpace(in.Name) != in.Name || in.Name == "" {
		return nil, fmt.Errorf("enter a non-empty profile name without surrounding whitespace")
	}
	if err := checkLocalFilamentName(ctx, c, in.Name, 0); err != nil {
		return nil, err
	}
	source, err := getFilament(ctx, c, in.Source, in.ID, false)
	if err != nil {
		return nil, err
	}
	next, diff, err := changedFilament(source.Effective, in.Changes)
	if err != nil {
		return nil, err
	}
	if err := restrictFilamentCompatibility(source, next, in.CompatiblePrinter, in.Nozzle); err != nil {
		return nil, err
	}
	setting := filamentMaterialValues(next)
	setting["name"] = in.Name
	setting["from"] = "system"
	setting["type"] = "filament"
	next["type"] = "filament"
	result := map[string]any{"source": source, "name": in.Name, "changes": diff, "dry_run": in.DryRun, "setting": setting}
	if in.DryRun {
		return result, nil
	}
	saved, err := saveLocalFilament(ctx, c, LocalFilamentInput{Name: in.Name, Setting: setting})
	if err != nil {
		return nil, err
	}
	id := strconv.Itoa(int(saved.(map[string]any)["id"].(float64)))
	if err := verifyEffectiveFilament(ctx, c, id, next); err != nil {
		return nil, err
	}
	result["saved"] = saved
	return result, nil
}

func readLocalFilament(ctx context.Context, c inventoryClient, id int) (map[string]any, error) {
	if id < 1 {
		return nil, fmt.Errorf("positive local filament ID required")
	}
	value, err := c.JSON(ctx, "GET", fmt.Sprintf("/local-presets/%d", id), nil)
	if err != nil {
		return nil, err
	}
	row, err := profileObject(value)
	if err != nil || row["preset_type"] != "filament" || row["id"] != float64(id) {
		return nil, fmt.Errorf("unexpected local filament record for ID %d", id)
	}
	return row, nil
}

func patchFilament(ctx context.Context, c inventoryClient, in PatchFilamentInput) (any, error) {
	if len(in.Changes) == 0 {
		return nil, fmt.Errorf("at least one filament change required")
	}
	row, err := readLocalFilament(ctx, c, in.ID)
	if err != nil {
		return nil, err
	}
	setting, err := profileObject(row["setting"])
	if err != nil || len(setting) == 0 {
		return nil, fmt.Errorf("stored local filament settings unavailable")
	}
	if inherits, ok := setting["inherits"].(string); ok && strings.TrimSpace(inherits) != "" {
		return nil, fmt.Errorf("local filament %d inherits %q; BamBuddy 1.3.2 PUT resolves inherited settings and cannot preserve the stored snapshot exactly; upstream exact-replacement support is required", in.ID, inherits)
	}
	next, diff, err := changedFilament(setting, in.Changes)
	if err != nil {
		return nil, err
	}
	result := map[string]any{"id": in.ID, "changes": diff, "dry_run": in.DryRun, "settings_source": "stored_local_preset"}
	if in.DryRun || len(diff) == 0 {
		return result, nil
	}
	name, _ := row["name"].(string)
	saved, err := saveLocalFilament(ctx, c, LocalFilamentInput{ID: in.ID, Name: name, Setting: next})
	if err != nil {
		return nil, err
	}
	result["saved"] = saved
	return result, nil
}

type DeleteFilamentInput struct {
	ID              int  `json:"id"`
	DryRun          bool `json:"dry_run,omitempty"`
	AllowReferenced bool `json:"allow_referenced,omitempty" jsonschema:"Explicit approval to leave listed inventory references unresolved"`
}

func deleteFilament(ctx context.Context, c inventoryClient, in DeleteFilamentInput) (any, error) {
	preset, err := readLocalFilament(ctx, c, in.ID)
	if err != nil {
		return nil, err
	}
	id, name := strconv.Itoa(in.ID), textField(preset, "name")
	if name == "" {
		return nil, fmt.Errorf("missing local filament name")
	}
	refers := func(row map[string]any) bool {
		return textField(row, "slicer_filament") == id || textField(row, "slicer_filament_name") == name
	}
	references := []string{}
	spools, err := listInventory(ctx, c, true)
	if err != nil {
		return nil, err
	}
	for _, raw := range spools {
		spool, err := profileObject(raw)
		if err != nil {
			return nil, err
		}
		spoolID, ok := spool["id"].(float64)
		if !ok || spoolID < 1 || spoolID != float64(int(spoolID)) {
			return nil, fmt.Errorf("invalid spool identity during reference scan")
		}
		path := fmt.Sprintf("%s/%d/filament-presets", spoolPath, int(spoolID))
		overrides, err := readProfileRows(ctx, c, path)
		if err != nil {
			return nil, err
		}
		if refers(spool) {
			references = append(references, fmt.Sprintf("spool %d", int(spoolID)))
		}
		for _, row := range overrides {
			if refers(row) {
				references = append(references, fmt.Sprintf("spool %d (%v, %v mm)", int(spoolID), row["printer_model"], row["nozzle_diameter"]))
			}
		}
	}
	defaults, err := readProfileRows(ctx, c, "/inventory/profile-defaults")
	if err != nil {
		return nil, err
	}
	for _, row := range defaults {
		presets, err := profileRows(row["presets"])
		if err != nil {
			return nil, err
		}
		for _, entry := range append(presets, row) {
			if refers(entry) {
				references = append(references, fmt.Sprintf("product default %v", row["id"]))
				break
			}
		}
	}
	out := map[string]any{"id": in.ID, "name": name, "references": references, "dry_run": in.DryRun}
	if in.DryRun {
		return out, nil
	}
	if len(references) != 0 && !in.AllowReferenced {
		return nil, fmt.Errorf("profile referenced by %s; explicit allow_referenced required", strings.Join(references, ", "))
	}
	path := fmt.Sprintf("/local-presets/%d", in.ID)
	if _, err := writeLocalPreset(ctx, c, "DELETE", path, nil); err != nil {
		return nil, fmt.Errorf("delete failed; check the local preset before retrying: %w", err)
	}
	_, err = c.JSON(ctx, "GET", path, nil)
	var status *bambuddy.HTTPError
	if !errors.As(err, &status) || status.Status != 404 {
		return nil, fmt.Errorf("delete sent; absence of local filament %d could not be verified", in.ID)
	}
	out["deleted"] = true
	return out, nil
}

func registerFilamentChanges(s *mcp.Server, c *bambuddy.Client, mu *sync.Mutex) {
	mcp.AddTool(s, &mcp.Tool{Name: "get_standard_filament_profile", Description: "Read an exact standard filament from the server Slicer catalog and retrieve its effective values. Requires upstream filament preset-value support."}, func(ctx context.Context, _ *mcp.CallToolRequest, in StandardFilamentInput) (*mcp.CallToolResult, Output, error) {
		v, err := getFilament(ctx, c, "standard", in.ID, true)
		return nil, Output{v}, err
	})
	mcp.AddTool(s, &mcp.Tool{Name: "clone_filament_profile", Description: "Preview or create a new local filament from an exact server Slicer reference, then verify effective readback."}, func(ctx context.Context, _ *mcp.CallToolRequest, in CloneFilamentInput) (*mcp.CallToolResult, Output, error) {
		mu.Lock()
		defer mu.Unlock()
		v, err := cloneFilament(ctx, c, in)
		return nil, Output{v}, err
	})
	mcp.AddTool(s, &mcp.Tool{Name: "patch_local_filament_profile", Description: "Preview or apply supported parameter changes to stored local filament JSON by numeric ID, then independently verify stored readback; BamBuddy 1.3.2 does not resolve filament values."}, func(ctx context.Context, _ *mcp.CallToolRequest, in PatchFilamentInput) (*mcp.CallToolResult, Output, error) {
		mu.Lock()
		defer mu.Unlock()
		v, err := patchFilament(ctx, c, in)
		return nil, Output{v}, err
	})
	mcp.AddTool(s, &mcp.Tool{Name: "delete_local_filament_profile", Description: "Preview references or delete a local filament by ID. Checks active and archived spools and product defaults, then verifies absence."}, func(ctx context.Context, _ *mcp.CallToolRequest, in DeleteFilamentInput) (*mcp.CallToolResult, Output, error) {
		mu.Lock()
		defer mu.Unlock()
		v, err := deleteFilament(ctx, c, in)
		return nil, Output{v}, err
	})

	mcp.AddTool(s, &mcp.Tool{Name: "set_spool_filament_presets_batch", Description: "Preview or set one exact filament reference for multiple spools at one printer model and nozzle. Checks material and vendor, verifies each write, and stops on the first failure."}, func(ctx context.Context, _ *mcp.CallToolRequest, in BatchFilamentInput) (*mcp.CallToolResult, Output, error) {
		mu.Lock()
		defer mu.Unlock()
		v, err := setSpoolFilamentBatch(ctx, c, in)
		return nil, Output{v}, err
	})

}
