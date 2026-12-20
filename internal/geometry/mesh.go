package geometry

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
)

const (
	degenerateAreaMM2 = 1e-12
	zeroVolumeMM3     = 1e-12
	maxUint32         = uint64(^uint32(0))
)

type Vec2 struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type Vec3 struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	Z float64 `json:"z"`
}

type Face [3]uint32

type Mesh struct {
	Vertices []Vec3
	Faces    []Face
}

type Bounds struct {
	Min Vec3 `json:"min_mm"`
	Max Vec3 `json:"max_mm"`
}

type Inspection struct {
	VertexCount               int      `json:"vertex_count"`
	FaceCount                 int      `json:"face_count"`
	UniqueEdgeCount           int      `json:"unique_edge_count"`
	BoundaryEdgeCount         int      `json:"boundary_edge_count"`
	NonManifoldEdgeCount      int      `json:"non_manifold_edge_count"`
	DegenerateFaceCount       int      `json:"degenerate_face_count"`
	SurfaceComponents         int      `json:"surface_components"`
	PositiveVolumeShellCount  int      `json:"positive_volume_shell_count"`
	NegativeVolumeShellCount  int      `json:"negative_volume_shell_count"`
	Closed                    bool     `json:"closed"`
	EdgeManifold              bool     `json:"edge_manifold"`
	ConsistentlyOriented      bool     `json:"consistently_oriented"`
	EulerCharacteristic       int64    `json:"euler_characteristic"`
	Bounds                    Bounds   `json:"bounds"`
	SurfaceAreaMM2            float64  `json:"surface_area_mm2"`
	SignedVolumeMM3           float64  `json:"signed_volume_mm3"`
	VolumeMM3                 *float64 `json:"volume_mm3"`
	VolumeStatus              string   `json:"volume_status"`
	CentroidMM                *Vec3    `json:"centroid_mm"`
	CentroidMethod            string   `json:"centroid_method"`
	NumericToleranceAreaMM2   float64  `json:"numeric_tolerance_area_mm2"`
	NumericToleranceVolumeMM3 float64  `json:"numeric_tolerance_volume_mm3"`
}

type edgeUse struct {
	a, b, face uint32
	direction  int8
}

func (m Mesh) Validate() error {
	if len(m.Vertices) == 0 || len(m.Faces) == 0 {
		return errors.New("mesh must contain vertices and faces")
	}
	for i, v := range m.Vertices {
		if !finite(v.X) || !finite(v.Y) || !finite(v.Z) {
			return fmt.Errorf("vertex %d is not finite", i)
		}
	}
	for i, f := range m.Faces {
		if uint64(f[0]) >= uint64(len(m.Vertices)) ||
			uint64(f[1]) >= uint64(len(m.Vertices)) ||
			uint64(f[2]) >= uint64(len(m.Vertices)) {
			return fmt.Errorf("face %d has an out-of-range vertex index", i)
		}
	}
	return nil
}

func Inspect(ctx context.Context, m Mesh) (Inspection, error) {
	return inspect(ctx, m, false)
}

func inspect(ctx context.Context, m Mesh, allowMixedShellOrientation bool) (Inspection, error) {
	if err := m.Validate(); err != nil {
		return Inspection{}, err
	}
	if uint64(len(m.Faces)) > maxUint32 || len(m.Faces) > int(^uint(0)>>1)/3 {
		return Inspection{}, errors.New("mesh has too many faces")
	}
	if err := ctx.Err(); err != nil {
		return Inspection{}, err
	}

	out := Inspection{
		VertexCount:               len(m.Vertices),
		FaceCount:                 len(m.Faces),
		EdgeManifold:              true,
		ConsistentlyOriented:      true,
		NumericToleranceAreaMM2:   degenerateAreaMM2,
		NumericToleranceVolumeMM3: zeroVolumeMM3,
	}
	out.Bounds.Min, out.Bounds.Max = m.Vertices[0], m.Vertices[0]
	for _, v := range m.Vertices[1:] {
		out.Bounds.Min.X = math.Min(out.Bounds.Min.X, v.X)
		out.Bounds.Min.Y = math.Min(out.Bounds.Min.Y, v.Y)
		out.Bounds.Min.Z = math.Min(out.Bounds.Min.Z, v.Z)
		out.Bounds.Max.X = math.Max(out.Bounds.Max.X, v.X)
		out.Bounds.Max.Y = math.Max(out.Bounds.Max.Y, v.Y)
		out.Bounds.Max.Z = math.Max(out.Bounds.Max.Z, v.Z)
	}

	parent := make([]uint32, len(m.Faces))
	rank := make([]uint8, len(m.Faces))
	for i := range parent {
		parent[i] = uint32(i)
	}
	edges := make([]edgeUse, 0, len(m.Faces)*3)
	componentVolume := make([]float64, len(m.Faces))
	componentCentroidNumerator := make([]Vec3, len(m.Faces))
	componentReference := make([]Vec3, len(m.Faces))
	componentReferenceSet := make([]bool, len(m.Faces))
	componentBoundsMin := make([]Vec3, len(m.Faces))
	componentBoundsMax := make([]Vec3, len(m.Faces))
	componentBoundsSet := make([]bool, len(m.Faces))
	areaCentroidOffset := Vec3{}
	usedVertices := make([]bool, len(m.Vertices))
	reference := m.Vertices[0]
	for i, f := range m.Faces {
		if i&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return Inspection{}, err
			}
		}
		a, b, c := m.Vertices[f[0]], m.Vertices[f[1]], m.Vertices[f[2]]
		usedVertices[f[0]], usedVertices[f[1]], usedVertices[f[2]] = true, true, true
		ab, ac := subtract(b, a), subtract(c, a)
		cross := crossProduct(ab, ac)
		doubleArea := length(cross)
		area := doubleArea / 2
		out.SurfaceAreaMM2 += area
		if area <= degenerateAreaMM2 {
			out.DegenerateFaceCount++
		}

		aOffset, bOffset, cOffset := subtract(a, reference), subtract(b, reference), subtract(c, reference)
		areaCentroidOffset = add(areaCentroidOffset, scale(add(add(aOffset, bOffset), cOffset), area/3))
		if !finite(area) {
			return Inspection{}, fmt.Errorf("face %d exceeds numeric range during area measurement", i)
		}
		if !finite(out.SurfaceAreaMM2) ||
			!finite(areaCentroidOffset.X) || !finite(areaCentroidOffset.Y) || !finite(areaCentroidOffset.Z) {
			return Inspection{}, errors.New("mesh measurements exceed numeric range")
		}

		for j := range 3 {
			u, v := f[j], f[(j+1)%3]
			var direction int8 = 1
			if u > v {
				u, v = v, u
				direction = -1
			}
			if u == v {
				direction = 0
			}
			edges = append(edges, edgeUse{a: u, b: v, face: uint32(i), direction: direction})
		}
	}
	if err := ctx.Err(); err != nil {
		return Inspection{}, err
	}

	sort.Slice(edges, func(i, j int) bool {
		if edges[i].a != edges[j].a {
			return edges[i].a < edges[j].a
		}
		return edges[i].b < edges[j].b
	})
	if err := ctx.Err(); err != nil {
		return Inspection{}, err
	}
	for start := 0; start < len(edges); {
		if start&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return Inspection{}, err
			}
		}
		end := start + 1
		directionBalance := int(edges[start].direction)
		for end < len(edges) && edges[end].a == edges[start].a && edges[end].b == edges[start].b {
			if end&4095 == 0 {
				if err := ctx.Err(); err != nil {
					return Inspection{}, err
				}
			}
			directionBalance += int(edges[end].direction)
			union(parent, rank, edges[start].face, edges[end].face)
			end++
		}
		count := end - start
		out.UniqueEdgeCount++
		switch {
		case count == 1:
			out.BoundaryEdgeCount++
		case count > 2:
			out.NonManifoldEdgeCount++
		case count == 2 && directionBalance != 0:
			out.ConsistentlyOriented = false
		}
		start = end
	}
	out.Closed = out.BoundaryEdgeCount == 0
	out.EdgeManifold = out.NonManifoldEdgeCount == 0

	componentCount := 0
	for i := range parent {
		if i&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return Inspection{}, err
			}
		}
		root := find(parent, uint32(i))
		if root == uint32(i) {
			componentCount++
			if !componentReferenceSet[root] {
				componentReference[root] = m.Vertices[m.Faces[i][0]]
				componentReferenceSet[root] = true
			}
		}
	}
	for i, f := range m.Faces {
		if i&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return Inspection{}, err
			}
		}
		root := find(parent, uint32(i))
		for _, vertexIndex := range f {
			vertex := m.Vertices[vertexIndex]
			if !componentBoundsSet[root] {
				componentBoundsMin[root], componentBoundsMax[root] = vertex, vertex
				componentBoundsSet[root] = true
			} else {
				componentBoundsMin[root].X = math.Min(componentBoundsMin[root].X, vertex.X)
				componentBoundsMin[root].Y = math.Min(componentBoundsMin[root].Y, vertex.Y)
				componentBoundsMin[root].Z = math.Min(componentBoundsMin[root].Z, vertex.Z)
				componentBoundsMax[root].X = math.Max(componentBoundsMax[root].X, vertex.X)
				componentBoundsMax[root].Y = math.Max(componentBoundsMax[root].Y, vertex.Y)
				componentBoundsMax[root].Z = math.Max(componentBoundsMax[root].Z, vertex.Z)
			}
		}
		ref := componentReference[root]
		a := subtract(m.Vertices[f[0]], ref)
		b := subtract(m.Vertices[f[1]], ref)
		c := subtract(m.Vertices[f[2]], ref)
		signedVolume := dot(a, crossProduct(b, c)) / 6
		if !finite(signedVolume) {
			return Inspection{}, fmt.Errorf("face %d exceeds numeric range during volume measurement", i)
		}
		componentVolume[root] += signedVolume
		componentCentroidNumerator[root] = add(
			componentCentroidNumerator[root],
			scale(add(add(a, b), c), signedVolume/4),
		)
		out.SignedVolumeMM3 += signedVolume
		if !finite(out.SignedVolumeMM3) ||
			!finite(componentVolume[root]) ||
			!finite(componentCentroidNumerator[root].X) ||
			!finite(componentCentroidNumerator[root].Y) ||
			!finite(componentCentroidNumerator[root].Z) {
			return Inspection{}, errors.New("mesh component measurements exceed numeric range")
		}
	}
	out.SurfaceComponents = componentCount
	for i, used := range usedVertices {
		if i&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return Inspection{}, err
			}
		}
		if used {
			out.EulerCharacteristic++
		}
	}
	out.EulerCharacteristic += int64(len(m.Faces)) - int64(out.UniqueEdgeCount)

	switch {
	case !out.Closed:
		out.VolumeStatus = "unknown_open_mesh"
	case !out.EdgeManifold:
		out.VolumeStatus = "unknown_non_manifold_edges"
	case !out.ConsistentlyOriented:
		out.VolumeStatus = "unknown_inconsistent_orientation"
	case out.DegenerateFaceCount > 0:
		out.VolumeStatus = "unknown_degenerate_faces"
	case math.Abs(out.SignedVolumeMM3) <= zeroVolumeMM3:
		out.VolumeStatus = "unknown_zero_signed_volume"
	default:
		var positive, negative bool
		for i := range parent {
			if find(parent, uint32(i)) != uint32(i) {
				continue
			}
			switch volume := componentVolume[i]; {
			case volume > zeroVolumeMM3:
				positive = true
				out.PositiveVolumeShellCount++
			case volume < -zeroVolumeMM3:
				negative = true
				out.NegativeVolumeShellCount++
			default:
				out.VolumeStatus = "unknown_zero_component_volume"
			}
		}
		switch {
		case out.VolumeStatus == "unknown_zero_component_volume":
		case positive && negative && !allowMixedShellOrientation:
			out.VolumeStatus = "unknown_mixed_component_orientation"
		case positive && negative:
			positiveRoots := make([]uint32, 0, len(parent))
			for i := range parent {
				if find(parent, uint32(i)) == uint32(i) && componentVolume[i] > zeroVolumeMM3 {
					positiveRoots = append(positiveRoots, uint32(i))
				}
			}
			mixedShellsNested := true
			for i := range parent {
				if find(parent, uint32(i)) != uint32(i) {
					continue
				}
				if componentVolume[i] < -zeroVolumeMM3 {
					nested := false
					for _, j := range positiveRoots {
						if componentBoundsMin[i].X >= componentBoundsMin[j].X &&
							componentBoundsMin[i].Y >= componentBoundsMin[j].Y &&
							componentBoundsMin[i].Z >= componentBoundsMin[j].Z &&
							componentBoundsMax[i].X <= componentBoundsMax[j].X &&
							componentBoundsMax[i].Y <= componentBoundsMax[j].Y &&
							componentBoundsMax[i].Z <= componentBoundsMax[j].Z {
							nested = negativeShellContainedInPositive(m, parent, uint32(i), j)
							if nested {
								break
							}
						}
					}
					mixedShellsNested = mixedShellsNested && nested
				}
			}
			if !mixedShellsNested {
				out.VolumeStatus = "unknown_mixed_component_orientation"
				break
			}
			volume := math.Abs(out.SignedVolumeMM3)
			out.VolumeMM3 = &volume
			out.VolumeStatus = "computed_from_boolean_backend_oriented_shells"
		default:
			volume := math.Abs(out.SignedVolumeMM3)
			out.VolumeMM3 = &volume
			out.VolumeStatus = "computed_from_closed_oriented_mesh"
			if positive && negative {
				out.VolumeStatus = "computed_from_boolean_backend_oriented_shells"
			}
		}
	}
	if out.VolumeMM3 != nil {
		var centroidNumerator Vec3
		for i := range parent {
			if find(parent, uint32(i)) == uint32(i) {
				centroidNumerator = add(
					centroidNumerator,
					add(
						scale(componentReference[i], componentVolume[i]),
						componentCentroidNumerator[i],
					),
				)
			}
		}
		centroid := scale(centroidNumerator, 1/out.SignedVolumeMM3)
		if !finite(centroid.X) || !finite(centroid.Y) || !finite(centroid.Z) {
			return Inspection{}, errors.New("mesh centroid exceeds numeric range")
		}
		out.CentroidMM = &centroid
		out.CentroidMethod = "signed_tetrahedral_volume"
	}
	if out.CentroidMM == nil && out.SurfaceAreaMM2 > 0 {
		centroid := add(reference, scale(areaCentroidOffset, 1/out.SurfaceAreaMM2))
		if !finite(centroid.X) || !finite(centroid.Y) || !finite(centroid.Z) {
			return Inspection{}, errors.New("mesh centroid exceeds numeric range")
		}
		out.CentroidMM = &centroid
		out.CentroidMethod = "triangle_surface_area_weighted"
	}
	return out, nil
}

func find(parent []uint32, x uint32) uint32 {
	root := x
	for parent[root] != root {
		root = parent[root]
	}
	for parent[x] != x {
		next := parent[x]
		parent[x] = root
		x = next
	}
	return root
}

func negativeShellContainedInPositive(m Mesh, parent []uint32, negativeRoot, positiveRoot uint32) bool {
	for faceIndex, face := range m.Faces {
		if find(parent, uint32(faceIndex)) != negativeRoot {
			continue
		}
		for _, vertexIndex := range face {
			point := m.Vertices[vertexIndex]
			if !pointInsideComponent(m, parent, positiveRoot, point) {
				return false
			}
		}
	}
	return true
}

func pointInsideComponent(m Mesh, parent []uint32, componentRoot uint32, point Vec3) bool {
	ray := Vec3{X: 1, Y: 0.0001, Z: 0.00001}
	intersections := 0
	for faceIndex, face := range m.Faces {
		if find(parent, uint32(faceIndex)) != componentRoot {
			continue
		}
		a, b, c := m.Vertices[face[0]], m.Vertices[face[1]], m.Vertices[face[2]]
		e1, e2 := subtract(b, a), subtract(c, a)
		p := crossProduct(ray, e2)
		determinant := dot(e1, p)
		if math.Abs(determinant) <= 1e-12 {
			continue
		}
		inverse := 1 / determinant
		t := subtract(point, a)
		u := dot(t, p) * inverse
		if u < -1e-10 || u > 1+1e-10 {
			continue
		}
		q := crossProduct(t, e1)
		v := dot(ray, q) * inverse
		if v < -1e-10 || u+v > 1+1e-10 {
			continue
		}
		distance := dot(e2, q) * inverse
		if distance > 1e-10 {
			intersections++
		}
	}
	return intersections%2 == 1
}

func union(parent []uint32, rank []uint8, a, b uint32) {
	ra, rb := find(parent, a), find(parent, b)
	if ra == rb {
		return
	}
	if rank[ra] < rank[rb] {
		ra, rb = rb, ra
	}
	parent[rb] = ra
	if rank[ra] == rank[rb] {
		rank[ra]++
	}
}

func Transform(m Mesh, matrix [12]float64) (Mesh, error) {
	if err := m.Validate(); err != nil {
		return Mesh{}, err
	}
	for i, v := range matrix {
		if !finite(v) {
			return Mesh{}, fmt.Errorf("transform value %d is not finite", i)
		}
	}
	determinant := matrix[0]*(matrix[4]*matrix[8]-matrix[5]*matrix[7]) -
		matrix[1]*(matrix[3]*matrix[8]-matrix[5]*matrix[6]) +
		matrix[2]*(matrix[3]*matrix[7]-matrix[4]*matrix[6])
	if determinant == 0 || !finite(determinant) {
		return Mesh{}, errors.New("transform is singular")
	}
	out := Mesh{Vertices: make([]Vec3, len(m.Vertices)), Faces: append([]Face(nil), m.Faces...)}
	for i, v := range m.Vertices {
		out.Vertices[i] = Vec3{
			X: v.X*matrix[0] + v.Y*matrix[3] + v.Z*matrix[6] + matrix[9],
			Y: v.X*matrix[1] + v.Y*matrix[4] + v.Z*matrix[7] + matrix[10],
			Z: v.X*matrix[2] + v.Y*matrix[5] + v.Z*matrix[8] + matrix[11],
		}
		if !finite(out.Vertices[i].X) || !finite(out.Vertices[i].Y) || !finite(out.Vertices[i].Z) {
			return Mesh{}, fmt.Errorf("transformed vertex %d is not finite", i)
		}
	}
	if determinant < 0 {
		for i := range out.Faces {
			out.Faces[i][1], out.Faces[i][2] = out.Faces[i][2], out.Faces[i][1]
		}
	}
	return out, nil
}

func subtract(a, b Vec3) Vec3 { return Vec3{a.X - b.X, a.Y - b.Y, a.Z - b.Z} }
func add(a, b Vec3) Vec3      { return Vec3{a.X + b.X, a.Y + b.Y, a.Z + b.Z} }
func scale(v Vec3, s float64) Vec3 {
	return Vec3{v.X * s, v.Y * s, v.Z * s}
}
func crossProduct(a, b Vec3) Vec3 {
	return Vec3{a.Y*b.Z - a.Z*b.Y, a.Z*b.X - a.X*b.Z, a.X*b.Y - a.Y*b.X}
}
func dot(a, b Vec3) float64 { return a.X*b.X + a.Y*b.Y + a.Z*b.Z }
func length(v Vec3) float64 { return math.Sqrt(dot(v, v)) }
func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}
