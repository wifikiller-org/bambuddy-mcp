package analysis

import (
	"math"
	"strings"
	"testing"
)

func TestAffineTranslationPreservesLinearMatrix(t *testing.T) {
	for _, tc := range []struct {
		name, linear  string
		mirror, shear bool
	}{
		{"identity", "1 0 0 0 1 0 0 0 1", false, false},
		{"rotation", "0 1 0 -1 0 0 0 0 1", false, false},
		{"mirror X", "-1 0 0 0 1 0 0 0 1", true, false},
		{"mirror Y", "1 0 0 0 -1 0 0 0 1", true, false},
		{"mirror Z", "1 0 0 0 1 0 0 0 -1", true, false},
		{"mirror rotation", "0 1 0 1 0 0 0 0 1", true, false},
		{"scale", "2 0 0 0 3 0 0 0 4", false, false},
		{"mirror scale", "2 0 0 0 -3 0 0 0 4", true, false},
		{"shear", "1 .25 0 0 1 0 0 0 1", false, true},
		{"small coefficients", "1 -1.2246468e-16 -0 -1.2246468e-16 -1 0 0 0 1", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := transform(tc.linear + " 99999 -99999 -0")
			if err != nil {
				t.Fatal(err)
			}
			in := ProjectInstance{Transform: m, Rotation: rotationXYZ(m), unitScale: 1}
			det, mirrored, shear, err := in.LinearProperties()
			if err != nil || mirrored != tc.mirror || shear != tc.shear || (det < 0) != tc.mirror {
				t.Fatalf("det=%g mirrored=%v shear=%v err=%v", det, mirrored, shear, err)
			}
			for _, dx := range []float64{.125, 1, -1.125} {
				moved, err := (InstanceMotion{Translate: &XYZ{X: dx}, Rotate: &XYZ{}}).apply(in)
				if err != nil || !linearEqual(m, moved) || !math.Signbit(moved[11]) || moved[9] != in.Transform[9]+dx {
					t.Fatalf("input=%v moved=%v err=%v", in.Transform, moved, err)
				}
				in.Transform = moved
			}
			if in.Transform != m {
				t.Fatal("round trip drift")
			}
			if tc.mirror || tc.shear {
				if _, err := (InstanceMotion{Rotate: &XYZ{Z: 90}}).apply(in); err == nil {
					t.Fatal("unsupported rotation accepted")
				}
			}
		})
	}
}

func TestAffineTranslationRejectsInvalidMatricesAndDeltas(t *testing.T) {
	for _, raw := range []string{"NaN", "+Inf", "nope"} {
		if _, err := transform(raw + " 0 0 0 1 0 0 0 1 0 0 0"); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	if _, err := transform("1 0 0"); err == nil {
		t.Fatal("accepted a short matrix")
	}
	for _, tc := range []struct {
		linear string
		delta  float64
		reason string
	}{
		{"1 0 0 1 0 0 0 0 1", 1, "singular"},
		{"1e200 0 0 0 1e200 0 0 0 1e200", 1, "numerically unsupported"},
		{"1 0 0 0 1 0 0 0 1", math.NaN(), "translation"},
		{"1 0 0 0 1 0 0 0 1", math.Inf(1), "translation"},
	} {
		m, err := transform(tc.linear + " 0 0 0")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := (InstanceMotion{Translate: &XYZ{X: tc.delta}}).apply(ProjectInstance{Transform: m, unitScale: 1}); err == nil || !strings.Contains(err.Error(), tc.reason) {
			t.Fatalf("wanted %s, got %v", tc.reason, err)
		}
	}
}
