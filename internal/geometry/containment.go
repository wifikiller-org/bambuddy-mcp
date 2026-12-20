package geometry

import (
	"context"
	"math"
	"sort"
)

func shellsNested(ctx context.Context, m Mesh, parent []uint32, volume []float64, lo, hi []Vec3) (bool, error) {
	shells := make(map[uint32][]Face)
	var roots []uint32
	for i, face := range m.Faces {
		if i&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return false, err
			}
		}
		root := find(parent, uint32(i))
		if len(shells[root]) == 0 {
			roots = append(roots, root)
		}
		shells[root] = append(shells[root], face)
	}
	// For non-intersecting closed shells, the smallest enclosing volume
	// is the immediate parent. Every top-level shell must face outward.
	sort.Slice(roots, func(i, j int) bool {
		return math.Abs(volume[roots[i]]) < math.Abs(volume[roots[j]])
	})
	indexes := make(map[uint32]*shellIndex)
	for k, i := range roots {
		wantPositive := true
		var vertices map[uint32]struct{}
		for _, j := range roots[k+1:] {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			if lo[i].X < lo[j].X || lo[i].Y < lo[j].Y || lo[i].Z < lo[j].Z ||
				hi[i].X > hi[j].X || hi[i].Y > hi[j].Y || hi[i].Z > hi[j].Z {
				continue
			}
			if vertices == nil {
				vertices = make(map[uint32]struct{})
				for _, face := range shells[i] {
					for _, v := range face {
						vertices[v] = struct{}{}
					}
				}
			}
			if indexes[j] == nil {
				index, err := buildShellIndex(ctx, m.Vertices, shells[j])
				if err != nil {
					return false, err
				}
				indexes[j] = index
			}
			nested := false
			for v := range vertices {
				var err error
				nested, err = indexes[j].contains(ctx, m.Vertices, m.Vertices[v])
				if err != nil {
					return false, err
				}
				if !nested {
					break
				}
			}
			if nested {
				wantPositive = volume[j] < 0
				break
			}
		}
		if (volume[i] > 0) != wantPositive {
			return false, nil
		}
	}
	return true, nil
}

// All rays travel along +X, so split the hierarchy in the YZ projection.
type shellIndex struct {
	minY, maxY, minZ, maxZ, maxX float64
	left, right                  *shellIndex
	faces                        []Face
}

func buildShellIndex(ctx context.Context, vertices []Vec3, faces []Face) (*shellIndex, error) {
	p := vertices[faces[0][0]]
	n := &shellIndex{minY: p.Y, maxY: p.Y, minZ: p.Z, maxZ: p.Z, maxX: p.X}
	for i, f := range faces {
		if i&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		for _, v := range f {
			q := vertices[v]
			n.minY, n.maxY = min(n.minY, q.Y), max(n.maxY, q.Y)
			n.minZ, n.maxZ = min(n.minZ, q.Z), max(n.maxZ, q.Z)
			n.maxX = max(n.maxX, q.X)
		}
	}
	if len(faces) <= 8 {
		n.faces = faces
		return n, nil
	}
	center := func(f Face) float64 {
		a, b, c := vertices[f[0]], vertices[f[1]], vertices[f[2]]
		if n.maxY-n.minY > n.maxZ-n.minZ {
			return a.Y + b.Y + c.Y
		}
		return a.Z + b.Z + c.Z
	}
	sort.Slice(faces, func(i, j int) bool { return center(faces[i]) < center(faces[j]) })
	mid := len(faces) / 2
	var err error
	n.left, err = buildShellIndex(ctx, vertices, faces[:mid])
	if err != nil {
		return nil, err
	}
	n.right, err = buildShellIndex(ctx, vertices, faces[mid:])
	return n, err
}

func (n *shellIndex) contains(ctx context.Context, vertices []Vec3, p Vec3) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if p.X >= n.maxX || p.Y < n.minY || p.Y > n.maxY || p.Z < n.minZ || p.Z > n.maxZ {
		return false, nil
	}
	if n.left != nil {
		left, err := n.left.contains(ctx, vertices, p)
		if err != nil {
			return false, err
		}
		right, err := n.right.contains(ctx, vertices, p)
		return left != right, err
	}
	odd := false
	for _, f := range n.faces {
		if crossesPositiveX(p, vertices[f[0]], vertices[f[1]], vertices[f[2]]) {
			odd = !odd
		}
	}
	return odd, nil
}

func crossesPositiveX(p, a, b, c Vec3) bool {
	a, b, c = subtract(a, p), subtract(b, p), subtract(c, p)
	// Round both products before subtraction so reversing an edge negates
	// its weight exactly. The half-open rule assigns ties to one side only.
	edge := func(u, v Vec3) float64 {
		return float64(u.Y*v.Z) - float64(u.Z*v.Y)
	}
	wa, wb, wc := edge(b, c), edge(c, a), edge(a, b)
	area := wa + wb + wc
	if area == 0 {
		return false
	}
	owns := func(w float64, u, v Vec3) bool {
		if w != 0 {
			return (w > 0) == (area > 0)
		}
		return (u.Z < v.Z || u.Z == v.Z && u.Y > v.Y) == (area > 0)
	}
	return owns(wa, b, c) && owns(wb, c, a) && owns(wc, a, b) &&
		(wa*a.X+wb*b.X+wc*c.X)/area > 1e-10
}
