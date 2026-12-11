package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type SpoolWeightMeasurement struct {
	ID                      int      `json:"id" jsonschema:"exact active inventory spool ID"`
	GrossWeight             *float64 `json:"gross_weight,omitempty" jsonschema:"measured gross grams; provide exactly one of gross_weight and remaining_weight"`
	RemainingWeight         *float64 `json:"remaining_weight,omitempty" jsonschema:"measured net filament grams"`
	CoreWeight              *int     `json:"core_weight,omitempty" jsonschema:"optional corrected empty spool weight in whole grams, excluding accessories"`
	AccessoryWeight         *float64 `json:"accessory_weight,omitempty" jsonschema:"grams to deduct from gross measurement only; not stored"`
	ExpectedRemainingWeight *float64 `json:"expected_remaining_weight,omitempty" jsonschema:"optional expected current net grams; abort if preflight differs"`
}

type SpoolWeightInput struct {
	SpoolWeightMeasurement
	DryRun bool `json:"dry_run,omitempty" jsonschema:"validate and calculate without writing"`
}

type SpoolWeightsBatchInput struct {
	Spools []SpoolWeightMeasurement `json:"spools" jsonschema:"1 to 32 measurements with distinct active spool IDs"`
	DryRun bool                     `json:"dry_run,omitempty" jsonschema:"validate and calculate the entire batch without writing"`
}

type spoolWeightDetails struct {
	Brand                   string   `json:"brand"`
	Material                string   `json:"material"`
	ColorName               string   `json:"color_name"`
	PreviousRemainingWeight float64  `json:"previous_remaining_weight"`
	GrossWeight             *float64 `json:"gross_weight,omitempty"`
	CoreWeight              float64  `json:"core_weight"`
	AccessoryWeight         float64  `json:"accessory_weight"`
	NewRemainingWeight      float64  `json:"new_remaining_weight"`
	Difference              float64  `json:"difference"`
	WeightLockedBefore      bool     `json:"weight_locked_before"`
}

type spoolWeightResult struct {
	ID int `json:"id"`
	*spoolWeightDetails
	WeightLockedAfter       *bool    `json:"weight_locked_after"`
	ReadbackRemainingWeight *float64 `json:"readback_remaining_weight,omitempty"`
	ReadbackVerified        bool     `json:"readback_verified"`
	WriteAttempted          bool     `json:"write_attempted"`
	Status                  string   `json:"status"`
	Error                   string   `json:"error,omitempty"`
}

type spoolWeightPlan struct {
	path    string
	before  map[string]any
	presets map[float64]map[string]any
	used    float64
	newCore *int
}

type spoolWeightState struct {
	path              string
	row               map[string]any
	label, core, used float64
	locked            bool
}

func readSpoolWeight(ctx context.Context, c inventoryClient, id int) (spoolWeightState, error) {
	path, row, err := activeSpool(ctx, c, id)
	if err != nil {
		return spoolWeightState{}, err
	}
	_, archivedPresent := row["archived_at"]
	label, labelOK := row["label_weight"].(float64)
	core, coreOK := row["core_weight"].(float64)
	used, usedOK := row["weight_used"].(float64)
	baseline, baselineOK := row["weight_used_baseline"].(float64)
	locked, lockedOK := row["weight_locked"].(bool)
	// BamBuddy permits legacy negative usage in reads but not in new writes.
	if row["id"] != float64(id) || !archivedPresent || !labelOK || !finite(label) || label <= 0 ||
		!coreOK || !finite(core) || core < 0 || !usedOK || !finite(used) ||
		!baselineOK || !finite(baseline) || !lockedOK {
		return spoolWeightState{}, fmt.Errorf("invalid spool ID, archive state, weights or lock in response")
	}
	return spoolWeightState{path: path, row: row, label: label, core: core, used: used, locked: locked}, nil
}

func spoolFilamentPresetSnapshot(ctx context.Context, c inventoryClient, path string) (map[float64]map[string]any, error) {
	rows, err := readProfileRows(ctx, c, path+"/filament-presets")
	if err != nil {
		return nil, err
	}
	byID := make(map[float64]map[string]any, len(rows))
	for _, row := range rows {
		id, ok := row["id"].(float64)
		if !ok || id <= 0 || byID[id] != nil {
			return nil, fmt.Errorf("invalid or duplicate spool filament preset ID")
		}
		byID[id] = row
	}
	return byID, nil
}

func sameSpoolGrams(a, b float64) bool {
	return math.Abs(a-b) <= 1e-6
}

func planSpoolWeight(ctx context.Context, c inventoryClient, in SpoolWeightMeasurement, result *spoolWeightResult) (spoolWeightPlan, error) {
	state, err := readSpoolWeight(ctx, c, in.ID)
	if err != nil {
		return spoolWeightPlan{}, fmt.Errorf("spool preflight: %w", err)
	}
	previous := math.Max(0, state.label-state.used)
	if expected := in.ExpectedRemainingWeight; expected != nil {
		if !finite(*expected) || *expected < 0 {
			return spoolWeightPlan{}, fmt.Errorf("expected_remaining_weight must be nonnegative and finite")
		}
		if !sameSpoolGrams(previous, *expected) {
			return spoolWeightPlan{}, fmt.Errorf("expected remaining weight %g g, found %g g", *expected, previous)
		}
	}
	core := state.core
	if in.CoreWeight != nil {
		core = float64(*in.CoreWeight)
		if core < 0 {
			return spoolWeightPlan{}, fmt.Errorf("core_weight must be nonnegative")
		}
	}
	var accessory float64
	if in.AccessoryWeight != nil {
		accessory = *in.AccessoryWeight
		if in.GrossWeight == nil || !finite(accessory) || accessory < 0 {
			return spoolWeightPlan{}, fmt.Errorf("accessory_weight requires gross_weight and must be nonnegative and finite")
		}
	}
	used, err := usage(state.label, core+accessory, in.GrossWeight, in.RemainingWeight)
	if err != nil {
		return spoolWeightPlan{}, err
	}
	net := state.label - used
	result.spoolWeightDetails = &spoolWeightDetails{
		Brand: textField(state.row, "brand"), Material: textField(state.row, "material"), ColorName: textField(state.row, "color_name"),
		PreviousRemainingWeight: previous, GrossWeight: in.GrossWeight, CoreWeight: core, AccessoryWeight: accessory,
		NewRemainingWeight: net, Difference: net - previous, WeightLockedBefore: state.locked,
	}
	presets, err := spoolFilamentPresetSnapshot(ctx, c, state.path)
	if err != nil {
		return spoolWeightPlan{}, fmt.Errorf("read spool filament presets before write: %w", err)
	}
	return spoolWeightPlan{path: state.path, before: state.row, presets: presets, used: used, newCore: in.CoreWeight}, nil
}

func applySpoolWeight(ctx context.Context, c inventoryClient, plan spoolWeightPlan, result *spoolWeightResult) error {
	current, err := readSpoolWeight(ctx, c, result.ID)
	if err != nil {
		return fmt.Errorf("recheck before write: %w", err)
	}
	if !reflect.DeepEqual(plan.before, current.row) {
		return fmt.Errorf("spool changed since preflight")
	}
	payload := map[string]any{"weight_used": plan.used}
	if plan.newCore != nil {
		payload["core_weight"] = *plan.newCore
	}
	result.WriteAttempted = true
	// BamBuddy locks manual weights in the same PATCH, including when already locked.
	_, writeErr := c.JSON(ctx, "PATCH", plan.path, payload)
	after, readErr := readSpoolWeight(ctx, c, result.ID)
	if readErr == nil {
		remaining := math.Max(0, after.label-after.used)
		result.WeightLockedAfter = &after.locked
		result.ReadbackRemainingWeight = &remaining
	} else {
		readErr = fmt.Errorf("spool readback failed: %w", readErr)
	}
	if writeErr != nil {
		return errors.Join(fmt.Errorf("spool PATCH failed; do not retry without checking current state: %w", writeErr), readErr)
	}
	if readErr != nil {
		return readErr
	}
	if !after.locked || !sameSpoolGrams(after.used, plan.used) || after.core != result.CoreWeight {
		return fmt.Errorf("spool readback differs in weight, core weight or lock")
	}
	beforeMetadata, afterMetadata := maps.Clone(plan.before), maps.Clone(after.row)
	for _, field := range []string{"weight_used", "core_weight", "weight_locked", "updated_at"} {
		delete(beforeMetadata, field)
		delete(afterMetadata, field)
	}
	if !reflect.DeepEqual(beforeMetadata, afterMetadata) {
		return fmt.Errorf("spool metadata changed during weight update")
	}
	presets, err := spoolFilamentPresetSnapshot(ctx, c, plan.path)
	if err != nil {
		return fmt.Errorf("spool filament preset readback failed: %w", err)
	}
	if !reflect.DeepEqual(plan.presets, presets) {
		return fmt.Errorf("spool filament presets changed during weight update")
	}
	result.ReadbackVerified = true
	result.Status = "verified"
	return nil
}

func updateInventoryWeight(ctx context.Context, c inventoryClient, in SpoolWeightInput) (spoolWeightResult, error) {
	result := spoolWeightResult{ID: in.ID}
	plan, err := planSpoolWeight(ctx, c, in.SpoolWeightMeasurement, &result)
	if err == nil {
		if in.DryRun {
			result.Status = "dry_run"
		} else {
			err = applySpoolWeight(ctx, c, plan, &result)
		}
	}
	if err != nil {
		result.Status, result.Error = "error", err.Error()
	}
	return result, err
}

type spoolWeightsBatchResult struct {
	Status string              `json:"status"`
	Spools []spoolWeightResult `json:"spools"`
	Error  string              `json:"error,omitempty"`
}

func updateInventoryWeightsBatch(ctx context.Context, c inventoryClient, in SpoolWeightsBatchInput) (spoolWeightsBatchResult, error) {
	out := spoolWeightsBatchResult{Spools: make([]spoolWeightResult, len(in.Spools))}
	fail := func(index int, err error) (spoolWeightsBatchResult, error) {
		if index >= 0 {
			entry := &out.Spools[index]
			entry.Status, entry.Error = "error", err.Error()
			err = fmt.Errorf("spool %d: %w", entry.ID, err)
		}
		out.Status, out.Error = "error", err.Error()
		return out, err
	}
	for i, entry := range in.Spools {
		out.Spools[i] = spoolWeightResult{ID: entry.ID, Status: "not_processed"}
	}
	if len(in.Spools) < 1 || len(in.Spools) > 32 {
		return fail(-1, fmt.Errorf("provide 1 to 32 spool measurements"))
	}
	seen := make(map[int]bool, len(in.Spools))
	for i, entry := range in.Spools {
		if entry.ID <= 0 || seen[entry.ID] {
			return fail(i, fmt.Errorf("invalid or duplicate spool ID"))
		}
		seen[entry.ID] = true
	}
	plans := make([]spoolWeightPlan, len(in.Spools))
	for i, entry := range in.Spools {
		plan, err := planSpoolWeight(ctx, c, entry, &out.Spools[i])
		if err != nil {
			return fail(i, err)
		}
		plans[i] = plan
	}
	if in.DryRun {
		out.Status = "dry_run"
		for i := range out.Spools {
			out.Spools[i].Status = out.Status
		}
		return out, nil
	}
	for i := range plans {
		if err := applySpoolWeight(ctx, c, plans[i], &out.Spools[i]); err != nil {
			return fail(i, err)
		}
	}
	out.Status = "verified"
	return out, nil
}

func registerInventoryWeights(s *mcp.Server, c inventoryClient, writes *sync.Mutex) {
	mcp.AddTool(s, &mcp.Tool{Name: "update_spool_weight", Description: "Record a manual weighing for an active spool by exact ID, even if locked. Use gross or net grams; preserves usage baseline and verifies readback."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in SpoolWeightInput) (*mcp.CallToolResult, Output, error) {
			writes.Lock()
			defer writes.Unlock()
			result, err := updateInventoryWeight(ctx, c, in)
			return structuredToolResult(&mcp.CallToolResult{IsError: err != nil}, result)
		})
	mcp.AddTool(s, &mcp.Tool{Name: "update_spool_weights_batch", Description: "Preflight 1 to 32 distinct active spool measurements, then record and verify each in order. Stops on first error; supports batch dry-run."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in SpoolWeightsBatchInput) (*mcp.CallToolResult, Output, error) {
			writes.Lock()
			defer writes.Unlock()
			result, err := updateInventoryWeightsBatch(ctx, c, in)
			return structuredToolResult(&mcp.CallToolResult{IsError: err != nil}, result)
		})
}
