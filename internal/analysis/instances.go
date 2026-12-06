package analysis

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"
)

type XYZ struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	Z float64 `json:"z"`
}

type Bounds3D struct {
	Min XYZ `json:"min"`
	Max XYZ `json:"max"`
}

type InstanceIdentity struct {
	ObjectID   int `json:"object_id"`
	InstanceID int `json:"instance_id" jsonschema:"Zero-based instance index within the object"`
}

type ProjectInstance struct {
	InstanceIdentity
	BuildItem     int       `json:"build_item" jsonschema:"One-based index in the main 3MF build"`
	Printable     bool      `json:"printable"`
	ResourcePath  string    `json:"resource_path"`
	PlateID       *int      `json:"plate_id"`
	Bounds        Bounds3D  `json:"bounds_mm"`
	Position      XYZ       `json:"position_mm"`
	Dimensions    XYZ       `json:"dimensions_mm"`
	Transform     matrix    `json:"transform_3mf"`
	Rotation      *XYZ      `json:"rotation_xyz_degrees"`
	PlatePosition *XYZ      `json:"plate_position_mm"`
	PlateBounds   *Bounds3D `json:"plate_bounds_mm"`
	unitScale     float64
}

// UnmarshalJSON treats a missing printable flag as printable, which is how
// snapshots persisted before 0.14.0 were sliced.
func (p *ProjectInstance) UnmarshalJSON(data []byte) error {
	type plain ProjectInstance
	decoded := plain{Printable: true}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*p = ProjectInstance(decoded)
	return nil
}

type ProjectPlate struct {
	ID       int               `json:"id"`
	Name     string            `json:"name"`
	Origin   *XYZ              `json:"workspace_origin_mm"`
	Settings map[string]string `json:"settings"`
}

type InstanceLayout struct {
	Plates    []ProjectPlate    `json:"plates"`
	Instances []ProjectInstance `json:"instances"`
}

func InspectProjectInstances(data []byte, archive *ProjectArchive) (InstanceLayout, error) {
	return inspectProjectInstances(context.Background(), data, archive)
}

func inspectProjectInstances(ctx context.Context, data []byte, archive *ProjectArchive) (InstanceLayout, error) {
	layout := InstanceLayout{Plates: []ProjectPlate{}, Instances: []ProjectInstance{}}
	index := map[InstanceIdentity]int{}
	err := walkGeometryContext(ctx, data, func(in expandedInstance) error {
		id := InstanceIdentity{in.item.ID, in.ordinal}
		if prev, exists := index[id]; exists || in.path != rootModel {
			return fmt.Errorf("unsupported or ambiguous build item identity at %d (previous index %d)", in.index+1, prev+1)
		}
		transform, err := transform(in.item.Transform)
		if err != nil {
			return err
		}
		minimum, maximum := geometryBounds(in.vertices)
		index[id] = len(layout.Instances)
		layout.Instances = append(layout.Instances, ProjectInstance{
			InstanceIdentity: id, BuildItem: in.index + 1, ResourcePath: in.path, Printable: !in.item.NotPrintable,
			Bounds:     Bounds3D{XYZ(minimum), XYZ(maximum)},
			Position:   XYZ{transform[9] * in.scale, transform[10] * in.scale, transform[11] * in.scale},
			Dimensions: XYZ{maximum.X - minimum.X, maximum.Y - minimum.Y, maximum.Z - minimum.Z},
			Transform:  transform, Rotation: rotationXYZ(transform), unitScale: in.scale,
		})
		return nil
	})
	if err != nil {
		return layout, err
	}
	if archive.members[ModelSettingsMember] == nil {
		return layout, nil
	}
	raw, err := archive.Read(ModelSettingsMember)
	if err != nil {
		return layout, err
	}
	raw, _, err = filterLayoutXML(raw, func(stack []xml.Name, elem xml.StartElement) bool {
		return len(stack) > 0 && elem.Name.Space != ""
	})
	if err != nil {
		return layout, err
	}
	var doc struct {
		XMLName xml.Name     `xml:"config"`
		Plates  []ModelPlate `xml:"plate"`
	}
	if err = xml.Unmarshal(raw, &doc); err != nil {
		return layout, err
	}
	plates := map[int]bool{}
	for _, plate := range doc.Plates {
		settings, err := uniqueMetadata(plate.Metadata)
		if err != nil {
			return layout, err
		}
		plateID, err := parseCanonicalInt(settings["plater_id"], 1)
		if err != nil || plates[plateID] {
			return layout, fmt.Errorf("invalid or duplicate Bambu plate ID %q", settings["plater_id"])
		}
		plates[plateID] = true
		layout.Plates = append(layout.Plates, ProjectPlate{ID: plateID, Name: settings["plater_name"], Settings: settings})
		for _, in := range plate.Instances {
			settings, err := uniqueMetadata(in.Metadata)
			if err != nil {
				return layout, err
			}
			object, objectErr := parseCanonicalInt(settings["object_id"], 1)
			ordinal, instanceErr := parseCanonicalInt(settings["instance_id"], 0)
			i, exists := index[InstanceIdentity{object, ordinal}]
			if objectErr != nil || instanceErr != nil || !exists || layout.Instances[i].PlateID != nil {
				return layout, fmt.Errorf("invalid, missing or duplicate plate assignment for object %q instance %q", settings["object_id"], settings["instance_id"])
			}
			layout.Instances[i].PlateID = &plateID
		}
	}
	if err := layout.addPlatePositions(archive); err != nil {
		return layout, err
	}
	return layout, nil
}

func uniqueMetadata(entries []Metadata) (map[string]string, error) {
	values := map[string]string{}
	for _, entry := range entries {
		if _, duplicate := values[entry.Key]; duplicate {
			return nil, fmt.Errorf("ambiguous duplicate metadata key %q", entry.Key)
		}
		values[entry.Key] = entry.Value
	}
	return values, nil
}

func parseCanonicalInt(raw string, min int) (int, error) {
	value, err := strconv.Atoi(raw)
	if err != nil || value < min || strconv.Itoa(value) != raw {
		return 0, fmt.Errorf("invalid ID %q", raw)
	}
	return value, nil
}

func linearAxes(m matrix) ([3]XYZ, float64) {
	axes := [3]XYZ{{m[0], m[1], m[2]}, {m[3], m[4], m[5]}, {m[6], m[7], m[8]}}
	scale := 1.0
	for i, a := range axes {
		n := math.Hypot(math.Hypot(a.X, a.Y), a.Z)
		if n == 0 || math.IsInf(n, 0) || math.IsNaN(n) {
			return axes, n
		}
		scale *= n
		axes[i] = XYZ{a.X / n, a.Y / n, a.Z / n}
	}
	return axes, scale
}

func determinant(axes [3]XYZ) float64 {
	a, b, c := axes[0], axes[1], axes[2]
	return dot(XYZ{a.Y*b.Z - a.Z*b.Y, a.Z*b.X - a.X*b.Z, a.X*b.Y - a.Y*b.X}, c)
}

func sheared(axes [3]XYZ) bool {
	a, b, c := axes[0], axes[1], axes[2]
	return math.Abs(dot(a, b)) > 1e-8 || math.Abs(dot(a, c)) > 1e-8 || math.Abs(dot(b, c)) > 1e-8
}

func (p ProjectInstance) LinearProperties() (det float64, mirrored, shear bool, err error) {
	axes, scale := linearAxes(p.Transform)
	if math.IsNaN(scale) || math.IsInf(scale, 0) {
		return 0, false, false, fmt.Errorf("numerically unsupported instance transform")
	}
	normalized := determinant(axes)
	if scale == 0 || normalized == 0 {
		return 0, false, false, fmt.Errorf("singular or numerically degenerate instance transform")
	}
	det = determinant([3]XYZ{{p.Transform[0], p.Transform[1], p.Transform[2]}, {p.Transform[3], p.Transform[4], p.Transform[5]}, {p.Transform[6], p.Transform[7], p.Transform[8]}})
	if math.Abs(normalized) < 1e-12 || det == 0 || math.IsNaN(det) || math.IsInf(det, 0) {
		return 0, false, false, fmt.Errorf("numerically unsupported near-singular or extreme instance transform")
	}
	return det, det < 0, sheared(axes), nil
}

func rotationXYZ(m matrix) *XYZ {
	for i := 0; i < 9; i += 3 {
		if math.Hypot(math.Hypot(m[i], m[i+1]), m[i+2]) < 1e-12 {
			return nil
		}
	}
	axes, _ := linearAxes(m)
	a, b, c := axes[0], axes[1], axes[2]
	if sheared(axes) || determinant(axes) <= 0 {
		return nil
	}
	y := math.Asin(math.Max(-1, math.Min(1, -a.Z)))
	x, z := math.Atan2(b.Z, c.Z), math.Atan2(a.Y, a.X)
	if math.Abs(math.Cos(y)) < 1e-8 {
		x, z = 0, math.Atan2(-b.X, b.Y)
	}
	const degrees = 180 / math.Pi
	return &XYZ{x * degrees, y * degrees, z * degrees}
}

func dot(a, b XYZ) float64 {
	return a.X*b.X + a.Y*b.Y + a.Z*b.Z
}

func offset(a, b XYZ) XYZ { return XYZ{a.X + b.X, a.Y + b.Y, a.Z + b.Z} }

func (layout *InstanceLayout) addPlatePositions(archive *ProjectArchive) error {
	if len(layout.Plates) == 0 {
		return nil
	}
	cfg, err := ReadProjectConfig(archive)
	if err != nil {
		return err
	}
	bed, ok := rectangularBed(cfg["printable_area"])
	for i := range layout.Plates {
		p := &layout.Plates[i]
		if p.ID != i+1 || (i > 0 && !ok) {
			return nil
		}
	}
	for i := range layout.Plates {
		origin := bambuPlateOrigin(i, len(layout.Plates), bed)
		layout.Plates[i].Origin = &origin
	}
	for i := range layout.Instances {
		in := &layout.Instances[i]
		if in.PlateID == nil {
			continue
		}
		origin := *layout.Plates[*in.PlateID-1].Origin
		negative := XYZ{-origin.X, -origin.Y, -origin.Z}
		position := offset(in.Position, negative)
		in.PlatePosition = &position
		in.PlateBounds = &Bounds3D{offset(in.Bounds.Min, negative), offset(in.Bounds.Max, negative)}
	}
	return nil
}

type InstanceMotion struct {
	Translate *XYZ `json:"translate_mm,omitempty" jsonschema:"Delta in workspace millimetres"`
	Rotate    *XYZ `json:"rotate_xyz_degrees,omitempty" jsonschema:"Delta about the instance origin in workspace axes, applied X then Y then Z"`
}

func (motion InstanceMotion) TranslationOnly() bool {
	return motion.Translate != nil && (motion.Rotate == nil || *motion.Rotate == (XYZ{}))
}

func (motion InstanceMotion) apply(in ProjectInstance) (matrix, error) {
	m := in.Transform
	if motion.Translate == nil && motion.Rotate == nil {
		return m, fmt.Errorf("supply translation or rotation")
	}
	_, mirrored, shear, err := in.LinearProperties()
	if err != nil {
		return m, err
	}
	if !motion.TranslationOnly() && in.Rotation == nil {
		switch {
		case mirrored:
			return m, fmt.Errorf("rotation of a mirrored instance is unsupported")
		case shear:
			return m, fmt.Errorf("rotation of a sheared instance is unsupported")
		default:
			return m, fmt.Errorf("rotation of this numerically extreme instance is unsupported")
		}
	}
	if motion.Translate != nil {
		p := *motion.Translate
		if !boundedXYZ(p, 1e5) {
			return m, fmt.Errorf("translation is outside the supported finite range")
		}
		for i, delta := range [...]float64{p.X, p.Y, p.Z} {
			if delta != 0 {
				m[9+i] += delta / in.unitScale
			}
		}
		if !boundedXYZ(XYZ{m[9], m[10], m[11]}, math.MaxFloat64) {
			return m, fmt.Errorf("resulting translation is not finite")
		}
	}
	if motion.Rotate != nil && !motion.TranslationOnly() {
		a := *motion.Rotate
		if !boundedXYZ(a, 360) {
			return m, fmt.Errorf("rotation is outside the supported finite range")
		}
		sx, cx := math.Sincos(a.X * math.Pi / 180)
		sy, cy := math.Sincos(a.Y * math.Pi / 180)
		sz, cz := math.Sincos(a.Z * math.Pi / 180)
		for i := 0; i < 9; i += 3 {
			x, y, z := m[i], m[i+1], m[i+2]
			y, z = cx*y-sx*z, sx*y+cx*z
			x, z = cy*x+sy*z, -sy*x+cy*z
			m[i], m[i+1], m[i+2] = cz*x-sz*y, sz*x+cz*y, z
		}
	}
	if m == in.Transform {
		return m, fmt.Errorf("no instance transform change")
	}
	return m, nil
}

func boundedXYZ(v XYZ, limit float64) bool {
	return math.Abs(v.X) <= limit && math.Abs(v.Y) <= limit && math.Abs(v.Z) <= limit
}

// Start-tag attributes are located lexically after encoding/xml verifies the
// element structure. This preserves namespace spelling and unknown markup.
var xmlAttribute = regexp.MustCompile(`[^\s=<>/]+\s*=\s*("[^"]*"|'[^']*')`)

func layoutAttributeRange(tag []byte, key string) (int, int, error) {
	start, end := -1, -1
	for _, match := range xmlAttribute.FindAllSubmatchIndex(tag, -1) {
		name, _, _ := bytes.Cut(tag[match[0]:match[2]], []byte("="))
		if strings.TrimSpace(string(name)) != key {
			continue
		}
		if start >= 0 {
			return -1, -1, fmt.Errorf("duplicate %s attribute", key)
		}
		start, end = match[2]+1, match[3]-1
	}
	return start, end, nil
}

var transformToken = regexp.MustCompile(`[^ \t\r\n]+`)

func rewriteBuildTransforms(raw []byte, updates map[int]matrix) ([]byte, error) {
	type edit struct {
		start, end int
		value      string
	}
	changes := []edit{}
	d := xml.NewDecoder(bytes.NewReader(raw))
	var stack []xml.Name
	item, matched := 0, 0
	for {
		start := int(d.InputOffset())
		token, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch node := token.(type) {
		case xml.StartElement:
			stack = append(stack, node.Name)
			if len(stack) != 3 || stack[0].Local != "model" || stack[1].Local != "build" ||
				node.Name.Local != "item" || node.Name.Space != stack[0].Space || stack[1].Space != stack[0].Space {
				continue
			}
			item++
			m, ok := updates[item]
			if !ok {
				continue
			}
			matched++
			fields := make([]string, len(m))
			for i, v := range m {
				fields[i] = strconv.FormatFloat(v, 'g', -1, 64)
			}
			value := strings.Join(fields, " ")
			end := int(d.InputOffset())
			tag := raw[start:end]
			begin, finish, err := layoutAttributeRange(tag, "transform")
			if err != nil {
				return nil, err
			}
			if begin >= 0 {
				tokens := transformToken.FindAllIndex(tag[begin:finish], -1)
				original, err := transform(attribute(node, "transform"))
				if err != nil {
					return nil, err
				}
				if len(tokens) == len(m) && linearEqual(original, m) {
					for i := 9; i < 12; i++ {
						if original[i] != m[i] {
							changes = append(changes, edit{start + begin + tokens[i][0], start + begin + tokens[i][1], fields[i]})
						}
					}
					continue
				}
			}
			if begin >= 0 {
				changes = append(changes, edit{start + begin, start + finish, value})
			} else {
				at := end - 1
				if raw[at-1] == '/' {
					at--
				}
				changes = append(changes, edit{at, at, ` transform="` + value + `"`})
			}
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		}
	}
	if matched != len(updates) {
		return nil, fmt.Errorf("could not locate all build items")
	}
	var result bytes.Buffer
	prev := 0
	for _, e := range changes {
		result.Write(raw[prev:e.start])
		result.WriteString(e.value)
		prev = e.end
	}
	result.Write(raw[prev:])
	return result.Bytes(), nil
}

func TransformProjectInstance(data []byte, archive *ProjectArchive, id InstanceIdentity, motion InstanceMotion) ([]byte, ProjectInstance, ProjectInstance, error) {
	var before, after ProjectInstance
	layout, err := InspectProjectInstances(data, archive)
	if err != nil {
		return nil, before, after, err
	}
	for _, in := range layout.Instances {
		if in.InstanceIdentity == id {
			before = in
			break
		}
	}
	if before.BuildItem == 0 {
		return nil, before, after, fmt.Errorf("unknown object or instance ID")
	}
	if before.PlateID != nil {
		for _, plate := range layout.Plates {
			if plate.ID == *before.PlateID && plate.Settings["locked"] == "true" {
				return nil, before, after, fmt.Errorf("instance plate is locked")
			}
		}
	}
	m, err := motion.apply(before)
	if err != nil {
		return nil, before, after, err
	}
	if archive.Sliced {
		return nil, before, after, fmt.Errorf("use an unsliced project")
	}
	root := strings.TrimPrefix(rootModel, "/")
	raw, err := archive.Read(root)
	if err != nil {
		return nil, before, after, err
	}
	replacement, err := rewriteBuildTransforms(raw, map[int]matrix{before.BuildItem: m})
	if err != nil {
		return nil, before, after, err
	}
	edited, err := archive.replaceLayout(map[string][]byte{root: replacement})
	if err != nil {
		return nil, before, after, err
	}
	p, err := OpenProjectArchive(edited)
	if err == nil {
		err = p.Verify()
	}
	if err == nil {
		err = archive.verifyUnchangedMeshMembers(context.Background(), p)
	}
	if err != nil {
		return nil, before, after, err
	}
	result, err := InspectProjectInstances(edited, p)
	if err != nil {
		return nil, before, after, err
	}
	if len(result.Instances) != len(layout.Instances) {
		return nil, before, after, fmt.Errorf("instance count changed during transform")
	}
	for i, in := range result.Instances {
		old := layout.Instances[i]
		if old.InstanceIdentity != id {
			if !reflect.DeepEqual(old, in) {
				return nil, before, after, fmt.Errorf("unrelated instance %v changed", old.InstanceIdentity)
			}
			continue
		}
		if in.InstanceIdentity != id || in.BuildItem != old.BuildItem || in.Transform != m || !reflect.DeepEqual(in.PlateID, old.PlateID) {
			return nil, before, after, fmt.Errorf("edited transform or plate could not be verified")
		}
		if motion.TranslationOnly() && !verifyTranslatedBounds(old, in, *motion.Translate) {
			return nil, before, after, fmt.Errorf("translated bounds or linear transform could not be verified")
		}
		after = in
	}
	return edited, before, after, nil
}

func linearEqual(a, b matrix) bool {
	for i := 0; i < 9; i++ {
		if math.Float64bits(a[i]) != math.Float64bits(b[i]) {
			return false
		}
	}
	return true
}

func (p ProjectInstance) SameLinearTransform(other ProjectInstance) bool {
	return linearEqual(p.Transform, other.Transform)
}

func verifyTranslatedBounds(before, after ProjectInstance, delta XYZ) bool {
	// Absolute millimetre tolerance; larger rounding errors are not accepted.
	const tolerance = 1e-7
	near := func(a, b XYZ) bool { return boundedXYZ(XYZ{a.X - b.X, a.Y - b.Y, a.Z - b.Z}, tolerance) }
	return before.SameLinearTransform(after) && near(after.Position, offset(before.Position, delta)) &&
		near(after.Bounds.Min, offset(before.Bounds.Min, delta)) && near(after.Bounds.Max, offset(before.Bounds.Max, delta)) &&
		near(after.Dimensions, before.Dimensions)
}
