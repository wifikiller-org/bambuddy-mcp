package analysis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"time"
)

// maxPlanPlacements is the largest number of placements one plan may hold.
const maxPlanPlacements = 512

const (
	ModeArrangeExisting = "arrange_existing"
	ModeMaximizeCopies  = "maximize_copies"
	ModeFixedCount      = "fixed_count"
	ModeDuplicate       = "duplicate"
)

// AutoArrangeRequest selects the plate, model and search space.
type AutoArrangeRequest struct {
	SourceID       int
	SourceSHA      string
	Mode           string
	PlateID        int
	Target         *InstanceIdentity
	Count          int
	MaxCount       int
	Rotations      []float64
	Strategy       string
	Options        ArrangeOptions
	PrinterProfile string
	SearchBudget   time.Duration
}

// ArrangeCandidate summarizes one evaluated arrangement.
type ArrangeCandidate struct {
	Strategy        string    `json:"strategy"`
	Count           int       `json:"count"`
	Rotations       []float64 `json:"rotations_degrees"`
	BoundingAreaMM2 float64   `json:"layout_bounding_area_mm2"`
}

// ArrangeOutcome is the search result. Optimality is always heuristic unless
// the requested count or cap is reached.
type ArrangeOutcome struct {
	Plan              ArrangePlan        `json:"-"`
	Strategy          string             `json:"strategy"`
	Requested         int                `json:"requested_count"`
	Achieved          int                `json:"achieved_count"`
	Satisfied         bool               `json:"satisfied"`
	Unplaced          []InstanceIdentity `json:"unplaced_instances"`
	Alternatives      []ArrangeCandidate `json:"alternatives"`
	Evaluated         int                `json:"candidates_evaluated"`
	AbortReason       string             `json:"abort_reason"`
	DurationMS        int64              `json:"duration_ms"`
	Optimality        string             `json:"optimality"`
	OptimalityNote    string             `json:"optimality_note"`
	AreaBoundEstimate *int               `json:"area_bound_estimate,omitempty"`
	CapReached        bool               `json:"cap_reached"`
	// RetainedInstances counts other printable instances of the template\'s
	// object that stay fixed on the plate; they are part of every total.
	RetainedInstances int                `json:"retained_instances"`
	Status            string             `json:"status"`
	PhaseMS           map[string]int64   `json:"phase_ms"`
	TranslationOnly   []InstanceIdentity `json:"translation_only_instances,omitempty"`
}

type arrangeShape struct {
	rot           float64
	base, dilated bandShape
	minX, maxX    float64
	kMin, kMax    int
}

type arrangeItem struct {
	src    ProjectInstance
	shapes []arrangeShape
}

type place struct {
	item, rot int
	x         float64
	m         int
}

type arranger struct {
	ctx     context.Context
	h       float64
	spacing float64
	area    ArrangeArea
	base    bandShape
	items   []arrangeItem
	buf     []span
}

type meshData struct {
	v []vertex
	t []triangle
}

func instanceMeshes(ctx context.Context, data []byte, items map[int]bool) (map[int]meshData, error) {
	out := map[int]meshData{}
	err := walkGeometryContext(ctx, data, func(in expandedInstance) error {
		if items[in.index+1] {
			out[in.index+1] = meshData{in.vertices, in.triangles}
		}
		return nil
	})
	return out, err
}

func rectShape(r Rect, h float64) bandShape {
	a, b := bandRange(r.MinY, r.MaxY, h)
	s := bandShape{h: h, k0: a, rows: make([][]span, b-a+1)}
	for i := range s.rows {
		s.rows[i] = []span{{r.MinX, r.MaxX}}
	}
	return s
}

// plateGrid returns the occupancy grid of the usable area: everything outside
// is blocked, and exclusion and prime tower regions are added as obstacles.
func plateGrid(ctx context.Context, area ArrangeArea, opts ArrangeOptions) (bandShape, error) {
	if err := ctx.Err(); err != nil {
		return bandShape{}, err
	}
	h := *opts.ResolutionMM
	u := area.UsableArea
	k0 := int(math.Ceil(u.MinY/h - bandTolerance))
	k1 := int(math.Floor(u.MaxY/h + bandTolerance))
	g := bandShape{h: h, k0: k0, rows: make([][]span, max(0, k1-k0)), blockedOutside: true}
	for i := range g.rows {
		g.rows[i] = []span{{math.Inf(-1), u.MinX}, {u.MaxX, math.Inf(1)}}
	}
	for _, e := range area.Exclusions {
		r := rectShape(e, h)
		d, err := r.dilate(ctx, *opts.EdgeMarginMM)
		if err != nil {
			return bandShape{}, err
		}
		g.add(&d, 0, 0)
	}
	if area.PrimeTower != nil {
		r := rectShape(*area.PrimeTower, h)
		d, err := r.dilate(ctx, *opts.MinSpacingMM)
		if err != nil {
			return bandShape{}, err
		}
		g.add(&d, 0, 0)
	}
	return g, ctx.Err()
}

func (a *arranger) shapeFor(ctx context.Context, mesh meshData, origin XYZ, rot, allowance float64) (arrangeShape, error) {
	tris, err := rotatedTriangles(ctx, mesh.v, mesh.t, origin, rot)
	if err != nil {
		return arrangeShape{}, err
	}
	raw, err := projectBands(ctx, tris, a.h)
	if err != nil {
		return arrangeShape{}, err
	}
	base, err := raw.dilate(ctx, allowance)
	if err != nil {
		return arrangeShape{}, err
	}
	dilated, err := base.dilate(ctx, a.spacing)
	if err != nil {
		return arrangeShape{}, err
	}
	s := arrangeShape{rot: rot, base: base, dilated: dilated}
	s.minX, s.maxX, s.kMin, s.kMax, _ = base.extent()
	return s, nil
}

func (a *arranger) check(i int) error {
	if i%32 == 0 {
		return a.ctx.Err()
	}
	return nil
}

// bottomLeft finds the lowest, then leftmost feasible position over the
// given rotations. start[r] holds the first band offset not yet ruled out;
// occupancy only grows, so it never decreases.
func (a *arranger) bottomLeft(occ *bandShape, item int, rots []int, start map[int]int) (place, bool, error) {
	var best place
	found := false
	for _, r := range rots {
		s := &a.items[item].shapes[r]
		lo := occ.k0 - s.base.k0
		if v, ok := start[r]; ok && v > lo {
			lo = v
		}
		hi := occ.k1() - s.base.k1()
		m := lo
		for ; m <= hi && (!found || m <= best.m); m++ {
			if err := a.check(m); err != nil {
				return best, false, err
			}
			forb, ok := forbiddenX(&s.base, occ, m, a.buf)
			a.buf = forb
			if !ok {
				continue
			}
			allowed := allowedX(forb)
			if len(allowed) == 0 || math.IsInf(allowed[0].A, 0) {
				continue
			}
			x := allowed[0].A
			if !found || m < best.m || x < best.x-1e-9 {
				best, found = place{item, r, x, m}, true
			}
			break
		}
		start[r] = m
	}
	return best, found, nil
}

func (a *arranger) put(occ *bandShape, p place) {
	s := &a.items[p.item].shapes[p.rot]
	occ.add(&s.dilated, p.x, p.m)
}

func (a *arranger) greedyTemplate(occ *bandShape, placed []place, rots []int, limit int) ([]place, error) {
	start := map[int]int{}
	for limit <= 0 || len(placed) < limit {
		p, ok, err := a.bottomLeft(occ, 0, rots, start)
		if err != nil {
			return placed, err
		}
		if !ok {
			break
		}
		placed = append(placed, p)
		a.put(occ, p)
	}
	return placed, nil
}

type motifMember struct {
	rot int
	dx  float64
	dm  int
}

func (a *arranger) compound(members []motifMember) (bandShape, bandShape) {
	base, dil := bandShape{h: a.h}, bandShape{h: a.h}
	for _, mm := range members {
		s := &a.items[0].shapes[mm.rot]
		base.add(&s.base, mm.dx, mm.dm)
		dil.add(&s.dilated, mm.dx, mm.dm)
	}
	return base, dil
}

// pairMotifs nests rotation r2 against rotation r1. Options are ranked by the
// area per motif of the row chain they form (row pitch times pair height),
// which finds interlocking ("zipper") pairs of concave shapes; the most
// compact pairs by bounding area are kept as well.
func (a *arranger) pairMotifs(r1, r2 int, keep int) ([][]motifMember, error) {
	A, B := &a.items[0].shapes[r1], &a.items[0].shapes[r2]
	K := int(math.Ceil(a.spacing/a.h)) + 1
	type option struct {
		dx                  float64
		dm                  int
		area, width, height float64
		chain               float64
	}
	var options []option
	for dm := A.kMin - B.kMax - K; dm <= A.kMax-B.kMin+K; dm++ {
		if err := a.check(dm); err != nil {
			return nil, err
		}
		forb, _ := forbiddenX(&B.base, &A.dilated, dm, a.buf)
		a.buf = forb
		for _, iv := range allowedX(forb) {
			for _, x := range [2]float64{iv.A, iv.B} {
				if math.IsInf(x, 0) {
					continue
				}
				w := math.Max(A.maxX, x+B.maxX) - math.Min(A.minX, x+B.minX)
				hgt := float64(max(A.kMax, B.kMax+dm)-min(A.kMin, B.kMin+dm)+1) * a.h
				options = append(options, option{x, dm, w * hgt, w, hgt, 0})
			}
		}
	}
	sort.SliceStable(options, func(i, j int) bool {
		if math.Abs(options[i].area-options[j].area) > 1e-6 {
			return options[i].area < options[j].area
		}
		if abs(options[i].dm) != abs(options[j].dm) {
			return abs(options[i].dm) < abs(options[j].dm)
		}
		return options[i].dx < options[j].dx
	})
	picks := append([]option(nil), options[:min(keep, len(options))]...)
	chained := make([]option, 0, len(options))
	for i, o := range options {
		if err := a.check(i); err != nil {
			return nil, err
		}
		base, dil := a.compound([]motifMember{{r1, 0, 0}, {r2, o.dx, o.dm}})
		if ux, ok := a.rowPitch(&base, &dil); ok {
			o.chain = ux * o.height
			chained = append(chained, o)
		}
	}
	sort.SliceStable(chained, func(i, j int) bool { return chained[i].chain < chained[j].chain-1e-6 })
	picks = append(picks, chained[:min(keep+1, len(chained))]...)
	var out [][]motifMember
	for _, o := range picks {
		duplicate := false
		for _, prev := range out {
			if prev[1].dm == o.dm && math.Abs(prev[1].dx-o.dx) < 1 {
				duplicate = true
			}
		}
		if !duplicate {
			out = append(out, []motifMember{{r1, 0, 0}, {r2, o.dx, o.dm}})
		}
	}
	return out, nil
}

// latticeVectors computes a row pitch ux and a row-to-row offset (vx, vm)
// for which every copy of the motif clears its neighbours.
// rowPitch returns the smallest positive shift whose multiples are all free.
// It lets concave motifs interlock within a row; the trailing free interval
// always works.
func (a *arranger) rowPitch(base, dil *bandShape) (float64, bool) {
	forb, _ := forbiddenX(base, dil, 0, a.buf)
	a.buf = forb
	allowed := allowedX(forb)
	if len(allowed) == 0 {
		return 0, false
	}
	ux := allowed[len(allowed)-1].A
	if math.IsInf(ux, 0) || ux <= 1e-6 {
		return 0, false
	}
	free := func(x float64) bool {
		for _, iv := range allowed {
			if iv.A <= x && x <= iv.B {
				return true
			}
		}
		return false
	}
	for _, iv := range allowed[:len(allowed)-1] {
		c := math.Max(iv.A, 1e-3)
		if c > iv.B || c >= ux {
			continue
		}
		ok := true
		for k := 2; ok && float64(k-1)*c < ux; k++ {
			ok = free(float64(k) * c)
		}
		if ok {
			ux = c
			break
		}
	}
	return ux, true
}

func (a *arranger) latticeVectors(base, dil *bandShape, staggered bool) (float64, float64, int, bool) {
	ux, ok := a.rowPitch(base, dil)
	if !ok {
		return 0, 0, 0, false
	}
	bMin, bMax, _, _, _ := base.extent()
	dMin, dMax, _, _, _ := dil.extent()
	n := int(math.Ceil(((bMax-bMin)+(dMax-dMin))/ux)) + 2
	if n > 400 {
		return 0, 0, 0, false
	}
	row := bandShape{h: a.h}
	for k := -n; k <= n; k++ {
		row.add(dil, float64(k)*ux, 0)
	}
	height := len(base.rows) + len(dil.rows)
	for vm := 1; vm <= height+1; vm++ {
		forb, _ := forbiddenX(base, &row, vm, a.buf)
		a.buf = forb
		allowed := allowedWithin(forb, -1e-9, ux)
		vx, ok := 0.0, false
		if staggered {
			bestDist := math.Inf(1)
			for _, iv := range allowed {
				lo, hi := math.Max(iv.A, 0), math.Min(iv.B, ux)
				if lo > hi {
					continue
				}
				c := math.Min(math.Max(ux/2, lo), hi)
				if d := math.Abs(c - ux/2); d < bestDist {
					bestDist, vx, ok = d, c, true
				}
			}
			if ok && (vx < 1e-6 || ux-vx < 1e-6) {
				ok = false
			}
		} else {
			for _, iv := range allowed {
				if iv.A <= 0 && 0 <= iv.B {
					ok = true
				}
			}
		}
		if !ok {
			continue
		}
		for j := 2; ok && (j-1)*vm <= height+1; j++ {
			ok = fitsAt(base, &row, math.Mod(float64(j)*vx, ux), j*vm)
		}
		if ok {
			return ux, vx, vm, true
		}
	}
	return 0, 0, 0, false
}

// fillLattice places motif members on lattice points over several phases.
// Every member is checked against the current occupancy, so partial motifs
// at plate edges are allowed and correctness does not depend on the lattice.
func (a *arranger) fillLattice(start *bandShape, members []motifMember, base *bandShape, ux, vx float64, vm, limit int) ([]place, bandShape, error) {
	bMinX, _, bKMin, _, _ := base.extent()
	u := a.area.UsableArea
	var best []place
	var bestOcc bandShape
	bestArea := math.Inf(1)
	for phase := range latticePhases * latticePhases {
		if err := a.ctx.Err(); err != nil {
			return best, bestOcc, err
		}
		py, px := phase/latticePhases, phase%latticePhases
		occ := start.clone()
		var placed []place
		mBase := start.k0 - bKMin + (py*vm)/latticePhases - vm
		xBase := u.MinX - bMinX + float64(px)*ux/latticePhases
	rows:
		for j := 0; mBase+j*vm+bKMin < start.k1(); j++ {
			m := mBase + j*vm
			x0 := xBase + math.Mod(float64(j)*vx, ux) - 2*ux
			for x := x0; x+bMinX <= u.MaxX; x += ux {
				for _, mm := range members {
					p := place{0, mm.rot, x + mm.dx, m + mm.dm}
					if fitsAt(&a.items[0].shapes[mm.rot].base, &occ, p.x, p.m) {
						placed = append(placed, p)
						a.put(&occ, p)
						if limit > 0 && len(placed) == limit {
							break rows
						}
					}
				}
			}
		}
		if area := a.boundingArea(placed); len(placed) > len(best) || (len(placed) == len(best) && area < bestArea-1e-6) {
			best, bestOcc, bestArea = placed, occ, area
		}
	}
	return best, bestOcc, nil
}

func (a *arranger) bounds(places []place) (float64, float64, int, int) {
	minX, maxX := math.Inf(1), math.Inf(-1)
	kMin, kMax := math.MaxInt, math.MinInt
	for _, p := range places {
		s := &a.items[p.item].shapes[p.rot]
		minX, maxX = math.Min(minX, p.x+s.minX), math.Max(maxX, p.x+s.maxX)
		kMin, kMax = min(kMin, p.m+s.kMin), max(kMax, p.m+s.kMax)
	}
	return minX, maxX, kMin, kMax
}

func (a *arranger) boundingArea(places []place) float64 {
	if len(places) == 0 {
		return 0
	}
	minX, maxX, kMin, kMax := a.bounds(places)
	return (maxX - minX) * float64(kMax-kMin+1) * a.h
}

// recenter shifts the whole layout to the centre of the usable area when the
// shifted layout still clears every fixed obstacle.
func (a *arranger) recenter(places []place) []place {
	if len(places) == 0 {
		return places
	}
	minX, maxX, kMin, kMax := a.bounds(places)
	u := a.area.UsableArea
	dx := ((u.MinX - minX) + (u.MaxX - maxX)) / 2
	dm := int(math.Round((float64(a.base.k0-kMin) + float64(a.base.k1()-1-kMax)) / 2))
	for _, shift := range []struct {
		dx float64
		dm int
	}{{dx, dm}, {dx, 0}, {0, dm}} {
		if shift.dx == 0 && shift.dm == 0 {
			continue
		}
		occ := a.base.clone()
		shifted := make([]place, len(places))
		ok := true
		for i, p := range places {
			p.x, p.m = p.x+shift.dx, p.m+shift.dm
			if !fitsAt(&a.items[p.item].shapes[p.rot].base, &occ, p.x, p.m) {
				ok = false
				break
			}
			a.put(&occ, p)
			shifted[i] = p
		}
		if ok {
			return shifted
		}
	}
	return places
}

// rowOrder sorts placements by row and then by X for a deterministic,
// plate-scanning instance order.
func (a *arranger) rowOrder(places []place) {
	sort.SliceStable(places, func(i, j int) bool {
		si, sj := &a.items[places[i].item].shapes[places[i].rot], &a.items[places[j].item].shapes[places[j].rot]
		yi := math.Round(float64(places[i].m)*a.h + float64(si.kMin+si.kMax)*a.h/2)
		yj := math.Round(float64(places[j].m)*a.h + float64(sj.kMin+sj.kMax)*a.h/2)
		if yi != yj {
			return yi < yj
		}
		return places[i].x+(si.minX+si.maxX)/2 < places[j].x+(sj.minX+sj.maxX)/2
	})
}

type candidate struct {
	strategy     string
	places       []place
	occ          bandShape
	area         float64
	keepPosition bool
}

func (a *arranger) better(c, best candidate) bool {
	if len(c.places) != len(best.places) {
		return len(c.places) > len(best.places)
	}
	return c.area < best.area-1e-6
}

func (a *arranger) rotationsOf(places []place) []float64 {
	seen := map[float64]bool{}
	var out []float64
	for _, p := range places {
		r := a.items[p.item].shapes[p.rot].rot
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	sort.Float64s(out)
	return out
}

func validRotations(in []float64) ([]float64, error) {
	if len(in) == 0 {
		return []float64{0, 90, 180, 270}, nil
	}
	if len(in) > 72 {
		return nil, fmt.Errorf("at most 72 rotations are supported")
	}
	seen := map[float64]bool{}
	var out []float64
	for _, r := range in {
		if math.IsNaN(r) || r < 0 || r >= 360 {
			return nil, fmt.Errorf("rotations must be in [0, 360) degrees")
		}
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	sort.Float64s(out)
	return out, nil
}

// RotationSteps expands a step angle into rotations from 0 below 360.
func RotationSteps(step float64) ([]float64, error) {
	if math.IsNaN(step) || step < 5 || step > 180 {
		return nil, fmt.Errorf("rotation_step_degrees must be between 5 and 180")
	}
	var out []float64
	for i := 0; float64(i)*step < 360-1e-9; i++ {
		out = append(out, math.Round(float64(i)*step*1e6)/1e6)
	}
	return out, nil
}

func strategyEnabled(selected, name string) bool { return selected == "auto" || selected == name }

type arrangeSetup struct {
	layout  InstanceLayout
	origin  XYZ
	opts    ArrangeOptions
	area    ArrangeArea
	meshes  map[int]meshData
	onPlate []ProjectInstance
}

func prepareArrange(ctx context.Context, data []byte, archive *ProjectArchive, plateID int, template *InstanceIdentity, rawOpts ArrangeOptions, printerProfile string, allowSequentialPreview bool) (*arrangeSetup, *ProjectInstance, error) {
	opts, err := rawOpts.Normalize()
	if err != nil {
		return nil, nil, err
	}
	if archive.Sliced {
		return nil, nil, fmt.Errorf("use an unsliced project; create one with create_editable_project")
	}
	layout, err := inspectProjectInstances(ctx, data, archive)
	if err != nil {
		return nil, nil, err
	}
	var src *ProjectInstance
	if template != nil {
		for i := range layout.Instances {
			if layout.Instances[i].InstanceIdentity == *template {
				src = &layout.Instances[i]
			}
		}
		if src == nil {
			return nil, nil, fmt.Errorf("unknown object %d instance %d", template.ObjectID, template.InstanceID)
		}
		if src.PlateID == nil || src.PlatePosition == nil {
			return nil, nil, fmt.Errorf("the template needs an unambiguous plate assignment")
		}
		_, _, shear, err := src.LinearProperties()
		if err != nil {
			return nil, nil, fmt.Errorf("template transform: %w", err)
		}
		if shear {
			return nil, nil, fmt.Errorf("the template has an unsupported sheared transform")
		}
	}
	origin, ok := plateOriginOf(layout, plateID)
	if !ok {
		return nil, nil, fmt.Errorf("plate %d is unknown or has no established plate coordinates", plateID)
	}
	if locked, _ := plateLocked(layout, plateID); locked {
		return nil, nil, fmt.Errorf("plate %d is locked", plateID)
	}
	setup := &arrangeSetup{layout: layout, origin: origin, opts: opts}
	objects := map[int]bool{}
	if src != nil {
		objects[src.ObjectID] = true
	}
	for _, in := range layout.Instances {
		if in.PlateID != nil && *in.PlateID == plateID {
			setup.onPlate = append(setup.onPlate, in)
			objects[in.ObjectID] = true
		}
	}
	var ids []int
	for id := range objects {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	if setup.area, err = resolveArrangeArea(archive, opts, printerProfile, plateID, ids, allowSequentialPreview); err != nil {
		return nil, nil, err
	}
	return setup, src, ctx.Err()
}

func (s *arrangeSetup) loadMeshes(ctx context.Context, data []byte, template *ProjectInstance) error {
	want := map[int]bool{}
	for _, in := range s.onPlate {
		want[in.BuildItem] = true
	}
	if template != nil {
		want[template.BuildItem] = true
	}
	var err error
	s.meshes, err = instanceMeshes(ctx, data, want)
	return err
}

func (s *arrangeSetup) arranger(ctx context.Context) (*arranger, error) {
	grid, err := plateGrid(ctx, s.area, s.opts)
	if err != nil {
		return nil, err
	}
	return &arranger{ctx: ctx, h: *s.opts.ResolutionMM, spacing: *s.opts.MinSpacingMM, area: s.area, base: grid}, nil
}

func (s *arrangeSetup) allowance(objectID int) float64 {
	return s.area.ObjectAllowanceMM[strconv.Itoa(objectID)]
}

// addObstacle adds a fixed instance in plate coordinates.
func (s *arrangeSetup) addObstacle(ctx context.Context, a *arranger, in ProjectInstance) error {
	shape, err := a.shapeFor(ctx, s.meshes[in.BuildItem], s.origin, 0, s.allowance(in.ObjectID))
	if err != nil {
		return err
	}
	a.base.add(&shape.dilated, 0, 0)
	return nil
}

func (s *arrangeSetup) item(ctx context.Context, a *arranger, in ProjectInstance, rotations []float64) (arrangeItem, error) {
	item := arrangeItem{src: in}
	for _, r := range rotations {
		shape, err := a.shapeFor(ctx, s.meshes[in.BuildItem], in.Position, r, s.allowance(in.ObjectID))
		if err != nil {
			return item, err
		}
		item.shapes = append(item.shapes, shape)
	}
	return item, nil
}

func (s *arrangeSetup) planned(a *arranger, p place, id InstanceIdentity, copyOf *InstanceIdentity) PlannedInstance {
	src := a.items[p.item].src
	y := float64(p.m) * a.h
	rot := a.items[p.item].shapes[p.rot].rot
	z := src.Position.Z - s.origin.Z
	return PlannedInstance{InstanceIdentity: id, CopyOf: copyOf, PlateID: 0, PositionMM: XYZ{p.x, y, z}, RotationZ: rot,
		Transform: placedTransform(src, s.origin, p.x, y, rot)}
}

func boundsShape(b Bounds3D, origin XYZ, h float64) bandShape {
	return rectShape(Rect{b.Min.X - origin.X, b.Min.Y - origin.Y, b.Max.X - origin.X, b.Max.Y - origin.Y}, h)
}

// boxArrangement tries translation-only packing before loading contour meshes.
// The same band clearance rules are applied to supersets of the true contours.
func (s *arrangeSetup) boxArrangement(ctx context.Context, arranged []ProjectInstance) (*arranger, candidate, error) {
	a, err := s.arranger(ctx)
	if err != nil {
		return nil, candidate{}, err
	}
	for _, in := range s.onPlate {
		if err := ctx.Err(); err != nil {
			return a, candidate{}, err
		}
		origin := s.origin
		if in.Printable {
			origin = in.Position
		}
		// Reject oversized bounds before allocating bands. The contour path
		// applies its own footprint limits.
		if !boundedXYZ(in.Bounds.Min, 1e5) || !boundedXYZ(in.Bounds.Max, 1e5) ||
			in.Dimensions.Y/a.h >= maxBands-1 {
			return a, candidate{}, nil
		}
		raw := boundsShape(in.Bounds, origin, a.h)
		base, err := raw.dilate(ctx, s.allowance(in.ObjectID))
		if err != nil {
			return a, candidate{}, err
		}
		dilated, err := base.dilate(ctx, a.spacing)
		if err != nil {
			return a, candidate{}, err
		}
		if !in.Printable {
			a.base.add(&dilated, 0, 0)
			continue
		}
		shape := arrangeShape{base: base, dilated: dilated}
		shape.minX, shape.maxX, shape.kMin, shape.kMax, _ = base.extent()
		a.items = append(a.items, arrangeItem{src: in, shapes: []arrangeShape{shape}})
	}
	if len(arranged) > 1 {
		occ := a.base.clone()
		current := candidate{strategy: "keep_existing", keepPosition: true}
		for i, in := range arranged {
			if err := ctx.Err(); err != nil {
				return a, current, err
			}
			raw := boundsShape(in.Bounds, s.origin, a.h)
			expanded, err := raw.dilate(ctx, s.allowance(in.ObjectID))
			if err != nil {
				return a, current, err
			}
			if !fitsAt(&expanded, &occ, 0, 0) {
				break
			}
			dilated, err := expanded.dilate(ctx, a.spacing)
			if err != nil {
				return a, current, err
			}
			occ.add(&dilated, 0, 0)
			current.places = append(current.places, place{item: i})
		}
		if len(current.places) == len(arranged) {
			return a, current, nil
		}
	}
	var best candidate
	err = a.arrangeExisting(func(c candidate) {
		c.area = a.boundingArea(c.places)
		if len(best.places) == 0 || a.better(c, best) {
			best = c
		}
	}, len(arranged))
	return a, best, err
}

// PlanAutoArrange searches arrangements within the context deadline.
func PlanAutoArrange(parent context.Context, data []byte, archive *ProjectArchive, req AutoArrangeRequest) (out ArrangeOutcome, retErr error) {
	began := time.Now()
	out = ArrangeOutcome{AbortReason: "completed", Optimality: "heuristic", Unplaced: []InstanceIdentity{}, Alternatives: []ArrangeCandidate{}, PhaseMS: map[string]int64{}}
	ctx := parent
	if req.SearchBudget > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(parent, req.SearchBudget)
		defer cancel()
	}
	defer func() {
		out.DurationMS = time.Since(began).Milliseconds()
		if parent.Err() != nil && req.SearchBudget > 0 {
			retErr = fmt.Errorf("arrangement request ended: %w", parent.Err())
		} else if req.SearchBudget > 0 && ctx.Err() == context.DeadlineExceeded && (retErr == nil || errors.Is(retErr, context.DeadlineExceeded)) {
			out.AbortReason = "time_limit"
			if len(out.Plan.Placements) == 0 {
				retErr = nil
				out.Status = "time_budget_exceeded"
			}
		}
	}()
	rotations, err := validRotations(req.Rotations)
	if err != nil {
		return out, err
	}
	if req.Strategy == "" {
		req.Strategy = "auto"
	}
	switch req.Strategy {
	case "auto", "grid", "staggered", "alternating", "greedy_nesting":
	default:
		return out, fmt.Errorf("strategy must be auto, grid, staggered, alternating or greedy_nesting")
	}
	switch req.Mode {
	case ModeArrangeExisting:
		if req.Strategy != "auto" && req.Strategy != "greedy_nesting" {
			return out, fmt.Errorf("arrange_existing uses greedy_nesting")
		}
		if req.Count != 0 || req.MaxCount != 0 {
			return out, fmt.Errorf("count and max_count apply to fixed_count and maximize_copies")
		}
	case ModeMaximizeCopies, ModeFixedCount:
		if req.Target == nil {
			return out, fmt.Errorf("%s requires object_id and instance_id", req.Mode)
		}
		if req.Mode == ModeFixedCount && (req.Count < 1 || req.Count > 500 || req.MaxCount != 0) {
			return out, fmt.Errorf("fixed_count requires count between 1 and 500 and no max_count")
		}
		if req.Mode == ModeMaximizeCopies && (req.Count != 0 || req.MaxCount < 0 || req.MaxCount > 500) {
			return out, fmt.Errorf("maximize_copies takes an optional max_count between 1 and 500 and no count")
		}
	default:
		return out, fmt.Errorf("mode must be arrange_existing, maximize_copies or fixed_count")
	}
	plateID := req.PlateID
	if req.Mode == ModeArrangeExisting && req.Target != nil {
		return out, fmt.Errorf("arrange_existing arranges every printable instance on the plate; omit object_id and instance_id")
	}
	setup, src, err := prepareArrange(ctx, data, archive, plateID, req.Target, req.Options, req.PrinterProfile, true)
	out.PhaseMS["preparation"] = time.Since(began).Milliseconds()
	if err != nil {
		return out, err
	}
	if src != nil && *src.PlateID != plateID {
		return out, fmt.Errorf("the template instance is on plate %d, not plate %d", *src.PlateID, plateID)
	}
	var a *arranger
	plan := ArrangePlan{Format: ArrangePlanFormat, SourceID: req.SourceID, SourceSHA256: req.SourceSHA, Mode: req.Mode, PlateID: plateID,
		Template: req.Target, PrinterProfile: req.PrinterProfile, Options: setup.opts, Area: setup.area, Placements: []PlannedInstance{}}
	out.Plan = plan
	var arranged []ProjectInstance
	var obstacles []ProjectInstance
	for _, in := range setup.onPlate {
		isTemplate := src != nil && in.InstanceIdentity == src.InstanceIdentity
		if req.Mode == ModeArrangeExisting && in.Printable {
			_, _, shear, err := in.LinearProperties()
			if err != nil {
				return out, fmt.Errorf("instance %d/%d: %w", in.ObjectID, in.InstanceID, err)
			}
			if shear {
				if !slices.Contains(rotations, 0) {
					return out, fmt.Errorf("instance %d/%d supports only translation; include rotation 0", in.ObjectID, in.InstanceID)
				}
				out.TranslationOnly = append(out.TranslationOnly, in.InstanceIdentity)
			}
			arranged = append(arranged, in)
			continue
		}
		if !isTemplate {
			if src != nil && in.ObjectID == src.ObjectID && in.Printable {
				out.RetainedInstances++
			}
			obstacles = append(obstacles, in)
		}
	}
	allRots := make([]int, len(rotations))
	for i := range allRots {
		allRots[i] = i
	}
	var best candidate
	var evaluated []candidate
	consider := func(c candidate) {
		c.area = a.boundingArea(c.places)
		evaluated = append(evaluated, c)
		if len(evaluated) == 1 || a.better(c, best) {
			best = c
		}
	}
	abort := func(err error) error {
		switch {
		case err == nil:
			return nil
		case err == context.DeadlineExceeded:
			out.AbortReason = "time_limit"
		case err == context.Canceled:
			out.AbortReason = "cancelled"
		default:
			return err
		}
		return nil
	}
	budget := 0
	if req.Mode == ModeArrangeExisting {
		if len(arranged) == 0 || len(arranged) > maxPlanPlacements {
			return out, fmt.Errorf("plate %d needs 1 to %d printable instances to arrange", plateID, maxPlanPlacements)
		}
		out.Requested = len(arranged)
		for _, in := range arranged {
			out.Unplaced = append(out.Unplaced, in.InstanceIdentity)
		}
	}
	if req.Mode == ModeArrangeExisting && req.Strategy == "auto" && slices.Contains(rotations, 0) {
		start := time.Now()
		boxes, c, boxErr := setup.boxArrangement(ctx, arranged)
		out.PhaseMS["bounding_box_search"] = time.Since(start).Milliseconds()
		if len(c.places) == len(arranged) || (len(c.places) > 0 && errors.Is(boxErr, context.DeadlineExceeded)) {
			a = boxes
			plan.BoundingBoxes = true
			c.strategy = "bounding_box_" + c.strategy
			consider(c)
			err = boxErr
		} else if boxErr != nil {
			return out, boxErr
		}
	}
	if !plan.BoundingBoxes {
		a, err = setup.arranger(ctx)
		if err != nil {
			return out, err
		}
		start := time.Now()
		if err := setup.loadMeshes(ctx, data, src); err != nil {
			return out, err
		}
		out.PhaseMS["mesh_loading"] = time.Since(start).Milliseconds()
		for _, in := range obstacles {
			if err := setup.addObstacle(ctx, a, in); err != nil {
				return out, err
			}
		}
	}
	start := time.Now()
	if plan.BoundingBoxes {
		// The ready conservative layout needs no contour search.
	} else if req.Mode == ModeArrangeExisting {
		for _, in := range arranged {
			rots := rotations
			_, _, shear, _ := in.LinearProperties()
			if shear {
				rots = []float64{0}
			}
			item, err := setup.item(ctx, a, in, rots)
			if err != nil {
				return out, err
			}
			a.items = append(a.items, item)
		}
		out.PhaseMS["contours"] = time.Since(start).Milliseconds()
		start = time.Now()
		err = a.arrangeExisting(consider, 0)
	} else {
		item, err2 := setup.item(ctx, a, *src, rotations)
		if err2 != nil {
			return out, err2
		}
		a.items = []arrangeItem{item}
		// Totals include retained instances; the budget counts placements.
		total := req.MaxCount
		if req.Mode == ModeFixedCount {
			total = req.Count
		}
		budget = maxPlanPlacements
		if total > 0 {
			budget = total - out.RetainedInstances
			if budget < 1 {
				return out, fmt.Errorf("the requested total %d does not exceed the %d instances of object %d that stay on plate %d", total, out.RetainedInstances, src.ObjectID, plateID)
			}
			budget = min(budget, maxPlanPlacements)
		}
		out.PhaseMS["contours"] = time.Since(start).Milliseconds()
		start = time.Now()
		err = a.searchTemplate(req.Strategy, allRots, budget, consider)
	}
	if !plan.BoundingBoxes {
		out.PhaseMS["contour_search"] = time.Since(start).Milliseconds()
	}
	if err = abort(err); err != nil {
		return out, err
	}
	out.Evaluated = len(evaluated)
	if len(evaluated) == 0 || len(best.places) == 0 {
		if req.SearchBudget > 0 {
			out.Status = "no_feasible_layout"
			return out, nil
		}
		if out.AbortReason != "completed" {
			return out, fmt.Errorf("no arrangement found before %s; increase max_duration_seconds or resolution_mm", out.AbortReason)
		}
		return out, fmt.Errorf("the selected model does not fit on the usable plate area with the requested allowances")
	}
	out.Strategy = best.strategy
	places := best.places
	if !best.keepPosition && ctx.Err() == nil {
		places = a.recenter(places)
	}
	if !best.keepPosition {
		a.rowOrder(places)
	}
	if req.Mode == ModeArrangeExisting {
		out.Unplaced = out.Unplaced[:0]
		placed := map[int]bool{}
		for _, p := range places {
			id := a.items[p.item].src.InstanceIdentity
			pi := setup.planned(a, p, id, nil)
			pi.PlateID = plateID
			if best.keepPosition {
				src := a.items[p.item].src
				pi.PositionMM, pi.Transform = *src.PlatePosition, src.Transform
			}
			plan.Placements = append(plan.Placements, pi)
			placed[p.item] = true
		}
		for i, item := range a.items {
			if !placed[i] {
				out.Unplaced = append(out.Unplaced, item.src.InstanceIdentity)
			}
		}
		out.Requested, out.Achieved = len(a.items), len(places)
		plan.RequestedCount = len(a.items)
	} else {
		next := 0
		for _, in := range setup.layout.Instances {
			if in.ObjectID == src.ObjectID {
				next++
			}
		}
		for i, p := range places {
			id, copyOf := src.InstanceIdentity, (*InstanceIdentity)(nil)
			if i > 0 {
				id = InstanceIdentity{src.ObjectID, next}
				copyOf = &InstanceIdentity{src.ObjectID, src.InstanceID}
				next++
			}
			pi := setup.planned(a, p, id, copyOf)
			pi.PlateID = plateID
			plan.Placements = append(plan.Placements, pi)
		}
		out.Achieved = len(places) + out.RetainedInstances
		out.Requested = req.Count
		plan.RequestedCount = budget
		if req.Mode == ModeMaximizeCopies {
			out.Requested = out.Achieved
			plan.RequestedCount = len(places)
		}
		if footprint := a.items[0].shapes[0].base.area(); footprint > 0 {
			bound := int(a.area.UsableArea.width() * a.area.UsableArea.height() / footprint)
			out.AreaBoundEstimate = &bound
		}
	}
	out.Satisfied = len(plan.Placements) == plan.RequestedCount
	out.Status = "complete"
	if !out.Satisfied {
		out.Status = "partial"
	} else if plan.BoundingBoxes {
		out.Status = "complete_with_fallback"
	}
	out.CapReached = req.Mode != ModeArrangeExisting && len(places) == budget
	switch {
	case out.CapReached && req.Mode == ModeMaximizeCopies && req.MaxCount == 0:
		out.Optimality = "placement_limit_reached"
		out.OptimalityNote = fmt.Sprintf("the plan limit of %d placements was reached; more copies may fit", maxPlanPlacements)
	case out.CapReached:
		out.Optimality = "requested_count_reached"
		out.OptimalityNote = "the requested count or cap is placed; a larger count was not searched"
	case req.Mode == ModeArrangeExisting && out.Satisfied:
		out.Optimality = "all_instances_placed"
		out.OptimalityNote = "every printable instance is placed; compactness is heuristic"
	default:
		out.OptimalityNote = "heuristic maximum found by the evaluated strategies; no global optimum is proven"
	}
	sort.SliceStable(evaluated, func(i, j int) bool { return a.better(evaluated[i], evaluated[j]) })
	for _, c := range evaluated {
		if c.strategy == best.strategy || len(out.Alternatives) == 4 || len(c.places) < len(best.places)-2 {
			continue
		}
		dup := false
		for _, alt := range out.Alternatives {
			dup = dup || alt.Strategy == c.strategy
		}
		if !dup {
			out.Alternatives = append(out.Alternatives, ArrangeCandidate{c.strategy, len(c.places), a.rotationsOf(c.places), math.Round(c.area)})
		}
	}
	out.Plan = plan
	return out, nil
}

func (a *arranger) arrangeExisting(consider func(candidate), stopAt int) error {
	orders := map[string][]int{}
	n := len(a.items)
	byArea, byDim, byID := make([]int, n), make([]int, n), make([]int, n)
	for i := range n {
		byArea[i], byDim[i], byID[i] = i, i, i
	}
	sort.SliceStable(byArea, func(i, j int) bool {
		return a.items[byArea[i]].shapes[0].base.area() > a.items[byArea[j]].shapes[0].base.area()
	})
	dim := func(i int) float64 {
		s := &a.items[i].shapes[0]
		return math.Max(s.maxX-s.minX, float64(s.kMax-s.kMin+1)*a.h)
	}
	sort.SliceStable(byDim, func(i, j int) bool { return dim(byDim[i]) > dim(byDim[j]) })
	orders["greedy_nesting_by_area"], orders["greedy_nesting_by_size"], orders["greedy_nesting_by_identity"] = byArea, byDim, byID
	for _, name := range []string{"greedy_nesting_by_area", "greedy_nesting_by_size", "greedy_nesting_by_identity"} {
		occ := a.base.clone()
		var placed []place
		for _, item := range orders[name] {
			if err := a.ctx.Err(); err != nil {
				consider(candidate{strategy: name, places: placed, occ: occ})
				return err
			}
			rots := make([]int, len(a.items[item].shapes))
			for i := range rots {
				rots[i] = i
			}
			p, ok, err := a.bottomLeft(&occ, item, rots, map[int]int{})
			if err != nil {
				consider(candidate{strategy: name, places: placed, occ: occ})
				return err
			}
			if ok {
				placed = append(placed, p)
				a.put(&occ, p)
			}
		}
		consider(candidate{strategy: name, places: placed, occ: occ})
		if stopAt > 0 && len(placed) == stopAt {
			return nil
		}
	}
	return nil
}

func (a *arranger) searchTemplate(strategy string, rots []int, limit int, consider func(candidate)) error {
	var lattices []candidate
	keep := func(name string, places []place, occ bandShape) {
		c := candidate{strategy: name, places: places, occ: occ}
		consider(c)
		lattices = append(lattices, c)
	}
	rotIndex := map[float64]int{}
	for _, r := range rots {
		rotIndex[a.items[0].shapes[r].rot] = r
	}
	label := func(kind string, r float64) string { return fmt.Sprintf("%s_%g", kind, r) }
	for _, r := range rots {
		rot := a.items[0].shapes[r].rot
		single := []motifMember{{r, 0, 0}}
		base, dil := a.compound(single)
		for _, kind := range []string{"grid", "staggered"} {
			if !strategyEnabled(strategy, kind) {
				continue
			}
			ux, vx, vm, ok := a.latticeVectors(&base, &dil, kind == "staggered")
			if !ok {
				continue
			}
			places, occ, err := a.fillLattice(&a.base, single, &base, ux, vx, vm, limit)
			if len(places) > 0 {
				keep(label(kind, rot), places, occ)
			}
			if err != nil {
				return err
			}
		}
		if r2, ok := rotIndex[math.Mod(rot+180, 360)]; ok && strategyEnabled(strategy, "alternating") {
			motifs, err := a.pairMotifs(r, r2, 2)
			if err != nil {
				return err
			}
			for i, motif := range motifs {
				base, dil := a.compound(motif)
				for _, staggered := range []bool{false, true} {
					ux, vx, vm, ok := a.latticeVectors(&base, &dil, staggered)
					if !ok {
						continue
					}
					places, occ, err := a.fillLattice(&a.base, motif, &base, ux, vx, vm, limit)
					name := fmt.Sprintf("alternating_%g_%g_pair%d", rot, math.Mod(rot+180, 360), i+1)
					if staggered {
						name += "_staggered"
					}
					if len(places) > 0 {
						keep(name, places, occ)
					}
					if err != nil {
						return err
					}
				}
			}
		}
	}
	if strategyEnabled(strategy, "greedy_nesting") {
		occ := a.base.clone()
		places, err := a.greedyTemplate(&occ, nil, rots, limit)
		if len(places) > 0 {
			consider(candidate{strategy: "greedy_nesting", places: places, occ: occ})
		}
		if err != nil {
			return err
		}
	}
	if strategy != "auto" || (limit > 0 && len(lattices) > 0 && len(lattices[0].places) >= limit) {
		return nil
	}
	// Top up the three best lattice layouts with bottom-left nesting in all
	// rotations, filling edge gaps the lattice leaves.
	sort.SliceStable(lattices, func(i, j int) bool { return a.better(lattices[i], lattices[j]) })
	for i := 0; i < len(lattices) && i < 3; i++ {
		occ := lattices[i].occ.clone()
		places := append([]place(nil), lattices[i].places...)
		places, err := a.greedyTemplate(&occ, places, rots, limit)
		if len(places) > len(lattices[i].places) {
			consider(candidate{strategy: lattices[i].strategy + "+greedy_nesting", places: places, occ: occ})
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// latticePhases is the number of origin offsets tried per lattice axis.
const latticePhases = 8

// VerifyArrangePlan checks a client-supplied auto-arrange plan against a
// fresh derivation from the source: options, resolved area, identities and
// the consistency of positions, rotations and transforms.
func VerifyArrangePlan(ctx context.Context, data []byte, archive *ProjectArchive, plan ArrangePlan) error {
	switch plan.Mode {
	case ModeArrangeExisting, ModeMaximizeCopies, ModeFixedCount:
	default:
		return fmt.Errorf("unsupported plan mode %q", plan.Mode)
	}
	if plan.Format != ArrangePlanFormat || len(plan.Placements) == 0 || len(plan.Placements) != plan.RequestedCount {
		return fmt.Errorf("plan is incomplete or not writable")
	}
	if (plan.Mode == ModeArrangeExisting) != (plan.Template == nil) {
		return fmt.Errorf("plan template does not match its mode")
	}
	if plan.BoundingBoxes && plan.Mode != ModeArrangeExisting {
		return fmt.Errorf("bounding-box validation is only supported for arrange_existing")
	}
	setup, _, err := prepareArrange(ctx, data, archive, plan.PlateID, plan.Template, plan.Options, plan.PrinterProfile, true)
	if err != nil {
		return err
	}
	want, _ := json.Marshal(struct {
		O ArrangeOptions
		A ArrangeArea
	}{setup.opts, setup.area})
	got, _ := json.Marshal(struct {
		O ArrangeOptions
		A ArrangeArea
	}{plan.Options, plan.Area})
	if string(want) != string(got) {
		return fmt.Errorf("plan options or plate area differ from the current source settings; preview again")
	}
	byID := map[InstanceIdentity]ProjectInstance{}
	for _, in := range setup.layout.Instances {
		byID[in.InstanceIdentity] = in
	}
	arranged := 0
	for _, in := range setup.onPlate {
		if in.Printable {
			arranged++
		}
	}
	for i, p := range plan.Placements {
		source := p.InstanceIdentity
		if p.CopyOf != nil {
			source = *p.CopyOf
		}
		switch {
		case plan.Mode == ModeArrangeExisting && p.CopyOf != nil,
			plan.Mode != ModeArrangeExisting && i == 0 && (p.CopyOf != nil || p.InstanceIdentity != *plan.Template),
			plan.Mode != ModeArrangeExisting && i > 0 && (p.CopyOf == nil || *p.CopyOf != *plan.Template):
			return fmt.Errorf("plan identities do not match the %s mode", plan.Mode)
		}
		in, ok := byID[source]
		if !ok {
			return fmt.Errorf("unknown plan source instance %d/%d", source.ObjectID, source.InstanceID)
		}
		if plan.Mode == ModeArrangeExisting && (!in.Printable || in.PlateID == nil || *in.PlateID != plan.PlateID) {
			return fmt.Errorf("instance %d/%d is not printable on the selected plate", p.ObjectID, p.InstanceID)
		}
		if plan.BoundingBoxes && p.RotationZ != 0 {
			return fmt.Errorf("bounding-box plans only allow translation")
		}
		unchanged := in.PlatePosition != nil && *in.PlatePosition == p.PositionMM && p.RotationZ == 0 && in.Transform == p.Transform
		if p.PositionMM.Z != in.Position.Z-setup.origin.Z || (!unchanged && placedTransform(in, setup.origin, p.PositionMM.X, p.PositionMM.Y, p.RotationZ) != p.Transform) {
			return fmt.Errorf("plan position, rotation and transform of %d/%d are inconsistent", p.ObjectID, p.InstanceID)
		}
	}
	if plan.Mode == ModeArrangeExisting && len(plan.Placements) != arranged {
		return fmt.Errorf("arrange_existing plans must place all %d printable instances of the plate", arranged)
	}
	return nil
}
