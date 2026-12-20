package analysis

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"strconv"
)

type ArrangeViolation struct {
	Kind       string             `json:"kind" jsonschema:"collision, below_min_spacing, outside_printable_area, inside_edge_margin, exclusion_area, prime_tower_reserve or build_height"`
	Instances  []InstanceIdentity `json:"instances"`
	DistanceMM *float64           `json:"distance_lower_bound_mm,omitempty"`
}

type ValidatedInstance struct {
	InstanceIdentity
	New              bool     `json:"new"`
	PlatePosition    XYZ      `json:"plate_position_mm"`
	RotationZ        *float64 `json:"rotation_z_degrees"`
	PlateBounds      Bounds3D `json:"plate_bounds_mm"`
	FootprintAreaMM2 float64  `json:"footprint_area_mm2"`
}

// ArrangeValidation is recomputed from the transformed meshes of the edited
// project, independently of the search.
type ArrangeValidation struct {
	Method              string              `json:"method"`
	Valid               bool                `json:"valid"`
	Checked             []ValidatedInstance `json:"instances"`
	Collisions          []ArrangeViolation  `json:"collisions"`
	OutOfArea           []ArrangeViolation  `json:"print_area_violations"`
	Violations          []ArrangeViolation  `json:"violations"`
	MinSpacingMM        *float64            `json:"min_spacing_lower_bound_mm"`
	MinSpacingAtLeast   bool                `json:"min_spacing_is_at_least"`
	FootprintUtilPct    float64             `json:"area_utilization_percent"`
	BoundingBoxUtilPct  float64             `json:"bounding_box_utilization_percent"`
	ContourResolutionMM float64             `json:"contour_resolution_mm"`
	BoundsOnly          bool                `json:"bounding_boxes_only,omitempty"`
}

type renderShape struct {
	raw, expanded bandShape
	planned       bool
	index         int
}

// PlanEvaluation is the in-memory result of applying a plan.
type PlanEvaluation struct {
	Edited     []byte
	After      InstanceLayout
	Validation ArrangeValidation
	area       ArrangeArea
	shapes     []renderShape
}

// EvaluatePlan applies the plan to an in-memory copy and validates the
// placed instances against the plan's area and allowances.
func EvaluatePlan(ctx context.Context, data []byte, archive *ProjectArchive, plan ArrangePlan) (*PlanEvaluation, error) {
	if plan.Format != ArrangePlanFormat {
		return nil, fmt.Errorf("unsupported plan format %q", plan.Format)
	}
	for i := range plan.Placements {
		if plan.Placements[i].PlateID != plan.PlateID {
			return nil, fmt.Errorf("every placement must be on plate %d", plan.PlateID)
		}
	}
	edited, after, err := applyInstancePlan(ctx, data, archive, plan.SourceSHA256, plan.Placements)
	if err != nil {
		return nil, err
	}
	ev := &PlanEvaluation{Edited: edited, After: after, area: plan.Area}
	if err := ev.validate(ctx, plan); err != nil {
		return nil, err
	}
	return ev, nil
}

func (ev *PlanEvaluation) validate(ctx context.Context, plan ArrangePlan) error {
	opts, err := plan.Options.Normalize()
	if err != nil {
		return err
	}
	h, spacing := *opts.ResolutionMM, *opts.MinSpacingMM
	origin, ok := plateOriginOf(ev.After, plan.PlateID)
	if !ok {
		return fmt.Errorf("plate %d has no established coordinates", plan.PlateID)
	}
	checked := map[InstanceIdentity]PlannedInstance{}
	for _, p := range plan.Placements {
		checked[p.InstanceIdentity] = p
	}
	var onPlate []ProjectInstance
	want := map[int]bool{}
	for _, in := range ev.After.Instances {
		if in.PlateID != nil && *in.PlateID == plan.PlateID && (in.Printable || plan.BoundingBoxes) {
			onPlate = append(onPlate, in)
			want[in.BuildItem] = true
		}
	}
	v := ArrangeValidation{Method: "XY projection of every transformed mesh triangle, merged per " + strconv.FormatFloat(h, 'g', -1, 64) +
		" mm band; conservative Euclidean band offsets for spacing; bounding boxes only as pre-filter", ContourResolutionMM: h,
		Checked: []ValidatedInstance{}, Collisions: []ArrangeViolation{}, OutOfArea: []ArrangeViolation{}, Violations: []ArrangeViolation{}}
	var meshes map[int]meshData
	if plan.BoundingBoxes {
		v.BoundsOnly = true
		v.Method = "conservative band envelopes of transformed XY bounding boxes including planning allowances; utilization is a bounding-box upper bound"
	} else if meshes, err = instanceMeshes(ctx, ev.Edited, want); err != nil {
		return err
	}
	raws := make([]bandShape, len(onPlate))
	exps := make([]bandShape, len(onPlate))
	for i, in := range onPlate {
		if err := ctx.Err(); err != nil {
			return err
		}
		var raw bandShape
		if plan.BoundingBoxes {
			if !boundedXYZ(in.Bounds.Min, 1e5) || !boundedXYZ(in.Bounds.Max, 1e5) || in.Dimensions.Y/h >= maxBands-1 {
				return errFootprintTooLarge
			}
			raw = boundsShape(in.Bounds, origin, h)
		} else {
			mesh := meshes[in.BuildItem]
			var tris []tri2
			tris, err = rotatedTriangles(ctx, mesh.v, mesh.t, origin, 0)
			if err != nil {
				return err
			}
			raw, err = projectBands(ctx, tris, h)
			if err != nil {
				return err
			}
		}
		raws[i], exps[i] = raw, raw
		if e := plan.Area.ObjectAllowanceMM[strconv.Itoa(in.ObjectID)]; e > 0 {
			exps[i], err = raw.dilate(ctx, e)
			if err != nil {
				return err
			}
		}
		p, isChecked := checked[in.InstanceIdentity]
		ev.shapes = append(ev.shapes, renderShape{raw: raw, expanded: exps[i], planned: isChecked, index: len(v.Checked)})
		if !isChecked {
			continue
		}
		var rot *float64
		if in.Rotation != nil {
			rot = &in.Rotation.Z
		}
		v.Checked = append(v.Checked, ValidatedInstance{InstanceIdentity: in.InstanceIdentity, New: p.CopyOf != nil,
			PlatePosition: *in.PlatePosition, RotationZ: rot, PlateBounds: *in.PlateBounds, FootprintAreaMM2: round3(raw.area())})
	}
	add := func(kind string, ids []InstanceIdentity, d *float64) {
		violation := ArrangeViolation{kind, ids, d}
		v.Violations = append(v.Violations, violation)
		switch kind {
		case "collision":
			v.Collisions = append(v.Collisions, violation)
		case "outside_printable_area", "inside_edge_margin", "exclusion_area", "prime_tower_reserve", "build_height":
			v.OutOfArea = append(v.OutOfArea, violation)
		}
	}
	usable, err := plateGrid(ctx, ArrangeArea{UsableArea: plan.Area.UsableArea}, opts)
	if err != nil {
		return err
	}
	exclusions := make([]bandShape, len(plan.Area.Exclusions))
	for i, e := range plan.Area.Exclusions {
		r := rectShape(e, h)
		exclusions[i], err = r.dilate(ctx, *opts.EdgeMarginMM)
		if err != nil {
			return err
		}
	}
	var tower bandShape
	if t := plan.Area.PrimeTower; t != nil {
		r := rectShape(*t, h)
		tower, err = r.dilate(ctx, spacing)
		if err != nil {
			return err
		}
	}
	bed := plan.Area.PrintableArea
	var footprint, boxes float64
	minSpacing := math.Inf(1)
	limit := spacing + 20
	for i, in := range onPlate {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, ok := checked[in.InstanceIdentity]; !ok {
			continue
		}
		id := []InstanceIdentity{in.InstanceIdentity}
		b := *in.PlateBounds
		footprint += raws[i].area()
		boxes += (b.Max.X - b.Min.X) * (b.Max.Y - b.Min.Y)
		if b.Min.X < bed.MinX-layoutEpsilon || b.Min.Y < bed.MinY-layoutEpsilon || b.Max.X > bed.MaxX+layoutEpsilon || b.Max.Y > bed.MaxY+layoutEpsilon {
			add("outside_printable_area", id, nil)
		} else if !fitsWithin(&exps[i], &usable, 0, 0, -validationTolerance) {
			add("inside_edge_margin", id, nil)
		}
		if in.Bounds.Min.Z < -layoutEpsilon || (plan.Area.PrintableHeightMM != nil && in.Bounds.Max.Z > *plan.Area.PrintableHeightMM+layoutEpsilon) {
			add("build_height", id, nil)
		}
		for j := range exclusions {
			if overlaps(&exps[i], 0, 0, &exclusions[j], 0, 0) {
				add("exclusion_area", id, nil)
				break
			}
		}
		if plan.Area.PrimeTower != nil && overlaps(&exps[i], 0, 0, &tower, 0, 0) {
			add("prime_tower_reserve", id, nil)
		}
		for j, other := range onPlate {
			if _, both := checked[other.InstanceIdentity]; j == i || (both && j < i) {
				continue
			}
			pair := []InstanceIdentity{in.InstanceIdentity, other.InstanceIdentity}
			if expandedDistance(&exps[i], &exps[j]) > limit {
				continue
			}
			if overlaps(&exps[i], 0, 0, &exps[j], 0, 0) {
				zero := 0.0
				add("collision", pair, &zero)
				minSpacing = 0
				continue
			}
			d := bandDistance(&exps[i], 0, 0, &exps[j], 0, 0, limit)
			minSpacing = math.Min(minSpacing, d)
			if d < spacing-1e-3 {
				rounded := round3(d)
				add("below_min_spacing", pair, &rounded)
			}
		}
	}
	if !math.IsInf(minSpacing, 1) {
		rounded := round3(minSpacing)
		v.MinSpacingMM = &rounded
		v.MinSpacingAtLeast = minSpacing >= limit
	}
	usableArea := plan.Area.UsableArea.width() * plan.Area.UsableArea.height()
	v.FootprintUtilPct = round3(100 * footprint / usableArea)
	v.BoundingBoxUtilPct = round3(100 * boxes / usableArea)
	v.Valid = len(v.Violations) == 0 && len(v.Checked) == len(plan.Placements)
	ev.Validation = v
	return nil
}

// expandedDistance is the gap between the allowance-expanded extents, used
// as a pre-filter so brim and support allowances are never skipped.
func expandedDistance(a, b *bandShape) float64 {
	ax0, ax1, ak0, ak1, okA := a.extent()
	bx0, bx1, bk0, bk1, okB := b.extent()
	if !okA || !okB {
		return math.Inf(1)
	}
	h := a.h
	return footprintDistance(Bounds3D{XYZ{X: ax0, Y: float64(ak0) * h}, XYZ{X: ax1, Y: float64(ak1+1) * h}},
		Bounds3D{XYZ{X: bx0, Y: float64(bk0) * h}, XYZ{X: bx1, Y: float64(bk1+1) * h}})
}

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }

var palette = []color.RGBA{
	{31, 119, 180, 255}, {255, 127, 14, 255}, {44, 160, 44, 255}, {214, 39, 40, 255}, {148, 103, 189, 255},
	{140, 86, 75, 255}, {227, 119, 194, 255}, {188, 189, 34, 255}, {23, 190, 207, 255},
}

// TopViewPNG renders a scale drawing of the plate: printable area, usable
// area, reserved regions, fixed instances (grey) and planned instances with
// their allowance halo. It is a geometric footprint, not a sliced preview.
func (ev *PlanEvaluation) TopViewPNG() ([]byte, float64, error) {
	bed := ev.area.PrintableArea
	const pad = 6.0
	scale := math.Min(4, 900/math.Max(bed.width()+2*pad, bed.height()+2*pad))
	w := int(math.Ceil((bed.width() + 2*pad) * scale))
	hgt := int(math.Ceil((bed.height() + 2*pad) * scale))
	img := image.NewRGBA(image.Rect(0, 0, w, hgt))
	toPX := func(x, y float64) (int, int) {
		return int(math.Floor((x - bed.MinX + pad) * scale)), int(math.Floor((bed.MaxY + pad - y) * scale))
	}
	fill := func(r Rect, c color.RGBA) {
		x0, y1 := toPX(r.MinX, r.MinY)
		x1, y0 := toPX(r.MaxX, r.MaxY)
		for y := max(0, y0); y < min(hgt, y1); y++ {
			for x := max(0, x0); x < min(w, x1); x++ {
				img.SetRGBA(x, y, c)
			}
		}
	}
	outline := func(r Rect, c color.RGBA) {
		x0, y1 := toPX(r.MinX, r.MinY)
		x1, y0 := toPX(r.MaxX, r.MaxY)
		for x := x0; x <= x1; x++ {
			img.SetRGBA(x, y0, c)
			img.SetRGBA(x, y1, c)
		}
		for y := y0; y <= y1; y++ {
			img.SetRGBA(x0, y, c)
			img.SetRGBA(x1, y, c)
		}
	}
	fill(Rect{bed.MinX - pad, bed.MinY - pad, bed.MaxX + pad, bed.MaxY + pad}, color.RGBA{250, 250, 250, 255})
	fill(bed, color.RGBA{225, 225, 225, 255})
	fill(ev.area.UsableArea, color.RGBA{238, 245, 238, 255})
	for _, e := range ev.area.Exclusions {
		fill(e, color.RGBA{230, 120, 120, 255})
	}
	if ev.area.PrimeTower != nil {
		fill(*ev.area.PrimeTower, color.RGBA{240, 170, 80, 255})
	}
	drawBands := func(s *bandShape, c color.RGBA) {
		for i, row := range s.rows {
			y0, y1 := float64(s.k0+i)*s.h, float64(s.k0+i+1)*s.h
			for _, v := range row {
				fill(Rect{v.A, y0, v.B, y1}, c)
			}
		}
	}
	for _, s := range ev.shapes {
		if s.planned {
			c := palette[s.index%len(palette)]
			drawBands(&s.expanded, color.RGBA{uint8((int(c.R) + 3*255) / 4), uint8((int(c.G) + 3*255) / 4), uint8((int(c.B) + 3*255) / 4), 255})
		}
	}
	for _, s := range ev.shapes {
		c := color.RGBA{120, 120, 120, 255}
		if s.planned {
			c = palette[s.index%len(palette)]
		}
		drawBands(&s.raw, c)
	}
	outline(bed, color.RGBA{0, 0, 0, 255})
	outline(ev.area.UsableArea, color.RGBA{40, 140, 40, 255})
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, 0, err
	}
	return out.Bytes(), scale, nil
}
