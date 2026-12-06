package analysis

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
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
		d, err := disc.dilate(context.Background(), tc.spacing)
		if err != nil {
			t.Fatal(err)
		}
		if got := fitsAt(&disc, &d, 46, 0); got != tc.fits {
			t.Fatalf("spacing %.0f: fits=%v", tc.spacing, got)
		}
	}
	// Diagonal neighbours 48.1 mm apart (8.1 mm gap) clear by contour although
	// their bounding boxes overlap; at 42.4 mm (2.4 mm gap) they do not.
	d, err := disc.dilate(context.Background(), 3)
	if err != nil {
		t.Fatal(err)
	}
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

func arrangeFixture(t testing.TB, objects []testfixtures.ArrangeObject, instances []testfixtures.ArrangeInstance, plates int, settings map[string]string) ([]byte, *ProjectArchive) {
	t.Helper()
	data := testfixtures.Zip(testfixtures.ArrangeProject(objects, instances, plates, settings))
	p, err := OpenProjectArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	return data, p
}

func BenchmarkArrangeExisting(b *testing.B) {
	for _, count := range []int{4, 12} {
		for _, segments := range []int{12, 2048} {
			for _, image := range []bool{false, true} {
				b.Run(fmt.Sprintf("%d/%d/image=%t", count, segments, image), func(b *testing.B) {
					objects := []testfixtures.ArrangeObject{{
						Name: "cylinder", Parts: []testfixtures.Prism{testfixtures.Disc(0, 0, 18, segments, 10)},
					}}
					instances := make([]testfixtures.ArrangeInstance, count)
					for i := range instances {
						instances[i] = testfixtures.ArrangeInstance{X: 24, Y: 24, Plate: 3}
					}
					data, project := arrangeFixture(b, objects, instances, 3, nil)
					req := AutoArrangeRequest{Mode: ModeArrangeExisting, PlateID: 3, Rotations: []float64{0, 90, 180, 270},
						Options: ArrangeOptions{Brim: "explicit", BrimMM: ptr(8.1), Support: "explicit", SupportMarginMM: ptr(2),
							MinSpacingMM: ptr(3), EdgeMarginMM: ptr(5), PrimeTower: "ignore", ResolutionMM: ptr(1)}}
					b.ReportAllocs()
					b.ResetTimer()
					var planNS, verifyNS, renderNS int64
					for range b.N {
						ctx := context.Background()
						began := time.Now()
						result, err := PlanAutoArrange(ctx, data, project, req)
						if err != nil || !result.Satisfied {
							b.Fatalf("search: %+v, %v", result, err)
						}
						planned := time.Now()
						ev, err := EvaluatePlan(ctx, data, project, result.Plan)
						if err != nil || !ev.Validation.Valid {
							b.Fatalf("validation: %v", err)
						}
						validated := time.Now()
						if image {
							if _, _, err := ev.TopViewPNG(); err != nil {
								b.Fatal(err)
							}
						}
						planNS += planned.Sub(began).Nanoseconds()
						verifyNS += validated.Sub(planned).Nanoseconds()
						renderNS += time.Since(validated).Nanoseconds()
					}
					b.ReportMetric(float64(planNS)/float64(b.N), "plan-ns/op")
					b.ReportMetric(float64(verifyNS)/float64(b.N), "verify-ns/op")
					if image {
						b.ReportMetric(float64(renderNS)/float64(b.N), "png-ns/op")
					}
				})
			}
		}
	}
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

func TestMagicGiftBoxArrangement(t *testing.T) {
	const geometryOptions = `{"brim":"explicit","brim_mm":8.1,"support":"explicit","support_margin_mm":2,"min_spacing_mm":3,"edge_margin_mm":5,"prime_tower":"ignore","resolution_mm":2}`
	opts := options(t, geometryOptions)
	dimensions := [][3]float64{{104.2, 104.2, 132.5}, {64.54, 64.54, 33.54}, {13.4, 13.4, 30}, {79.99, 63.8, 11.6}, {79.99, 63.8, 11.6}, {7.6, 11.5, 1.6}, {7.6, 11.5, 1.6}, {15.45, 65.91, 120}, {18.34, 121, 8.37}, {18.34, 121, 8.37}, {18.34, 121, 8.37}, {18.34, 121, 8.37}}
	objects := []testfixtures.ArrangeObject{disc(38)}
	instances := []testfixtures.ArrangeInstance{{X: 64, Y: 64, Plate: 1}, {X: 64, Y: 192, Plate: 1}, {X: 192, Y: 64, Plate: 1}, {X: 192, Y: 192, Plate: 1}}
	for i, d := range dimensions {
		objects = append(objects, testfixtures.ArrangeObject{Name: fmt.Sprintf("object-%d", i), Paint: true, Extruder: 2,
			Parts: []testfixtures.Prism{testfixtures.Box(-d[0]/2, -d[1]/2, d[0]/2, d[1]/2, d[2])}})
		plate := 3
		if i != 0 && i != 1 && i != 3 && i != 4 {
			plate = 5
		}
		instances = append(instances, testfixtures.ArrangeInstance{Object: i + 1, X: 128, Y: 128, Plate: plate})
	}
	objects = append(objects, testfixtures.ArrangeObject{Name: "box", Parts: []testfixtures.Prism{testfixtures.Box(-49.8, -49.8, 49.8, 49.8, 111)}})
	instances = append(instances, testfixtures.ArrangeInstance{Object: len(objects) - 1, X: 70, Y: 70, Plate: 4})
	members := testfixtures.ArrangeProject(objects, instances, 5, nil)
	for _, object := range []int{12, 20, 24} {
		old := fmt.Sprintf(`(<item objectid="%d"[^>]+transform=")1 0 0 -?0 1`, object)
		members["3D/3dmodel.model"] = regexp.MustCompile(old).ReplaceAllString(members["3D/3dmodel.model"], `${1}1 -1.2246468e-16 -0 -1.2246468e-16 -1`)
	}
	data := testfixtures.Zip(members)
	project, err := OpenProjectArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	source, err := InspectProjectInstances(data, project)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[InstanceIdentity]ProjectInstance{}
	for _, in := range source.Instances {
		byID[in.InstanceIdentity] = in
	}
	for plate, count := range map[int]int{1: 4, 3: 4, 4: 1, 5: 8} {
		t.Run(fmt.Sprint(plate), func(t *testing.T) {
			req := AutoArrangeRequest{Mode: ModeArrangeExisting, PlateID: plate, Rotations: []float64{0}, Options: opts}
			out, ev := runArrange(t, data, project, req)
			again, err := PlanAutoArrange(context.Background(), data, project, req)
			h1, _ := PlanHash(out.Plan)
			h2, _ := PlanHash(again.Plan)
			if err != nil || h1 != h2 || out.Achieved != count || out.Plan.NewCopies() != 0 || !out.Satisfied ||
				len(ev.After.Instances) != len(source.Instances) || !ev.Validation.BoundsOnly {
				t.Fatalf("result=%+v, validation=%+v err=%v", out, ev.Validation, err)
			}
			for _, p := range out.Plan.Placements {
				old := byID[p.InstanceIdentity]
				if !linearEqual(p.Transform, old.Transform) || p.Transform[11] != old.Transform[11] ||
					(plate == 1 && p.Transform != old.Transform) ||
					(plate == 4 && (p.PositionMM.X != 128 || p.PositionMM.Y != 128)) {
					t.Fatalf("unexpected placement: %+v", p)
				}
				if out.Plan.Area.ObjectAllowanceMM[strconv.Itoa(p.ObjectID)] != 10.1 {
					t.Fatalf("expected combined brim and support allowance")
				}
				if (plate == 3 || plate == 5) && p.PositionMM == *old.PlatePosition {
					t.Fatalf("overlapping starting position retained")
				}
			}
			if plate == 3 && (len(out.TranslationOnly) != 1 || out.TranslationOnly[0].ObjectID != 12) {
				t.Fatalf("missing mirror metadata: %+v", out.TranslationOnly)
			}
		})
	}
}

func TestArrangeInternalBudgetAndExternalCancellation(t *testing.T) {
	data, p := arrangeFixture(t, []testfixtures.ArrangeObject{disc(18)}, []testfixtures.ArrangeInstance{{Plate: 1, X: 128, Y: 128}}, 1, nil)
	req := AutoArrangeRequest{Mode: ModeArrangeExisting, PlateID: 1, SearchBudget: time.Nanosecond}
	out, err := PlanAutoArrange(context.Background(), data, p, req)
	if err != nil || out.Status != "time_budget_exceeded" || out.Satisfied || len(out.Plan.Placements) != 0 {
		t.Fatalf("internal budget: out=%+v, err=%v", out, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := PlanAutoArrange(ctx, data, p, req); !errors.Is(err, context.Canceled) {
		t.Fatalf("external cancellation: %v", err)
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
