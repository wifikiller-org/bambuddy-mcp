package analysis

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

func rectangularBed(raw json.RawMessage) (Bounds3D, bool) {
	var coords []string
	if json.Unmarshal(raw, &coords) != nil || len(coords) != 4 {
		return Bounds3D{}, false
	}
	var points [4]XYZ
	bed := Bounds3D{Min: XYZ{X: math.Inf(1), Y: math.Inf(1)}, Max: XYZ{X: math.Inf(-1), Y: math.Inf(-1)}}
	seen := map[XYZ]bool{}
	for i, coord := range coords {
		x, y, split := strings.Cut(coord, "x")
		xv, ex := strconv.ParseFloat(x, 64)
		yv, ey := strconv.ParseFloat(y, 64)
		p := XYZ{X: xv, Y: yv}
		if !split || ex != nil || ey != nil || !boundedXYZ(p, 1e4) || seen[p] {
			return Bounds3D{}, false
		}
		seen[p] = true
		points[i] = p
		bed.Min.X = math.Min(bed.Min.X, p.X)
		bed.Min.Y = math.Min(bed.Min.Y, p.Y)
		bed.Max.X = math.Max(bed.Max.X, p.X)
		bed.Max.Y = math.Max(bed.Max.Y, p.Y)
	}
	for i, p := range points {
		q := points[(i+1)%len(points)]
		if (p.X != bed.Min.X && p.X != bed.Max.X) || (p.Y != bed.Min.Y && p.Y != bed.Max.Y) || (p.X != q.X && p.Y != q.Y) {
			return Bounds3D{}, false
		}
	}
	return bed, bed.Max.X > bed.Min.X && bed.Max.Y > bed.Min.Y
}

// The Bambu Studio 02.08 plate grid uses ceil(sqrt(count)) columns and
// strides of 1.2 times the plate dimensions, with rows in negative Y.
func bambuPlateOrigin(index, count int, bed Bounds3D) XYZ {
	columns := int(math.Ceil(math.Sqrt(float64(count))))
	return XYZ{X: float64(index%columns) * 1.2 * (bed.Max.X - bed.Min.X), Y: -float64(index/columns) * 1.2 * (bed.Max.Y - bed.Min.Y)}
}
