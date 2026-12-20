package analysis

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

func box(name string, w, d float64) testfixtures.ArrangeObject {
	return testfixtures.ArrangeObject{Name: name, Parts: []testfixtures.Prism{testfixtures.Box(-w/2, -d/2, w/2, d/2, 10)}}
}

func disc(r float64) testfixtures.ArrangeObject {
	return testfixtures.ArrangeObject{Name: "disc", Parts: []testfixtures.Prism{testfixtures.Disc(0, 0, r, 72, 5)}}
}

func quickArrange(t *testing.T, objects []testfixtures.ArrangeObject, instances []testfixtures.ArrangeInstance, settings map[string]string, req AutoArrangeRequest) (ArrangeOutcome, *PlanEvaluation) {
	t.Helper()
	data, p := arrangeFixture(t, objects, instances, 1, settings)
	if req.PlateID == 0 {
		req.PlateID = 1
	}
	if req.Options.ResolutionMM == nil {
		half := 0.5
		req.Options.ResolutionMM = &half
	}
	return runArrange(t, data, p, req)
}

var first = &InstanceIdentity{ObjectID: 2}

func TestRectangularAndRoundCapacity(t *testing.T) {
	rect, _ := quickArrange(t, []testfixtures.ArrangeObject{box("rect", 40, 30)}, []testfixtures.ArrangeInstance{{X: 100, Y: 100, Plate: 1}}, nil,
		AutoArrangeRequest{Mode: ModeMaximizeCopies, Target: first, Strategy: "grid", Rotations: []float64{0}})
	if rect.Achieved != 35 {
		t.Fatalf("40x30 grid placed %d, want 5x7=35", rect.Achieved)
	}
	grid, _ := quickArrange(t, []testfixtures.ArrangeObject{disc(20)}, []testfixtures.ArrangeInstance{{X: 100, Y: 100, Plate: 1}}, nil,
		AutoArrangeRequest{Mode: ModeMaximizeCopies, Target: first, Strategy: "grid", Rotations: []float64{0}})
	staggered, ev := quickArrange(t, []testfixtures.ArrangeObject{disc(20)}, []testfixtures.ArrangeInstance{{X: 100, Y: 100, Plate: 1}}, nil,
		AutoArrangeRequest{Mode: ModeMaximizeCopies, Target: first, Strategy: "staggered", Rotations: []float64{0}})
	if grid.Achieved != 25 || staggered.Achieved < 28 {
		t.Fatalf("discs: grid %d (want 25), staggered %d (want hexagonal packing >= 28)", grid.Achieved, staggered.Achieved)
	}
	if ev.Validation.BoundingBoxUtilPct <= ev.Validation.FootprintUtilPct {
		t.Fatalf("round footprints should use less area than their boxes: %+v", ev.Validation)
	}
}

func TestPlateSizeExclusionBrimAndPrimeTower(t *testing.T) {
	objects := []testfixtures.ArrangeObject{box("rect", 40, 30)}
	at := []testfixtures.ArrangeInstance{{X: 90, Y: 90, Plate: 1}}
	req := AutoArrangeRequest{Mode: ModeMaximizeCopies, Target: first}
	base, _ := quickArrange(t, objects, at, nil, req)
	mini, _ := quickArrange(t, objects, at, map[string]string{"printable_area": `["0x0","180x0","180x180","0x180"]`}, req)
	excluded, evEx := quickArrange(t, objects, at, map[string]string{"bed_exclude_area": `["0x0","100x0","100x100","0x100"]`}, req)
	brimReq := req
	brimReq.Options = ArrangeOptions{Brim: "explicit", BrimMM: ptr(5.0)}
	brim, _ := quickArrange(t, objects, at, nil, brimReq)
	tower, evTower := quickArrange(t, objects, at, map[string]string{"filament_colour": `["#FF0000","#00FF00"]`}, req)
	t.Logf("base %d, 180 mm bed %d, exclusion %d, brim %d, tower %d", base.Achieved, mini.Achieved, excluded.Achieved, brim.Achieved, tower.Achieved)
	if !(mini.Achieved < base.Achieved && excluded.Achieved < base.Achieved && brim.Achieved < base.Achieved && tower.Achieved < base.Achieved) {
		t.Fatal("plate size, exclusion, brim and prime tower must each reduce capacity")
	}
	for _, in := range evEx.Validation.Checked {
		if in.PlateBounds.Min.X < 100 && in.PlateBounds.Min.Y < 100 {
			t.Fatalf("instance %+v inside the exclusion area", in)
		}
	}
	reserve := *evTower.area.PrimeTower
	if reserve != (Rect{162, 197, 203, 238}) {
		t.Fatalf("prime tower reserve %+v", reserve)
	}
	for _, in := range evTower.Validation.Checked {
		b := in.PlateBounds
		if b.Max.X > reserve.MinX && b.Min.X < reserve.MaxX && b.Max.Y > reserve.MinY && b.Min.Y < reserve.MaxY {
			t.Fatalf("instance %+v overlaps the prime tower reserve", in)
		}
	}
}

func ptr(v float64) *float64 { return &v }

func TestRotationStepsAndExistingArrangement(t *testing.T) {
	steps, err := RotationSteps(15)
	if err != nil || len(steps) != 24 || steps[23] != 345 {
		t.Fatalf("steps %v %v", steps, err)
	}
	out, ev := quickArrange(t, []testfixtures.ArrangeObject{box("bar", 120, 20)}, []testfixtures.ArrangeInstance{{X: 120, Y: 120, Plate: 1}}, nil,
		AutoArrangeRequest{Mode: ModeFixedCount, Count: 3, Target: first, Rotations: []float64{0, 15, 30, 45, 60, 75, 90}, Strategy: "greedy_nesting"})
	if !out.Satisfied || !ev.Validation.Valid {
		t.Fatalf("%+v", out)
	}
	for _, p := range out.Plan.Placements {
		if math.Mod(p.RotationZ, 15) != 0 {
			t.Fatalf("rotation %v", p.RotationZ)
		}
	}
	// Three different overlapping objects are spread out without collisions.
	objects := []testfixtures.ArrangeObject{box("a", 80, 60), portaTag(), disc(30)}
	at := []testfixtures.ArrangeInstance{{Object: 0, X: 128, Y: 128, Plate: 1}, {Object: 1, X: 130, Y: 120, Plate: 1}, {Object: 2, X: 125, Y: 125, Plate: 1}}
	existing, ev := quickArrange(t, objects, at, nil, AutoArrangeRequest{Mode: ModeArrangeExisting})
	if !existing.Satisfied || len(existing.Plan.Placements) != 3 || existing.Optimality != "all_instances_placed" || existing.Plan.NewCopies() != 0 || len(ev.Validation.Checked) != 3 {
		t.Fatalf("arrange_existing: %+v", existing)
	}
}

func TestFixedCountBeyondCapacity(t *testing.T) {
	out, err := PlanAutoArrange(context.Background(), mustFixture(t, []testfixtures.ArrangeObject{box("big", 100, 100)}), mustArchive(t, []testfixtures.ArrangeObject{box("big", 100, 100)}),
		AutoArrangeRequest{Mode: ModeFixedCount, Count: 9, PlateID: 1, Target: first})
	if err != nil || out.Satisfied || out.Achieved != 4 || out.Plan.RequestedCount != 9 {
		t.Fatalf("%+v %v", out, err)
	}
	huge := []testfixtures.ArrangeObject{box("huge", 250, 100)}
	if _, err := PlanAutoArrange(context.Background(), mustFixture(t, huge), mustArchive(t, huge), AutoArrangeRequest{Mode: ModeMaximizeCopies, PlateID: 1, Target: first}); err == nil || !strings.Contains(err.Error(), "does not fit") {
		t.Fatalf("oversized model: %v", err)
	}
}

func mustFixture(t *testing.T, objects []testfixtures.ArrangeObject) []byte {
	data, _ := arrangeFixture(t, objects, []testfixtures.ArrangeInstance{{X: 128, Y: 128, Plate: 1}}, 1, nil)
	return data
}

func mustArchive(t *testing.T, objects []testfixtures.ArrangeObject) *ProjectArchive {
	_, p := arrangeFixture(t, objects, []testfixtures.ArrangeInstance{{X: 128, Y: 128, Plate: 1}}, 1, nil)
	return p
}

func TestArrangeRejectsInvalidRequests(t *testing.T) {
	objects := []testfixtures.ArrangeObject{box("rect", 40, 30)}
	at := []testfixtures.ArrangeInstance{{X: 90, Y: 90, Plate: 1}}
	for name, tc := range map[string]struct {
		settings map[string]string
		req      AutoArrangeRequest
		want     string
	}{
		"printer mismatch": {nil, AutoArrangeRequest{Mode: ModeMaximizeCopies, Target: first, PrinterProfile: "Bambu Lab X1 Carbon 0.4 nozzle"}, "differs"},
		"unknown target":   {nil, AutoArrangeRequest{Mode: ModeMaximizeCopies, Target: &InstanceIdentity{ObjectID: 2, InstanceID: 5}}, "unknown object"},
		"bad rotation":     {nil, AutoArrangeRequest{Mode: ModeMaximizeCopies, Target: first, Rotations: []float64{400}}, "rotations"},
		"bad spacing":      {nil, AutoArrangeRequest{Mode: ModeMaximizeCopies, Target: first, Options: ArrangeOptions{MinSpacingMM: ptr(-1)}}, "min_spacing_mm"},
		"missing brim":     {nil, AutoArrangeRequest{Mode: ModeMaximizeCopies, Target: first, Options: ArrangeOptions{Brim: "explicit"}}, "brim_mm"},
		"bad mode":         {nil, AutoArrangeRequest{Mode: "everything", Target: first}, "mode"},
		"no usable area":   {nil, AutoArrangeRequest{Mode: ModeMaximizeCopies, Target: first, Options: ArrangeOptions{EdgeMarginMM: ptr(50), MinSpacingMM: ptr(50)}}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			data, p := arrangeFixture(t, objects, at, 1, tc.settings)
			tc.req.PlateID = 1
			out, err := PlanAutoArrange(context.Background(), data, p, tc.req)
			if name == "no usable area" {
				if err != nil || out.Achieved != 4 {
					t.Fatalf("50 mm spacing and margin: %+v %v", out, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
	sliced := testfixtures.Zip(testfixtures.SlicedProject())
	p, err := OpenProjectArchive(sliced)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PlanAutoArrange(context.Background(), sliced, p, AutoArrangeRequest{Mode: ModeMaximizeCopies, PlateID: 1, Target: first}); err == nil || !strings.Contains(err.Error(), "unsliced") {
		t.Fatalf("sliced source: %v", err)
	}
	data := mustFixture(t, objects)
	if _, err := OpenProjectArchive(data[:len(data)/2]); err == nil {
		t.Fatal("truncated 3MF accepted")
	}
}

func modelInstances(t *testing.T, raw []byte) (identify map[string]int, assemble int) {
	t.Helper()
	var doc struct {
		Plates []ModelPlate `xml:"plate"`
		Items  []struct {
			Object string `xml:"object_id,attr"`
		} `xml:"assemble>assemble_item"`
	}
	if err := xml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	identify = map[string]int{}
	for _, plate := range doc.Plates {
		for _, in := range plate.Instances {
			for _, m := range in.Metadata {
				if m.Key == "identify_id" {
					identify[m.Value]++
				}
			}
		}
	}
	return identify, len(doc.Items)
}

func TestDuplicationWritesBambuInstancesAndSharesMeshes(t *testing.T) {
	painted := portaTag()
	painted.Paint, painted.Extruder = true, 2
	objects := []testfixtures.ArrangeObject{painted, box("other", 30, 30)}
	at := []testfixtures.ArrangeInstance{{Object: 0, X: 60, Y: 60, Plate: 1}, {Object: 1, X: 200, Y: 200, Plate: 1}, {Object: 0, X: 128, Y: 128, Plate: 2}}
	data, p := arrangeFixture(t, objects, at, 2, map[string]string{"filament_colour": `["#FF0000","#00FF00"]`})
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		req    DuplicationRequest
		plate  int
		first  int
		copies int
	}{
		{"auto positions", DuplicationRequest{Target: InstanceIdentity{2, 0}, Copies: 2, Options: ArrangeOptions{PrimeTower: "ignore"}}, 1, 2, 2},
		{"second instance onto plate 2", DuplicationRequest{Target: InstanceIdentity{2, 1}, Copies: 1, PlateID: 2, Positions: []DuplicatePosition{{X: 50, Y: 50, RotationZ: 90}}, Options: ArrangeOptions{PrimeTower: "ignore"}}, 2, 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.req.SourceSHA = "source"
			plan, outcome, err := PlanDuplication(ctx, data, p, tc.req)
			if err != nil || outcome.NewInstances != tc.copies || outcome.ExistingInstances != 2 || outcome.TotalInstances != 2+tc.copies {
				t.Fatalf("%+v %v", outcome, err)
			}
			ev, err := EvaluatePlan(ctx, data, p, plan)
			if err != nil || !ev.Validation.Valid {
				t.Fatalf("%v %+v", err, ev)
			}
			if len(ev.After.Instances) != 3+tc.copies {
				t.Fatalf("instances %d", len(ev.After.Instances))
			}
			for i, want := range plan.Placements {
				got := ev.After.Instances[3+i]
				if got.InstanceIdentity != (InstanceIdentity{2, tc.first + i}) || *got.PlateID != tc.plate || got.Transform != want.Transform {
					t.Fatalf("copy %d: %+v", i, got)
				}
			}
			if tc.name == "second instance onto plate 2" {
				got := ev.After.Instances[3]
				if math.Abs(got.PlatePosition.X-50) > 1e-9 || math.Abs(got.PlatePosition.Y-50) > 1e-9 || got.Rotation.Z != 90 {
					t.Fatalf("plate-local copy %+v", got)
				}
			}
			for _, name := range []string{"3D/Objects/object_1.model", "3D/Objects/object_2.model", ProjectSettingsMember, "3D/_rels/3dmodel.model.rels"} {
				a, _ := Member(data, name, 1<<20)
				b, err := Member(ev.Edited, name, 1<<20)
				if err != nil || !bytes.Equal(a, b) {
					t.Fatalf("%s changed", name)
				}
			}
			mesh, _ := Member(ev.Edited, "3D/Objects/object_1.model", 1<<20)
			if !bytes.Contains(mesh, []byte(`paint_color="8"`)) {
				t.Fatal("paint lost")
			}
			if _, err := Member(ev.Edited, "Metadata/plate_1.png", 1<<20); err == nil {
				t.Fatal("stale preview kept")
			}
			root, _ := Member(ev.Edited, "3D/3dmodel.model", 1<<20)
			if c := bytes.Count(root, []byte("<object id=")); c != 2 {
				t.Fatalf("mesh resources duplicated: %d objects", c)
			}
			uuids := map[string]bool{}
			for _, m := range uuidAttribute.FindAll(root, -1) {
				if uuids[string(m)] {
					t.Fatalf("duplicate UUID %s", m)
				}
				uuids[string(m)] = true
			}
			settings, _ := Member(ev.Edited, ModelSettingsMember, 1<<20)
			identify, assembled := modelInstances(t, settings)
			if len(identify) != 3+tc.copies || assembled != 3+tc.copies {
				t.Fatalf("identify %v assemble %d", identify, assembled)
			}
			for id, n := range identify {
				if n != 1 {
					t.Fatalf("identify_id %s used %d times", id, n)
				}
			}
			if !bytes.Contains(settings, []byte(`key="extruder" value="2"`)) {
				t.Fatal("object filament assignment lost")
			}
			model, err := ReadModelSettings(ev.Edited)
			if err != nil || len(model.Objects) != 2 {
				t.Fatalf("model settings: %v", err)
			}
			// slice_model's pre-slice verification accepts the result.
			expectation, err := PrepareSlice(ev.Edited, tc.plate)
			if err != nil || len(expectation.Layout.Instances) != 3+tc.copies {
				t.Fatalf("pre-slice verification: %v", err)
			}
		})
	}
}

func TestDuplicationReportsCollisionsSpacingAndArea(t *testing.T) {
	objects := []testfixtures.ArrangeObject{box("rect", 40, 30)}
	at := []testfixtures.ArrangeInstance{{X: 60, Y: 60, Plate: 1}}
	data, p := arrangeFixture(t, objects, at, 1, map[string]string{"bed_exclude_area": `["200x200","256x200","256x256","200x256"]`})
	for _, tc := range []struct {
		pos  DuplicatePosition
		kind string
	}{
		{DuplicatePosition{X: 70, Y: 60}, "collision"},
		{DuplicatePosition{X: 101.5, Y: 60}, "below_min_spacing"},
		{DuplicatePosition{X: 250, Y: 60}, "outside_printable_area"},
		{DuplicatePosition{X: 22, Y: 120}, "inside_edge_margin"},
		{DuplicatePosition{X: 215, Y: 220}, "exclusion_area"},
		{DuplicatePosition{X: 120, Y: 60, RotationZ: 90}, ""},
	} {
		plan, _, err := PlanDuplication(context.Background(), data, p, DuplicationRequest{Target: InstanceIdentity{2, 0}, Copies: 1, Positions: []DuplicatePosition{tc.pos}})
		if err != nil {
			t.Fatal(err)
		}
		ev, err := EvaluatePlan(context.Background(), data, p, plan)
		if err != nil {
			t.Fatal(err)
		}
		kinds := map[string]bool{}
		for _, v := range ev.Validation.Violations {
			kinds[v.Kind] = true
		}
		if (tc.kind == "") != ev.Validation.Valid || (tc.kind != "" && !kinds[tc.kind]) {
			t.Fatalf("%+v: %+v", tc.pos, ev.Validation.Violations)
		}
	}
}

func TestMirroredDuplicationAndFixedCount(t *testing.T) {
	data, p := arrangeFixture(t, []testfixtures.ArrangeObject{{Name: "asymmetric", Parts: []testfixtures.Prism{testfixtures.Box(0, 0, 30, 18, 10)}}},
		[]testfixtures.ArrangeInstance{{X: 60, Y: 60, Plate: 1, MirrorY: true}}, 1, nil)
	ctx := context.Background()
	layout, err := InspectProjectInstances(data, p)
	if err != nil {
		t.Fatal(err)
	}
	src := layout.Instances[0]
	plan, _, err := PlanDuplication(ctx, data, p, DuplicationRequest{Target: src.InstanceIdentity, Copies: 2,
		Positions: []DuplicatePosition{{X: 120, Y: 60}, {X: 180, Y: 60, RotationZ: 90}}})
	if err != nil {
		t.Fatal(err)
	}
	if !linearEqual(src.Transform, plan.Placements[0].Transform) ||
		plan.Placements[1].Transform != placedTransform(src, XYZ{}, 180, 60, 90) {
		t.Fatalf("incorrect transforms: %+v", plan.Placements)
	}
	ev, err := EvaluatePlan(ctx, data, p, plan)
	if err != nil || !ev.Validation.Valid {
		t.Fatalf("duplication: %v %+v", err, ev)
	}
	for _, in := range ev.After.Instances {
		_, mirrored, shear, err := in.LinearProperties()
		if err != nil || !mirrored || shear {
			t.Fatalf("reflection lost: %+v %v", in, err)
		}
	}
	if got := ev.After.Instances[2].PlateBounds; got.Min.X != 180 || got.Max.X != 198 || got.Min.Y != 60 || got.Max.Y != 90 {
		t.Fatalf("rotated mirrored geometry: %+v", got)
	}
	out, ev := runArrange(t, data, p, AutoArrangeRequest{Mode: ModeFixedCount, PlateID: 1, Target: first, Count: 4,
		Rotations: []float64{90}, Strategy: "grid", Options: ArrangeOptions{ResolutionMM: ptr(0.5)}})
	if !out.Satisfied || len(ev.After.Instances) != 4 {
		t.Fatalf("fixed count: %+v", out)
	}
	if err := VerifyArrangePlan(ctx, data, p, out.Plan); err != nil {
		t.Fatal(err)
	}
	for _, in := range ev.After.Instances {
		_, mirrored, _, err := in.LinearProperties()
		if err != nil || !mirrored {
			t.Fatalf("fixed count reflection: %+v %v", in, err)
		}
	}
}

func TestGroupDuplicationCenteredAndValidated(t *testing.T) {
	objects := []testfixtures.ArrangeObject{box("first", 16, 16), box("second", 16, 16)}
	objects[0].Paint, objects[1].Extruder = true, 2
	data, p := arrangeFixture(t, objects, []testfixtures.ArrangeInstance{
		{Object: 0, X: 60, Y: 60, Plate: 1, MirrorY: true, Z: 2}, {Object: 1, X: 85, Y: 60, Plate: 1},
	}, 1, nil)
	req := DuplicationRequest{Target: InstanceIdentity{2, 0}, Group: []InstanceIdentity{{4, 0}}, Copies: 3,
		GroupPositions: []DuplicatePosition{{X: 75, Y: 88}, {X: 156, Y: 88}, {X: 75, Y: 168}, {X: 156, Y: 168}},
		Options:        ArrangeOptions{EdgeMarginMM: ptr(20), MinSpacingMM: ptr(3), Brim: "explicit", BrimMM: ptr(1), ResolutionMM: ptr(0.5)}}
	ctx := context.Background()
	plan, out, err := PlanDuplication(ctx, data, p, req)
	if err != nil || out.NewInstances != 6 || len(plan.Placements) != 8 {
		t.Fatalf("group plan: %+v %v", out, err)
	}
	ev, err := EvaluatePlan(ctx, data, p, plan)
	if err != nil || !ev.Validation.Valid {
		t.Fatalf("group evaluation: %v %+v", err, ev)
	}
	for _, in := range ev.After.Instances {
		_, mirrored, _, err := in.LinearProperties()
		wantZ := 0.0
		if in.ObjectID == 2 {
			wantZ = 2
		}
		if err != nil || mirrored != (in.ObjectID == 2) || in.PlateID == nil || *in.PlateID != 1 || in.Position.Z != wantZ {
			t.Fatalf("group instance: %+v %v", in, err)
		}
	}
	minX, maxX, minY, maxY := math.Inf(1), math.Inf(-1), math.Inf(1), math.Inf(-1)
	for _, in := range ev.After.Instances {
		minX, maxX = math.Min(minX, in.PlateBounds.Min.X), math.Max(maxX, in.PlateBounds.Max.X)
		minY, maxY = math.Min(minY, in.PlateBounds.Min.Y), math.Max(maxY, in.PlateBounds.Max.Y)
	}
	if (minX+maxX)/2 != 128 || (minY+maxY)/2 != 128 {
		t.Fatalf("not centered: %v %v %v %v", minX, maxX, minY, maxY)
	}
	for _, name := range []string{"3D/Objects/object_1.model", "3D/Objects/object_2.model", ProjectSettingsMember} {
		a, _ := Member(data, name, 1<<20)
		b, _ := Member(ev.Edited, name, 1<<20)
		if !bytes.Equal(a, b) {
			t.Fatalf("%s changed", name)
		}
	}
	rotated := req
	rotated.GroupPositions = append([]DuplicatePosition(nil), req.GroupPositions...)
	rotated.GroupPositions[1].RotationZ = 90
	plan, _, err = PlanDuplication(ctx, data, p, rotated)
	if err != nil {
		t.Fatal(err)
	}
	a, b := plan.Placements[2], plan.Placements[3]
	if math.Abs(b.PositionMM.X-a.PositionMM.X) > 1e-9 || math.Abs(b.PositionMM.Y-a.PositionMM.Y-25) > 1e-9 {
		t.Fatalf("group rotation lost relative offsets: %+v %+v", a, b)
	}
	ev, err = EvaluatePlan(ctx, data, p, plan)
	if err != nil || !ev.Validation.Valid {
		t.Fatalf("rotated group: %v %+v", err, ev)
	}
	for _, tc := range []struct {
		name string
		edit func(*DuplicationRequest)
		kind string
	}{
		{"collision", func(r *DuplicationRequest) { r.GroupPositions[1] = r.GroupPositions[0] }, "collision"},
		{"outside", func(r *DuplicationRequest) { r.GroupPositions[1].X = 255 }, "outside_printable_area"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := req
			bad.GroupPositions = append([]DuplicatePosition(nil), req.GroupPositions...)
			tc.edit(&bad)
			plan, _, err := PlanDuplication(ctx, data, p, bad)
			if err != nil {
				t.Fatal(err)
			}
			ev, err := EvaluatePlan(ctx, data, p, plan)
			if err != nil || ev.Validation.Valid {
				t.Fatalf("invalid group accepted: %v %+v", err, ev)
			}
			found := false
			for _, v := range ev.Validation.Violations {
				found = found || v.Kind == tc.kind
			}
			if !found {
				t.Fatalf("missing %s: %+v", tc.kind, ev.Validation.Violations)
			}
		})
	}
}

func TestDuplicationRejectsInvalidLinearTransforms(t *testing.T) {
	for _, tc := range []struct{ linear, want string }{
		{"1 0.25 0 0 1 0 0 0 1", "sheared"},
		{"1 0 0 0 0 0 0 0 1", "singular"},
	} {
		data, p := arrangeFixture(t, []testfixtures.ArrangeObject{box("part", 10, 10)},
			[]testfixtures.ArrangeInstance{{X: 60, Y: 60, Plate: 1, Linear: tc.linear}}, 1, nil)
		_, _, err := PlanDuplication(context.Background(), data, p, DuplicationRequest{Target: InstanceIdentity{2, 0}, Copies: 1})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: %v", tc.linear, err)
		}
	}
}

func TestGroupDuplicationRejectsInvalidMembers(t *testing.T) {
	data, p := arrangeFixture(t, []testfixtures.ArrangeObject{box("part", 10, 10)},
		[]testfixtures.ArrangeInstance{{X: 40, Y: 40, Plate: 1}, {X: 70, Y: 70, Plate: 2}}, 2, nil)
	base := DuplicationRequest{Target: InstanceIdentity{2, 0}, Copies: 1,
		GroupPositions: []DuplicatePosition{{X: 40, Y: 40}, {X: 100, Y: 100}}}
	for _, id := range []InstanceIdentity{{2, 0}, {2, 1}, {2, 9}} {
		req := base
		req.Group = []InstanceIdentity{id}
		if _, _, err := PlanDuplication(context.Background(), data, p, req); err == nil {
			t.Fatalf("invalid group member accepted: %+v", id)
		}
	}
}

func TestPlanHashDetectsManipulation(t *testing.T) {
	data, p := arrangeFixture(t, []testfixtures.ArrangeObject{box("rect", 40, 30)}, []testfixtures.ArrangeInstance{{X: 60, Y: 60, Plate: 1}}, 1, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := PlanAutoArrange(ctx, data, p, AutoArrangeRequest{Mode: ModeFixedCount, Count: 4, PlateID: 1, Target: first, Options: ArrangeOptions{ResolutionMM: ptr(0.5)}})
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyArrangePlan(ctx, data, p, out.Plan); err != nil {
		t.Fatal(err)
	}
	original, _ := PlanHash(out.Plan)
	moved := out.Plan
	moved.Placements = append([]PlannedInstance(nil), out.Plan.Placements...)
	moved.Placements[1].PositionMM.X += 1
	if h, _ := PlanHash(moved); h == original {
		t.Fatal("hash ignores positions")
	}
	if err := VerifyArrangePlan(ctx, data, p, moved); err == nil || !strings.Contains(err.Error(), "inconsistent") {
		t.Fatalf("inconsistent plan accepted: %v", err)
	}
	widened := out.Plan
	widened.Area.UsableArea.MaxX += 10
	if err := VerifyArrangePlan(ctx, data, p, widened); err == nil || !strings.Contains(err.Error(), "plate area") {
		t.Fatalf("widened usable area accepted: %v", err)
	}
	// A consistent but colliding plan passes identity checks and fails geometry.
	colliding := out.Plan
	colliding.Placements = append([]PlannedInstance(nil), out.Plan.Placements...)
	src := colliding.Placements[0]
	colliding.Placements[1].PositionMM, colliding.Placements[1].RotationZ = src.PositionMM, src.RotationZ
	colliding.Placements[1].Transform = src.Transform
	ev, err := EvaluatePlan(ctx, data, p, colliding)
	if err != nil || ev.Validation.Valid || len(ev.Validation.Collisions) == 0 {
		t.Fatalf("colliding plan: %v %+v", err, ev)
	}
}

func TestTotalsIncludeRetainedInstancesAndCap(t *testing.T) {
	objects := []testfixtures.ArrangeObject{box("rect", 40, 30)}
	at := []testfixtures.ArrangeInstance{{X: 60, Y: 60, Plate: 1}, {X: 190, Y: 190, Plate: 1}}
	data, p := arrangeFixture(t, objects, at, 1, nil)
	ctx := context.Background()
	res := ptr(0.5)
	out, err := PlanAutoArrange(ctx, data, p, AutoArrangeRequest{Mode: ModeFixedCount, Count: 3, PlateID: 1, Target: first, Options: ArrangeOptions{ResolutionMM: res}})
	if err != nil || out.RetainedInstances != 1 || len(out.Plan.Placements) != 2 || out.Achieved != 3 || out.Requested != 3 || !out.Satisfied {
		t.Fatalf("fixed_count with a retained instance: %+v %v", out, err)
	}
	out, err = PlanAutoArrange(ctx, data, p, AutoArrangeRequest{Mode: ModeMaximizeCopies, MaxCount: 2, PlateID: 1, Target: first, Options: ArrangeOptions{ResolutionMM: res}})
	if err != nil || len(out.Plan.Placements) != 1 || out.Achieved != 2 || !out.CapReached {
		t.Fatalf("max_count with a retained instance: %+v %v", out, err)
	}
	if _, err := PlanAutoArrange(ctx, data, p, AutoArrangeRequest{Mode: ModeFixedCount, Count: 1, PlateID: 1, Target: first}); err == nil || !strings.Contains(err.Error(), "does not exceed") {
		t.Fatalf("total below retained count: %v", err)
	}
	// Without max_count, tiny parts stop at the plan placement limit.
	small, ps := arrangeFixture(t, []testfixtures.ArrangeObject{box("tiny", 5, 5)}, []testfixtures.ArrangeInstance{{X: 60, Y: 60, Plate: 1}}, 1, nil)
	out, err = PlanAutoArrange(ctx, small, ps, AutoArrangeRequest{Mode: ModeMaximizeCopies, PlateID: 1, Target: first, Strategy: "grid", Rotations: []float64{0}, Options: ArrangeOptions{ResolutionMM: res}})
	if err != nil || len(out.Plan.Placements) != maxPlanPlacements || out.Optimality != "placement_limit_reached" || !out.Satisfied {
		t.Fatalf("placement limit: %d %s %v", len(out.Plan.Placements), out.Optimality, err)
	}
	if ev, err := EvaluatePlan(ctx, small, ps, out.Plan); err != nil || !ev.Validation.Valid {
		t.Fatalf("capped plan: %v", err)
	}
}

func TestInnerOnlyBrimIsReserved(t *testing.T) {
	opts, _ := ArrangeOptions{}.Normalize()
	got, _ := objectAllowance(map[string]json.RawMessage{"brim_type": json.RawMessage(`"inner_only"`), "brim_width": json.RawMessage(`"5"`)}, ModelObject{}, opts)
	if math.Abs(got-5.1) > 1e-9 {
		t.Fatalf("inner_only allowance %v, want brim width plus gap", got)
	}
	none, _ := objectAllowance(map[string]json.RawMessage{"brim_type": json.RawMessage(`"no_brim"`)}, ModelObject{}, opts)
	if none != 0 {
		t.Fatalf("no_brim allowance %v", none)
	}
}

func TestValidationIncludesAllowancesInPrefilter(t *testing.T) {
	data, p := arrangeFixture(t, []testfixtures.ArrangeObject{box("square", 20, 20)}, []testfixtures.ArrangeInstance{{X: 60, Y: 120, Plate: 1}}, 1, nil)
	// A 55 mm gap exceeds the old bounds cutoff (spacing + 50 mm) but is
	// overlapped by two 30 mm allowances.
	plan, _, err := PlanDuplication(context.Background(), data, p, DuplicationRequest{Target: InstanceIdentity{2, 0}, Copies: 1,
		Positions: []DuplicatePosition{{X: 135, Y: 120}}, Options: ArrangeOptions{Brim: "explicit", BrimMM: ptr(30), EdgeMarginMM: ptr(0)}})
	if err != nil {
		t.Fatal(err)
	}
	ev, err := EvaluatePlan(context.Background(), data, p, plan)
	if err != nil || ev.Validation.Valid || len(ev.Validation.Collisions) == 0 {
		t.Fatalf("allowance overlap not detected: %v %+v", err, ev.Validation.Violations)
	}
}

// expiringContext reports a deadline after a fixed number of Err calls.
type expiringContext struct {
	context.Context
	calls, after int
}

func (c *expiringContext) Err() error {
	c.calls++
	if c.calls > c.after {
		return context.DeadlineExceeded
	}
	return nil
}

func TestDilationDiscardsIncompleteResultOnDeadline(t *testing.T) {
	shape := rectShape(Rect{0, 0, 100, 100}, 0.25)
	ctx := &expiringContext{Context: context.Background(), after: 4}
	got, err := shape.dilate(ctx, 20)
	if err != context.DeadlineExceeded || len(got.rows) != 0 {
		t.Fatalf("dilation returned %d rows, err=%v", len(got.rows), err)
	}
}

func TestDeadlineKeepsPartialBoundingBoxPlan(t *testing.T) {
	data, p := arrangeFixture(t, []testfixtures.ArrangeObject{box("rect", 30, 36)}, []testfixtures.ArrangeInstance{
		{X: 300, Y: 190, Plate: 1}, {X: 300, Y: 190, Plate: 1}, {X: 300, Y: 190, Plate: 1},
	}, 1, nil)
	req := AutoArrangeRequest{Mode: ModeArrangeExisting, PlateID: 1, Rotations: []float64{0}, Options: ArrangeOptions{ResolutionMM: ptr(2)}}
	for after := 1; after < 250; after++ {
		out, err := PlanAutoArrange(&expiringContext{Context: context.Background(), after: after}, data, p, req)
		if err != nil || out.AbortReason != "time_limit" || out.Achieved == 0 || out.Satisfied {
			continue
		}
		if out.Status != "partial" || !out.Plan.BoundingBoxes || out.Requested != 3 ||
			out.Plan.RequestedCount != 3 || len(out.Unplaced) != 3-out.Achieved {
			t.Fatalf("invalid partial result: %+v", out)
		}
		ev, err := EvaluatePlan(context.Background(), data, p, out.Plan)
		if err != nil || !ev.Validation.Valid {
			t.Fatalf("partial plan was not independently validated: %+v, %v", ev, err)
		}
		if err := VerifyArrangePlan(context.Background(), data, p, out.Plan); err == nil {
			t.Fatal("partial plan accepted for writing")
		}
		return
	}
	t.Fatal("no bounding-box candidate survived a simulated deadline")
}

func TestDeadlineKeepsCompletedLatticeResult(t *testing.T) {
	data, p := arrangeFixture(t, []testfixtures.ArrangeObject{box("rect", 40, 30)}, []testfixtures.ArrangeInstance{{X: 60, Y: 60, Plate: 1}}, 1, nil)
	req := AutoArrangeRequest{Mode: ModeMaximizeCopies, PlateID: 1, Target: first, Strategy: "grid", Rotations: []float64{0}, Options: ArrangeOptions{ResolutionMM: ptr(0.5)}}
	for after := 1; after < 500; after++ {
		out, err := PlanAutoArrange(&expiringContext{Context: context.Background(), after: after}, data, p, req)
		if err == nil && out.AbortReason == "time_limit" {
			if out.Achieved < 1 || len(out.Plan.Placements) != out.Achieved {
				t.Fatalf("partial result: %+v", out)
			}
			return
		}
	}
	t.Fatal("no run returned the lattice result completed before the deadline")
}

func TestPrimeTowerReserveIsBounded(t *testing.T) {
	two := `["#FF0000","#00FF00"]`
	for name, tc := range map[string]struct {
		settings map[string]string
		want     string
		reserve  *Rect
	}{
		"huge width":    {map[string]string{"filament_colour": two, "prime_tower_width": `"1000000000"`}, "prime_tower_width", nil},
		"huge brim":     {map[string]string{"filament_colour": two, "prime_tower_brim_width": `"1e9"`}, "prime_tower_brim_width", nil},
		"huge position": {map[string]string{"filament_colour": two, "wipe_tower_x": `["1e12"]`}, "wipe_tower_x", nil},
		"clipped":       {map[string]string{"filament_colour": two, "wipe_tower_x": `["240"]`}, "", &Rect{237, 197, 256, 238}},
		"off the bed":   {map[string]string{"filament_colour": two, "wipe_tower_x": `["400"]`}, "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			_, p := arrangeFixture(t, []testfixtures.ArrangeObject{box("rect", 40, 30)}, []testfixtures.ArrangeInstance{{X: 60, Y: 60, Plate: 1}}, 1, tc.settings)
			opts, _ := ArrangeOptions{}.Normalize()
			area, err := ResolveArrangeArea(p, opts, "", 1, []int{2})
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("got %v, want %q", err, tc.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if (tc.reserve == nil) != (area.PrimeTower == nil) || (tc.reserve != nil && *area.PrimeTower != *tc.reserve) {
				t.Fatalf("reserve %+v, want %+v", area.PrimeTower, tc.reserve)
			}
		})
	}
}
