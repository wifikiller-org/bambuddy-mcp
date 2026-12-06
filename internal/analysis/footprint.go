package analysis

import (
	"cmp"
	"context"
	"math"
	"slices"
)

// A bandShape is the XY projection of a triangulated mesh, stored as the
// exact union of projected x-ranges inside horizontal bands of height h.
// Band k covers y in [k*h, (k+1)*h). Every point of the true projection lies
// inside the stored spans, so overlap and distance tests on bands are
// conservative: they never miss a real contact. Concave notches and
// through-holes remain as gaps between spans.
type bandShape struct {
	h    float64
	k0   int
	rows [][]span
	// blockedOutside marks every band outside rows as fully occupied. It is
	// used for the plate occupancy grid.
	blockedOutside bool
}

type span struct{ A, B float64 }

const (
	bandEpsilon = 1e-6
	maxBands    = 200000
)

func (s *bandShape) k1() int { return s.k0 + len(s.rows) }

var fullSpan = []span{{math.Inf(-1), math.Inf(1)}}

func (s *bandShape) row(k int) []span {
	if k < s.k0 || k >= s.k1() {
		if s.blockedOutside {
			return fullSpan
		}
		return nil
	}
	return s.rows[k-s.k0]
}

func (s *bandShape) empty() bool {
	for _, r := range s.rows {
		if len(r) > 0 {
			return false
		}
	}
	return true
}

// extent returns the x-range and occupied band range of the shape.
func (s *bandShape) extent() (minX, maxX float64, kMin, kMax int, ok bool) {
	minX, maxX = math.Inf(1), math.Inf(-1)
	kMin, kMax = math.MaxInt, math.MinInt
	for i, r := range s.rows {
		if len(r) == 0 {
			continue
		}
		minX = math.Min(minX, r[0].A)
		maxX = math.Max(maxX, r[len(r)-1].B)
		kMin = min(kMin, s.k0+i)
		kMax = max(kMax, s.k0+i)
		ok = true
	}
	return
}

func (s *bandShape) area() float64 {
	var a float64
	for _, r := range s.rows {
		for _, v := range r {
			a += v.B - v.A
		}
	}
	return a * s.h
}

func mergeSpans(in []span) []span {
	if len(in) < 2 {
		return in
	}
	slices.SortFunc(in, func(a, b span) int {
		if c := cmp.Compare(a.A, b.A); c != 0 {
			return c
		}
		return cmp.Compare(a.B, b.B)
	})
	out := in[:1]
	for _, v := range in[1:] {
		last := &out[len(out)-1]
		if v.A <= last.B+1e-9 {
			last.B = math.Max(last.B, v.B)
			continue
		}
		out = append(out, v)
	}
	return out
}

type tri2 [3]point2

// bandTolerance (in bands) absorbs floating-point noise from transforms so a
// vertex on a band boundary does not add a spurious band.
const bandTolerance = 1e-7

func bandRange(lo, hi, h float64) (int, int) {
	a := int(math.Floor(lo/h + bandTolerance))
	b := int(math.Floor(hi/h - bandTolerance))
	return a, max(a, b)
}

// slabX returns the x-range of the triangle intersected with y in [y0, y1].
func slabX(t tri2, y0, y1 float64) (float64, float64, bool) {
	lo, hi := math.Inf(1), math.Inf(-1)
	for i := range 3 {
		p, q := t[i], t[(i+1)%3]
		if p.Y >= y0 && p.Y <= y1 {
			lo, hi = math.Min(lo, p.X), math.Max(hi, p.X)
		}
		if p.Y == q.Y {
			continue
		}
		for _, y := range [2]float64{y0, y1} {
			if (y-p.Y)*(y-q.Y) <= 0 {
				x := p.X + (y-p.Y)/(q.Y-p.Y)*(q.X-p.X)
				lo, hi = math.Min(lo, x), math.Max(hi, x)
			}
		}
	}
	return lo, hi, lo <= hi
}

// projectBands builds the band union of all projected triangles. Vertical
// faces project to segments and are included, so walls bound the footprint.
func projectBands(ctx context.Context, tris []tri2, h float64) (bandShape, error) {
	out := bandShape{h: h}
	if len(tris) == 0 {
		return out, errEmptyFootprint
	}
	minY, maxY := math.Inf(1), math.Inf(-1)
	for i, t := range tris {
		if i%8192 == 0 {
			if err := ctx.Err(); err != nil {
				return out, err
			}
		}
		for _, p := range t {
			minY, maxY = math.Min(minY, p.Y), math.Max(maxY, p.Y)
		}
	}
	k0, kLast := bandRange(minY, maxY, h)
	if kLast-k0+1 > maxBands {
		return out, errFootprintTooLarge
	}
	out.k0 = k0
	out.rows = make([][]span, kLast-k0+1)
	for i, t := range tris {
		if i%128 == 0 {
			if err := ctx.Err(); err != nil {
				return out, err
			}
		}
		lo, hi := math.Min(t[0].Y, math.Min(t[1].Y, t[2].Y)), math.Max(t[0].Y, math.Max(t[1].Y, t[2].Y))
		a, b := bandRange(lo, hi, h)
		a, b = max(a, k0), min(b, kLast)
		for k := a; k <= b; k++ {
			if k-a > 0 && (k-a)%1024 == 0 {
				if err := ctx.Err(); err != nil {
					return out, err
				}
			}
			x0, x1, ok := slabX(t, (float64(k)-bandTolerance)*h, (float64(k+1)+bandTolerance)*h)
			if ok {
				row := &out.rows[k-k0]
				*row = append(*row, span{x0, x1})
				if len(*row) > 256 {
					*row = mergeSpans(*row)
				}
			}
		}
	}
	for i := range out.rows {
		out.rows[i] = mergeSpans(out.rows[i])
	}
	return out, nil
}

// dilate returns a conservative superset of the Minkowski sum with a disk of
// radius d: rows j are widened by sqrt(d²-g²), where g is the smallest
// vertical gap between band i and band j.
func (s *bandShape) dilate(ctx context.Context, d float64) (bandShape, error) {
	if err := ctx.Err(); err != nil {
		return bandShape{}, err
	}
	if d <= 0 {
		// Dilation callers only read these rows.
		return *s, nil
	}
	K := int(math.Ceil(d / s.h))
	out := bandShape{h: s.h, k0: s.k0 - K, rows: make([][]span, len(s.rows)+2*K), blockedOutside: s.blockedOutside}
	for i := range out.rows {
		if i%32 == 0 {
			if err := ctx.Err(); err != nil {
				return bandShape{}, err
			}
		}
		k := out.k0 + i
		var acc []span
		for j := k - K; j <= k+K; j++ {
			g := float64(max(0, abs(k-j)-1)) * s.h
			if g >= d {
				continue
			}
			if (j-k+K)%64 == 0 {
				if err := ctx.Err(); err != nil {
					return bandShape{}, err
				}
			}
			r := math.Sqrt(d*d - g*g)
			for i, v := range s.row(j) {
				if i > 0 && i%1024 == 0 {
					if err := ctx.Err(); err != nil {
						return bandShape{}, err
					}
				}
				acc = append(acc, span{v.A - r, v.B + r})
			}
		}
		out.rows[i] = mergeSpans(acc)
	}
	return out, ctx.Err()
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func (s *bandShape) clone() bandShape {
	out := *s
	out.rows = make([][]span, len(s.rows))
	for i, r := range s.rows {
		out.rows[i] = append([]span(nil), r...)
	}
	return out
}

// add merges shape o, shifted by tx and m bands, into s. Rows outside the
// existing range of s are ignored when s is an occupancy grid.
func (s *bandShape) add(o *bandShape, tx float64, m int) {
	if !s.blockedOutside {
		lo, hi := min(s.k0, o.k0+m), max(s.k1(), o.k1()+m)
		if len(s.rows) == 0 {
			lo, hi = o.k0+m, o.k1()+m
		}
		if lo != s.k0 || hi != s.k1() {
			rows := make([][]span, hi-lo)
			for i, r := range s.rows {
				rows[s.k0+i-lo] = r
			}
			s.rows, s.k0 = rows, lo
		}
	}
	for i, r := range o.rows {
		k := o.k0 + i + m
		if k < s.k0 || k >= s.k1() || len(r) == 0 {
			continue
		}
		row := append([]span(nil), s.rows[k-s.k0]...)
		for _, v := range r {
			row = append(row, span{v.A + tx, v.B + tx})
		}
		s.rows[k-s.k0] = mergeSpans(row)
	}
}

// forbiddenX lists the open translation ranges in which shape c, moved by m
// bands, would overlap the occupied spans of o. It reports false when a row
// of c falls on a fully blocked band.
func forbiddenX(c, o *bandShape, m int, buf []span) ([]span, bool) {
	buf = buf[:0]
	for i, r := range c.rows {
		if len(r) == 0 {
			continue
		}
		occupied := o.row(c.k0 + i + m)
		for _, b := range occupied {
			if math.IsInf(b.A, -1) && math.IsInf(b.B, 1) {
				return buf, false
			}
			for _, a := range r {
				buf = append(buf, span{b.A - a.B - bandEpsilon, b.B - a.A + bandEpsilon})
			}
		}
	}
	return buf, true
}

// allowedX returns the closed complement of the open forbidden ranges.
func allowedX(forbidden []span) []span {
	slices.SortFunc(forbidden, func(a, b span) int { return cmp.Compare(a.A, b.A) })
	var out []span
	cursor := math.Inf(-1)
	for _, f := range forbidden {
		if f.A >= cursor && !(math.IsInf(cursor, -1) && math.IsInf(f.A, -1)) {
			out = append(out, span{cursor, f.A})
		}
		cursor = math.Max(cursor, f.B)
	}
	if !math.IsInf(cursor, 1) {
		out = append(out, span{cursor, math.Inf(1)})
	}
	return out
}

// allowedWithin is allowedX restricted to [lo, hi]; ranges outside the
// window are dropped before sorting.
func allowedWithin(forbidden []span, lo, hi float64) []span {
	kept := forbidden[:0]
	for _, f := range forbidden {
		if f.B > lo && f.A < hi {
			kept = append(kept, f)
		}
	}
	var out []span
	for _, iv := range allowedX(kept) {
		if a, b := math.Max(iv.A, lo), math.Min(iv.B, hi); a <= b {
			out = append(out, span{a, b})
		}
	}
	return out
}

// validationTolerance lets the independent validator accept placements the
// planner put exactly on an ε-widened boundary despite float noise.
const validationTolerance = 1e-4

// fitsAt reports whether c at (tx, m) avoids every occupied span of o.
func fitsAt(c, o *bandShape, tx float64, m int) bool {
	return fitsWithin(c, o, tx, m, bandEpsilon)
}

// fitsWithin is fitsAt with an explicit tolerance; negative values accept
// intrusions up to that depth.
func fitsWithin(c, o *bandShape, tx float64, m int, eps float64) bool {
	for i, r := range c.rows {
		if len(r) == 0 {
			continue
		}
		for _, b := range o.row(c.k0 + i + m) {
			for _, a := range r {
				if tx > b.A-a.B-eps && tx < b.B-a.A+eps {
					return false
				}
			}
		}
	}
	return true
}

// bandDistance is a lower bound of the XY distance between a at (ax, am) and
// b at (bx, bm). Pairs beyond limit return limit.
func bandDistance(a *bandShape, ax float64, am int, b *bandShape, bx float64, bm int, limit float64) float64 {
	best := limit
	K := int(math.Ceil(limit/a.h)) + 1
	for i, ra := range a.rows {
		if len(ra) == 0 {
			continue
		}
		ka := a.k0 + i + am
		for kb := ka - K; kb <= ka+K; kb++ {
			g := float64(max(0, abs(ka-kb)-1)) * a.h
			if g >= best {
				continue
			}
			for _, vb := range b.row(kb - bm) {
				for _, va := range ra {
					gx := math.Max(0, math.Max((va.A+ax)-(vb.B+bx), (vb.A+bx)-(va.B+ax)))
					best = math.Min(best, math.Hypot(gx, g))
					if best == 0 {
						return 0
					}
				}
			}
		}
	}
	return best
}

// overlaps reports a conservative overlap of a at (ax, am) and b at (bx, bm).
func overlaps(a *bandShape, ax float64, am int, b *bandShape, bx float64, bm int) bool {
	for i, ra := range a.rows {
		k := a.k0 + i + am
		for _, vb := range b.row(k - bm) {
			for _, va := range ra {
				if va.A+ax < vb.B+bx-bandEpsilon && vb.A+bx < va.B+ax-bandEpsilon {
					return true
				}
			}
		}
	}
	return false
}

// rotatedTriangles projects triangles relative to origin and rotates them
// counter-clockwise about the vertical axis by degrees.
func rotatedTriangles(ctx context.Context, v []vertex, t []triangle, origin XYZ, degrees float64) ([]tri2, error) {
	s, c := exactSinCos(degrees)
	pts := make([]point2, len(v))
	for i, p := range v {
		if i%8192 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		x, y := p.X-origin.X, p.Y-origin.Y
		pts[i] = point2{c*x - s*y, s*x + c*y}
	}
	out := make([]tri2, 0, len(t))
	for i, tr := range t {
		if i%8192 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		out = append(out, tri2{pts[tr.A], pts[tr.B], pts[tr.C]})
	}
	return out, nil
}

// exactSinCos keeps quarter turns exact so 90° rotations do not introduce
// 1e-16 shear terms into 3MF transforms.
func exactSinCos(degrees float64) (float64, float64) {
	d := math.Mod(degrees, 360)
	if d < 0 {
		d += 360
	}
	switch d {
	case 0:
		return 0, 1
	case 90:
		return 1, 0
	case 180:
		return 0, -1
	case 270:
		return -1, 0
	}
	return math.Sincos(d * math.Pi / 180)
}

type footprintError string

func (e footprintError) Error() string { return string(e) }

const (
	errEmptyFootprint    footprintError = "empty footprint geometry"
	errFootprintTooLarge footprintError = "footprint exceeds the supported band count; increase resolution_mm"
)
