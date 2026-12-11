package analysis

import (
	"math"
	"testing"
)

func TestCircleFit(t *testing.T) {
	p := []point2{}
	for i := 0; i < 64; i++ {
		a := float64(i) * 2 * math.Pi / 64
		p = append(p, point2{3 + 10*math.Cos(a), 7 + 10*math.Sin(a)})
	}
	b, ok := circle(p, 2)
	if !ok || math.Abs(b.Diameter-20) > 0.001 || math.Abs(b.X-3) > 0.001 {
		t.Fatalf("bad fit: %+v", b)
	}
}
func TestGeometryTransform(t *testing.T) {
	m, e := transform("2 0 0 0 3 0 0 0 4 5 6 7")
	if e != nil {
		t.Fatal(e)
	}
	if v := m.apply(vertex{1, 2, 3}); v != (vertex{7, 12, 19}) {
		t.Fatalf("bad transform: %+v", v)
	}
}
