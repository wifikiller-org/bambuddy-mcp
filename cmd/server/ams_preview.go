package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type AMSAssignmentPreview struct {
	AMSPrinter
	Slot      explicitSlot  `json:"slot"`
	SpoolID   int           `json:"spool_id" jsonschema:"Exact inventory spool ID, including the currently assigned spool for unassignment"`
	Operation string        `json:"operation" jsonschema:"assign or unassign"`
	Profile   *SpoolPreview `json:"profile,omitempty" jsonschema:"Optional explicit single-spool Slicer plan to resolve"`
}

func previewAMSAssignment(ctx context.Context, c *bambuddy.Client, in AMSAssignmentPreview) (any, error) {
	if in.Slot.AMS == nil || in.Slot.Tray == nil || *in.Slot.AMS < 0 || *in.Slot.AMS > 255 || *in.Slot.Tray < 0 || in.PrinterID < 1 || in.SpoolID < 1 || (in.Operation != "assign" && in.Operation != "unassign") {
		return nil, fmt.Errorf("provide exact printer, AMS, tray and spool IDs and an assign or unassign operation")
	}
	slot := slotAddress{*in.Slot.AMS, *in.Slot.Tray}
	snapshot, err := readAMSSlots(ctx, c, in.PrinterID)
	if err != nil {
		return nil, err
	}
	p, spool, err := activeSpool(ctx, c, in.SpoolID)
	if err != nil {
		return nil, err
	}
	k, err := readProfileRows(ctx, c, p+"/k-profiles")
	if err != nil {
		return nil, err
	}
	reasons := []string{}
	if !snapshot.Connected || !strings.EqualFold(snapshot.State, "IDLE") {
		reasons = append(reasons, "connected printer in explicit idle state required")
	}
	age := float64(time.Now().UnixMilli())/1000 - snapshot.LastAMSUpdate
	if slot.AMS != 255 && (snapshot.LastAMSUpdate <= 0 || age < 0 || age > 45) {
		reasons = append(reasons, "printer-wide AMS update missing or older than 45 seconds")
	}
	var current *amsSlot
	for _, s := range snapshot.Slots {
		if s.slotAddress == slot {
			current = s
			continue
		}
		if in.Operation == "assign" && s.SpoolID == in.SpoolID {
			reasons = append(reasons, "requested spool is assigned to another slot on this printer")
		}
	}
	if current == nil || current.Telemetry.ID == nil {
		reasons = append(reasons, "target slot has no reported telemetry")
	} else {
		reasons = append(reasons, "target slot freshness cannot be verified from BamBuddy telemetry")
	}
	if in.Operation == "assign" && current != nil && current.SpoolID != 0 && current.SpoolID != in.SpoolID {
		reasons = append(reasons, "target has a different inventory assignment")
	}
	if in.Operation == "unassign" && (current == nil || current.SpoolID != in.SpoolID) {
		reasons = append(reasons, "target does not contain the requested inventory assignment")
	}

	matchingK := []map[string]any{}
	for _, row := range k {
		if row["printer_id"] == float64(in.PrinterID) {
			matchingK = append(matchingK, row)
		}
	}
	var resolved any
	if in.Profile != nil {
		if len(in.Profile.Resolution.Spools) != 1 || in.Profile.Resolution.Spools[0].ID != in.SpoolID {
			return nil, fmt.Errorf("profile preview must target the same single spool")
		}
		if len(snapshot.Nozzles) != 1 || snapshot.Nozzles[0].Diameter != in.Profile.Resolution.Nozzle {
			reasons = append(reasons, "requested nozzle could not be matched to printer telemetry")
		}
		if !snapshot.Connected || len(snapshot.Nozzles) != 1 || snapshot.Nozzles[0].Diameter != in.Profile.Resolution.Nozzle {
			reasons = append(reasons, "profile preview requires a connected printer with the requested nozzle")
		} else {
			var printer struct {
				Model string `json:"model"`
			}
			if err = c.DecodeJSON(ctx, "GET", fmt.Sprintf("/printers/%d", in.PrinterID), nil, &printer); err != nil {
				return nil, err
			}
			if !equalLabel(printer.Model, in.Profile.Resolution.PrinterModel) || printer.Model == "" {
				reasons = append(reasons, "requested model differs from stored target printer model")
			} else {
				resolved, err = resolveSpools(ctx, c, in.Profile.Resolution, in.Profile.Printer)
				if err != nil {
					return nil, err
				}
			}
		}
	}
	return map[string]any{"operation": in.Operation, "printer_id": in.PrinterID, "requested_slot": slot, "current_slot": current,
		"requested_spool_id": in.SpoolID, "spool": pickProfile(spool, []string{"material", "brand", "rgba", "color_name", "slicer_filament", "slicer_filament_name"}),
		"stored_k_assignments": matchingK, "resolved_filament": resolved, "observed_conflicts": reasons, "target_telemetry_freshness": "unverified",
		"write_supported": false, "write_blocker": "BamBuddy does not expose a conditional inventory-only slot write with separately controlled device effects",
	}, nil
}

func registerAMSPreview(s *mcp.Server, c *bambuddy.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "preview_ams_assignment", Description: "Read-only review of a proposed exact AMS or external-slot assignment or removal. Separates inventory association, telemetry and stored K, reports stale or active state and conflicts, and optionally resolves a Slicer profile. This preview cannot authorize a write.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, _ *mcp.CallToolRequest, in AMSAssignmentPreview) (*mcp.CallToolResult, Output, error) {
		v, err := previewAMSAssignment(ctx, c, in)
		return nil, Output{v}, err
	})
}
