package camera

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"testing"
)

func TestSyntheticMetrics(t *testing.T) {
	for _, value := range []uint8{0, 255} {
		img := image.NewGray(image.Rect(0, 0, 9, 9))
		for i := range img.Pix {
			img.Pix[i] = value
		}
		m, err := Analyze(img, nil, true)
		if err != nil || m.Luminance.Mean != float64(value) || m.Luminance.StdDev != 0 || m.Percentiles["p99"] != int(value) || m.DynamicRange != 0 || m.RMSContrast != 0 || m.LaplacianVariance == nil || *m.LaplacianVariance != 0 || m.Histogram[value] != 81 {
			t.Fatalf("constant %d: %+v %v", value, m, err)
		}
		for _, row := range m.Grid {
			for _, cell := range row {
				if cell == nil || *cell != float64(value) {
					t.Fatalf("constant grid: %v", m.Grid)
				}
			}
		}
		if (value == 0 && (m.DarkFraction != 1 || m.ClippedBlackFraction != 1 || m.BrightFraction != 0)) ||
			(value == 255 && (m.BrightFraction != 1 || m.ClippedWhiteFraction != 1 || m.DarkFraction != 0)) {
			t.Fatalf("clipping: %+v", m)
		}
	}
	gradient := image.NewGray(image.Rect(0, 0, 256, 3))
	for y := 0; y < 3; y++ {
		for x := 0; x < 256; x++ {
			gradient.SetGray(x, y, color.Gray{uint8(x)})
		}
	}
	m, err := Analyze(gradient, nil, true)
	if err != nil || m.Luminance.Mean != 127.5 || m.Luminance.Median != 127 || m.Percentiles["p1"] != 2 || m.Percentiles["p5"] != 12 || m.Percentiles["p95"] != 243 || m.Percentiles["p99"] != 253 || m.DynamicRange != 251 {
		t.Fatalf("gradient: %+v %v", m, err)
	}
	if math.Abs(m.Luminance.StdDev-math.Sqrt(65535.0/12)) > 1e-8 || m.DarkFraction != 33.0/256 || m.BrightFraction != 33.0/256 || m.ClippedBlackFraction != 2.0/256 || m.ClippedWhiteFraction != 2.0/256 {
		t.Fatalf("gradient fractions/statistics: %+v", m)
	}
	for _, count := range m.Histogram {
		if count != 3 {
			t.Fatal("gradient histogram mismatch")
		}
	}
}

func TestContrastRGBAndROI(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 6, 6))
	for y := 0; y < 6; y++ {
		for x := 0; x < 6; x++ {
			v := uint8((x + y) % 2 * 255)
			img.SetRGBA(x, y, color.RGBA{v, v, v, 255})
		}
	}
	m, err := Analyze(img, nil, false)
	if err != nil || m.Luminance.Mean != 127.5 || m.Luminance.StdDev != 127.5 || m.RMSContrast != .5 || m.LaplacianVariance == nil || *m.LaplacianVariance != 1040400 || m.Histogram != nil {
		t.Fatalf("checkerboard: %+v %v", m, err)
	}
	img.SetRGBA(0, 0, color.RGBA{255, 0, 0, 255})
	m, err = Analyze(img, &ROI{0, 0, 1, 1}, true)
	if err != nil || m.Luminance.Mean != 54 || m.RGB[0].Mean != 255 || m.RGB[1].Mean != 0 || m.RGB[2].Mean != 0 || m.LaplacianVariance != nil || m.Pixels != 1 || m.Grid[1][1] != nil {
		t.Fatalf("red ROI: %+v %v", m, err)
	}
	for _, roi := range []ROI{{-1, 0, 1, 1}, {0, 0, 0, 1}, {5, 5, 2, 1}, {math.MaxInt, 0, 2, 1}} {
		if _, err := Analyze(img, &roi, false); err == nil {
			t.Fatalf("accepted ROI %+v", roi)
		}
	}
}

func TestImageValidationAndScaling(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 200, 100))
	img.SetGray(0, 0, color.Gray{255})
	for _, options := range []Options{{Format: "png", MaxWidth: 51}, {Format: "jpeg", MaxHeight: 25, Quality: 85}} {
		data, mime, decoded, err := Encode(img, options)
		if err != nil || len(data) == 0 || mime != "image/"+options.Format || decoded.Bounds().Dx() > 51 || decoded.Bounds().Dy() != 25 {
			t.Fatalf("scale %+v: %v %v", options, decoded, err)
		}

		if len(Hash(data)) != 64 {
			t.Fatal("missing frame digest")
		}
	}
	_, _, decoded, err := Encode(img, Options{MaxWidth: 1000, MaxHeight: 1000})
	if err != nil || decoded.Bounds().Dx() != 200 {
		t.Fatal("upscaled source")
	}
	for _, invalid := range [][]byte{nil, []byte("not an image"), make([]byte, MaxBytes+1)} {
		if _, err := Decode(invalid); err == nil {
			t.Fatal("accepted invalid image")
		}
	}
	large := image.NewGray(image.Rect(0, 0, MaxSide+1, 1))
	var out bytes.Buffer
	if err := png.Encode(&out, large); err != nil {
		t.Fatal(err)
	}
	if _, err := Decode(out.Bytes()); err == nil {
		t.Fatal("accepted oversized dimensions")
	}
	for _, options := range []Options{{Format: "gif"}, {MaxWidth: -1}, {MaxHeight: MaxSide + 1}, {Quality: 101}, {Format: "png", Quality: 80}} {
		if options.Validate() == nil {
			t.Fatalf("accepted options %+v", options)
		}
	}
	var bounded boundedBuffer
	if _, err := bounded.Write(make([]byte, MaxBytes+1)); err == nil || bounded.Len() != 0 {
		t.Fatal("output ceiling not enforced")
	}
}

func TestDecodedRGBIsNotRangeExpandedAgain(t *testing.T) {
	for _, value := range []uint8{16, 128, 235} {
		img := image.NewGray(image.Rect(0, 0, 3, 3))
		for i := range img.Pix {
			img.Pix[i] = value
		}
		_, _, delivered, err := Encode(img, Options{Format: "png"})
		if err != nil {
			t.Fatal(err)
		}
		m, err := Analyze(delivered, nil, false)
		if err != nil || m.Luminance.Mean != float64(value) {
			t.Fatalf("decoded RGB was expanded again: %d -> %v (%v)", value, m.Luminance.Mean, err)
		}
	}
}
