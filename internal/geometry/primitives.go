package geometry

import (
	"context"
	"errors"
	"fmt"
	"math"
)

const (
	// MaxPrimitiveSegments bounds the tessellation of cylinders, cones and frustums.
	MaxPrimitiveSegments = 2048
	// MaxPolygonVertices bounds all rings in one polygonal extrusion.
	MaxPolygonVertices = 2048
	// MaxPolygonHoles bounds the number of inner contours per extrusion.
	MaxPolygonHoles = 128
	// MaxSphereSlices bounds the longitude tessellation of spheres.
	MaxSphereSlices = 512
	// MaxSphereStacks bounds the latitude tessellation of spheres.
	MaxSphereStacks  = 256
	polygonTolerance = 1e-12
)

func Box(size, origin Vec3) (Mesh, error) {
	if !positiveFinite(size.X) || !positiveFinite(size.Y) || !positiveFinite(size.Z) ||
		!finite(origin.X) || !finite(origin.Y) || !finite(origin.Z) {
		return Mesh{}, errors.New("box dimensions must be finite and positive and origin must be finite")
	}
	v := []Vec3{
		origin,
		{origin.X + size.X, origin.Y, origin.Z},
		{origin.X + size.X, origin.Y + size.Y, origin.Z},
		{origin.X, origin.Y + size.Y, origin.Z},
		{origin.X, origin.Y, origin.Z + size.Z},
		{origin.X + size.X, origin.Y, origin.Z + size.Z},
		{origin.X + size.X, origin.Y + size.Y, origin.Z + size.Z},
		{origin.X, origin.Y + size.Y, origin.Z + size.Z},
	}
	f := []Face{
		{0, 2, 1}, {0, 3, 2},
		{4, 5, 6}, {4, 6, 7},
		{0, 1, 5}, {0, 5, 4},
		{1, 2, 6}, {1, 6, 5},
		{2, 3, 7}, {2, 7, 6},
		{3, 0, 4}, {3, 4, 7},
	}
	return validatePrimitive(v, f)
}

func Cylinder(radius, height float64, segments int, origin Vec3) (Mesh, error) {
	if !positiveFinite(radius) || !positiveFinite(height) ||
		segments < 3 || segments > MaxPrimitiveSegments || !finite(origin.X) || !finite(origin.Y) || !finite(origin.Z) {
		return Mesh{}, errors.New("cylinder requires positive finite dimensions, 3–2048 segments and a finite origin")
	}
	vertices := make([]Vec3, 0, 2*segments+2)
	for z := 0; z < 2; z++ {
		for i := range segments {
			angle := 2 * math.Pi * float64(i) / float64(segments)
			vertices = append(vertices, Vec3{
				X: origin.X + radius*math.Cos(angle),
				Y: origin.Y + radius*math.Sin(angle),
				Z: origin.Z + float64(z)*height,
			})
		}
	}
	bottomCenter, topCenter := uint32(2*segments), uint32(2*segments+1)
	vertices = append(vertices, Vec3{origin.X, origin.Y, origin.Z}, Vec3{origin.X, origin.Y, origin.Z + height})
	faces := make([]Face, 0, 4*segments)
	for i := range segments {
		next := (i + 1) % segments
		bi, bj := uint32(i), uint32(next)
		ti, tj := uint32(segments+i), uint32(segments+next)
		faces = append(faces, Face{bi, bj, tj}, Face{bi, tj, ti})
		faces = append(faces, Face{bottomCenter, bj, bi}, Face{topCenter, ti, tj})
	}
	return validatePrimitive(vertices, faces)
}

func Cone(radius, height float64, segments int, origin Vec3) (Mesh, error) {
	if !positiveFinite(radius) || !positiveFinite(height) ||
		segments < 3 || segments > MaxPrimitiveSegments || !finite(origin.X) || !finite(origin.Y) || !finite(origin.Z) {
		return Mesh{}, errors.New("cone requires positive finite dimensions, 3–2048 segments and a finite origin")
	}
	vertices := make([]Vec3, 0, segments+2)
	for i := range segments {
		angle := 2 * math.Pi * float64(i) / float64(segments)
		vertices = append(vertices, Vec3{
			X: origin.X + radius*math.Cos(angle),
			Y: origin.Y + radius*math.Sin(angle),
			Z: origin.Z,
		})
	}
	apex := uint32(len(vertices))
	vertices = append(vertices, Vec3{X: origin.X, Y: origin.Y, Z: origin.Z + height})
	center := uint32(len(vertices))
	vertices = append(vertices, Vec3{X: origin.X, Y: origin.Y, Z: origin.Z})
	faces := make([]Face, 0, 2*segments)
	for i := range segments {
		next := (i + 1) % segments
		faces = append(faces, Face{uint32(i), uint32(next), apex}, Face{center, uint32(next), uint32(i)})
	}
	return validatePrimitive(vertices, faces)
}

func Sphere(radius float64, slices, stacks int, origin Vec3) (Mesh, error) {
	if !positiveFinite(radius) || slices < 3 || slices > MaxSphereSlices || stacks < 2 || stacks > MaxSphereStacks ||
		!finite(origin.X) || !finite(origin.Y) || !finite(origin.Z) {
		return Mesh{}, errors.New("sphere requires a positive finite radius, 3–512 slices, 2–256 stacks and a finite origin")
	}
	vertices := make([]Vec3, 0, 2+(stacks-1)*slices)
	vertices = append(vertices, Vec3{X: origin.X, Y: origin.Y, Z: origin.Z + radius})
	for stack := 1; stack < stacks; stack++ {
		phi := math.Pi * float64(stack) / float64(stacks)
		for slice := range slices {
			theta := 2 * math.Pi * float64(slice) / float64(slices)
			vertices = append(vertices, Vec3{
				X: origin.X + radius*math.Sin(phi)*math.Cos(theta),
				Y: origin.Y + radius*math.Sin(phi)*math.Sin(theta),
				Z: origin.Z + radius*math.Cos(phi),
			})
		}
	}
	south := uint32(len(vertices))
	vertices = append(vertices, Vec3{X: origin.X, Y: origin.Y, Z: origin.Z - radius})
	faces := make([]Face, 0, 2*slices*(stacks-1))
	firstRing := uint32(1)
	for i := range slices {
		next := (i + 1) % slices
		faces = append(faces, Face{0, firstRing + uint32(i), firstRing + uint32(next)})
	}
	for stack := 0; stack < stacks-2; stack++ {
		upper := uint32(1 + stack*slices)
		lower := upper + uint32(slices)
		for i := range slices {
			next := (i + 1) % slices
			ui, uj := upper+uint32(i), upper+uint32(next)
			li, lj := lower+uint32(i), lower+uint32(next)
			faces = append(faces, Face{ui, li, lj}, Face{ui, lj, uj})
		}
	}
	lastRing := uint32(1 + (stacks-2)*slices)
	for i := range slices {
		next := (i + 1) % slices
		faces = append(faces, Face{lastRing + uint32(i), south, lastRing + uint32(next)})
	}
	return validatePrimitive(vertices, faces)
}

func ExtrudePolygon(points []Vec2, height float64, origin Vec3) (Mesh, error) {
	if len(points) < 3 || len(points) > MaxPolygonVertices {
		return Mesh{}, errors.New("polygon extrusion requires 3–2048 vertices")
	}
	if !positiveFinite(height) || !finite(origin.X) || !finite(origin.Y) || !finite(origin.Z) {
		return Mesh{}, errors.New("extrusion height must be positive and origin must be finite")
	}
	for i, point := range points {
		if !finite(point.X) || !finite(point.Y) {
			return Mesh{}, fmt.Errorf("polygon point %d is not finite", i)
		}
		next := points[(i+1)%len(points)]
		if distance2(point, next) <= polygonTolerance*polygonTolerance {
			return Mesh{}, fmt.Errorf("polygon edge %d has zero length", i)
		}
	}
	area := signedPolygonArea(points)
	if math.Abs(area) <= polygonTolerance {
		return Mesh{}, errors.New("polygon area is zero within tolerance")
	}
	if hasSelfIntersection(points) {
		return Mesh{}, errors.New("self-intersecting polygons are unsupported")
	}
	ordered := append([]Vec2(nil), points...)
	if area < 0 {
		for i, j := 0, len(ordered)-1; i < j; i, j = i+1, j-1 {
			ordered[i], ordered[j] = ordered[j], ordered[i]
		}
	}
	caps, err := triangulate(ordered)
	if err != nil {
		return Mesh{}, err
	}
	n := len(ordered)
	vertices := make([]Vec3, 2*n)
	for i, point := range ordered {
		vertices[i] = Vec3{X: origin.X + point.X, Y: origin.Y + point.Y, Z: origin.Z}
		vertices[n+i] = Vec3{X: origin.X + point.X, Y: origin.Y + point.Y, Z: origin.Z + height}
		if !finite(vertices[i].X) || !finite(vertices[i].Y) || !finite(vertices[n+i].Z) {
			return Mesh{}, fmt.Errorf("extruded vertex %d is not finite", i)
		}
	}
	faces := make([]Face, 0, 2*len(caps)+2*n)
	for _, cap := range caps {
		faces = append(faces,
			Face{cap[0], cap[2], cap[1]},
			Face{uint32(n) + cap[0], uint32(n) + cap[1], uint32(n) + cap[2]},
		)
	}
	for i := range n {
		next := (i + 1) % n
		a, b := uint32(i), uint32(next)
		at, bt := a+uint32(n), b+uint32(n)
		faces = append(faces, Face{a, b, bt}, Face{a, bt, at})
	}
	return validatePrimitive(vertices, faces)
}

func validatePrimitive(vertices []Vec3, faces []Face) (Mesh, error) {
	mesh := Mesh{Vertices: vertices, Faces: faces}
	if err := mesh.Validate(); err != nil {
		return Mesh{}, fmt.Errorf("invalid primitive mesh: %w", err)
	}
	inspection, err := Inspect(context.Background(), mesh)
	if err != nil {
		return Mesh{}, fmt.Errorf("inspect primitive mesh: %w", err)
	}
	if inspection.DegenerateFaceCount != 0 || !inspection.Closed ||
		!inspection.EdgeManifold || !inspection.ConsistentlyOriented ||
		inspection.VolumeMM3 == nil || *inspection.VolumeMM3 <= zeroVolumeMM3 {
		return Mesh{}, errors.New("primitive is degenerate or does not form a closed, positively oriented solid")
	}
	return mesh, nil
}

func triangulate(polygon []Vec2) ([]Face, error) {
	remaining := make([]uint32, len(polygon))
	for i := range remaining {
		remaining[i] = uint32(i)
	}
	triangles := make([]Face, 0, len(polygon)-2)
	for len(remaining) > 3 {
		clipped := false
		for i, current := range remaining {
			prev := remaining[(i+len(remaining)-1)%len(remaining)]
			next := remaining[(i+1)%len(remaining)]
			if cross2(polygon[prev], polygon[current], polygon[next]) <= polygonTolerance {
				continue
			}
			contains := false
			for _, candidate := range remaining {
				if candidate == prev || candidate == current || candidate == next {
					continue
				}
				if pointInTriangle(polygon[candidate], polygon[prev], polygon[current], polygon[next]) {
					contains = true
					break
				}
			}
			if contains {
				continue
			}
			triangles = append(triangles, Face{prev, current, next})
			remaining = append(remaining[:i], remaining[i+1:]...)
			clipped = true
			break
		}
		if !clipped {
			return nil, errors.New("polygon could not be triangulated within tolerance")
		}
	}
	triangles = append(triangles, Face{remaining[0], remaining[1], remaining[2]})
	return triangles, nil
}

func hasSelfIntersection(polygon []Vec2) bool {
	for i := range polygon {
		a, b := polygon[i], polygon[(i+1)%len(polygon)]
		for j := i + 1; j < len(polygon); j++ {
			if j == i || j == (i+1)%len(polygon) || (j+1)%len(polygon) == i {
				continue
			}
			c, d := polygon[j], polygon[(j+1)%len(polygon)]
			if segmentsIntersect(a, b, c, d) {
				return true
			}
		}
	}
	return false
}

func segmentsIntersect(a, b, c, d Vec2) bool {
	o1, o2 := cross2(a, b, c), cross2(a, b, d)
	o3, o4 := cross2(c, d, a), cross2(c, d, b)
	if ((o1 > polygonTolerance && o2 < -polygonTolerance) || (o1 < -polygonTolerance && o2 > polygonTolerance)) &&
		((o3 > polygonTolerance && o4 < -polygonTolerance) || (o3 < -polygonTolerance && o4 > polygonTolerance)) {
		return true
	}
	return nearZero(o1) && onSegment(a, b, c) ||
		nearZero(o2) && onSegment(a, b, d) ||
		nearZero(o3) && onSegment(c, d, a) ||
		nearZero(o4) && onSegment(c, d, b)
}

func onSegment(a, b, point Vec2) bool {
	return nearZero(cross2(a, b, point)) &&
		point.X >= math.Min(a.X, b.X)-polygonTolerance &&
		point.X <= math.Max(a.X, b.X)+polygonTolerance &&
		point.Y >= math.Min(a.Y, b.Y)-polygonTolerance &&
		point.Y <= math.Max(a.Y, b.Y)+polygonTolerance
}

func pointInTriangle(p, a, b, c Vec2) bool {
	return cross2(a, b, p) >= -polygonTolerance &&
		cross2(b, c, p) >= -polygonTolerance &&
		cross2(c, a, p) >= -polygonTolerance
}

func cross2(a, b, c Vec2) float64 {
	return (b.X-a.X)*(c.Y-a.Y) - (b.Y-a.Y)*(c.X-a.X)
}

func signedPolygonArea(polygon []Vec2) float64 {
	if len(polygon) == 0 {
		return 0
	}
	origin := polygon[0]
	var twiceArea float64
	for i, point := range polygon {
		next := polygon[(i+1)%len(polygon)]
		x1, y1 := point.X-origin.X, point.Y-origin.Y
		x2, y2 := next.X-origin.X, next.Y-origin.Y
		twiceArea += x1*y2 - x2*y1
	}
	return twiceArea / 2
}

func distance2(a, b Vec2) float64 {
	dx, dy := a.X-b.X, a.Y-b.Y
	return dx*dx + dy*dy
}

func nearZero(value float64) bool { return math.Abs(value) <= polygonTolerance }

func positiveFinite(value float64) bool { return value > 0 && finite(value) }
