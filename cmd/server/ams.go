package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type AMSPrinter struct {
	PrinterID int `json:"printer_id" jsonschema:"BamBuddy inventory printer ID"`
}

type slotAddress struct {
	AMS  int `json:"ams_id" jsonschema:"AMS unit ID or 255 for an external holder"`
	Tray int `json:"tray_id" jsonschema:"BamBuddy inventory tray index (zero-based)"`
}

type amsTray struct {
	ID               *int     `json:"id"`
	Material         string   `json:"tray_type"`
	Color            string   `json:"tray_color"`
	ProfileLabel     string   `json:"tray_sub_brands"`
	FilamentID       string   `json:"tray_info_idx"`
	CalibrationIndex *int     `json:"cali_idx"`
	K                *float64 `json:"k"`
	Exists           *bool    `json:"exists"`
	State            *int     `json:"state"`
}

type amsSlot struct {
	slotAddress
	Module    string         `json:"module_type,omitempty"`
	AMSType   *int           `json:"ams_type,omitempty"`
	Telemetry amsTray        `json:"telemetry"`
	SpoolID   int            `json:"spool_id,omitempty"`
	Spool     map[string]any `json:"inventory_spool,omitempty"`
}

type amsSnapshot struct {
	State         string     `json:"state,omitempty"`
	LastAMSUpdate float64    `json:"last_ams_update,omitempty"`
	Connected     bool       `json:"connected"`
	Slots         []*amsSlot `json:"slots"`
	Nozzles       []struct {
		Diameter string `json:"nozzle_diameter"`
	} `json:"nozzles"`
}

func readAMSSlots(ctx context.Context, c *bambuddy.Client, printerID int) (amsSnapshot, error) {
	var out amsSnapshot
	if printerID < 1 {
		return out, fmt.Errorf("invalid printer ID")
	}
	var status struct {
		amsSnapshot
		ID    int `json:"id"`
		Units []struct {
			ID     *int      `json:"id"`
			Module string    `json:"module_type"`
			Type   *int      `json:"ams_type"`
			Trays  []amsTray `json:"tray"`
		} `json:"ams"`
		External []amsTray `json:"vt_tray"`
	}
	if err := c.DecodeJSON(ctx, "GET", fmt.Sprintf("/printers/%d/status", printerID), nil, &status); err != nil {
		return out, err
	}
	if status.ID != printerID {
		return out, fmt.Errorf("unexpected printer status ID")
	}
	out.Connected = status.Connected
	if status.Connected {
		out.State = status.State
		out.LastAMSUpdate = status.LastAMSUpdate
		out.Nozzles = status.Nozzles
	} else {
		status.Units = nil
		status.External = nil
	}
	out.Slots = []*amsSlot{}
	index := map[slotAddress]*amsSlot{}
	units := map[int]bool{}
	add := func(s *amsSlot) error {
		if index[s.slotAddress] != nil {
			return fmt.Errorf("duplicate slot address")
		}
		index[s.slotAddress] = s
		out.Slots = append(out.Slots, s)
		return nil
	}
	for _, unit := range status.Units {
		if unit.ID == nil || *unit.ID < 0 || *unit.ID >= 255 || units[*unit.ID] {
			return out, fmt.Errorf("invalid or duplicate AMS unit ID")
		}
		units[*unit.ID] = true
		for _, tray := range unit.Trays {
			if tray.ID == nil || *tray.ID < 0 {
				return out, fmt.Errorf("invalid AMS tray ID")
			}
			if err := add(&amsSlot{slotAddress: slotAddress{*unit.ID, *tray.ID}, Module: unit.Module, AMSType: unit.Type, Telemetry: tray}); err != nil {
				return out, err
			}
		}
	}
	for _, tray := range status.External {
		if tray.ID == nil || *tray.ID < 247 || *tray.ID > 255 {
			return out, fmt.Errorf("unsupported external tray identity")
		}
		id := *tray.ID - 247 + 2
		if *tray.ID >= 254 {
			id = *tray.ID - 254
		}
		if err := add(&amsSlot{slotAddress: slotAddress{255, id}, Module: "external", Telemetry: tray}); err != nil {
			return out, err
		}
	}
	var assignments []struct {
		slotAddress
		SpoolID   int            `json:"spool_id"`
		PrinterID int            `json:"printer_id"`
		Spool     map[string]any `json:"spool"`
	}
	if err := c.DecodeJSON(ctx, "GET", fmt.Sprintf("/inventory/assignments?printer_id=%d", printerID), nil, &assignments); err != nil {
		return out, err
	}
	assigned := map[slotAddress]bool{}
	for _, a := range assignments {
		if a.PrinterID != printerID || a.SpoolID < 1 || assigned[a.slotAddress] {
			return out, fmt.Errorf("invalid or duplicate inventory slot assignment")
		}
		assigned[a.slotAddress] = true
		slot := index[a.slotAddress]
		if slot == nil {
			// Inventory can retain an assignment while the unit is offline or absent.
			slot = &amsSlot{slotAddress: a.slotAddress}
			if err := add(slot); err != nil {
				return out, err
			}
		}
		slot.SpoolID = a.SpoolID
		slot.Spool = pickProfile(a.Spool, []string{"brand", "material", "subtype", "rgba", "color_name", "slicer_filament", "slicer_filament_name"})
	}
	return out, nil
}

type explicitSlot struct {
	AMS  *int `json:"ams_id" jsonschema:"Exact reported AMS unit ID, or 255 for external"`
	Tray *int `json:"tray_id" jsonschema:"Exact zero-based inventory tray index"`
}

type AMSMapping struct {
	AMSPrinter
	SpoolPreview
	ID    int            `json:"id" jsonschema:"Completed sliced library 3MF ID"`
	Slots []explicitSlot `json:"slots" jsonschema:"Exact inventory slot for each ordered filament position"`
}

func compareSlotK(ctx context.Context, c inventoryClient, printerID, spoolID int, nozzle string, tray amsTray) (map[string]any, error) {
	p, err := spoolURL(spoolID)
	if err != nil {
		return nil, err
	}
	rows, err := readProfileRows(ctx, c, p+"/k-profiles")
	if err != nil {
		return nil, err
	}
	var assigned map[string]any
	for _, row := range rows {
		if row["printer_id"] != float64(printerID) || row["nozzle_diameter"] != nozzle || row["extruder"] != float64(0) {
			continue
		}
		if assigned != nil {
			return nil, fmt.Errorf("ambiguous stored K assignment")
		}
		assigned = row
	}
	result := map[string]any{"state": "no_stored_assignment", "stored_assignment": assigned, "status_cali_idx": tray.CalibrationIndex, "status_k": tray.K}
	if assigned == nil {
		return result, nil
	}
	path, err := printerKPath(PrinterKInput{printerID, nozzle})
	if err != nil {
		return nil, err
	}
	live, err := c.JSON(ctx, "GET", path, nil)
	if err != nil {
		return nil, err
	}
	r, err := profileObject(live)
	if err != nil {
		return nil, err
	}
	rows, err = profileRows(r["profiles"])
	if err != nil {
		return nil, err
	}
	matches := 0
	want, validK := assigned["k_value"].(float64)
	for _, row := range rows {
		tableK, kErr := strconv.ParseFloat(fmt.Sprint(row["k_value"]), 64)
		if row["slot_id"] == assigned["cali_idx"] && row["name"] == assigned["name"] && row["extruder_id"] == float64(0) &&
			row["nozzle_diameter"] == nozzle && textField(row, "setting_id") == textField(assigned, "setting_id") && validK && kErr == nil && math.Abs(tableK-want) <= 1e-6 {
			matches++
		}
	}
	state := "profile_missing_or_ambiguous_on_printer"
	result["printer_profile_matches"] = matches == 1
	if matches == 1 {
		switch {
		case tray.CalibrationIndex == nil || tray.K == nil:
			state = "slot_status_unverified"
		case assigned["cali_idx"] == float64(*tray.CalibrationIndex) && math.Abs(*tray.K-want) <= 1e-6:
			// BamBuddy can fill status K from the same printer profile table.
			state = "slot_k_source_unverified"
		default:
			state = "stored_assignment_and_slot_status_differ"
		}
	}
	result["state"] = state
	return result, nil
}

func trayColor(s string) string {
	s = strings.ToUpper(strings.TrimPrefix(strings.TrimSpace(s), "#"))
	if len(s) == 8 && s[6:] == "FF" {
		s = s[:6]
	}
	return s
}

func trayPresent(tray amsTray) bool {
	if tray.ID == nil {
		return false
	}
	if tray.Exists != nil {
		return *tray.Exists
	}
	return (tray.State == nil || (*tray.State != 9 && *tray.State != 10)) && strings.TrimSpace(tray.Material) != ""
}

func trayLabelMatches(label string, p resolvedSpool) bool {
	if strings.TrimSpace(label) == "" {
		return false
	}
	if equalLabel(label, p.Name) {
		return true
	}
	stem, _, bundled := strings.Cut(p.Name, " @BBL ")
	return p.Reference.Source == "standard" && bundled && equalLabel(label, stem)
}

func compareSlotFilament(slot *amsSlot, p resolvedSpool) map[string]any {
	tray := slot.Telemetry
	expectedColor := trayColor(textField(slot.Spool, "rgba"))
	return map[string]any{
		"slot": slot.slotAddress, "expected_spool_id": p.SpoolID, "inventory_spool_id": slot.SpoolID,
		"inventory_spool_matches":        slot.SpoolID == p.SpoolID,
		"reported_material_matches":      equalLabel(tray.Material, p.Material),
		"reported_color_matches":         expectedColor != "" && trayColor(tray.Color) == expectedColor,
		"reported_profile_label_matches": trayLabelMatches(tray.ProfileLabel, p),
		"reported_present":               trayPresent(tray),
		"identity_evidence":              "Inventory assignment and reported tray material, color and device label; not a filament ID or physical identity check",
	}
}

func slicedProjectSettings(ctx context.Context, c *bambuddy.Client, id int) (map[string]json.RawMessage, error) {
	data, err := c.Download(ctx, id)
	if err != nil {
		return nil, err
	}
	report, err := analysis.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("library 3MF %d has no valid sliced-plate metadata: %w", id, err)
	}
	for _, plate := range report.Plates {
		gcode, err := analysis.PlateGcode(data, plate.Index)
		if err != nil {
			return nil, fmt.Errorf("library 3MF %d plate %d G-code: %w", id, plate.Index, err)
		}
		if len(bytes.TrimSpace(gcode)) == 0 {
			return nil, fmt.Errorf("library 3MF %d plate %d has empty G-code", id, plate.Index)
		}
	}
	return projectSettings(data)
}

func validateAMSMapping(ctx context.Context, c *bambuddy.Client, in AMSMapping) (any, error) {
	if in.ID < 1 || len(in.Slots) == 0 || len(in.Slots) > 32 || len(in.Slots) != len(in.Resolution.Spools) {
		return nil, fmt.Errorf("provide one explicit slot for each ordered filament position and a result 3MF ID")
	}
	seen := map[slotAddress]int{}
	addresses := make([]slotAddress, 0, len(in.Slots))
	for i, input := range in.Slots {
		if input.AMS == nil || input.Tray == nil {
			return nil, fmt.Errorf("explicit AMS unit and tray IDs are required")
		}
		address := slotAddress{*input.AMS, *input.Tray}
		if address.AMS < 0 || address.AMS > 255 || address.Tray < 0 {
			return nil, fmt.Errorf("invalid AMS slot")
		}
		spoolID := in.Resolution.Spools[i].ID
		if previous, ok := seen[address]; ok && previous != spoolID {
			return nil, fmt.Errorf("position %d selects a different spool for AMS %d tray %d", i+1, address.AMS, address.Tray)
		}
		seen[address] = spoolID
		addresses = append(addresses, address)
	}
	var printer struct {
		Model string `json:"model"`
	}
	if in.PrinterID < 1 {
		return nil, fmt.Errorf("invalid printer ID")
	}
	if err := c.DecodeJSON(ctx, "GET", fmt.Sprintf("/printers/%d", in.PrinterID), nil, &printer); err != nil {
		return nil, err
	}
	if printer.Model == "" || !equalLabel(printer.Model, in.Resolution.PrinterModel) {
		return nil, fmt.Errorf("selected printer model differs from resolution")
	}
	snapshot, err := readAMSSlots(ctx, c, in.PrinterID)
	if err != nil {
		return nil, err
	}
	if !snapshot.Connected || len(snapshot.Nozzles) != 1 || snapshot.Nozzles[0].Diameter != in.Resolution.Nozzle {
		return nil, fmt.Errorf("cannot confirm requested nozzle on connected single-nozzle printer")
	}
	byAddress := map[slotAddress]*amsSlot{}
	for _, slot := range snapshot.Slots {
		byAddress[slot.slotAddress] = slot
	}
	plans, err := resolveSpools(ctx, c, in.Resolution, in.Printer)
	if err != nil {
		return nil, err
	}
	cfg, err := slicedProjectSettings(ctx, c, in.ID)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(plans))
	for _, plan := range plans {
		names = append(names, plan.Name)
	}
	project := sliceFilamentEvidence(cfg, SliceFilamentCheck{ID: in.ID, ExpectedNames: names, Nozzle: in.Resolution.Nozzle})
	var materials []string
	if err := json.Unmarshal(cfg["filament_type"], &materials); err != nil {
		return nil, fmt.Errorf("library 3MF %d filament_type: %w", in.ID, err)
	}
	materialsMatch := len(materials) == len(plans)
	reports := make([]map[string]any, 0, len(plans))
	matched := true
	for i, plan := range plans {
		materialsMatch = materialsMatch && equalLabel(materials[i], plan.Material)
		slot := byAddress[addresses[i]]
		if slot == nil {
			return nil, fmt.Errorf("slot %d has no telemetry or inventory assignment", i+1)
		}
		report := compareSlotFilament(slot, plan)
		report["position"] = i + 1
		report["resolved"] = plan
		if slot.SpoolID == plan.SpoolID {
			k, err := compareSlotK(ctx, c, in.PrinterID, plan.SpoolID, in.Resolution.Nozzle, slot.Telemetry)
			if err != nil {
				return nil, fmt.Errorf("position %d K verification: %w", i+1, err)
			}
			report["k"] = k
			matched = matched && k["state"] == "no_stored_assignment"
		}
		for _, field := range []string{"inventory_spool_matches", "reported_material_matches", "reported_present", "reported_color_matches", "reported_profile_label_matches"} {
			matched = matched && report[field] == true
		}
		reports = append(reports, report)
	}
	return map[string]any{"project": project, "project_materials_match": materialsMatch, "slots": reports,
		"checks_match": matched && materialsMatch && project["embedded_names_match"] == true && project["embedded_nozzle_matches"] == true,
		"scope":        "Snapshot of inventory, sliced project metadata and reported tray state; physical spool identity and print readiness require operator confirmation"}, nil
}

func registerAMS(s *mcp.Server, c *bambuddy.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "list_ams_slots", Description: "Read AMS/AMS Lite and external-holder tray telemetry and separately join BamBuddy inventory assignments by exact printer/unit/tray. Requires Read access. Returns offline or missing telemetry separately from stored data; rejects ambiguous addresses."}, func(ctx context.Context, _ *mcp.CallToolRequest, in AMSPrinter) (*mcp.CallToolResult, Output, error) {
		v, err := readAMSSlots(ctx, c, in.PrinterID)
		return nil, Output{v}, err
	})
	mcp.AddTool(s, &mcp.Tool{Name: "validate_ams_mapping", Description: "Read-only validation of sliced library 3MF evidence, an ordered spool plan and explicit AMS slot addresses on a connected single-nozzle printer. Requires inventory, library, Slicer catalog, printer and K-profile read access. Compares tray material, color and device label, and reports stored K, the printer profile table check and slot status separately. Matching status K does not verify its source. Fails on conflicting slot assignments or unknown target nozzle."}, func(ctx context.Context, _ *mcp.CallToolRequest, in AMSMapping) (*mcp.CallToolResult, Output, error) {
		v, err := validateAMSMapping(ctx, c, in)
		return nil, Output{v}, err
	})
}
