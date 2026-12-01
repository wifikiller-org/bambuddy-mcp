package analysis

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"math"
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
	layout := InstanceLayout{Plates: []ProjectPlate{}, Instances: []ProjectInstance{}}
	index := map[InstanceIdentity]int{}
	err := walkGeometry(data, func(in expandedInstance) error {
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

func rotationXYZ(m matrix) *XYZ {
	axes := [3]XYZ{{m[0], m[1], m[2]}, {m[3], m[4], m[5]}, {m[6], m[7], m[8]}}
	for i, a := range axes {
		n := math.Hypot(math.Hypot(a.X, a.Y), a.Z)
		if n < 1e-12 {
			return nil
		}
		axes[i] = XYZ{a.X / n, a.Y / n, a.Z / n}
	}
	a, b, c := axes[0], axes[1], axes[2]
	if math.Abs(dot(a, b)) > 1e-8 || math.Abs(dot(a, c)) > 1e-8 || math.Abs(dot(b, c)) > 1e-8 ||
		dot(XYZ{a.Y*b.Z - a.Z*b.Y, a.Z*b.X - a.X*b.Z, a.X*b.Y - a.Y*b.X}, c) < 0 {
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

func (motion InstanceMotion) apply(in ProjectInstance) (matrix, error) {
	m := in.Transform
	if in.Rotation == nil {
		return m, fmt.Errorf("singular, mirrored or sheared instance transform is unsupported for editing")
	}
	if motion.Translate == nil && motion.Rotate == nil {
		return m, fmt.Errorf("supply translation or rotation")
	}
	if motion.Translate != nil {
		p := *motion.Translate
		if !boundedXYZ(p, 1e5) {
			return m, fmt.Errorf("translation is outside the supported finite range")
		}
		m[9] += p.X / in.unitScale
		m[10] += p.Y / in.unitScale
		m[11] += p.Z / in.unitScale
	}
	if motion.Rotate != nil {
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

func rewriteBuildTransforms(raw []byte, updates map[int]matrix) ([]byte, error) {
	type edit struct {
		start, end int
		value      string
	}
	changes := []edit{}
	d := xml.NewDecoder(bytes.NewReader(raw))
	var stack []xml.Name
	item := 0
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
	if len(changes) != len(updates) {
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
	if err != nil {
		return nil, before, after, err
	}
	layout, err = InspectProjectInstances(edited, p)
	if err != nil {
		return nil, before, after, err
	}
	for _, in := range layout.Instances {
		if in.InstanceIdentity == id && in.Transform == m {
			return edited, before, in, nil
		}
	}
	return nil, before, after, fmt.Errorf("edited transform could not be verified")
}
