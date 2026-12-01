package main

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type BatchFilamentInput struct {
	IDs          []int  `json:"ids" jsonschema:"1 to 32 distinct active inventory spool IDs"`
	Printer      Preset `json:"printer" jsonschema:"Exact Slicer printer reference"`
	PrinterModel string `json:"printer_model"`
	Nozzle       string `json:"nozzle_diameter"`
	Filament     Preset `json:"filament" jsonschema:"Exact local or standard Slicer filament reference"`
	DryRun       bool   `json:"dry_run,omitempty"`
}

type spoolFilamentChange struct {
	ID               int              `json:"id"`
	Before           []map[string]any `json:"before"`
	After            []map[string]any `json:"after"`
	Verified         bool             `json:"verified"`
	expectedMaterial string
	expectedVendor   string
}

func filamentBrand(label string) string {
	switch value := strings.ToLower(strings.TrimSpace(label)); value {
	case "bambu", "bambu lab":
		return "bambu lab"
	default:
		return value
	}
}

var nativeInventoryFilamentID = regexp.MustCompile(`^GF[A-Za-z0-9]+(?:_[A-Za-z0-9]+)?$`)

func inventoryFilamentID(ref Preset, values map[string]any) (string, error) {
	if ref.Source == "local" {
		return ref.ID, nil
	}
	for _, key := range []string{"filament_id", "setting_id"} {
		id, _ := values[key].(string)
		if nativeInventoryFilamentID.MatchString(id) {
			return id, nil
		}
	}
	return "", fmt.Errorf("standard filament %q has no authoritative native inventory ID", ref.ID)
}

func mergeSpoolFilament(rows []map[string]any, entry map[string]any) ([]map[string]any, error) {
	model := textField(entry, "printer_model")
	nozzle := textField(entry, "nozzle_diameter")
	if err := validatePresetKeys(rows); err != nil {
		return nil, err
	}
	for _, row := range rows {
		rowModel := textField(row, "printer_model")
		rowNozzle := textField(row, "nozzle_diameter")
		if strings.EqualFold(rowModel, model) && rowNozzle == nozzle {
			entry["printer_model"] = row["printer_model"]
			entry["nozzle_diameter"] = row["nozzle_diameter"]
		}
	}
	return mergeProfile(rows, entry, []string{"printer_model", "nozzle_diameter"}, presetFields)
}

func setSpoolFilamentBatch(ctx context.Context, c *bambuddy.Client, in BatchFilamentInput) (any, error) {
	if len(in.IDs) < 1 || len(in.IDs) > 32 || !validPreset(in.Filament) ||
		(in.Filament.Source != "local" && in.Filament.Source != "standard") {
		return nil, fmt.Errorf("provide 1–32 spool IDs and an exact local or standard filament reference")
	}
	target := SpoolResolution{PrinterModel: in.PrinterModel, Nozzle: in.Nozzle}
	seen := map[int]bool{}
	for _, id := range in.IDs {
		if id < 1 || seen[id] {
			return nil, fmt.Errorf("invalid or duplicate spool ID %d", id)
		}
		seen[id] = true
		target.Spools = append(target.Spools, SpoolSelection{ID: id, Preset: &in.Filament})
	}
	resolved, err := resolveSpools(ctx, c, target, in.Printer)
	if err != nil {
		return nil, err
	}
	effective, err := effectiveFilament(ctx, c, in.Filament.Source, in.Filament.ID)
	if err != nil {
		return nil, err
	}
	values, _ := profileObject(effective["values"])
	vendor := filamentVendor(values)
	inventoryID, err := inventoryFilamentID(in.Filament, values)
	if err != nil {
		return nil, err
	}
	writes := make([]spoolFilamentChange, 0, len(in.IDs))
	for _, profile := range resolved {
		path, spool, err := activeSpool(ctx, c, profile.SpoolID)
		if err != nil {
			return nil, err
		}
		if profile.Generic || filamentBrand(vendor) == "" || filamentBrand(vendor) != filamentBrand(textField(spool, "brand")) {
			return nil, fmt.Errorf("filament vendor cannot be matched to spool %d", profile.SpoolID)
		}
		rows, err := readProfileRows(ctx, c, path+"/filament-presets")
		if err != nil {
			return nil, err
		}
		entry := map[string]any{"printer_model": in.PrinterModel, "nozzle_diameter": in.Nozzle,
			"slicer_filament": inventoryID, "slicer_filament_name": profile.Name}
		next, err := mergeSpoolFilament(rows, entry)
		if err != nil {
			return nil, err
		}
		writes = append(writes, spoolFilamentChange{
			ID: profile.SpoolID, Before: rows, After: next,
			expectedMaterial: profile.Material, expectedVendor: vendor,
		})
	}
	result := map[string]any{"dry_run": in.DryRun, "spools": writes}
	if in.DryRun {
		return result, nil
	}
	for i := range writes {
		entry := &writes[i]
		if err := writeSpoolFilamentChange(ctx, c, target, in, entry); err != nil {
			result["stopped_at_spool_id"] = entry.ID
			result["error"] = err.Error()
			return result, nil
		}
		entry.Verified = true
	}
	return result, nil
}

func writeSpoolFilamentChange(ctx context.Context, c *bambuddy.Client, target SpoolResolution, in BatchFilamentInput, entry *spoolFilamentChange) error {
	path := fmt.Sprintf("%s/%d/filament-presets", spoolPath, entry.ID)
	current, err := readProfileRows(ctx, c, path)
	if err != nil {
		return err
	}
	if !verifyProfiles(current, entry.Before, presetFields) {
		return fmt.Errorf("spool assignments changed after preflight")
	}
	_, spool, err := activeSpool(ctx, c, entry.ID)
	if err != nil {
		return err
	}
	if !strings.EqualFold(textField(spool, "material"), entry.expectedMaterial) {
		return fmt.Errorf("spool material changed after preflight")
	}
	if filamentBrand(textField(spool, "brand")) != filamentBrand(entry.expectedVendor) {
		return fmt.Errorf("spool vendor changed after preflight")
	}
	if _, err := c.JSON(ctx, "PUT", path, entry.After); err != nil {
		return fmt.Errorf("assignment failed; check current spool state before retrying: %w", err)
	}
	got, err := readProfileRows(ctx, c, path)
	if err != nil {
		return fmt.Errorf("assignment sent; readback failed: %w", err)
	}
	if !verifyProfiles(got, entry.After, presetFields) {
		return fmt.Errorf("assignment sent; readback differs")
	}
	target.Spools = []SpoolSelection{{ID: entry.ID}}
	resolved, err := resolveSpools(ctx, c, target, in.Printer)
	if err != nil {
		return fmt.Errorf("assignment sent; Slicer reference resolution failed: %w", err)
	}
	if resolved[0].Reference != in.Filament || resolved[0].Assignment != "spool_nozzle" {
		return fmt.Errorf("assignment sent; Slicer resolved a different reference or assignment tier")
	}
	return nil
}
