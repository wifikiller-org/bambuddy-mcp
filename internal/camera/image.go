// Package camera implements bounded, read-only camera frame processing.
package camera

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
)

const (
	MaxBytes  = 4 << 20
	MaxPixels = 4096 * 2160
	MaxSide   = 4096
)

type Options struct {
	Format    string `json:"format,omitempty" jsonschema:"jpeg (default) or png"`
	MaxWidth  int    `json:"max_width,omitempty" jsonschema:"Optional bounding width 1..4096; never upscales"`
	MaxHeight int    `json:"max_height,omitempty" jsonschema:"Optional bounding height 1..4096; preserves aspect ratio"`
	Quality   int    `json:"quality,omitempty" jsonschema:"JPEG quality 1..100; default 90; not applicable to PNG"`
}

func (o Options) Validate() error {
	if o.Format != "" && o.Format != "jpeg" && o.Format != "png" {
		return fmt.Errorf("format must be jpeg or png")
	}
	if o.MaxWidth < 0 || o.MaxWidth > MaxSide || o.MaxHeight < 0 || o.MaxHeight > MaxSide || o.Quality < 0 || o.Quality > 100 {
		return fmt.Errorf("invalid camera size or quality")
	}
	if o.Format == "png" && o.Quality != 0 {
		return fmt.Errorf("quality is only supported for JPEG")
	}
	return nil
}

func Decode(data []byte) (image.Image, error) {
	if len(data) == 0 || len(data) > MaxBytes {
		return nil, fmt.Errorf("camera image must be 1..%d bytes", MaxBytes)
	}
	cfg, kind, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (kind != "jpeg" && kind != "png") {
		return nil, fmt.Errorf("camera image must be valid JPEG or PNG")
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > MaxSide || cfg.Height > MaxSide || cfg.Width > MaxPixels/cfg.Height {
		return nil, fmt.Errorf("camera image dimensions exceed limits")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("camera image decoding failed")
	}
	return img, nil
}

type boundedBuffer struct{ buffer bytes.Buffer }

func (b *boundedBuffer) Len() int      { return b.buffer.Len() }
func (b *boundedBuffer) Bytes() []byte { return b.buffer.Bytes() }

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if len(p) > MaxBytes-b.Len() {
		return 0, fmt.Errorf("camera image exceeds %d bytes", MaxBytes)
	}
	return b.buffer.Write(p)
}

// Encode flattens transparency onto black and returns the decoded output, so
// metrics describe the delivered frame even after lossy JPEG encoding.
func Encode(img image.Image, o Options) ([]byte, string, image.Image, error) {
	if err := o.Validate(); err != nil {
		return nil, "", nil, err
	}
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	scale := 1.0
	if o.MaxWidth > 0 {
		scale = math.Min(scale, float64(o.MaxWidth)/float64(w))
	}
	if o.MaxHeight > 0 {
		scale = math.Min(scale, float64(o.MaxHeight)/float64(h))
	}
	nw, nh := max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale))
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		for x := 0; x < nw; x++ {
			r, g, b, _ := img.At(bounds.Min.X+x*w/nw, bounds.Min.Y+y*h/nh).RGBA()
			dst.SetRGBA(x, y, color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), 255})
		}
	}
	var out boundedBuffer
	mime := "image/jpeg"
	var err error
	if o.Format == "png" {
		mime = "image/png"
		err = png.Encode(&out, dst)
	} else {
		q := o.Quality
		if q == 0 {
			q = 90
		}
		err = jpeg.Encode(&out, dst, &jpeg.Options{Quality: q})
	}
	if err != nil {
		return nil, "", nil, err
	}
	decoded, err := Decode(out.Bytes())
	return out.Bytes(), mime, decoded, err
}

func Hash(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

type ROI struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

func (r ROI) Validate(w, h int) error {
	if r.X < 0 || r.Y < 0 || r.Width < 1 || r.Height < 1 || r.X > w || r.Y > h || r.Width > w-r.X || r.Height > h-r.Y {
		return fmt.Errorf("ROI must be a nonempty rectangle inside the delivered image")
	}
	return nil
}

type Statistics struct {
	Mean   float64 `json:"mean"`
	Median float64 `json:"median"`
	StdDev float64 `json:"stddev"`
	Min    float64 `json:"min"`
	Max    float64 `json:"max"`
}

type Metrics struct {
	ROI                  ROI            `json:"roi"`
	Pixels               int            `json:"pixels"`
	Luminance            Statistics     `json:"luminance"`
	Percentiles          map[string]int `json:"percentiles"`
	DynamicRange         int            `json:"dynamic_range"`
	RMSContrast          float64        `json:"rms_contrast"`
	DarkFraction         float64        `json:"dark_fraction"`
	BrightFraction       float64        `json:"bright_fraction"`
	ClippedBlackFraction float64        `json:"clipped_black_fraction"`
	ClippedWhiteFraction float64        `json:"clipped_white_fraction"`
	RGB                  [3]Statistics  `json:"rgb"`
	LaplacianVariance    *float64       `json:"laplacian_variance"`
	Grid                 [3][3]*float64 `json:"luminance_grid_3x3"`
	Histogram            []int          `json:"histogram,omitempty"`
}

func percentile(hist []int, n int, p float64) int {
	target, seen := max(1, int(math.Ceil(p*float64(n)))), 0
	for v, count := range hist {
		seen += count
		if seen >= target {
			return v
		}
	}
	return 255
}

func stats(hist []int, n int) Statistics {
	sum, squares := 0.0, 0.0
	lo, hi := 255, 0
	for v, count := range hist {
		if count > 0 {
			lo, hi = min(lo, v), max(hi, v)
		}
		sum += float64(v * count)
		squares += float64(v*v) * float64(count)
	}
	mean := sum / float64(n)
	return Statistics{mean, float64(percentile(hist, n, .5)), math.Sqrt(math.Max(0, squares/float64(n)-mean*mean)), float64(lo), float64(hi)}
}

func Analyze(img image.Image, roi *ROI, histogram bool) (Metrics, error) {
	b := img.Bounds()
	r := ROI{Width: b.Dx(), Height: b.Dy()}
	if roi != nil {
		r = *roi
	}
	if err := r.Validate(b.Dx(), b.Dy()); err != nil {
		return Metrics{}, err
	}
	n := r.Width * r.Height
	out := Metrics{ROI: r, Pixels: n, Percentiles: map[string]int{}}
	luma := make([]uint8, n)
	hist := make([]int, 256)
	var rgb [3][256]int
	var gridSum [3][3]float64
	var gridCount [3][3]int
	dark, bright, black, white := 0, 0, 0, 0
	for y := 0; y < r.Height; y++ {
		for x := 0; x < r.Width; x++ {
			pr, pg, pb, _ := img.At(b.Min.X+r.X+x, b.Min.Y+r.Y+y).RGBA()
			cr, cg, cb := int(pr>>8), int(pg>>8), int(pb>>8)
			v := int(math.Round(.2126*float64(cr) + .7152*float64(cg) + .0722*float64(cb)))
			luma[y*r.Width+x] = uint8(v)
			hist[v]++
			rgb[0][cr]++
			rgb[1][cg]++
			rgb[2][cb]++
			gy, gx := min(2, y*3/r.Height), min(2, x*3/r.Width)
			gridSum[gy][gx] += float64(v)
			gridCount[gy][gx]++
			if v <= 32 {
				dark++
			}
			if v >= 223 {
				bright++
			}
			if v <= 1 {
				black++
			}
			if v >= 254 {
				white++
			}
		}
	}
	out.Luminance = stats(hist, n)
	for i := range rgb {
		out.RGB[i] = stats(rgb[i][:], n)
	}
	for _, p := range []int{1, 5, 50, 95, 99} {
		out.Percentiles[fmt.Sprintf("p%d", p)] = percentile(hist, n, float64(p)/100)
	}
	out.DynamicRange = out.Percentiles["p99"] - out.Percentiles["p1"]
	out.RMSContrast = out.Luminance.StdDev / 255
	out.DarkFraction, out.BrightFraction = float64(dark)/float64(n), float64(bright)/float64(n)
	out.ClippedBlackFraction, out.ClippedWhiteFraction = float64(black)/float64(n), float64(white)/float64(n)
	for y := range gridSum {
		for x := range gridSum[y] {
			if gridCount[y][x] > 0 {
				v := gridSum[y][x] / float64(gridCount[y][x])
				out.Grid[y][x] = &v
			}
		}
	}
	if r.Width >= 3 && r.Height >= 3 {
		sum, sq, count := 0.0, 0.0, 0
		for y := 1; y < r.Height-1; y++ {
			for x := 1; x < r.Width-1; x++ {
				i := y*r.Width + x
				v := float64(int(luma[i-1]) + int(luma[i+1]) + int(luma[i-r.Width]) + int(luma[i+r.Width]) - 4*int(luma[i]))
				sum, sq, count = sum+v, sq+v*v, count+1
			}
		}
		v := math.Max(0, sq/float64(count)-math.Pow(sum/float64(count), 2))
		out.LaplacianVariance = &v
	}
	if histogram {
		out.Histogram = hist
	}
	return out, nil
}
