package analysis

import (
	"context"
	"fmt"
	"math"
)

// DuplicatePosition is an explicit plate-local origin position and rotation
// for one new copy.
type DuplicatePosition struct {
	X         float64 `json:"x_mm" jsonschema:"Plate-local X of the copy's origin in millimetres"`
	Y         float64 `json:"y_mm" jsonschema:"Plate-local Y of the copy's origin in millimetres"`
	RotationZ float64 `json:"rotation_z_degrees,omitempty" jsonschema:"Counter-clockwise rotation about Z relative to the template, -360 to 360"`
}

type DuplicationRequest struct {
	SourceID       int
	SourceSHA      string
	Target         InstanceIdentity
	Copies         int
	PlateID        int
	Positions      []DuplicatePosition
	Group          []InstanceIdentity
	GroupPositions []DuplicatePosition
	Options        ArrangeOptions
	PrinterProfile string
}

type DuplicationOutcome struct {
	ExistingInstances int                `json:"existing_instances" jsonschema:"Instances of the object before duplication"`
	NewInstances      int                `json:"new_instances"`
	TotalInstances    int                `json:"total_instances"`
	Unplaced          int                `json:"unplaced_copies"`
	ProposedIDs       []InstanceIdentity `json:"proposed_instance_ids"`
	PositionSource    string             `json:"position_source"`
}

// PlanDuplication plans new copies of one instance. Without explicit
// positions, copies keep the template rotation and take the lowest, then
// leftmost free contour positions on the destination plate. The proposal is
// deterministic and not time-limited, so a patch reproduces it exactly.
func PlanDuplication(ctx context.Context, data []byte, archive *ProjectArchive, req DuplicationRequest) (ArrangePlan, DuplicationOutcome, error) {
	out := DuplicationOutcome{ProposedIDs: []InstanceIdentity{}}
	var plan ArrangePlan
	if req.Copies < 1 || req.Copies > 200 {
		return plan, out, fmt.Errorf("copies must be between 1 and 200")
	}
	if len(req.Group) > 0 || len(req.GroupPositions) > 0 {
		return planGroupDuplication(ctx, data, archive, req)
	}
	if len(req.Positions) != 0 && len(req.Positions) != req.Copies {
		return plan, out, fmt.Errorf("supply exactly one position per copy or none")
	}

	for _, p := range req.Positions {
		if math.IsNaN(p.X+p.Y+p.RotationZ) || math.Abs(p.X) > 1e4 || math.Abs(p.Y) > 1e4 || math.Abs(p.RotationZ) > 360 {
			return plan, out, fmt.Errorf("positions must be finite plate coordinates and rotations within ±360°")
		}
	}
	target := req.Target
	layout, err := InspectProjectInstances(data, archive)
	if err != nil {
		return plan, out, err
	}
	plateID := req.PlateID
	for _, in := range layout.Instances {
		if in.InstanceIdentity == target && plateID == 0 && in.PlateID != nil {
			plateID = *in.PlateID
		}
	}
	setup, src, err := prepareArrange(ctx, data, archive, plateID, &target, req.Options, req.PrinterProfile, false)
	if err != nil {
		return plan, out, err
	}
	for _, in := range setup.layout.Instances {
		if in.ObjectID == target.ObjectID {
			out.ExistingInstances++
		}
	}
	plan = ArrangePlan{Format: ArrangePlanFormat, SourceID: req.SourceID, SourceSHA256: req.SourceSHA, Mode: ModeDuplicate, PlateID: plateID,
		Template: &target, RequestedCount: req.Copies, PrinterProfile: req.PrinterProfile, Options: setup.opts, Area: setup.area, Placements: []PlannedInstance{}}
	next := out.ExistingInstances
	appendCopy := func(x, y, rot float64) {
		id := InstanceIdentity{target.ObjectID, next}
		next++
		plan.Placements = append(plan.Placements, PlannedInstance{InstanceIdentity: id, CopyOf: &InstanceIdentity{target.ObjectID, target.InstanceID},
			PlateID: plateID, PositionMM: XYZ{x, y, src.Position.Z - setup.origin.Z}, RotationZ: rot, Transform: placedTransform(*src, setup.origin, x, y, rot)})
		out.ProposedIDs = append(out.ProposedIDs, id)
	}
	if len(req.Positions) > 0 {
		out.PositionSource = "explicit"
		for _, p := range req.Positions {
			appendCopy(p.X, p.Y, p.RotationZ)
		}
	} else {
		out.PositionSource = "proposed_bottom_left_contour_fit"
		if err := setup.loadMeshes(ctx, data, src); err != nil {
			return plan, out, err
		}
		a, err := setup.arranger(ctx)
		if err != nil {
			return plan, out, err
		}
		for _, in := range setup.onPlate {
			if in.Printable {
				if err := setup.addObstacle(ctx, a, in); err != nil {
					return plan, out, err
				}
			}
		}
		item, err := setup.item(ctx, a, *src, []float64{0})
		if err != nil {
			return plan, out, err
		}
		a.items = []arrangeItem{item}
		occ := a.base.clone()
		places, err := a.greedyTemplate(&occ, nil, []int{0}, req.Copies)
		if err != nil {
			return plan, out, err
		}
		for _, p := range places {
			appendCopy(p.x, float64(p.m)*a.h, 0)
		}
	}
	out.NewInstances = len(plan.Placements)
	out.Unplaced = req.Copies - out.NewInstances
	out.TotalInstances = out.ExistingInstances + out.NewInstances
	return plan, out, nil
}

// Group positions locate the first selected instance's origin; every other
// member follows its original offset, rotated around that anchor.
func planGroupDuplication(ctx context.Context, data []byte, archive *ProjectArchive, req DuplicationRequest) (ArrangePlan, DuplicationOutcome, error) {
	out := DuplicationOutcome{ProposedIDs: []InstanceIdentity{}, PositionSource: "explicit_group"}
	var plan ArrangePlan
	if len(req.Group) == 0 || len(req.Positions) != 0 || len(req.GroupPositions) != req.Copies+1 {
		return plan, out, fmt.Errorf("group duplication requires group members and exactly copies+1 group_positions, and no positions")
	}
	targets := append([]InstanceIdentity{req.Target}, req.Group...)
	if len(targets)*(req.Copies+1) > maxPlanPlacements {
		return plan, out, fmt.Errorf("group plan exceeds %d placements", maxPlanPlacements)
	}
	for _, p := range req.GroupPositions {
		if !boundedXYZ(XYZ{p.X, p.Y, p.RotationZ}, 1e4) || math.Abs(p.RotationZ) > 360 {
			return plan, out, fmt.Errorf("group positions must be finite plate coordinates and rotations within ±360°")
		}
	}
	layout, err := inspectProjectInstances(ctx, data, archive)
	if err != nil {
		return plan, out, err
	}
	byID := map[InstanceIdentity]ProjectInstance{}
	counts := map[int]int{}
	for _, in := range layout.Instances {
		byID[in.InstanceIdentity] = in
		counts[in.ObjectID]++
	}
	anchor, ok := byID[req.Target]
	if !ok || anchor.PlateID == nil {
		return plan, out, fmt.Errorf("group anchor needs an unambiguous plate assignment")
	}
	plateID := req.PlateID
	if plateID == 0 {
		plateID = *anchor.PlateID
	}
	setup, _, err := prepareArrange(ctx, data, archive, plateID, &req.Target, req.Options, req.PrinterProfile, false)
	if err != nil {
		return plan, out, err
	}
	seen := map[InstanceIdentity]bool{}
	for _, id := range targets {
		in, exists := byID[id]
		if seen[id] || !exists || in.PlateID == nil || *in.PlateID != plateID || in.PlatePosition == nil || !in.Printable {
			return plan, out, fmt.Errorf("group member %d/%d must be unique and printable on plate %d", id.ObjectID, id.InstanceID, plateID)
		}
		_, _, shear, e := in.LinearProperties()
		if e != nil {
			return plan, out, fmt.Errorf("group member %d/%d: %w", id.ObjectID, id.InstanceID, e)
		}
		if shear {
			return plan, out, fmt.Errorf("group member %d/%d has an unsupported sheared transform", id.ObjectID, id.InstanceID)
		}
		seen[id] = true
	}
	plan = ArrangePlan{Format: ArrangePlanFormat, SourceID: req.SourceID, SourceSHA256: req.SourceSHA, Mode: ModeDuplicate,
		PlateID: plateID, Template: &req.Target, RequestedCount: len(targets) * len(req.GroupPositions),
		PrinterProfile: req.PrinterProfile, Options: setup.opts, Area: setup.area, Placements: []PlannedInstance{}}
	out.ExistingInstances = len(targets)
	for set, pos := range req.GroupPositions {
		s, c := exactSinCos(pos.RotationZ)
		for _, id := range targets {
			src := byID[id]
			dx, dy := src.Position.X-anchor.Position.X, src.Position.Y-anchor.Position.Y
			x, y := pos.X+c*dx-s*dy, pos.Y+s*dx+c*dy
			p := PlannedInstance{InstanceIdentity: id, PlateID: plateID, PositionMM: XYZ{x, y, src.Position.Z - setup.origin.Z},
				RotationZ: pos.RotationZ, Transform: placedTransform(src, setup.origin, x, y, pos.RotationZ)}
			if set > 0 {
				p.InstanceIdentity = InstanceIdentity{id.ObjectID, counts[id.ObjectID]}
				counts[id.ObjectID]++
				copyOf := id
				p.CopyOf = &copyOf
				out.ProposedIDs = append(out.ProposedIDs, p.InstanceIdentity)
			}
			plan.Placements = append(plan.Placements, p)
		}
	}
	out.NewInstances = len(out.ProposedIDs)
	out.TotalInstances = out.ExistingInstances + out.NewInstances
	return plan, out, nil
}
