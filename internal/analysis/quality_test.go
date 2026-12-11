package analysis

import (
	"bytes"
	"context"
	"image/png"
	"testing"
)

func TestViewportAndToolPaths(t *testing.T) {
	r, s, e := ParseLayers(context.Background(), []byte("G90\nM83\nG1 X0 Y0\n; CHANGE_LAYER\n; FEATURE: Support\nT2\nG1 X10 E1 F600\n"), 1)
	if e != nil {
		t.Fatal(e)
	}
	if r.SupportLayers != 1 || r.SupportTotalMM != 10 || r.Layers[0].ToolPathMM["2"] != 10 || s[0].speed != 10 {
		t.Fatalf("unexpected %+v", r)
	}
	view := Bounds{2, -2, 8, 2}
	b, v, e := RenderLayerWithOptions(s, RenderOptions{Mode: "filament", View: &view, ToolColors: map[string]string{"2": "#123456"}})
	if e != nil || v != view {
		t.Fatalf("view failed %v", e)
	}
	im, e := png.Decode(bytes.NewReader(b))
	if e != nil {
		t.Fatal(e)
	}
	rr, gg, bb, _ := im.At(384, 384).RGBA()
	if rr>>8 != 0x12 || gg>>8 != 0x34 || bb>>8 != 0x56 {
		t.Fatal("wrong filament color")
	}
}
func TestMatrixTolerance(t *testing.T) {
	a := "1 0 0 0 0 1 0 0 0 0 1 0 0 0 0 1"
	if !matrixNear(a, "1 0 0 0.00000001 0 1 0 0 0 0 1 0 0 0 0 1") {
		t.Fatal("noise not ignored")
	}
	if matrixNear(a, "1 0 0 0 0 1 0 0 0 0 2 0 0 0 0 1") {
		t.Fatal("scale change ignored")
	}
}
