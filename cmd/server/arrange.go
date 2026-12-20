package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type ArrangeShared struct {
	PrinterProfile string `json:"printer_profile,omitempty" jsonschema:"Optional exact printer preset name; must equal the project's embedded printer_settings_id, for example Bambu Lab A1 0.4 nozzle"`
	analysis.ArrangeOptions
}

type DuplicationInput struct {
	ID             int                          `json:"id" jsonschema:"Unsliced library 3MF file ID"`
	ObjectID       int                          `json:"object_id" jsonschema:"Bambu object ID from inspect_project_instances"`
	InstanceID     int                          `json:"instance_id" jsonschema:"Zero-based instance index of the template"`
	Copies         int                          `json:"copies" jsonschema:"Number of additional copies, 1–200"`
	PlateID        int                          `json:"plate_id,omitempty" jsonschema:"Destination plate ID; default the template's plate"`
	Positions      []analysis.DuplicatePosition `json:"positions,omitempty" jsonschema:"Optional plate-local origin position and rotation per copy. Without positions, copies keep the template rotation and are fitted lowest-then-leftmost by contour."`
	Group          []analysis.InstanceIdentity  `json:"group,omitempty" jsonschema:"Additional unique printable instances on the same plate to duplicate together with the anchor"`
	GroupPositions []analysis.DuplicatePosition `json:"group_positions,omitempty" jsonschema:"Explicit anchor positions for the original group followed by each additional set; exactly copies+1 entries. Rotations apply to the entire group and preserve relative offsets."`
	ArrangeShared
}

type DuplicationWrite struct {
	DuplicationInput
	SourceSHA string `json:"expected_source_sha256" jsonschema:"source_sha256 from the preview"`
	PlanSHA   string `json:"expected_plan_sha256" jsonschema:"plan_sha256 from the preview"`
	Name      string `json:"filename" jsonschema:"Distinct unsliced 3MF filename"`
	Folder    int    `json:"folder_id" jsonschema:"Exact destination version folder ID"`
}

type AutoArrangeInput struct {
	ID                 int       `json:"id" jsonschema:"Unsliced library 3MF file ID"`
	PlateID            int       `json:"plate_id,omitempty" jsonschema:"Exact Bambu plate ID to arrange (required unless plan is supplied to patch_auto_arrange)"`
	Mode               string    `json:"mode,omitempty" jsonschema:"arrange_existing, maximize_copies or fixed_count (required unless plan is supplied to patch_auto_arrange)"`
	ObjectID           *int      `json:"object_id,omitempty" jsonschema:"Template object ID for maximize_copies and fixed_count"`
	InstanceID         *int      `json:"instance_id,omitempty" jsonschema:"Zero-based template instance index for maximize_copies and fixed_count"`
	Count              int       `json:"count,omitempty" jsonschema:"fixed_count: total instances of the model on the plate including the template, 1–500"`
	MaxCount           int       `json:"max_count,omitempty" jsonschema:"maximize_copies: optional upper limit for the total instances, 1–500"`
	Rotations          []float64 `json:"rotations_degrees,omitempty" jsonschema:"Allowed Z rotations relative to the current orientation, degrees in [0, 360). Default 0, 90, 180, 270."`
	RotationStep       float64   `json:"rotation_step_degrees,omitempty" jsonschema:"Instead of rotations_degrees: every multiple of this step, 5–180, for example 15"`
	Strategy           string    `json:"strategy,omitempty" jsonschema:"auto (default), grid, staggered, alternating or greedy_nesting"`
	MaxDurationSeconds float64   `json:"max_duration_seconds,omitempty" jsonschema:"Internal preparation and search budget in seconds, default 20, range 1–90. Download, final validation and optional rendering are separate and still subject to the request deadline."`
	ReferenceFileID    int       `json:"reference_sliced_file_id,omitempty" jsonschema:"Optional sliced 3MF with exactly one instance of the model; its recorded filament weight gives a linear filament estimate"`
	IncludeTopView     *bool     `json:"include_top_view,omitempty" jsonschema:"Return a scale PNG top view of the footprints, default true"`
	ArrangeShared
}

type AutoArrangeWrite struct {
	AutoArrangeInput
	Plan      *analysis.ArrangePlan `json:"plan,omitempty" jsonschema:"Optional unmodified plan object from preview_auto_arrange. Without it, the preview arguments are recomputed and must yield the same plan hash."`
	PlanJSON  string                `json:"plan_json,omitempty" jsonschema:"Lossless plan_json string from preview_auto_arrange. Pass it unchanged instead of plan or preview arguments."`
	SourceSHA string                `json:"expected_source_sha256" jsonschema:"source_sha256 from the preview"`
	PlanSHA   string                `json:"expected_plan_sha256" jsonschema:"plan_sha256 from the preview"`
	Name      string                `json:"filename" jsonschema:"Distinct unsliced 3MF filename"`
	Folder    int                   `json:"folder_id" jsonschema:"Exact destination version folder ID"`
}

const duplicationTimeout = 60 * time.Second

func duplicationRequest(in DuplicationInput, sha string) analysis.DuplicationRequest {
	return analysis.DuplicationRequest{SourceID: in.ID, SourceSHA: sha, Target: analysis.InstanceIdentity{ObjectID: in.ObjectID, InstanceID: in.InstanceID},
		Copies: in.Copies, PlateID: in.PlateID, Positions: in.Positions, Group: in.Group, GroupPositions: in.GroupPositions, Options: in.ArrangeOptions, PrinterProfile: in.PrinterProfile}
}

func planDuplication(ctx context.Context, data []byte, p *analysis.ProjectArchive, in DuplicationInput) (analysis.ArrangePlan, analysis.DuplicationOutcome, error) {
	ctx, cancel := context.WithTimeout(ctx, duplicationTimeout)
	defer cancel()
	return analysis.PlanDuplication(ctx, data, p, duplicationRequest(in, digest(data)))
}

func autoArrangeRequest(in AutoArrangeInput, sha string) (analysis.AutoArrangeRequest, time.Duration, error) {
	req := analysis.AutoArrangeRequest{SourceID: in.ID, SourceSHA: sha, Mode: in.Mode, PlateID: in.PlateID, Count: in.Count, MaxCount: in.MaxCount,
		Rotations: in.Rotations, Strategy: in.Strategy, Options: in.ArrangeOptions, PrinterProfile: in.PrinterProfile}
	if (in.ObjectID == nil) != (in.InstanceID == nil) {
		return req, 0, fmt.Errorf("supply object_id and instance_id together")
	}
	if in.ObjectID != nil {
		req.Target = &analysis.InstanceIdentity{ObjectID: *in.ObjectID, InstanceID: *in.InstanceID}
	}
	if in.RotationStep != 0 {
		if len(in.Rotations) > 0 {
			return req, 0, fmt.Errorf("use rotations_degrees or rotation_step_degrees, not both")
		}
		steps, err := analysis.RotationSteps(in.RotationStep)
		if err != nil {
			return req, 0, err
		}
		req.Rotations = steps
	}
	if req.PlateID < 1 {
		return req, 0, fmt.Errorf("positive plate_id required")
	}
	limit := in.MaxDurationSeconds
	if limit == 0 {
		limit = 20
	}
	if math.IsNaN(limit) || limit < 1 || limit > 90 {
		return req, 0, fmt.Errorf("max_duration_seconds must be between 1 and 90")
	}
	return req, time.Duration(limit * float64(time.Second)), nil
}

func planAutoArrange(ctx context.Context, data []byte, p *analysis.ProjectArchive, in AutoArrangeInput) (analysis.ArrangeOutcome, error) {
	req, limit, err := autoArrangeRequest(in, digest(data))
	if err != nil {
		return analysis.ArrangeOutcome{}, err
	}
	req.SearchBudget = limit
	return analysis.PlanAutoArrange(ctx, data, p, req)
}

func planSummary(plan analysis.ArrangePlan, ev *analysis.PlanEvaluation) (map[string]any, error) {
	hash, err := analysis.PlanHash(plan)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"source_id": plan.SourceID, "source_sha256": plan.SourceSHA256, "plan_sha256": hash, "plan": plan, "plate_id": plan.PlateID,
		"printer_profile": plan.Area.PrinterSettingsID, "area_source": plan.Area.AreaSource,
		"printable_area_mm": plan.Area.PrintableArea, "usable_area_mm": plan.Area.UsableArea,
		"plate_dimensions_mm": map[string]float64{"x": plan.Area.PrintableArea.MaxX - plan.Area.PrintableArea.MinX, "y": plan.Area.PrintableArea.MaxY - plan.Area.PrintableArea.MinY},
		"usable_area_mm2":     (plan.Area.UsableArea.MaxX - plan.Area.UsableArea.MinX) * (plan.Area.UsableArea.MaxY - plan.Area.UsableArea.MinY),
		"placements":          plan.Placements, "warnings": plan.Area.Notes, "requires_slicing": true,
		"requires_slice_validation": "geometry is validated before writing; supports, brims, the prime tower and print time are only established by slicing the saved project",
		"writable":                  false, "collisions": []any{}, "print_area_violations": []any{},
	}
	if ev != nil {
		v := ev.Validation
		out["geometry_validation"], out["collisions"], out["print_area_violations"] = v, v.Collisions, v.OutOfArea
		out["min_spacing_lower_bound_mm"], out["area_utilization_percent"], out["bounding_box_utilization_percent"] = v.MinSpacingMM, v.FootprintUtilPct, v.BoundingBoxUtilPct
		out["instances"] = v.Checked
		edited, err := analysis.OpenProjectArchive(ev.Edited)
		if err != nil {
			return nil, err
		}
		box, err := analysis.ValidateProjectLayout(ev.After, edited, *plan.Options.MinSpacingMM)
		if err != nil {
			return nil, err
		}
		out["bounding_box_check"] = box
		out["result_sha256"] = digest(ev.Edited)
		out["writable"] = !plan.Area.Sequential && v.Valid && len(plan.Placements) == plan.RequestedCount
	}
	if plan.Area.Sequential {
		out["sequential_collision_safety"] = "unknown: no native toolhead, gantry, rod or toolpath collision validation is available; XY geometry is not proof of safety"
		out["sequential_print_order"] = "unknown: the slicer determines the actual order"
		out["requires_slice_validation"] = "preview only: sequential collision safety is not established, so this plan cannot be written"
	}
	return out, nil
}

func evaluate(ctx context.Context, data []byte, p *analysis.ProjectArchive, plan analysis.ArrangePlan) (*analysis.PlanEvaluation, error) {
	if len(plan.Placements) == 0 {
		return nil, nil
	}
	return analysis.EvaluatePlan(ctx, data, p, plan)
}

// writeVerifiedPlan stores an already validated plan result as a new file and
// confirms the stored instances and the unchanged source by readback.
func writeVerifiedPlan(ctx context.Context, c *bambuddy.Client, plan analysis.ArrangePlan, ev *analysis.PlanEvaluation, name string, folder int) (map[string]any, error) {
	if plan.Area.Sequential {
		return nil, fmt.Errorf("plan is not writable: sequential toolhead, gantry and rod collision safety is unverified")
	}
	if ev == nil || !ev.Validation.Valid || len(plan.Placements) != plan.RequestedCount {
		return nil, fmt.Errorf("plan is not writable: it has collisions, area violations or unplaced instances; preview again")
	}
	sourceName, err := exportName(ctx, c, plan.SourceID)
	if err != nil {
		return nil, err
	}
	saved, err := saveProjectCopy(ctx, c, plan.SourceID, sourceName, name, ev.Edited, &folder)
	if err != nil {
		return nil, err
	}
	if saved["sha256"] != digest(ev.Edited) {
		return nil, fmt.Errorf("file %v readback hash differs from the validated result; inspect before retrying", saved["file_id"])
	}
	readback, err := analysis.OpenProjectArchive(ev.Edited)
	if err != nil {
		return nil, fmt.Errorf("file %v stored, but its readback could not be opened; inspect before retrying: %w", saved["file_id"], err)
	}
	layout, err := analysis.InspectProjectInstances(ev.Edited, readback)
	if err != nil {
		return nil, fmt.Errorf("file %v stored, but its instances could not be read back; inspect before retrying: %w", saved["file_id"], err)
	}
	checked := 0
	for _, in := range layout.Instances {
		for _, p := range plan.Placements {
			if in.InstanceIdentity == p.InstanceIdentity {
				if in.Transform != p.Transform || in.PlateID == nil || *in.PlateID != p.PlateID {
					return nil, fmt.Errorf("file %v readback differs from the plan for instance %d/%d; inspect before retrying", saved["file_id"], p.ObjectID, p.InstanceID)
				}
				checked++
			}
		}
	}
	if checked != len(plan.Placements) || len(layout.Instances) != len(ev.After.Instances) {
		return nil, fmt.Errorf("file %v readback instance count differs from the plan; inspect before retrying", saved["file_id"])
	}
	source, err := c.DownloadLimited(ctx, plan.SourceID, analysis.ArchiveLimit())
	if err != nil || digest(source) != plan.SourceSHA256 {
		return nil, fmt.Errorf("file %v stored and verified, but the source file %d readback is unconfirmed or changed; inspect before retrying (error %v)", saved["file_id"], plan.SourceID, err)
	}
	plateTotal := 0
	for _, in := range layout.Instances {
		if in.Printable && in.PlateID != nil && *in.PlateID == plan.PlateID && (plan.Template == nil || plan.Mode == analysis.ModeDuplicate && plan.RequestedCount != plan.NewCopies() || in.ObjectID == plan.Template.ObjectID) {
			plateTotal++
		}
	}
	return map[string]any{"copy": saved, "instance_count": plateTotal, "readback": map[string]any{"instances": len(layout.Instances), "planned_instances_verified": checked,
		"instance_count_on_plate":          plateTotal,
		"transforms_and_plates_match_plan": true, "source_sha256_unchanged": true}, "validation": ev.Validation}, nil
}

func filamentEstimate(ctx context.Context, c *bambuddy.Client, id, count int) map[string]any {
	out := map[string]any{"available": false}
	data, err := c.DownloadLimited(ctx, id, 64<<20)
	if err != nil {
		out["reason"] = err.Error()
		return out
	}
	report, err := analysis.Parse(data)
	if err != nil || len(report.Plates) != 1 || report.Plates[0].Grams <= 0 {
		out["reason"] = "the reference needs a parsable slice report with exactly one plate and a recorded weight"
		return out
	}
	expectation, err := analysis.PrepareSlice(data, report.Plates[0].Index)
	instances := 0
	if err == nil {
		for _, in := range expectation.Layout.Instances {
			if in.PlateID != nil && *in.PlateID == report.Plates[0].Index && in.Printable {
				instances++
			}
		}
	}
	if instances != 1 {
		out["reason"] = "the reference plate must contain exactly one printable instance"
		return out
	}
	grams := report.Plates[0].Grams
	return map[string]any{"available": true, "reference_file_id": id, "reference_grams_per_copy": grams, "copies": count,
		"estimated_grams": math.Round(grams*float64(count)*100) / 100,
		"basis":           "linear scaling of the reference slice's recorded weight; brim, support, purge and prime tower differences are not included",
		"print_time":      "not estimated: multiple copies change travel, cooling and layer times; slice the saved project for the actual time"}
}

func registerArrange(s *mcp.Server, c *bambuddy.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "preview_instance_duplication", Description: "Preview additional copies of one exact 3MF instance, or an explicitly positioned group, on an unsliced project. Supports unsheared mirrored instances and Z rotations. Reports instance IDs, transforms, plate-local bounds, contour collisions and print-area violations. Copies share mesh, paint, parts, modifiers and object settings. Read-only.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, _ *mcp.CallToolRequest, in DuplicationInput) (*mcp.CallToolResult, Output, error) {
		data, p, err := readEditableLayout(ctx, c, in.ID)
		if err != nil {
			return nil, Output{}, err
		}
		plan, outcome, err := planDuplication(ctx, data, p, in)
		if err != nil {
			return nil, Output{}, err
		}
		ev, err := evaluate(ctx, data, p, plan)
		if err != nil {
			return nil, Output{}, err
		}
		out, err := planSummary(plan, ev)
		if err != nil {
			return nil, Output{}, err
		}
		out["duplication"] = outcome
		return nil, Output{out}, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "patch_instance_duplication", Description: "Save a previewed duplication as a distinct unsliced 3MF in an exact version folder. Recomputes the preview, requires the same source and plan hashes, refuses collisions, area violations and unplaced copies, and verifies stored instances and the unchanged source by readback. No automatic retries.", Annotations: &mcp.ToolAnnotations{DestructiveHint: new(bool)}}, func(ctx context.Context, _ *mcp.CallToolRequest, in DuplicationWrite) (*mcp.CallToolResult, Output, error) {
		if in.Folder < 1 {
			return nil, Output{}, fmt.Errorf("positive destination folder ID required")
		}
		data, p, err := readEditableLayout(ctx, c, in.ID)
		if err != nil {
			return nil, Output{}, err
		}
		if in.SourceSHA != digest(data) {
			return nil, Output{}, fmt.Errorf("source hash differs; preview again")
		}
		plan, outcome, err := planDuplication(ctx, data, p, in.DuplicationInput)
		if err != nil {
			return nil, Output{}, err
		}
		if hash, err := analysis.PlanHash(plan); err != nil || hash != in.PlanSHA {
			return nil, Output{}, fmt.Errorf("plan differs from the preview (stale or modified); preview again")
		}
		if outcome.Unplaced > 0 {
			return nil, Output{}, fmt.Errorf("%d copies could not be placed; supply positions or reduce copies", outcome.Unplaced)
		}
		ev, err := evaluate(ctx, data, p, plan)
		if err != nil {
			return nil, Output{}, err
		}
		result, err := writeVerifiedPlan(ctx, c, plan, ev, in.Name, in.Folder)
		if err != nil {
			return nil, Output{}, err
		}
		result["duplication"], result["plan_sha256"] = outcome, in.PlanSHA
		return nil, Output{result}, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "preview_auto_arrange", Description: "Read-only arrangement: arrange_existing, maximize_copies or fixed_count. Existing instances can use a conservative bounding-box layout before contour nesting. Both use spacing, edge margin, exclusions and brim/support/prime tower allowances. Sequential projects get a non-writable XY-only candidate, not a toolhead, gantry, rod or toolpath collision check. Reports validation method, search status and timings; an exhausted internal budget may return a non-writable result without a plan. Optional scale PNG. Results are heuristic.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, _ *mcp.CallToolRequest, in AutoArrangeInput) (*mcp.CallToolResult, Output, error) {
		began := time.Now()
		data, err := c.DownloadLimited(ctx, in.ID, analysis.ArchiveLimit())
		if err != nil {
			return nil, Output{}, fmt.Errorf("arrangement source download: %w", err)
		}
		downloaded := time.Now()
		p, err := analysis.OpenProjectArchive(data)
		if err == nil {
			err = p.VerifyContext(ctx)
		}
		if err != nil {
			return nil, Output{}, fmt.Errorf("arrangement source ZIP verification: %w", err)
		}
		verified := time.Now()
		outcome, err := planAutoArrange(ctx, data, p, in)
		if err != nil {
			return nil, Output{}, err
		}
		outcome.PhaseMS["download"] = downloaded.Sub(began).Milliseconds()
		outcome.PhaseMS["zip_verification"] = verified.Sub(downloaded).Milliseconds()
		if len(outcome.Plan.Placements) == 0 {
			return nil, Output{map[string]any{
				"mode": in.Mode, "source_id": in.ID, "plate_id": in.PlateID, "source_sha256": digest(data),
				"search": outcome, "status": outcome.Status, "abort_reason": outcome.AbortReason, "writable": false,
				"instance_count": 0, "placements": []analysis.PlannedInstance{}, "total_duration_ms": time.Since(began).Milliseconds(),
			}}, nil
		}
		plannedAt := time.Now()
		ev, err := evaluate(ctx, data, p, outcome.Plan)
		if err != nil {
			return nil, Output{}, err
		}
		out, err := planSummary(outcome.Plan, ev)
		if err != nil {
			return nil, Output{}, err
		}
		outcome.PhaseMS["validation_and_preview_summary"] = time.Since(plannedAt).Milliseconds()
		if !ev.Validation.Valid {
			outcome.Status = "geometry_validation_failed"
		}
		out["mode"], out["search"] = outcome.Plan.Mode, outcome
		planJSON, err := json.Marshal(outcome.Plan)
		if err != nil {
			return nil, Output{}, err
		}
		out["plan_json"] = string(planJSON)
		out["status"], out["resolution_mm"] = outcome.Status, outcome.Plan.Options.ResolutionMM
		out["strategy"], out["alternatives"] = outcome.Strategy, outcome.Alternatives
		out["instance_count"], out["computation_ms"], out["abort_reason"] = outcome.Achieved, outcome.DurationMS, outcome.AbortReason
		out["optimality"], out["optimality_note"] = outcome.Optimality, outcome.OptimalityNote
		if outcome.Plan.Mode != analysis.ModeArrangeExisting {
			out["additional_copies"] = outcome.Plan.NewCopies()
		}
		if !outcome.Satisfied {
			out["writable"] = false
		}
		if in.ReferenceFileID > 0 {
			out["filament_estimate"] = filamentEstimate(ctx, c, in.ReferenceFileID, outcome.Achieved)
		}
		var result *mcp.CallToolResult
		if ev != nil && (in.IncludeTopView == nil || *in.IncludeTopView) {
			if err := ctx.Err(); err != nil {
				return nil, Output{}, err
			}
			renderBegan := time.Now()
			png, scale, err := ev.TopViewPNG()
			if err != nil {
				return nil, Output{}, err
			}
			note := "scale drawing of geometric footprints (dark) and brim/support allowances (light); grey instances are fixed; not a sliced layer preview"
			if ev.Validation.BoundsOnly {
				note = "scale drawing of conservative bounding-box envelopes and planning allowances; not a contour drawing or sliced layer preview"
			}
			out["top_view"] = map[string]any{"format": "image/png", "scale_px_per_mm": scale, "note": note}
			summary, _ := json.Marshal(map[string]any{"plan_sha256": out["plan_sha256"], "instance_count": outcome.Achieved, "strategy": outcome.Strategy, "writable": out["writable"]})
			result = &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(summary)}, &mcp.ImageContent{Data: png, MIMEType: "image/png"}}}
			outcome.PhaseMS["render"] = time.Since(renderBegan).Milliseconds()
		}
		if err := ctx.Err(); err != nil {
			return nil, Output{}, err
		}
		out["total_duration_ms"] = time.Since(began).Milliseconds()
		return result, Output{out}, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "patch_auto_arrange", Description: "Save a previewed arrangement as a distinct unsliced 3MF in an exact version folder. Takes the exact plan or recomputes the preview arguments; either way the plan hash and source hash must match. Sequential plans are refused because collision clearance is unverified. Creates required copies, sets positions and rotations, refuses XY collisions and area violations, and verifies stored instances and the unchanged source by readback. No automatic retries.", Annotations: &mcp.ToolAnnotations{DestructiveHint: new(bool)}}, func(ctx context.Context, _ *mcp.CallToolRequest, in AutoArrangeWrite) (*mcp.CallToolResult, Output, error) {
		if in.Folder < 1 {
			return nil, Output{}, fmt.Errorf("positive destination folder ID required")
		}
		data, p, err := readEditableLayout(ctx, c, in.ID)
		if err != nil {
			return nil, Output{}, err
		}
		if in.SourceSHA != digest(data) {
			return nil, Output{}, fmt.Errorf("source hash differs; preview again")
		}
		var plan analysis.ArrangePlan
		if in.Plan != nil || in.PlanJSON != "" {
			if in.Mode != "" {
				return nil, Output{}, fmt.Errorf("supply either plan or the preview arguments, not both")
			}
			if in.Plan != nil && in.PlanJSON != "" {
				return nil, Output{}, fmt.Errorf("supply only one of plan and plan_json")
			}
			if in.Plan != nil {
				plan = *in.Plan
			} else if err := json.Unmarshal([]byte(in.PlanJSON), &plan); err != nil {
				return nil, Output{}, fmt.Errorf("invalid plan_json: %w", err)
			}
			if err := analysis.VerifyArrangePlan(ctx, data, p, plan); err != nil {
				return nil, Output{}, err
			}
		} else {
			outcome, err := planAutoArrange(ctx, data, p, in.AutoArrangeInput)
			if err != nil {
				return nil, Output{}, err
			}
			if !outcome.Satisfied {
				return nil, Output{}, fmt.Errorf("arrangement is incomplete (%s); preview again", outcome.Status)
			}
			plan = outcome.Plan
		}
		if hash, err := analysis.PlanHash(plan); err != nil || hash != in.PlanSHA {
			return nil, Output{}, fmt.Errorf("plan differs from the preview (stale, modified or time-limited search); preview again")
		}
		if plan.SourceID != in.ID || plan.SourceSHA256 != in.SourceSHA {
			return nil, Output{}, fmt.Errorf("plan belongs to another source file or version")
		}
		ev, err := evaluate(ctx, data, p, plan)
		if err != nil {
			return nil, Output{}, err
		}
		result, err := writeVerifiedPlan(ctx, c, plan, ev, in.Name, in.Folder)
		if err != nil {
			return nil, Output{}, err
		}
		result["plan_sha256"] = in.PlanSHA
		return nil, Output{result}, nil
	})
}
