package geometry

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
)

func ConeFrustum(bottomRadius, topRadius, height float64, segments int, origin Vec3) (Mesh, error) {
	if !finite(bottomRadius) || bottomRadius < 0 || !finite(topRadius) || topRadius < 0 ||
		(bottomRadius <= 0 && topRadius <= 0) || !positiveFinite(height) ||
		segments < 3 || segments > MaxPrimitiveSegments ||
		!finite(origin.X) || !finite(origin.Y) || !finite(origin.Z) {
		return Mesh{}, errors.New("frustum requires positive finite height, non-negative finite radii, 3–2048 segments and a finite origin")
	}
	vertices := make([]Vec3, 0, 2*segments+2)
	bottom := make([]uint32, segments)
	top := make([]uint32, segments)
	if bottomRadius == 0 {
		bottomApex := uint32(len(vertices))
		vertices = append(vertices, Vec3{X: origin.X, Y: origin.Y, Z: origin.Z})
		for i := range bottom {
			bottom[i] = bottomApex
		}
	} else {
		for i := range bottom {
			angle := 2 * math.Pi * float64(i) / float64(segments)
			bottom[i] = uint32(len(vertices))
			vertices = append(vertices, Vec3{
				X: origin.X + bottomRadius*math.Cos(angle),
				Y: origin.Y + bottomRadius*math.Sin(angle),
				Z: origin.Z,
			})
		}
	}
	if topRadius == 0 {
		topApex := uint32(len(vertices))
		vertices = append(vertices, Vec3{X: origin.X, Y: origin.Y, Z: origin.Z + height})
		for i := range top {
			top[i] = topApex
		}
	} else {
		for i := range top {
			angle := 2 * math.Pi * float64(i) / float64(segments)
			top[i] = uint32(len(vertices))
			vertices = append(vertices, Vec3{
				X: origin.X + topRadius*math.Cos(angle),
				Y: origin.Y + topRadius*math.Sin(angle),
				Z: origin.Z + height,
			})
		}
	}
	var bottomCenter, topCenter uint32
	if bottomRadius > 0 {
		bottomCenter = uint32(len(vertices))
		vertices = append(vertices, Vec3{X: origin.X, Y: origin.Y, Z: origin.Z})
	}
	if topRadius > 0 {
		topCenter = uint32(len(vertices))
		vertices = append(vertices, Vec3{X: origin.X, Y: origin.Y, Z: origin.Z + height})
	}
	faces := make([]Face, 0, 4*segments)
	for i := range segments {
		next := (i + 1) % segments
		bi, bj := bottom[i], bottom[next]
		ti, tj := top[i], top[next]
		switch {
		case bottomRadius > 0 && topRadius > 0:
			faces = append(faces, Face{bi, bj, tj}, Face{bi, tj, ti})
		case bottomRadius > 0:
			faces = append(faces, Face{bi, bj, ti})
		case topRadius > 0:
			faces = append(faces, Face{bi, tj, ti})
		}
		if bottomRadius > 0 {
			faces = append(faces, Face{bottomCenter, bj, bi})
		}
		if topRadius > 0 {
			faces = append(faces, Face{topCenter, ti, tj})
		}
	}
	return validatePrimitive(vertices, faces)
}

func Wedge(size Vec3, origin Vec3) (Mesh, error) {
	if !positiveFinite(size.X) || !positiveFinite(size.Y) || !positiveFinite(size.Z) ||
		!finite(origin.X) || !finite(origin.Y) || !finite(origin.Z) {
		return Mesh{}, errors.New("wedge dimensions must be finite and positive and origin must be finite")
	}
	v := []Vec3{
		{X: origin.X, Y: origin.Y, Z: origin.Z},
		{X: origin.X + size.X, Y: origin.Y, Z: origin.Z},
		{X: origin.X, Y: origin.Y, Z: origin.Z + size.Z},
		{X: origin.X, Y: origin.Y + size.Y, Z: origin.Z},
		{X: origin.X + size.X, Y: origin.Y + size.Y, Z: origin.Z},
		{X: origin.X, Y: origin.Y + size.Y, Z: origin.Z + size.Z},
	}
	f := []Face{
		{0, 1, 2}, {3, 5, 4},
		{0, 3, 4}, {0, 4, 1},
		{0, 5, 3}, {0, 2, 5},
		{1, 4, 5}, {1, 5, 2},
	}
	return validatePrimitive(v, f)
}

func ExtrudePolygonWithHoles(outer []Vec2, holes [][]Vec2, height float64, origin Vec3) (Mesh, error) {
	if len(holes) == 0 {
		return ExtrudePolygon(outer, height, origin)
	}
	if len(holes) > MaxPolygonHoles {
		return Mesh{}, fmt.Errorf("extrusion supports at most %d inner contours", MaxPolygonHoles)
	}
	totalVertices := len(outer)
	for _, hole := range holes {
		totalVertices += len(hole)
		if totalVertices > MaxPolygonVertices {
			return Mesh{}, fmt.Errorf("extrusion contours exceed %d total vertices", MaxPolygonVertices)
		}
	}
	if err := validateSimpleRing(outer); err != nil {
		return Mesh{}, fmt.Errorf("outer contour: %w", err)
	}
	for i, hole := range holes {
		if err := validateSimpleRing(hole); err != nil {
			return Mesh{}, fmt.Errorf("inner contour %d: %w", i, err)
		}
		if !pointInPolygon(hole[0], outer) || ringsIntersect(hole, outer) {
			return Mesh{}, fmt.Errorf("inner contour %d is not strictly inside the outer contour", i)
		}
		for j := 0; j < i; j++ {
			if pointInPolygon(hole[0], holes[j]) || pointInPolygon(holes[j][0], hole) ||
				ringsIntersect(hole, holes[j]) {
				return Mesh{}, fmt.Errorf("inner contours %d and %d overlap or touch", i, j)
			}
		}
	}
	result, err := ExtrudePolygon(outer, height, origin)
	if err != nil {
		return Mesh{}, err
	}
	for i, hole := range holes {
		cutter, err := ExtrudePolygon(hole, height, origin)
		if err != nil {
			return Mesh{}, fmt.Errorf("inner contour %d: %w", i, err)
		}
		result, _, err = Boolean(context.Background(), BooleanDifference, []Mesh{result, cutter}, BooleanRequirements{RequireSingleComponent: true, RequireClosedMesh: true, RequirePositiveVolume: true})
		if err != nil {
			return Mesh{}, fmt.Errorf("subtract inner contour %d: %w", i, err)
		}
	}
	return result, nil
}

func validateSimpleRing(ring []Vec2) error {
	if len(ring) < 3 || len(ring) > MaxPolygonVertices {
		return errors.New("contour requires 3–2048 vertices")
	}
	for i, point := range ring {
		if !finite(point.X) || !finite(point.Y) {
			return fmt.Errorf("point %d is not finite", i)
		}
		if distance2(point, ring[(i+1)%len(ring)]) <= polygonTolerance*polygonTolerance {
			return fmt.Errorf("edge %d has zero length", i)
		}
	}
	if math.Abs(signedPolygonArea(ring)) <= polygonTolerance {
		return errors.New("contour area is zero within tolerance")
	}
	if hasSelfIntersection(ring) {
		return errors.New("self-intersecting contours are unsupported")
	}
	return nil
}

func pointInPolygon(point Vec2, polygon []Vec2) bool {
	inside := false
	for i, a := range polygon {
		b := polygon[(i+1)%len(polygon)]
		if onSegment(a, b, point) {
			return false
		}
		if (a.Y > point.Y) != (b.Y > point.Y) && point.X < (b.X-a.X)*(point.Y-a.Y)/(b.Y-a.Y)+a.X {
			inside = !inside
		}
	}
	return inside
}

func ringsIntersect(a, b []Vec2) bool {
	for i := range a {
		for j := range b {
			if segmentsIntersect(a[i], a[(i+1)%len(a)], b[j], b[(j+1)%len(b)]) {
				return true
			}
		}
	}
	return false
}

type pointKey [3]uint64

func Hash(mesh Mesh) (string, error) {
	if err := mesh.Validate(); err != nil {
		return "", err
	}
	vertices := make(map[pointKey]Vec3, len(mesh.Vertices))
	vertexKeys := make([]pointKey, 0, len(mesh.Vertices))
	keyFor := func(point Vec3) pointKey {
		key := pointKey{math.Float64bits(point.X), math.Float64bits(point.Y), math.Float64bits(point.Z)}
		for i := range key {
			if key[i] == 1<<63 {
				key[i] = 0
			}
		}
		return key
	}
	for _, point := range mesh.Vertices {
		key := keyFor(point)
		if _, ok := vertices[key]; !ok {
			vertices[key] = point
			vertexKeys = append(vertexKeys, key)
		}
	}
	sort.Slice(vertexKeys, func(i, j int) bool {
		a, b := vertices[vertexKeys[i]], vertices[vertexKeys[j]]
		if a.X != b.X {
			return a.X < b.X
		}
		if a.Y != b.Y {
			return a.Y < b.Y
		}
		return a.Z < b.Z
	})
	indexes := make(map[pointKey]uint32, len(vertexKeys))
	for i, key := range vertexKeys {
		indexes[key] = uint32(i)
	}
	faces := make([]Face, len(mesh.Faces))
	for i, face := range mesh.Faces {
		canonical := Face{
			indexes[keyFor(mesh.Vertices[face[0]])],
			indexes[keyFor(mesh.Vertices[face[1]])],
			indexes[keyFor(mesh.Vertices[face[2]])],
		}
		if canonical[1] < canonical[0] && canonical[1] < canonical[2] {
			canonical = Face{canonical[1], canonical[2], canonical[0]}
		} else if canonical[2] < canonical[0] && canonical[2] < canonical[1] {
			canonical = Face{canonical[2], canonical[0], canonical[1]}
		}
		faces[i] = canonical
	}
	sort.Slice(faces, func(i, j int) bool {
		for k := range 3 {
			if faces[i][k] != faces[j][k] {
				return faces[i][k] < faces[j][k]
			}
		}
		return false
	})
	hash := sha256.New()
	var raw [8]byte
	binary.LittleEndian.PutUint64(raw[:], uint64(len(vertexKeys)))
	_, _ = hash.Write(raw[:])
	binary.LittleEndian.PutUint64(raw[:], uint64(len(faces)))
	_, _ = hash.Write(raw[:])
	for _, key := range vertexKeys {
		for _, value := range key {
			binary.LittleEndian.PutUint64(raw[:], value)
			_, _ = hash.Write(raw[:])
		}
	}
	for _, face := range faces {
		for _, index := range face {
			binary.LittleEndian.PutUint32(raw[:4], index)
			_, _ = hash.Write(raw[:4])
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func Components(mesh Mesh) ([]Mesh, error) {
	if err := mesh.Validate(); err != nil {
		return nil, err
	}
	parent := make([]uint32, len(mesh.Faces))
	rank := make([]uint8, len(mesh.Faces))
	for i := range parent {
		parent[i] = uint32(i)
	}
	type edge struct {
		a, b, face uint32
	}
	edges := make([]edge, 0, len(mesh.Faces)*3)
	for faceIndex, face := range mesh.Faces {
		for i := range 3 {
			a, b := face[i], face[(i+1)%3]
			if a > b {
				a, b = b, a
			}
			edges = append(edges, edge{a: a, b: b, face: uint32(faceIndex)})
		}
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].a != edges[j].a {
			return edges[i].a < edges[j].a
		}
		return edges[i].b < edges[j].b
	})
	for start := 0; start < len(edges); {
		end := start + 1
		for end < len(edges) && edges[start].a == edges[end].a && edges[start].b == edges[end].b {
			union(parent, rank, edges[start].face, edges[end].face)
			end++
		}
		start = end
	}
	groups := make(map[uint32][]int)
	var roots []uint32
	for i := range mesh.Faces {
		root := find(parent, uint32(i))
		if _, ok := groups[root]; !ok {
			roots = append(roots, root)
		}
		groups[root] = append(groups[root], i)
	}
	sort.Slice(roots, func(i, j int) bool { return groups[roots[i]][0] < groups[roots[j]][0] })
	out := make([]Mesh, 0, len(roots))
	for _, root := range roots {
		component := Mesh{Vertices: make([]Vec3, 0), Faces: make([]Face, 0, len(groups[root]))}
		vertexMap := map[uint32]uint32{}
		for _, faceIndex := range groups[root] {
			var face Face
			for i, old := range mesh.Faces[faceIndex] {
				index, ok := vertexMap[old]
				if !ok {
					index = uint32(len(component.Vertices))
					component.Vertices = append(component.Vertices, mesh.Vertices[old])
					vertexMap[old] = index
				}
				face[i] = index
			}
			component.Faces = append(component.Faces, face)
		}
		out = append(out, component)
	}
	return out, nil
}
