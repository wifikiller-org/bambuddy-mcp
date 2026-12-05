package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type SpoolSelection struct {
	ID     int     `json:"spool_id" jsonschema:"BamBuddy inventory spool ID"`
	Preset *Preset `json:"preset,omitempty" jsonschema:"Explicit local or standard Slicer reference for this spool"`
}

type SpoolResolution struct {
	PrinterModel string           `json:"printer_model" jsonschema:"Model as reported by BamBuddy, such as A1"`
	Nozzle       string           `json:"nozzle_diameter" jsonschema:"Selected nozzle diameter in mm, such as 0.2"`
	Spools       []SpoolSelection `json:"spools" jsonschema:"One entry per 3MF filament position in order"`
	AllowGeneric bool             `json:"allow_generic_fallback,omitempty" jsonschema:"Allow a compatible standard Generic preset when no assignment exists"`
}

type slicerPreset struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Material   string   `json:"filament_type"`
	Compatible []string `json:"compatible_printers"`
	Inherits   string   `json:"inherits"`
}

type slicerCatalog map[string]map[string][]slicerPreset

type resolvedSpool struct {
	SpoolID              int    `json:"spool_id"`
	Reference            Preset `json:"slicer_reference"`
	Name                 string `json:"profile_name"`
	Material             string `json:"material"`
	Assignment           string `json:"assignment_source"`
	StoredSpoolReference string `json:"stored_spool_reference,omitempty"`
	LocalPresetID        int    `json:"local_preset_id,omitempty"`
	Colour               string `json:"colour,omitempty"`
	Generic              bool   `json:"generic"`
}

func textField(r map[string]any, key string) string {
	v, _ := r[key].(string)
	return strings.TrimSpace(v)
}

func matchingOverride(rows []map[string]any, in SpoolResolution) (map[string]any, error) {
	for _, nozzle := range []string{in.Nozzle, ""} {
		var match map[string]any
		for _, row := range rows {
			if !strings.EqualFold(textField(row, "printer_model"), in.PrinterModel) || textField(row, "nozzle_diameter") != nozzle {
				continue
			}
			if match != nil {
				return nil, fmt.Errorf("ambiguous model/nozzle association for %q", nozzle)
			}
			match = row
		}
		if match != nil {
			return match, nil
		}
	}
	return nil, nil
}

func hasAssignment(row map[string]any) bool {
	return textField(row, "slicer_filament") != "" || textField(row, "slicer_filament_name") != ""
}

func spoolAssignment(ctx context.Context, c inventoryClient, spoolPath string, spool map[string]any, in SpoolResolution) (map[string]any, string, error) {
	rows, err := readProfileRows(ctx, c, spoolPath+"/filament-presets")
	if err != nil {
		return nil, "", err
	}
	override, err := matchingOverride(rows, in)
	if err != nil {
		return nil, "", err
	}
	if override != nil {
		if textField(override, "nozzle_diameter") == "" {
			return override, "spool_model", nil
		}
		return override, "spool_nozzle", nil
	}
	if hasAssignment(spool) {
		return spool, "spool_general", nil
	}
	key, err := defaultProductKey(spool)
	if err != nil {
		return nil, "", err
	}
	defaults, err := readProfileRows(ctx, c, "/inventory/profile-defaults")
	if err != nil {
		return nil, "", err
	}
	var exact, allColors map[string]any
	for _, row := range defaults {
		rowKey, err := defaultProductKey(row)
		if err != nil {
			return nil, "", err
		}
		if rowKey == key {
			if exact != nil {
				return nil, "", fmt.Errorf("ambiguous exact product default")
			}
			exact = row
		} else if rowKey == key[:strings.LastIndex(key, "\x1f")+1] {
			if allColors != nil {
				return nil, "", fmt.Errorf("ambiguous all-color product default")
			}
			allColors = row
		}
	}
	if exact == nil {
		exact = allColors
	}
	if exact != nil {
		rows, err := profileRows(exact["presets"])
		if err != nil {
			return nil, "", err
		}
		override, err := matchingOverride(rows, in)
		if err != nil {
			return nil, "", err
		}
		if override != nil {
			return override, "product_default", nil
		}
		if hasAssignment(exact) {
			return exact, "product_default", nil
		}
	}
	return nil, "generic_fallback", nil
}

func equalLabel(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

func targetLabels(p slicerPreset, in SpoolResolution) bool {
	name := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(p.Name), "# "))
	name = strings.TrimSpace(strings.TrimPrefix(name, "Bambu Lab "))
	model := in.PrinterModel
	if equalLabel(model, "X1C") {
		model = "X1 Carbon"
	}
	return equalLabel(name, in.PrinterModel+" "+in.Nozzle+" nozzle") || equalLabel(name, model+" "+in.Nozzle+" nozzle")
}

func compatibleFilament(p slicerPreset, in SpoolResolution, printer slicerPreset) bool {
	if len(p.Compatible) > 0 {
		return slices.ContainsFunc(p.Compatible, func(name string) bool {
			return equalLabel(name, printer.Name) || (printer.Inherits != "" && equalLabel(name, printer.Inherits))
		})
	}
	// Bundled entries can expose compatibility only in the exact model/nozzle suffix.
	_, suffix, ok := strings.Cut(p.Name, "@BBL ")
	return ok && (equalLabel(suffix, in.PrinterModel+" "+in.Nozzle) || equalLabel(suffix, in.PrinterModel+" "+in.Nozzle+" nozzle"))
}

func resolveSpools(ctx context.Context, c *bambuddy.Client, in SpoolResolution, printerRef Preset) ([]resolvedSpool, error) {
	if len(in.Spools) < 1 || len(in.Spools) > 32 || !validNozzle(in.Nozzle) || strings.TrimSpace(in.PrinterModel) != in.PrinterModel || in.PrinterModel == "" || !validPreset(printerRef) {
		return nil, fmt.Errorf("provide 1–32 spools and a valid printer preset, model and nozzle")
	}
	var response struct {
		Local    map[string][]slicerPreset `json:"local"`
		Standard map[string][]slicerPreset `json:"standard"`
	}
	if err := c.DecodeJSON(ctx, "GET", "/slicer/presets", nil, &response); err != nil {
		return nil, err
	}
	catalog := slicerCatalog{"local": response.Local, "standard": response.Standard}
	var printer slicerPreset
	printerMatches := 0
	for _, p := range catalog[printerRef.Source]["printer"] {
		if p.ID != printerRef.ID {
			continue
		}
		printer = p
		printerMatches++
	}
	if printerMatches != 1 || (!targetLabels(printer, in) && !targetLabels(slicerPreset{Name: printer.Inherits}, in)) {
		return nil, fmt.Errorf("printer preset model or nozzle cannot be confirmed uniquely")
	}
	out := make([]resolvedSpool, 0, len(in.Spools))
	for i, selection := range in.Spools {
		p, err := resolveOneSpool(ctx, c, selection, in, catalog, printer)
		if err != nil {
			return nil, fmt.Errorf("filament position %d (spool %d): %w", i+1, selection.ID, err)
		}
		out = append(out, p)
	}
	return out, nil
}

func resolveOneSpool(ctx context.Context, c inventoryClient, selection SpoolSelection, in SpoolResolution, catalog slicerCatalog, printer slicerPreset) (resolvedSpool, error) {
	spoolPath, spool, err := activeSpool(ctx, c, selection.ID)
	if err != nil {
		return resolvedSpool{}, err
	}
	material := textField(spool, "material")
	if material == "" {
		return resolvedSpool{}, fmt.Errorf("spool material missing")
	}
	var stored map[string]any
	origin := "explicit"
	if selection.Preset == nil {
		stored, origin, err = spoolAssignment(ctx, c, spoolPath, spool, in)
		if err != nil {
			return resolvedSpool{}, err
		}
	} else if !validPreset(*selection.Preset) {
		return resolvedSpool{}, fmt.Errorf("invalid explicit Slicer reference")
	}
	if origin == "generic_fallback" && !in.AllowGeneric {
		return resolvedSpool{}, fmt.Errorf("no assignment found; generic fallback requires opt-in")
	}
	name := textField(stored, "slicer_filament_name")
	storedID := textField(stored, "slicer_filament")
	localID, localIDError := strconv.Atoi(storedID)
	hasLocalID := localIDError == nil && localID > 0 && strconv.Itoa(localID) == storedID
	if selection.Preset == nil && stored != nil && name == "" && !hasLocalID {
		return resolvedSpool{}, fmt.Errorf("assignment lacks an exact Slicer profile name; supply explicit reference")
	}
	colour := ""
	if raw := textField(spool, "rgba"); rgbaPattern.MatchString(raw) {
		colour = "#" + strings.ToUpper(raw[:6])
	}
	matches := []resolvedSpool{}
	for _, source := range []string{"local", "standard"} {
		for _, p := range catalog[source]["filament"] {
			ref := Preset{Source: source, ID: p.ID}
			generic := strings.HasPrefix(strings.ToLower(p.Name), "generic ")
			selected := p.Name == name
			if selection.Preset != nil {
				selected = ref == *selection.Preset
			}
			if origin == "generic_fallback" {
				selected = source == "standard" && equalLabel(strings.TrimSpace(strings.SplitN(p.Name, "@", 2)[0]), "Generic "+material)
			}
			// A stored catalog label may lack the model suffix of its bundled entry.
			if source == "standard" && name != "" && selection.Preset == nil {
				selected = selected || strings.TrimSpace(strings.SplitN(p.Name, "@", 2)[0]) == name
			}
			if hasLocalID {
				selected = source == "local" && p.ID == storedID && (name == "" || p.Name == name)
			}
			if selected && p.ID != "" && equalLabel(p.Material, material) && compatibleFilament(p, in, printer) {
				var resolvedLocalID int
				if source == "local" {
					id, err := strconv.Atoi(p.ID)
					if err != nil || id < 1 || strconv.Itoa(id) != p.ID {
						return resolvedSpool{}, fmt.Errorf("invalid numeric local preset ID in Slicer catalog")
					}
					resolvedLocalID = id
				}
				matches = append(matches, resolvedSpool{
					SpoolID: selection.ID, Reference: ref, Name: p.Name, Material: material, Assignment: origin,
					StoredSpoolReference: storedID, LocalPresetID: resolvedLocalID, Colour: colour, Generic: generic,
				})
			}
		}
	}
	if len(matches) != 1 {
		return resolvedSpool{}, fmt.Errorf("expected one compatible Slicer preset for %s, found %d", origin, len(matches))
	}
	return matches[0], nil
}

type SpoolPreview struct {
	Printer    Preset          `json:"printer"`
	Resolution SpoolResolution `json:"resolution"`
}

type SliceFilamentCheck struct {
	ID            int      `json:"id" jsonschema:"Result library 3MF ID returned by a completed slice job"`
	ExpectedNames []string `json:"expected_names" jsonschema:"Resolved exact profile names in filament order"`
	Nozzle        string   `json:"nozzle_diameter"`
}

var filamentSettingKey = regexp.MustCompile(`^(filament_|nozzle_temperature|nozzle_diameter|pressure_advance|enable_pressure_advance|retract|fan_|overhang_fan|slow_down|close_fan|full_fan|.*(plate|bed)_temp)`)

func sliceFilamentEvidence(cfg map[string]json.RawMessage, in SliceFilamentCheck) map[string]any {
	embedded := map[string]json.RawMessage{}
	for key, value := range cfg {
		if filamentSettingKey.MatchString(key) {
			embedded[key] = value
		}
	}
	var names []string
	json.Unmarshal(cfg["filament_settings_id"], &names)
	var diameters []string
	if json.Unmarshal(cfg["nozzle_diameter"], &diameters) != nil {
		diameters = nil
		var numeric []json.Number
		if json.Unmarshal(cfg["nozzle_diameter"], &numeric) == nil {
			for _, n := range numeric {
				diameters = append(diameters, n.String())
			}
		}
	}
	nozzleMatch := len(diameters) > 0
	for _, d := range diameters {
		nozzleMatch = nozzleMatch && strings.TrimRight(strings.TrimRight(d, "0"), ".") == in.Nozzle
	}
	return map[string]any{
		"embedded_settings":           embedded,
		"embedded_names_match":        len(names) > 0 && slices.Equal(names, in.ExpectedNames),
		"embedded_nozzle_matches":     nozzleMatch,
		"effective_parameters_status": "unverified; embedded values alone cannot establish G-code behavior",
		"inheritance_status":          "unverified; 3MF does not identify the provenance of each effective value",
		"object_overrides_status":     "inspect_model_settings lists recorded overrides separately",
		"printer_k_status":            "unverified; static Slicer pressure advance is independent of printer K calibration",
	}
}

func registerSpoolResolution(s *mcp.Server, c *bambuddy.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "resolve_spool_filament_profile", Description: "Read-only preview of ordered Slicer filament references for inventory spool IDs, exact printer preset/model and nozzle. Resolves explicit, nozzle-specific, whole-model, general, product-default and opt-in generic fallback in order. Requires inventory and Slicer catalog read access. Rejects ambiguous or unconfirmed compatibility."}, func(ctx context.Context, _ *mcp.CallToolRequest, in SpoolPreview) (*mcp.CallToolResult, Output, error) {
		v, err := resolveSpools(ctx, c, in.Resolution, in.Printer)
		return nil, Output{v}, err
	})
	mcp.AddTool(s, &mcp.Tool{Name: "validate_slice_filament_profiles", Description: "Read a completed slice's exported library 3MF and compare embedded filament profile names and nozzle with the submitted plan. Reports embedded temperatures, material, flow, cooling, retraction and static pressure advance where recorded. Effective G-code behavior, inheritance and printer K require separate evidence."}, func(ctx context.Context, _ *mcp.CallToolRequest, in SliceFilamentCheck) (*mcp.CallToolResult, Output, error) {
		if in.ID < 1 || len(in.ExpectedNames) < 1 || len(in.ExpectedNames) > 32 || !validNozzle(in.Nozzle) {
			return nil, Output{}, fmt.Errorf("provide result 3MF ID, expected profile names and nozzle")
		}
		cfg, err := settings(ctx, c, in.ID)
		if err != nil {
			return nil, Output{}, err
		}
		return nil, Output{sliceFilamentEvidence(cfg, in)}, nil
	})
}
