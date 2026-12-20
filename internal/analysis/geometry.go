package analysis

import (
	"context"
	"encoding/xml"
	"fmt"
	"math"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/wifikiller-org/bambuddy-mcp/internal/geometry"
	"github.com/wifikiller-org/bambuddy-mcp/internal/limits"
)

type vertex struct {
	X float64 `xml:"x,attr"`
	Y float64 `xml:"y,attr"`
	Z float64 `xml:"z,attr"`
}
type triangle struct {
	A int `xml:"v1,attr"`
	B int `xml:"v2,attr"`
	C int `xml:"v3,attr"`
}
type instance struct {
	ID        int
	Path      string
	Transform string
	// NotPrintable is set by printable="0" or "false" on a build item.
	NotPrintable bool
}

func (in *instance) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	const production = "http://schemas.microsoft.com/3dmanufacturing/production/2015/06"
	seen := map[string]bool{}
	for _, attr := range start.Attr {
		name := attr.Name
		switch {
		case name.Space == "" && (name.Local == "objectid" || name.Local == "transform" || name.Local == "printable"):
		case name.Local == "path" && (name.Space == production || name.Space == ""):
		default:
			continue
		}
		if seen[name.Local] {
			return fmt.Errorf("duplicate instance attribute %s", name.Local)
		}
		seen[name.Local] = true
		switch name.Local {
		case "objectid":
			id, err := strconv.Atoi(attr.Value)
			if err != nil {
				return fmt.Errorf("invalid instance object ID: %w", err)
			}
			in.ID = id
		case "transform":
			in.Transform = attr.Value
		case "path":
			in.Path = attr.Value
		case "printable":
			switch strings.TrimSpace(attr.Value) {
			case "0", "false":
				in.NotPrintable = true
			case "1", "true":
			default:
				return fmt.Errorf("invalid printable attribute %q", attr.Value)
			}
		}
	}
	return d.Skip()
}

type meshObject struct {
	ID         int        `xml:"id,attr"`
	Vertices   []vertex   `xml:"mesh>vertices>vertex"`
	Triangles  []triangle `xml:"mesh>triangles>triangle"`
	Components []instance `xml:"components>component"`
}
type meshModel struct {
	XMLName xml.Name     `xml:"model"`
	Unit    string       `xml:"unit,attr"`
	Objects []meshObject `xml:"resources>object"`
	Build   []instance   `xml:"build>item"`
}
type matrix [12]float64

func transform(s string) (matrix, error) {
	m := matrix{1, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0}
	if s == "" {
		return m, nil
	}
	f := strings.Fields(s)
	if len(f) != 12 {
		return m, fmt.Errorf("invalid 3MF transform: expected 12 values, got %d", len(f))
	}
	for i, x := range f {
		v, e := strconv.ParseFloat(x, 64)
		if e != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return m, fmt.Errorf("invalid 3MF transform: value %d must be a finite number", i+1)
		}
		m[i] = v
	}
	return m, nil
}

func completeTransformReflected(chain []matrix) bool {
	reflected := false
	for _, m := range chain {
		determinant := m[0]*(m[4]*m[8]-m[5]*m[7]) -
			m[1]*(m[3]*m[8]-m[5]*m[6]) +
			m[2]*(m[3]*m[7]-m[4]*m[6])
		if determinant < 0 {
			reflected = !reflected
		}
	}
	return reflected
}
func (m matrix) apply(v vertex) vertex {
	return vertex{v.X*m[0] + v.Y*m[3] + v.Z*m[6] + m[9], v.X*m[1] + v.Y*m[4] + v.Z*m[7] + m[10], v.X*m[2] + v.Y*m[5] + v.Z*m[8] + m[11]}
}

type point2 struct{ X, Y float64 }
type edge2 struct{ A, B point2 }
type bore struct {
	X        float64 `json:"center_x_mm"`
	Y        float64 `json:"center_y_mm"`
	Diameter float64 `json:"diameter_mm"`
	Z        float64 `json:"section_z_mm"`
	Residual float64 `json:"max_radial_residual_mm"`
}

func roundPoint(v point2) point2 { return point2{math.Round(v.X*1e5) / 1e5, math.Round(v.Y*1e5) / 1e5} }
func circle(points []point2, z float64) (bore, bool) {
	if len(points) < 12 {
		return bore{}, false
	}
	// Algebraic circle fit around centroid, followed by radial residual check.
	var x, y float64
	for _, p := range points {
		x += p.X
		y += p.Y
	}
	x /= float64(len(points))
	y /= float64(len(points))
	var a, b, c, d, e float64
	for _, p := range points {
		u, v := p.X-x, p.Y-y
		q := u*u + v*v
		a += u * u
		b += u * v
		c += v * v
		d += u * q / 2
		e += v * q / 2
	}
	det := a*c - b*b
	if det <= 1e-12 {
		return bore{}, false
	}
	x += (c*d - b*e) / det
	y += (a*e - b*d) / det
	var r float64
	for _, p := range points {
		r += math.Hypot(p.X-x, p.Y-y)
	}
	r /= float64(len(points))
	var err float64
	for _, p := range points {
		err = math.Max(err, math.Abs(math.Hypot(p.X-x, p.Y-y)-r))
	}
	if r < 0.1 || err > math.Max(0.025, r*0.008) {
		return bore{}, false
	}
	return bore{x, y, 2 * r, z, err}, true
}
func section(v []vertex, t []triangle, z float64) []bore {
	adj := map[point2][]point2{}
	edges := map[edge2]bool{}
	for _, tri := range t {
		pts := []point2{}
		vv := []vertex{v[tri.A], v[tri.B], v[tri.C]}
		for i, p := range vv {
			q := vv[(i+1)%3]
			if (p.Z <= z) == (q.Z <= z) {
				continue
			}
			f := (z - p.Z) / (q.Z - p.Z)
			pts = append(pts, roundPoint(point2{p.X + f*(q.X-p.X), p.Y + f*(q.Y-p.Y)}))
		}
		if len(pts) != 2 || pts[0] == pts[1] {
			continue
		}
		a, b := pts[0], pts[1]
		if edges[edge2{a, b}] || edges[edge2{b, a}] {
			continue
		}
		edges[edge2{a, b}] = true
		adj[a] = append(adj[a], b)
		adj[b] = append(adj[b], a)
	}
	seen := map[point2]bool{}
	loops := [][]point2{}
	for start := range adj {
		if seen[start] {
			continue
		}
		p := start
		prev := point2{}
		first := true
		loop := []point2{}
		closed := false
		for !seen[p] {
			seen[p] = true
			loop = append(loop, p)
			n := adj[p]
			if len(n) != 2 {
				break
			}
			next := n[0]
			if !first && next == prev {
				next = n[1]
			}
			first = false
			prev, p = p, next
			if p == start {
				closed = true
				break
			}
		}
		if closed && len(loop) >= 3 {
			loops = append(loops, loop)
		}
	}
	inside := func(p point2, poly []point2) bool {
		hit := false
		for i, a := range poly {
			b := poly[(i+1)%len(poly)]
			if (a.Y > p.Y) != (b.Y > p.Y) && p.X < (b.X-a.X)*(p.Y-a.Y)/(b.Y-a.Y)+a.X {
				hit = !hit
			}
		}
		return hit
	}
	out := []bore{}
	for i, l := range loops {
		depth := 0
		for j, outer := range loops {
			if i != j && inside(l[0], outer) {
				depth++
			}
		}
		if depth%2 != 1 {
			continue
		}
		if b, ok := circle(l, z); ok {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].X == out[j].X {
			return out[i].Y < out[j].Y
		}
		return out[i].X < out[j].X
	})
	return out
}

const rootModel = "/3D/3dmodel.model"

var modelUnitMM = map[string]float64{"": 1, "millimeter": 1, "micron": 0.001, "centimeter": 10, "meter": 1000, "inch": 25.4, "foot": 304.8}

type expandedInstance struct {
	item           instance
	index, ordinal int
	path           string
	scale          float64
	vertices       []vertex
	triangles      []triangle
	parts          []meshPartZ
}

type meshPartZ struct {
	id       int
	min, max float64
}

func walkGeometry(data []byte, visit func(expandedInstance) error) error {
	return walkGeometryContext(context.Background(), data, visit)
}

func walkGeometryContext(ctx context.Context, data []byte, visit func(expandedInstance) error) error {
	return walkGeometryWithLimits(ctx, data, false, limits.Vertices.Value(), limits.Triangles.Value(), visit)
}

func walkGeometryParts(ctx context.Context, data []byte, collectParts bool, visit func(expandedInstance) error) error {
	return walkGeometryWithLimits(ctx, data, collectParts, limits.Vertices.Value(), limits.Triangles.Value(), visit)
}

func walkGeometryWithLimits(ctx context.Context, data []byte, collectParts bool, vertexLimit, triangleLimit int64, visit func(expandedInstance) error) error {
	zr, e := readArchive(data)
	if e != nil {
		return e
	}
	models := map[string]meshModel{}
	var total uint64
	for _, f := range zr.zip.File {
		if !strings.HasSuffix(strings.ToLower(f.Name), ".model") {
			continue
		}
		if err := checkModelSize(f, &total); err != nil {
			return err
		}
		var m meshModel
		if err := scanModelContext(ctx, f, func(d *xml.Decoder) error { return d.Decode(&m) }); err != nil {
			return err
		}
		name := path.Clean("/" + f.Name)
		if _, duplicate := models[name]; duplicate {
			return fmt.Errorf("duplicate model member %s", name)
		}
		ids := map[int]bool{}
		for _, obj := range m.Objects {
			if obj.ID < 1 || ids[obj.ID] {
				return fmt.Errorf("invalid or duplicate resource object ID %d in %s", obj.ID, name)
			}
			ids[obj.ID] = true
		}
		models[name] = m
	}
	m, ok := models[rootModel]
	if !ok || len(m.Build) == 0 {
		return fmt.Errorf("missing standard 3MF build")
	}
	scale, ok := modelUnitMM[m.Unit]
	if !ok {
		return fmt.Errorf("unsupported model unit")
	}
	var expand func(string, instance, []matrix, int) ([]vertex, []triangle, error)
	expanded, triangles, visited := 0, 0, 0
	var parts []meshPartZ
	recordPart := func(id int, v []vertex, t []triangle) {
		if !collectParts {
			return
		}
		part := meshPartZ{id: id, min: math.Inf(1), max: math.Inf(-1)}
		for _, tr := range t {
			for _, i := range [...]int{tr.A, tr.B, tr.C} {
				part.min = min(part.min, v[i].Z)
				part.max = max(part.max, v[i].Z)
			}
		}
		parts = append(parts, part)
	}
	expand = func(name string, in instance, parents []matrix, depth int) ([]vertex, []triangle, error) {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		visited++
		if visited > 100000 || depth > 32 {
			return nil, nil, fmt.Errorf("component nesting limit")
		}
		parent := models[name]
		name = componentPath(name, in.Path)
		model, ok := models[name]
		if !ok {
			return nil, nil, fmt.Errorf("missing component model %s", name)
		}
		parentUnit, childUnit := parent.Unit, model.Unit
		childScale, ok := modelUnitMM[childUnit]
		if !ok {
			return nil, nil, fmt.Errorf("unsupported model unit %q", childUnit)
		}
		unitRatio := childScale / modelUnitMM[parentUnit]
		mx, e := transform(in.Transform)
		if e != nil {
			return nil, nil, e
		}
		for i := range 9 {
			mx[i] *= unitRatio
		}
		chain := append([]matrix{mx}, parents...)
		for _, obj := range model.Objects {
			if obj.ID != in.ID {
				continue
			}
			expanded += len(obj.Vertices)
			if int64(expanded) > vertexLimit {
				return nil, nil, fmt.Errorf("expanded vertices %d exceed geometry limit %d", expanded, vertexLimit)
			}
			triangles += len(obj.Triangles)
			if int64(triangles) > triangleLimit {
				return nil, nil, fmt.Errorf("expanded triangles %d exceed geometry limit %d", triangles, triangleLimit)
			}
			v := append([]vertex(nil), obj.Vertices...)
			t := append([]triangle(nil), obj.Triangles...)
			if completeTransformReflected(chain) {
				for i := range t {
					t[i].B, t[i].C = t[i].C, t[i].B
				}
			}
			for i, p := range v {
				if i%8192 == 0 {
					if err := ctx.Err(); err != nil {
						return nil, nil, err
					}
				}
				for _, a := range chain {
					p = a.apply(p)
				}
				p.X *= scale
				p.Y *= scale
				p.Z *= scale
				if math.IsNaN(p.X+p.Y+p.Z) || math.IsInf(p.X+p.Y+p.Z, 0) {
					return nil, nil, fmt.Errorf("invalid vertex")
				}
				v[i] = p
			}
			for i, tr := range t {
				if i%8192 == 0 {
					if err := ctx.Err(); err != nil {
						return nil, nil, err
					}
				}
				if tr.A < 0 || tr.B < 0 || tr.C < 0 || tr.A >= len(v) || tr.B >= len(v) || tr.C >= len(v) {
					return nil, nil, fmt.Errorf("invalid triangle index")
				}
			}
			if depth == 0 && (len(v) > 0 || len(obj.Components) == 0) {
				recordPart(in.ID, v, t)
			}
			for _, child := range obj.Components {
				cv, ct, e := expand(name, child, chain, depth+1)
				if e != nil {
					return nil, nil, e
				}
				if depth == 0 {
					recordPart(child.ID, cv, ct)
				}
				offset := len(v)
				for _, tr := range ct {
					t = append(t, triangle{tr.A + offset, tr.B + offset, tr.C + offset})
				}
				v = append(v, cv...)
			}
			return v, t, nil
		}
		return nil, nil, fmt.Errorf("%s /model/resources/object[@id=%d]: missing resource", name, in.ID)
	}

	ordinals := map[int]int{}
	for index, in := range m.Build {
		parts = nil
		v, t, e := expand(rootModel, in, nil, 0)
		if e != nil {
			return e
		}
		if len(v) == 0 || len(t) == 0 {
			return fmt.Errorf("empty mesh")
		}
		ordinal := ordinals[in.ID]
		ordinals[in.ID]++
		if err := visit(expandedInstance{in, index, ordinal, componentPath(rootModel, in.Path), scale, v, t, parts}); err != nil {
			return err
		}
	}
	return nil
}

func componentPath(parent, reference string) string {
	if reference == "" {
		return parent
	}
	if strings.HasPrefix(reference, "/") {
		return path.Clean(reference)
	}
	return path.Join(path.Dir(parent), reference)
}

func Geometry(data []byte) (any, error) {
	return GeometryContext(context.Background(), data)
}

func GeometryContext(ctx context.Context, data []byte) (any, error) {
	objects := []any{}
	warnings := []string{"Circular hole candidates are fitted from five XY sections of triangulated meshes. Only vertical holes detected; bore depths and through/blind status are not established. Faceting, non-manifold meshes and overlapping components can affect results.", "Mesh measures are calculated from expanded triangulated geometry in global model millimetres. Topology uses shared vertex indices only; coincident but separately indexed vertices are not welded. Volume is withheld when closure, edge manifoldness, face orientation or shell signs are ambiguous. Local-coordinate measurements, self-intersection detection and vertex-manifold proof are unsupported."}
	err := walkGeometryContext(ctx, data, func(in expandedInstance) error {
		v, t := in.vertices, in.triangles
		lo, hi := geometryBounds(v)
		sections := []any{}
		for _, fraction := range []float64{0.1, 0.25, 0.5, 0.75, 0.9} {
			z := lo.Z + (hi.Z-lo.Z)*fraction
			sections = append(sections, map[string]any{"z_mm": z, "circular_hole_candidates": section(v, t, z)})
		}
		object := map[string]any{
			"object_id":         in.item.ID,
			"instance_id":       in.ordinal,
			"build_index":       in.index,
			"coordinate_system": "global_model_mm",
			"dimensions_mm":     map[string]float64{"x": hi.X - lo.X, "y": hi.Y - lo.Y, "z": hi.Z - lo.Z},
			"sections":          sections,
		}
		if int64(len(t)) > limits.GeometryFaces.Value() {
			object["mesh_inspection"] = map[string]any{
				"status":        "not_computed_resource_limit",
				"face_count":    len(t),
				"maximum_faces": limits.GeometryFaces.Value(),
			}
			warnings = append(warnings, fmt.Sprintf("object %d instance %d: mesh topology and mass properties were not computed because the face limit was exceeded", in.item.ID, in.ordinal))
		} else {
			mesh := geometry.Mesh{Vertices: make([]geometry.Vec3, len(v)), Faces: make([]geometry.Face, len(t))}
			for i, point := range v {
				mesh.Vertices[i] = geometry.Vec3{X: point.X, Y: point.Y, Z: point.Z}
			}
			for i, face := range t {
				mesh.Faces[i] = geometry.Face{uint32(face.A), uint32(face.B), uint32(face.C)}
			}
			inspection, err := geometry.Inspect(ctx, mesh)
			if err != nil {
				return err
			}
			object["mesh_inspection"] = map[string]any{"status": "computed", "metrics": inspection}
		}
		objects = append(objects, object)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"objects": objects, "warnings": warnings}, nil
}

func geometryBounds(v []vertex) (vertex, vertex) {
	lo, hi := v[0], v[0]
	for _, p := range v {
		lo.X = math.Min(lo.X, p.X)
		lo.Y = math.Min(lo.Y, p.Y)
		lo.Z = math.Min(lo.Z, p.Z)
		hi.X = math.Max(hi.X, p.X)
		hi.Y = math.Max(hi.Y, p.Y)
		hi.Z = math.Max(hi.Z, p.Z)
	}
	return lo, hi
}
