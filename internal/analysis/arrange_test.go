package analysis

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

func prismTriangles(parts []testfixtures.Prism) []tri2 {
	var out []tri2
	for _, p := range parts {
		for i := 1; i+1 < len(p.Points); i++ {
			a, b, c := p.Points[0], p.Points[i], p.Points[i+1]
			out = append(out, tri2{{a[0], a[1]}, {b[0], b[1]}, {c[0], c[1]}})
		}
	}
	return out
}

func shapeOf(t *testing.T, parts []testfixtures.Prism, h float64) bandShape {
	t.Helper()
	s, err := projectBands(context.Background(), prismTriangles(parts), h)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestFootprintPreservesConcaveOpening(t *testing.T) {
	c := shapeOf(t, testfixtures.CShape(60, 60, 10, 5), 0.25)
	if a := c.area(); math.Abs(a-(60*60-50*40)) > 60*0.25*2 {
		t.Fatalf("C footprint area %.1f, want about %d", a, 60*60-50*40)
	}
	// A 30x30 block fits inside the opening although the bounding boxes overlap.
	block := shapeOf(t, []testfixtures.Prism{testfixtures.Box(-12, -12, 12, 12, 5)}, 0.25)
	if overlaps(&c, 0, 0, &block, 8, 0) {
		t.Fatal("block inside the C opening reported as collision")
	}
	if !overlaps(&c, 0, 0, &block, -20, 0) {
		t.Fatal("block over the C spine not reported")
	}
	// The nearest walls are the C arms, 8 mm above and below the block.
	if d := bandDistance(&c, 0, 0, &block, 8, 0, 50); d < 7.7 || d > 8+1e-9 {
		t.Fatalf("distance lower bound %.3f, want about 8 mm", d)
	}
}

func TestFootprintDiscAndDilation(t *testing.T) {
	disc := shapeOf(t, []testfixtures.Prism{testfixtures.Disc(0, 0, 20, 96, 5)}, 0.25)
	if a := disc.area(); math.Abs(a-math.Pi*400) > 35 {
		t.Fatalf("disc area %.1f", a)
	}
	// Two discs 46 mm apart have a 6 mm gap: clear at 5 mm spacing, too close at 7 mm.
	for _, tc := range []struct {
		spacing float64
		fits    bool
	}{{5, true}, {7, false}} {
		d := disc.dilate(tc.spacing)
		if got := fitsAt(&disc, &d, 46, 0); got != tc.fits {
			t.Fatalf("spacing %.0f: fits=%v", tc.spacing, got)
		}
	}
	// Diagonal neighbours 48.1 mm apart (8.1 mm gap) clear by contour although
	// their bounding boxes overlap; at 42.4 mm (2.4 mm gap) they do not.
	d := disc.dilate(3)
	if !fitsAt(&disc, &d, 34, int(34/0.25)) || fitsAt(&disc, &d, 30, int(30/0.25)) {
		t.Fatal("diagonal discs with bounding-box overlap should clear by contour")
	}
}

func TestAllowedXComplement(t *testing.T) {
	got := allowedX([]span{{math.Inf(-1), 0}, {5, 10}, {8, 12}, {20, math.Inf(1)}})
	want := []span{{0, 5}, {12, 20}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("allowed %v", got)
	}
}

const tagAllowance = `{"min_spacing_mm":3,"edge_margin_mm":5}`

// portaTag approximates the production use case: an open C (65.5 x 70.9 mm)
// with a side tab.
func portaTag() testfixtures.ArrangeObject {
	parts := testfixtures.CShape(55, 70.9, 9, 8.3)
	parts = append(parts, testfixtures.Box(-27.5-10.5, -8, -27.5, 8, 3))
	return testfixtures.ArrangeObject{Name: "porta tag", Parts: parts}
}

func arrangeFixture(t *testing.T, objects []testfixtures.ArrangeObject, instances []testfixtures.ArrangeInstance, plates int, settings map[string]string) ([]byte, *ProjectArchive) {
	t.Helper()
	data := testfixtures.Zip(testfixtures.ArrangeProject(objects, instances, plates, settings))
	p, err := OpenProjectArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	return data, p
}

func options(t *testing.T, raw string) ArrangeOptions {
	t.Helper()
	var o ArrangeOptions
	if err := json.Unmarshal([]byte(raw), &o); err != nil {
		t.Fatal(err)
	}
	return o
}

func runArrange(t *testing.T, data []byte, p *ProjectArchive, req AutoArrangeRequest) (ArrangeOutcome, *PlanEvaluation) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, err := PlanAutoArrange(ctx, data, p, req)
	if err != nil {
		t.Fatal(err)
	}
	ev, err := EvaluatePlan(ctx, data, p, out.Plan)
	if err != nil {
		t.Fatal(err)
	}
	if !ev.Validation.Valid {
		t.Fatalf("plan from %s failed validation: %+v", out.Strategy, ev.Validation.Violations)
	}
	return out, ev
}

func TestMaximizeCopiesNestsConcaveShapes(t *testing.T) {
	data, p := arrangeFixture(t, []testfixtures.ArrangeObject{portaTag()}, []testfixtures.ArrangeInstance{{X: 128, Y: 128, Plate: 1}}, 1, nil)
	target := InstanceIdentity{ObjectID: 2}
	grid, _ := runArrange(t, data, p, AutoArrangeRequest{Mode: ModeMaximizeCopies, PlateID: 1, Target: &target, Strategy: "grid", Rotations: []float64{0}, Options: options(t, tagAllowance)})
	best, ev := runArrange(t, data, p, AutoArrangeRequest{Mode: ModeMaximizeCopies, PlateID: 1, Target: &target, Options: options(t, tagAllowance)})
	t.Logf("grid=%d best=%d (%s) in %d ms, utilization %.1f%%", grid.Achieved, best.Achieved, best.Strategy, best.DurationMS, ev.Validation.FootprintUtilPct)
	if grid.Achieved != 9 {
		t.Fatalf("plain grid placed %d tags, want 9", grid.Achieved)
	}
	if best.Achieved <= grid.Achieved || best.Optimality != "heuristic" || best.AbortReason != "completed" {
		t.Fatalf("auto search: %+v", best)
	}
	if len(best.Plan.Placements) != best.Achieved || best.Plan.Placements[0].CopyOf != nil || *best.Plan.Placements[1].CopyOf != target {
		t.Fatalf("placements: %+v", best.Plan.Placements[:2])
	}
	if ev.Validation.MinSpacingMM == nil || *ev.Validation.MinSpacingMM < 3-1e-3 {
		t.Fatalf("min spacing %v", ev.Validation.MinSpacingMM)
	}
	if png, _, err := ev.TopViewPNG(); err != nil || !bytes.HasPrefix(png, []byte("\x89PNG")) {
		t.Fatalf("top view: %v", err)
	}
}

func TestArrangementIsDeterministic(t *testing.T) {
	data, p := arrangeFixture(t, []testfixtures.ArrangeObject{portaTag()}, []testfixtures.ArrangeInstance{{X: 128, Y: 128, Plate: 1}}, 1, nil)
	target := InstanceIdentity{ObjectID: 2}
	req := AutoArrangeRequest{Mode: ModeFixedCount, Count: 6, PlateID: 1, Target: &target, Options: options(t, `{"min_spacing_mm":3,"resolution_mm":0.5}`)}
	a, _ := runArrange(t, data, p, req)
	b, _ := runArrange(t, data, p, req)
	ha, _ := PlanHash(a.Plan)
	hb, _ := PlanHash(b.Plan)
	if ha != hb || a.Achieved != 6 || !a.Satisfied || a.Optimality != "requested_count_reached" {
		t.Fatalf("non-deterministic or unsatisfied: %s %s %+v", ha, hb, a)
	}
}

func TestArrangeRespectsTimeLimitAndCancellation(t *testing.T) {
	data, p := arrangeFixture(t, []testfixtures.ArrangeObject{portaTag()}, []testfixtures.ArrangeInstance{{X: 128, Y: 128, Plate: 1}}, 1, nil)
	target := InstanceIdentity{ObjectID: 2}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := PlanAutoArrange(ctx, data, p, AutoArrangeRequest{Mode: ModeMaximizeCopies, PlateID: 1, Target: &target}); err == nil {
		t.Fatal("cancelled search returned a plan")
	}
	ctx, cancel = context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	out, err := PlanAutoArrange(ctx, data, p, AutoArrangeRequest{Mode: ModeMaximizeCopies, PlateID: 1, Target: &target, Options: options(t, `{"resolution_mm":0.1}`), Rotations: []float64{0, 15, 30, 45, 60, 75, 90, 105, 120, 135, 150, 165, 180, 195, 210, 225, 240, 255, 270, 285, 300, 315, 330, 345}})
	if err == nil && out.AbortReason != "time_limit" {
		t.Fatalf("expected time_limit abort, got %+v", out)
	}
	if err != nil && !strings.Contains(err.Error(), "time_limit") && ctx.Err() == nil {
		t.Fatal(err)
	}
}
