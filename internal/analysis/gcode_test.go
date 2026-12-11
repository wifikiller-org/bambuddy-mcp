package analysis

import (
	"bytes"
	"context"
	"image/png"
	"math"
	"testing"
)

func TestLayerPaths(t *testing.T) {
	g := []byte("G90\nM83\nG1 X0 Y0 Z0.2\n; CHANGE_LAYER\n; Z_HEIGHT: 0.2\n; FEATURE: Outer wall\nG1 X10 E1\n; FEATURE: Support\nG1 Y5 E1\nG1 X0\n; CHANGE_LAYER\n; Z_HEIGHT: 0.4\nM82\nG92 E0\n; FEATURE: Inner wall\nG1 X5 E1\nG2 X6 Y6 E2\n")
	r, s, e := ParseLayers(context.Background(), g, 1)
	if e != nil {
		t.Fatal(e)
	}
	if r.Layers[0].Tools["0"] != 2 {
		t.Fatal("wrong tool count")
	}
	if len(r.Layers) != 2 || r.Layers[0].ModelMM != 10 || r.Layers[0].SupportMM != 5 || r.Layers[0].TravelMM != 10 || r.Layers[1].ModelMM != 5 || r.UnsupportedArcs != 1 {
		t.Fatalf("unexpected %+v", r)
	}
	b, e := RenderLayer(s, false)
	if e != nil {
		t.Fatal(e)
	}
	cfg, e := png.DecodeConfig(bytes.NewReader(b))
	if e != nil || cfg.Width != 768 {
		t.Fatal("invalid preview")
	}
}
func TestNoLayers(t *testing.T) {
	if _, _, e := ParseLayers(context.Background(), []byte("G1 X10"), 0); e == nil {
		t.Fatal("missing markers accepted")
	}
}

func TestXYArcs(t *testing.T) {
	g := []byte("G90\nM83\nG1 X10 Y0\n; CHANGE_LAYER\n; FEATURE: Outer wall\nG3 X0 Y10 I-10 J0 E1\nG2 X10 Y0 I0 J-10 E1\nG2 I-10 J0 E1\nG18\nG2 X0 Y0 I-5 E1\n")
	r, s, e := ParseLayers(context.Background(), g, 1)
	if e != nil {
		t.Fatal(e)
	}
	if r.RenderedArcs != 3 || r.UnsupportedArcs != 1 || r.Layers[0].ExtrusionMoves != 3 {
		t.Fatalf("wrong counts: %+v", r)
	}
	if math.Abs(r.Layers[0].ModelMM-30*math.Pi) > 1e-6 {
		t.Fatalf("wrong arc length: %f", r.Layers[0].ModelMM)
	}
	if len(s) < 100 {
		t.Fatal("arc chords missing")
	}
}
func TestInvalidArcCenter(t *testing.T) {
	if _, ok := makeXYArc(0, 0, 10, 0, 0, 1, false); ok {
		t.Fatal("invalid radius accepted")
	}
}
