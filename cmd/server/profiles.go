package main

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type ProfileID struct {
	ID int `json:"id"`
}
type LocalFilamentInput struct {
	ID      int            `json:"id,omitempty" jsonschema:"existing local filament ID to update; zero creates"`
	Name    string         `json:"name"`
	Setting map[string]any `json:"setting"`
	DryRun  bool           `json:"dry_run,omitempty" jsonschema:"Check local identity and name without signing in or writing"`
}
type SpoolPresetInput struct {
	ID           int    `json:"id"`
	PrinterModel string `json:"printer_model"`
	Nozzle       string `json:"nozzle_diameter"`
	FilamentID   string `json:"slicer_filament"`
	Name         string `json:"slicer_filament_name"`
}
type PrinterKInput struct {
	PrinterID int    `json:"printer_id"`
	Nozzle    string `json:"nozzle_diameter"`
}
type AssignKInput struct {
	PrinterKInput
	ID       int    `json:"id"`
	Name     string `json:"name" jsonschema:"exact existing printer K-profile name"`
	Extruder int    `json:"extruder"`
}
type DefaultFromSpool struct {
	ID        int  `json:"id"`
	AllColors bool `json:"all_colors,omitempty" jsonschema:"explicitly apply to all colors of this product"`
	Replace   bool `json:"replace,omitempty" jsonschema:"explicitly replace an existing product default"`
}

func validNozzle(s string) bool { return s == "0.2" || s == "0.4" || s == "0.6" || s == "0.8" }
func profileObject(v any) (map[string]any, error) {
	r, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("unexpected profile object")
	}
	return r, nil
}
func profileRows(v any) ([]map[string]any, error) {
	a, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("unexpected profile list")
	}
	out := make([]map[string]any, 0, len(a))
	for _, v := range a {
		r, e := profileObject(v)
		if e != nil {
			return nil, e
		}
		out = append(out, r)
	}
	return out, nil
}
func pickProfile(r map[string]any, keys []string) map[string]any {
	p := map[string]any{}
	for _, k := range keys {
		if v, ok := r[k]; ok {
			p[k] = v
		}
	}
	return p
}

var presetFields = []string{"printer_model", "nozzle_diameter", "slicer_filament", "slicer_filament_name"}
var kFields = []string{"printer_id", "extruder", "nozzle_diameter", "nozzle_type", "k_value", "name", "cali_idx", "setting_id"}

func matchesProfile(r, w map[string]any, keys []string) bool {
	for _, k := range keys {
		if !reflect.DeepEqual(r[k], w[k]) {
			return false
		}
	}
	return true
}
func mergeProfile(rows []map[string]any, target map[string]any, keys, fields []string) ([]map[string]any, error) {
	out := make([]map[string]any, 0, len(rows)+1)
	found := false
	for _, r := range rows {
		if matchesProfile(r, target, keys) {
			if found {
				return nil, fmt.Errorf("duplicate profile key")
			}
			found = true
			out = append(out, target)
		} else {
			out = append(out, pickProfile(r, fields))
		}
	}
	if !found {
		out = append(out, target)
	}
	return out, nil
}
func verifyProfiles(rows, want []map[string]any, fields []string) bool {
	if len(rows) != len(want) {
		return false
	}
	used := make([]bool, len(rows))
	for _, w := range want {
		found := false
		for i, r := range rows {
			if !used[i] && matchesProfile(r, w, fields) {
				used[i] = true
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
func readProfileRows(ctx context.Context, c inventoryClient, path string) ([]map[string]any, error) {
	v, e := c.JSON(ctx, "GET", path, nil)
	if e != nil {
		return nil, e
	}
	return profileRows(v)
}
func activeSpool(ctx context.Context, c inventoryClient, id int) (string, map[string]any, error) {
	p, e := spoolURL(id)
	if e != nil {
		return "", nil, e
	}
	v, e := c.JSON(ctx, "GET", p, nil)
	if e != nil {
		return "", nil, e
	}
	r, e := profileObject(v)
	if e != nil {
		return "", nil, e
	}
	if r["archived_at"] != nil {
		return "", nil, fmt.Errorf("archived spool")
	}
	return p, r, nil
}
func writeProfile(ctx context.Context, c inventoryClient, path string, target map[string]any, keys, fields []string) (any, error) {
	rows, e := readProfileRows(ctx, c, path)
	if e != nil {
		return nil, e
	}
	want, e := mergeProfile(rows, target, keys, fields)
	if e != nil {
		return nil, e
	}
	if _, e = c.JSON(ctx, "PUT", path, want); e != nil {
		return nil, fmt.Errorf("write outcome uncertain; read back before retry: %w", e)
	}
	got, e := readProfileRows(ctx, c, path)
	if e != nil {
		return nil, fmt.Errorf("write sent; verification failed: %w", e)
	}
	if !verifyProfiles(got, want, fields) {
		return nil, fmt.Errorf("write sent; profile readback differs")
	}
	return got, nil
}
func printerKPath(in PrinterKInput) (string, error) {
	if in.PrinterID < 1 || !validNozzle(in.Nozzle) {
		return "", fmt.Errorf("invalid printer or nozzle")
	}
	return fmt.Sprintf("/printers/%d/kprofiles/?nozzle_diameter=%s", in.PrinterID, in.Nozzle), nil
}
func assignExistingK(ctx context.Context, c inventoryClient, in AssignKInput) (any, error) {
	path, e := printerKPath(in.PrinterKInput)
	if e != nil || strings.TrimSpace(in.Name) == "" || in.Extruder < 0 {
		return nil, fmt.Errorf("invalid K profile selection")
	}
	v, e := c.JSON(ctx, "GET", path, nil)
	if e != nil {
		return nil, e
	}
	r, e := profileObject(v)
	if e != nil {
		return nil, e
	}
	rows, e := profileRows(r["profiles"])
	if e != nil {
		return nil, e
	}
	var target map[string]any
	for _, p := range rows {
		if p["name"] != in.Name || p["nozzle_diameter"] != in.Nozzle || p["extruder_id"] != float64(in.Extruder) {
			continue
		}
		if target != nil {
			return nil, fmt.Errorf("ambiguous K profile name")
		}
		k, e := strconv.ParseFloat(fmt.Sprint(p["k_value"]), 64)
		if e != nil || !finite(k) || k < 0 {
			return nil, fmt.Errorf("invalid printer K value")
		}
		idx, ok := p["slot_id"].(float64)
		if !ok || idx < 0 {
			return nil, fmt.Errorf("missing calibration index")
		}
		target = map[string]any{"printer_id": float64(in.PrinterID), "extruder": float64(in.Extruder), "nozzle_diameter": in.Nozzle, "k_value": k, "name": in.Name, "cali_idx": idx, "setting_id": p["setting_id"]}
	}
	if target == nil {
		return nil, fmt.Errorf("K profile not found")
	}
	p, _, e := activeSpool(ctx, c, in.ID)
	if e != nil {
		return nil, e
	}
	return writeProfile(ctx, c, p+"/k-profiles", target, []string{"printer_id", "extruder", "nozzle_diameter"}, kFields)
}
func checkLocalFilamentName(ctx context.Context, c inventoryClient, name string, exceptID int) error {
	v, err := c.JSON(ctx, "GET", "/local-presets/", nil)
	if err != nil {
		return err
	}
	r, err := profileObject(v)
	if err != nil {
		return err
	}
	rows, err := profileRows(r["filament"])
	if err != nil {
		return err
	}
	for _, p := range rows {
		existing, _ := p["name"].(string)
		if equalLabel(existing, name) && (exceptID == 0 || p["id"] != float64(exceptID)) {
			if exceptID == 0 {
				return fmt.Errorf("preset exists; use explicit ID to update")
			}
			return fmt.Errorf("another local filament preset already uses this name")
		}
	}
	return nil
}

func writeLocalPreset(ctx context.Context, c inventoryClient, method, path string, input map[string]any) (any, error) {
	if writer, ok := c.(interface {
		WriteLocalPreset(context.Context, string, string, map[string]any) (any, error)
	}); ok {
		return writer.WriteLocalPreset(ctx, method, path, input)
	}
	if input == nil {
		return c.JSON(ctx, method, path, nil)
	}
	return c.JSON(ctx, method, path, input)
}

func saveLocalFilament(ctx context.Context, c inventoryClient, in LocalFilamentInput) (any, error) {
	if in.ID < 0 || strings.TrimSpace(in.Name) == "" || len(in.Setting) == 0 {
		return nil, fmt.Errorf("name and full filament settings required")
	}
	if t, ok := in.Setting["type"]; ok && t != "filament" {
		return nil, fmt.Errorf("only filament settings allowed")
	}
	path := "/local-presets/"
	method := "POST"
	payload := map[string]any{"name": in.Name, "setting": in.Setting}
	if in.ID > 0 {
		path = fmt.Sprintf("/local-presets/%d", in.ID)
		method = "PUT"
		r, e := readLocalFilament(ctx, c, in.ID)
		if e != nil {
			return nil, e
		}
		if r["name"] != in.Name {
			if err := checkLocalFilamentName(ctx, c, in.Name, in.ID); err != nil {
				return nil, err
			}
		}
	}
	if in.ID == 0 {
		if err := checkLocalFilamentName(ctx, c, in.Name, 0); err != nil {
			return nil, err
		}
		payload["preset_type"] = "filament"
	}
	if in.DryRun {
		return map[string]any{"id": in.ID, "name": in.Name, "dry_run": true, "setting_keys": len(in.Setting)}, nil
	}
	preset := fmt.Sprintf("local filament preset %q", in.Name)
	if in.ID > 0 {
		preset += fmt.Sprintf(" (ID %d)", in.ID)
	}
	v, e := writeLocalPreset(ctx, c, method, path, payload)
	if e != nil {
		var rejected *bambuddy.PresetWriteRejected
		if errors.As(e, &rejected) {
			return nil, e
		}
		var status *bambuddy.HTTPError
		if errors.As(e, &status) {
			switch status.Status {
			case 403:
				return nil, fmt.Errorf("local preset write requires settings:update: %w", e)
			case 401, 404, 422:
				return nil, e
			}
		}

		return nil, fmt.Errorf("%s write outcome uncertain; read local presets before retrying: %w", preset, e)
	}
	r, e := profileObject(v)
	if e != nil {
		return nil, fmt.Errorf("%s write outcome uncertain; read local presets before retrying: %w", preset, e)
	}
	id, ok := r["id"].(float64)
	if !ok || !finite(id) || id < 1 || id != float64(int(id)) {
		return nil, fmt.Errorf("%s write outcome uncertain: invalid returned ID; read local presets before retrying", preset)
	}
	preset = fmt.Sprintf("local filament preset %q (ID %d)", in.Name, int(id))
	v, e = c.JSON(ctx, "GET", fmt.Sprintf("/local-presets/%d", int(id)), nil)
	if e != nil {
		return nil, fmt.Errorf("%s write sent; verification failed; read local presets before retrying: %w", preset, e)
	}
	r, e = profileObject(v)
	if e != nil {
		return nil, fmt.Errorf("%s write sent; verification failed; read local presets before retrying: %w", preset, e)
	}
	if (in.ID > 0 && int(id) != in.ID) || r["id"] != id || r["name"] != in.Name || r["preset_type"] != "filament" {
		return nil, fmt.Errorf("%s write sent; verification failed: preset readback differs; read local presets before retrying", preset)
	}
	setting, e := profileObject(r["setting"])
	if e != nil {
		return nil, fmt.Errorf("%s write sent; verification failed; read local presets before retrying: %w", preset, e)
	}
	if !reflect.DeepEqual(setting, in.Setting) {
		return nil, fmt.Errorf("%s write sent; verification failed: stored preset settings differ; read local presets before retrying", preset)
	}
	return r, nil
}

var defaultProductFields = []string{"brand", "material", "subtype", "color_name"}

func trimmedDefaultProduct(r map[string]any) (map[string]string, error) {
	out := make(map[string]string, len(defaultProductFields))
	for _, key := range defaultProductFields {
		value := ""
		if r[key] != nil {
			var ok bool
			value, ok = r[key].(string)
			if !ok {
				return nil, fmt.Errorf("invalid default product field %s", key)
			}
		}
		out[key] = strings.TrimSpace(value)
	}
	return out, nil
}
func defaultProductKey(r map[string]any) (string, error) {
	product, e := trimmedDefaultProduct(r)
	if e != nil {
		return "", e
	}
	parts := make([]string, 0, len(defaultProductFields))
	for _, key := range defaultProductFields {
		parts = append(parts, strings.ToLower(product[key]))
	}
	return strings.Join(parts, "\x1f"), nil
}
func validatePresetKeys(rows []map[string]any) error {
	for i, row := range rows {
		model := textField(row, "printer_model")
		nozzle := textField(row, "nozzle_diameter")
		for _, previous := range rows[:i] {
			if equalLabel(textField(previous, "printer_model"), model) && textField(previous, "nozzle_diameter") == nozzle {
				return fmt.Errorf("ambiguous model/nozzle association for %s / %s", model, nozzle)
			}
		}
	}
	return nil
}

func saveDefault(ctx context.Context, c inventoryClient, in DefaultFromSpool) (any, error) {
	p, r, e := activeSpool(ctx, c, in.ID)
	if e != nil {
		return nil, e
	}
	target := pickProfile(r, []string{"brand", "material", "subtype", "color_name", "slicer_filament", "slicer_filament_name"})
	product, e := trimmedDefaultProduct(target)
	if e != nil {
		return nil, e
	}
	if product["brand"] == "" || product["material"] == "" || (in.AllColors && product["subtype"] == "") {
		return nil, fmt.Errorf("brand and material are required; all_colors also requires a product subtype")
	}
	for key, value := range product {
		target[key] = value
	}
	if in.AllColors {
		target["color_name"] = ""
	} else if target["color_name"] == "" {
		return nil, fmt.Errorf("color missing; explicit all_colors required")
	}
	presets, e := readProfileRows(ctx, c, p+"/filament-presets")
	if e != nil {
		return nil, e
	}
	if e := validatePresetKeys(presets); e != nil {
		return nil, fmt.Errorf("source spool: %w", e)
	}
	presetPayload := make([]map[string]any, 0, len(presets))
	for _, row := range presets {
		presetPayload = append(presetPayload, pickProfile(row, presetFields))
	}
	target["presets"] = presetPayload
	kPayload := []map[string]any{}
	path := "/inventory/profile-defaults"
	key, e := defaultProductKey(target)
	if e != nil {
		return nil, e
	}
	rows, e := readProfileRows(ctx, c, path)
	if e != nil {
		return nil, e
	}
	found := false
	for _, row := range rows {
		rowKey, e := defaultProductKey(row)
		if e != nil {
			return nil, e
		}
		if rowKey != key {
			continue
		}
		if found {
			return nil, fmt.Errorf("ambiguous product default")
		}
		found = true
		if !in.Replace {
			return nil, fmt.Errorf("default exists; explicit replace required")
		}
		previous, e := profileRows(row["presets"])
		if e != nil {
			return nil, fmt.Errorf("cannot preserve existing default assignments: %w", e)
		}
		if e := validatePresetKeys(previous); e != nil {
			return nil, fmt.Errorf("existing product default: %w", e)
		}
		for _, assignment := range previous {
			if slices.ContainsFunc(presetPayload, func(preset map[string]any) bool {
				return equalLabel(textField(preset, "printer_model"), textField(assignment, "printer_model")) && textField(preset, "nozzle_diameter") == textField(assignment, "nozzle_diameter")
			}) {
				continue
			}
			presetPayload = append(presetPayload, pickProfile(assignment, presetFields))
		}
		target["presets"] = presetPayload
		kRows, e := profileRows(row["k_profiles"])
		if e != nil {
			return nil, fmt.Errorf("cannot preserve existing default calibration: %w", e)
		}
		for _, k := range kRows {
			kPayload = append(kPayload, pickProfile(k, kFields))
		}
	}
	target["k_profiles"] = kPayload
	if _, e = c.JSON(ctx, "PUT", path, target); e != nil {
		return nil, fmt.Errorf("default write outcome uncertain; read profile defaults before retrying: %w", e)
	}
	rows, e = readProfileRows(ctx, c, path)
	if e != nil {
		return nil, fmt.Errorf("default write sent; verification failed; read profile defaults before retrying: %w", e)
	}
	for _, row := range rows {
		rowKey, e := defaultProductKey(row)
		if e != nil {
			return nil, fmt.Errorf("default write sent; verification failed; read profile defaults before retrying: %w", e)
		}
		if rowKey == key && matchesProfile(row, target, []string{"slicer_filament", "slicer_filament_name"}) {
			a, e := profileRows(row["presets"])
			if e != nil {
				return nil, fmt.Errorf("default write sent; verification failed; read profile defaults before retrying: %w", e)
			}
			b, e := profileRows(row["k_profiles"])
			if e != nil {
				return nil, fmt.Errorf("default write sent; verification failed; read profile defaults before retrying: %w", e)
			}
			if verifyProfiles(a, target["presets"].([]map[string]any), presetFields) && verifyProfiles(b, target["k_profiles"].([]map[string]any), kFields) {
				return row, nil
			}
		}
	}
	return nil, fmt.Errorf("default write sent; verification failed: readback differs; read profile defaults before retrying")
}
func registerProfileManagement(s *mcp.Server, c *bambuddy.Client, mu *sync.Mutex) {
	registerFilamentChanges(s, c, mu)
	mcp.AddTool(s, &mcp.Tool{Name: "list_printers", Description: "Read registered printers for profile selection"}, func(ctx context.Context, _ *mcp.CallToolRequest, _ Empty) (*mcp.CallToolResult, Output, error) {
		v, e := c.JSON(ctx, "GET", "/printers/", nil)
		return nil, Output{v}, e
	})
	mcp.AddTool(s, &mcp.Tool{Name: "get_local_filament_profile", Description: "Read full local filament preset by numeric ID"}, func(ctx context.Context, _ *mcp.CallToolRequest, in ProfileID) (*mcp.CallToolResult, Output, error) {
		if in.ID < 1 {
			return nil, Output{}, fmt.Errorf("invalid ID")
		}
		v, e := c.JSON(ctx, "GET", fmt.Sprintf("/local-presets/%d", in.ID), nil)
		if e != nil {
			return nil, Output{}, e
		}
		r, e := profileObject(v)
		if e != nil || r["preset_type"] != "filament" {
			return nil, Output{}, fmt.Errorf("not a filament preset")
		}
		return nil, Output{r}, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "save_local_filament_profile", Description: "Preview, create or replace a local filament profile from complete JSON settings. Updating needs an existing local filament ID. Writes verify stored readback; BamBuddy 1.3.2 needs optional user authentication with settings:update."}, func(ctx context.Context, _ *mcp.CallToolRequest, in LocalFilamentInput) (*mcp.CallToolResult, Output, error) {
		mu.Lock()
		defer mu.Unlock()
		v, e := saveLocalFilament(ctx, c, in)
		return nil, Output{v}, e
	})
	mcp.AddTool(s, &mcp.Tool{Name: "list_spool_filament_presets", Description: "Read spool printer and nozzle specific overrides"}, func(ctx context.Context, _ *mcp.CallToolRequest, in SpoolID) (*mcp.CallToolResult, Output, error) {
		p, e := spoolURL(in.ID)
		if e != nil {
			return nil, Output{}, e
		}
		v, e := c.JSON(ctx, "GET", p+"/filament-presets", nil)
		return nil, Output{v}, e
	})
	mcp.AddTool(s, &mcp.Tool{Name: "set_spool_filament_preset", Description: "Set one nozzle-specific spool override using the exact BamBuddy filament ID and name; preserve other overrides"}, func(ctx context.Context, _ *mcp.CallToolRequest, in SpoolPresetInput) (*mcp.CallToolResult, Output, error) {
		mu.Lock()
		defer mu.Unlock()
		if !validNozzle(in.Nozzle) || strings.TrimSpace(in.PrinterModel) == "" || strings.TrimSpace(in.FilamentID) == "" || strings.TrimSpace(in.Name) == "" {
			return nil, Output{}, fmt.Errorf("invalid preset selection")
		}
		p, _, e := activeSpool(ctx, c, in.ID)
		if e != nil {
			return nil, Output{}, e
		}
		v, e := writeProfile(ctx, c, p+"/filament-presets", map[string]any{"printer_model": in.PrinterModel, "nozzle_diameter": in.Nozzle, "slicer_filament": in.FilamentID, "slicer_filament_name": in.Name}, []string{"printer_model", "nozzle_diameter"}, presetFields)
		return nil, Output{v}, e
	})
	mcp.AddTool(s, &mcp.Tool{Name: "list_printer_k_profiles", Description: "Read existing printer calibration profiles for explicit nozzle"}, func(ctx context.Context, _ *mcp.CallToolRequest, in PrinterKInput) (*mcp.CallToolResult, Output, error) {
		p, e := printerKPath(in)
		if e != nil {
			return nil, Output{}, e
		}
		v, e := c.JSON(ctx, "GET", p, nil)
		return nil, Output{v}, e
	})
	mcp.AddTool(s, &mcp.Tool{Name: "list_spool_k_profiles", Description: "Read stored spool K profile assignments"}, func(ctx context.Context, _ *mcp.CallToolRequest, in SpoolID) (*mcp.CallToolResult, Output, error) {
		p, e := spoolURL(in.ID)
		if e != nil {
			return nil, Output{}, e
		}
		v, e := c.JSON(ctx, "GET", p+"/k-profiles", nil)
		return nil, Output{v}, e
	})
	mcp.AddTool(s, &mcp.Tool{Name: "assign_spool_k_profile", Description: "Assign an existing printer K profile by exact name and nozzle; never calibrates or writes to printer"}, func(ctx context.Context, _ *mcp.CallToolRequest, in AssignKInput) (*mcp.CallToolResult, Output, error) {
		mu.Lock()
		defer mu.Unlock()
		v, e := assignExistingK(ctx, c, in)
		return nil, Output{v}, e
	})
	mcp.AddTool(s, &mcp.Tool{Name: "list_profile_defaults", Description: "Read product profile defaults"}, func(ctx context.Context, _ *mcp.CallToolRequest, _ Empty) (*mcp.CallToolResult, Output, error) {
		v, e := c.JSON(ctx, "GET", "/inventory/profile-defaults", nil)
		return nil, Output{v}, e
	})
	mcp.AddTool(s, &mcp.Tool{Name: "save_spool_as_profile_default", Description: "Copy a spool's filament assignments to a product default for future spools, retaining the target default's existing calibration. Color specific unless explicitly all_colors"}, func(ctx context.Context, _ *mcp.CallToolRequest, in DefaultFromSpool) (*mcp.CallToolResult, Output, error) {
		mu.Lock()
		defer mu.Unlock()
		v, e := saveDefault(ctx, c, in)
		return nil, Output{v}, e
	})
}
