package analysis

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const ArrangePlanFormat = "bambuddy-mcp/instance-plan/v1"

// PlannedInstance is one resulting instance. Existing instances keep their
// identity; new copies have CopyOf set and take the next free zero-based
// instance index of the object. Transform is the exact 3MF build transform.
type PlannedInstance struct {
	InstanceIdentity
	CopyOf     *InstanceIdentity `json:"copy_of,omitempty" jsonschema:"Template instance for a new copy; absent for an existing instance"`
	PlateID    int               `json:"plate_id"`
	PositionMM XYZ               `json:"plate_position_mm" jsonschema:"Instance origin in plate-local millimetres"`
	RotationZ  float64           `json:"rotation_z_delta_degrees" jsonschema:"Counter-clockwise rotation about Z relative to the source instance"`
	Transform  matrix            `json:"transform_3mf"`
}

// ArrangePlan is the exact, hashable plan shared by preview and patch.
type ArrangePlan struct {
	Format       string            `json:"format"`
	SourceID     int               `json:"source_id"`
	SourceSHA256 string            `json:"source_sha256"`
	Mode         string            `json:"mode"`
	PlateID      int               `json:"plate_id"`
	Template     *InstanceIdentity `json:"template,omitempty"`
	// RequestedCount is the number of placements a writable plan must hold.
	RequestedCount int               `json:"requested_count"`
	PrinterProfile string            `json:"printer_profile,omitempty"`
	Options        ArrangeOptions    `json:"options"`
	Area           ArrangeArea       `json:"area"`
	BoundingBoxes  bool              `json:"bounding_box_validation,omitempty"`
	Placements     []PlannedInstance `json:"placements"`
}

// PlanHash is the SHA-256 of the canonical JSON encoding of the plan.
func PlanHash(plan ArrangePlan) (string, error) {
	raw, err := json.Marshal(plan)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func (p ArrangePlan) NewCopies() int {
	n := 0
	for _, in := range p.Placements {
		if in.CopyOf != nil {
			n++
		}
	}
	return n
}

func formatTransform(m matrix) string {
	fields := make([]string, len(m))
	for i, v := range m {
		fields[i] = strconv.FormatFloat(v, 'g', -1, 64)
	}
	return strings.Join(fields, " ")
}

// rotateTransformZ rotates the linear part of m counter-clockwise about the
// workspace Z axis and leaves the translation unchanged.
func rotateTransformZ(m matrix, degrees float64) matrix {
	if degrees == 0 {
		return m
	}
	s, c := exactSinCos(degrees)
	for i := 0; i < 9; i += 3 {
		x, y := m[i], m[i+1]
		m[i], m[i+1] = c*x-s*y, s*x+c*y
	}
	return m
}

// placedTransform rotates the source transform about its origin and moves the
// origin to a plate-local XY position. Z is preserved.
func placedTransform(src ProjectInstance, plateOrigin XYZ, x, y, degrees float64) matrix {
	m := rotateTransformZ(src.Transform, degrees)
	m[9] = (plateOrigin.X + x) / src.unitScale
	m[10] = (plateOrigin.Y + y) / src.unitScale
	return m
}

// zOnlyChange accepts transforms that differ from src by a rotation about Z
// and an XY translation.
func zOnlyChange(src, m matrix) bool {
	for _, v := range m {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	if m[2] != src[2] || m[5] != src[5] || m[8] != src[8] || m[11] != src[11] || !boundedXYZ(XYZ{m[9], m[10], 0}, 1e5) {
		return false
	}
	if linearEqual(src, m) {
		_, _, _, err := (ProjectInstance{Transform: src}).LinearProperties()
		return err == nil
	}
	_, _, shear, err := (ProjectInstance{Transform: src}).LinearProperties()
	if err != nil || shear {
		return false
	}
	for i := 0; i < 9; i += 3 {
		a, b := math.Hypot(src[i], src[i+1]), math.Hypot(m[i], m[i+1])
		if math.Abs(a-b) > 1e-9*math.Max(1, a) {
			return false
		}
	}
	// The XY parts of all three rows must turn by the same angle.
	var angle *float64
	for i := 0; i < 9; i += 3 {
		if math.Hypot(src[i], src[i+1]) < 1e-12 {
			continue
		}
		a := math.Atan2(m[i+1], m[i]) - math.Atan2(src[i+1], src[i])
		a = math.Remainder(a, 2*math.Pi)
		if angle == nil {
			angle = &a
		} else if math.Abs(math.Remainder(a-*angle, 2*math.Pi)) > 1e-9 {
			return false
		}
	}
	return true
}

func plateOriginOf(layout InstanceLayout, plateID int) (XYZ, bool) {
	for _, p := range layout.Plates {
		if p.ID == plateID && p.Origin != nil {
			return *p.Origin, true
		}
	}
	return XYZ{}, false
}

func plateLocked(layout InstanceLayout, plateID int) (bool, bool) {
	for _, p := range layout.Plates {
		if p.ID == plateID {
			return p.Settings["locked"] == "true", true
		}
	}
	return false, false
}

// ValidatePlanIdentities checks plan identities against the source layout.
func validatePlanIdentities(layout InstanceLayout, placements []PlannedInstance) (map[InstanceIdentity]ProjectInstance, error) {
	byID := map[InstanceIdentity]ProjectInstance{}
	count := map[int]int{}
	for _, in := range layout.Instances {
		byID[in.InstanceIdentity] = in
		count[in.ObjectID]++
	}
	if len(placements) == 0 || len(placements) > 512 {
		return nil, fmt.Errorf("a plan needs 1 to 512 placements")
	}
	seen := map[InstanceIdentity]bool{}
	next := map[int]int{}
	for _, p := range placements {
		if seen[p.InstanceIdentity] {
			return nil, fmt.Errorf("duplicate planned instance %d/%d", p.ObjectID, p.InstanceID)
		}
		seen[p.InstanceIdentity] = true
		locked, exists := plateLocked(layout, p.PlateID)
		if !exists {
			return nil, fmt.Errorf("unknown plate %d", p.PlateID)
		}
		if locked {
			return nil, fmt.Errorf("plate %d is locked", p.PlateID)
		}
		src, ok := byID[p.InstanceIdentity]
		if p.CopyOf != nil {
			if ok {
				return nil, fmt.Errorf("new copy %d/%d already exists", p.ObjectID, p.InstanceID)
			}
			src, ok = byID[*p.CopyOf]
			if !ok || p.CopyOf.ObjectID != p.ObjectID {
				return nil, fmt.Errorf("copy template %v is unknown or belongs to another object", *p.CopyOf)
			}
			want := count[p.ObjectID] + next[p.ObjectID]
			if p.InstanceID != want {
				return nil, fmt.Errorf("new copy of object %d must take instance ID %d", p.ObjectID, want)
			}
			next[p.ObjectID]++
		} else {
			if !ok {
				return nil, fmt.Errorf("unknown instance %d/%d", p.ObjectID, p.InstanceID)
			}
			if src.PlateID == nil || *src.PlateID != p.PlateID {
				return nil, fmt.Errorf("instance %d/%d is not on plate %d; plate moves use patch_project_plate", p.ObjectID, p.InstanceID, p.PlateID)
			}
		}
		if src.PlateID == nil || src.PlatePosition == nil {
			return nil, fmt.Errorf("instance %d/%d needs an unambiguous plate assignment", src.ObjectID, src.InstanceID)
		}
		_, _, shear, err := src.LinearProperties()
		if err != nil || (shear && (p.CopyOf != nil || p.RotationZ != 0 || !linearEqual(src.Transform, p.Transform))) || !zOnlyChange(src.Transform, p.Transform) {
			return nil, fmt.Errorf("planned transform for %d/%d is not a Z rotation and XY move of its source", p.ObjectID, p.InstanceID)
		}
	}
	return byID, nil
}

var uuidAttribute = regexp.MustCompile(`([A-Za-z_][\w.-]*:)?UUID\s*=\s*("[^"]*"|'[^']*')`)

func copyUUID(sourceSHA string, id InstanceIdentity, salt string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d", sourceSHA, salt, id.ObjectID, id.InstanceID)))
	h := hex.EncodeToString(sum[:16])
	return h[0:8] + "-" + h[8:12] + "-5" + h[13:16] + "-a" + h[17:20] + "-" + h[20:32]
}

func setAttribute(tag []byte, key, value string) ([]byte, error) {
	var escaped bytes.Buffer
	if err := xml.EscapeText(&escaped, []byte(value)); err != nil {
		return nil, err
	}
	start, end, err := layoutAttributeRange(tag, key)
	if err != nil {
		return nil, err
	}
	if start >= 0 {
		return bytes.Join([][]byte{tag[:start], escaped.Bytes(), tag[end:]}, nil), nil
	}
	at := len(tag) - 1
	if tag[at-1] == '/' {
		at--
	}
	return bytes.Join([][]byte{tag[:at], []byte(" " + key + `="`), escaped.Bytes(), []byte(`"`), tag[at:]}, nil), nil
}

type elementSpan struct {
	xmlSpan
	openEnd int
}

// buildItemSpans locates the <item> elements of the root build and the
// position of the closing </build>.
func buildItemSpans(raw []byte) ([]elementSpan, int, error) {
	d := xml.NewDecoder(bytes.NewReader(raw))
	var stack []xml.Name
	var items []elementSpan
	closeAt := -1
	for {
		start := int(d.InputOffset())
		token, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, 0, err
		}
		end := int(d.InputOffset())
		switch node := token.(type) {
		case xml.StartElement:
			stack = append(stack, node.Name)
			if len(stack) == 3 && stack[0].Local == "model" && stack[1].Local == "build" && node.Name.Local == "item" &&
				node.Name.Space == stack[0].Space && stack[1].Space == stack[0].Space {
				items = append(items, elementSpan{xmlSpan{start, 0}, end})
			}
		case xml.EndElement:
			if len(stack) == 3 && stack[1].Local == "build" && node.Name.Local == "item" && len(items) > 0 {
				items[len(items)-1].end = end
			}
			if len(stack) == 2 && stack[0].Local == "model" && node.Name.Local == "build" {
				if start == end {
					return nil, 0, fmt.Errorf("self-closing build element is unsupported")
				}
				closeAt = start
			}
			stack = stack[:len(stack)-1]
		}
	}
	if closeAt < 0 {
		return nil, 0, fmt.Errorf("missing 3MF build element")
	}
	return items, closeAt, nil
}

// replaceMetadataValue sets the value of the direct <metadata key=...> child
// inside an element snippet.
func replaceMetadataValue(snippet []byte, key, value string) ([]byte, bool, error) {
	d := xml.NewDecoder(bytes.NewReader(snippet))
	depth := 0
	for {
		start := int(d.InputOffset())
		token, err := d.Token()
		if err == io.EOF {
			return snippet, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		end := int(d.InputOffset())
		switch e := token.(type) {
		case xml.StartElement:
			depth++
			if depth == 2 && e.Name.Local == "metadata" && attribute(e, "key") == key {
				tag, err := setAttribute(snippet[start:end], "value", value)
				if err != nil {
					return nil, false, err
				}
				return bytes.Join([][]byte{snippet[:start], tag, snippet[end:]}, nil), true, nil
			}
		case xml.EndElement:
			depth--
		}
	}
}

func maxIdentifyID(raw []byte) (int, error) {
	var doc struct {
		Plates []ModelPlate `xml:"plate"`
	}
	if err := decodeEvidenceXML(raw, "config", &doc); err != nil {
		return 0, err
	}
	top := 0
	for _, plate := range doc.Plates {
		for _, in := range plate.Instances {
			for _, m := range in.Metadata {
				if m.Key == "identify_id" {
					if v, err := strconv.Atoi(m.Value); err == nil && v > top {
						top = v
					}
				}
			}
		}
	}
	return top, nil
}

// ApplyInstancePlan writes moved and new instances into an unsliced copy.
// Mesh resources are shared through new build items, so paint, part,
// modifier and object settings apply unchanged to every copy.
func ApplyInstancePlan(data []byte, archive *ProjectArchive, sourceSHA string, placements []PlannedInstance) ([]byte, InstanceLayout, error) {
	return applyInstancePlan(context.Background(), data, archive, sourceSHA, placements)
}

func applyInstancePlan(ctx context.Context, data []byte, archive *ProjectArchive, sourceSHA string, placements []PlannedInstance) ([]byte, InstanceLayout, error) {
	var empty InstanceLayout
	if archive.Sliced {
		return nil, empty, fmt.Errorf("use an unsliced project; create one with create_editable_project")
	}
	before, err := inspectProjectInstances(ctx, data, archive)
	if err != nil {
		return nil, empty, err
	}
	byID, err := validatePlanIdentities(before, placements)
	if err != nil {
		return nil, empty, err
	}
	rootName := strings.TrimPrefix(rootModel, "/")
	root, err := archive.Read(rootName)
	if err != nil {
		return nil, empty, err
	}
	updates := map[int]matrix{}
	var copies []PlannedInstance
	for _, p := range placements {
		if p.CopyOf != nil {
			copies = append(copies, p)
			continue
		}
		if src := byID[p.InstanceIdentity]; src.Transform != p.Transform {
			updates[src.BuildItem] = p.Transform
		}
	}
	if len(updates) > 0 {
		if root, err = rewriteBuildTransforms(root, updates); err != nil {
			return nil, empty, err
		}
	}
	replacements := map[string][]byte{}
	if len(copies) > 0 {
		sort.SliceStable(copies, func(i, j int) bool {
			if copies[i].ObjectID != copies[j].ObjectID {
				return copies[i].ObjectID < copies[j].ObjectID
			}
			return copies[i].InstanceID < copies[j].InstanceID
		})
		items, closeAt, err := buildItemSpans(root)
		if err != nil {
			return nil, empty, err
		}
		if len(items) != len(before.Instances) {
			return nil, empty, fmt.Errorf("build items could not be matched to instances")
		}
		var added bytes.Buffer
		for _, p := range copies {
			template := items[byID[*p.CopyOf].BuildItem-1]
			tag, err := setAttribute(root[template.start:template.openEnd], "transform", formatTransform(p.Transform))
			if err != nil {
				return nil, empty, err
			}
			tag = uuidAttribute.ReplaceAllFunc(tag, func(attr []byte) []byte {
				name, _, _ := bytes.Cut(attr, []byte("="))
				return []byte(strings.TrimSpace(string(name)) + `="` + copyUUID(sourceSHA, p.InstanceIdentity, "item") + `"`)
			})
			added.WriteString("\n  ")
			added.Write(tag)
			added.Write(root[template.openEnd:template.end])
		}
		root = bytes.Join([][]byte{root[:closeAt], added.Bytes(), []byte("\n "), root[closeAt:]}, nil)
		settings, err := archive.Read(ModelSettingsMember)
		if err != nil {
			return nil, empty, fmt.Errorf("new instances require Bambu plate configuration: %w", err)
		}
		if settings, err = addSettingsInstances(settings, sourceSHA, copies); err != nil {
			return nil, empty, err
		}
		replacements[ModelSettingsMember] = settings
	}
	replacements[rootName] = root
	edited, err := archive.replaceLayout(replacements)
	if err != nil {
		return nil, empty, err
	}
	after, err := verifyInstancePlan(ctx, archive, edited, before, placements)
	if err != nil {
		return nil, empty, fmt.Errorf("planned instances could not be verified: %w", err)
	}
	return edited, after, nil
}

func addSettingsInstances(raw []byte, sourceSHA string, copies []PlannedInstance) ([]byte, error) {
	_, plates, assemble, err := scanSelectionSettings(raw)
	if err != nil {
		return nil, err
	}
	identify, err := maxIdentifyID(raw)
	if err != nil {
		return nil, err
	}
	instanceOf := map[InstanceIdentity]settingsInstance{}
	closeOf := map[int]int{}
	for _, plate := range plates {
		closeOf[plate.id] = plate.closeAt
		for _, in := range plate.instances {
			instanceOf[in.identity] = in
		}
	}
	assembleOf := map[InstanceIdentity]settingsAssembleItem{}
	lastAssemble := -1
	for _, item := range assemble {
		if !item.volume {
			assembleOf[item.identity] = item
		}
		lastAssemble = max(lastAssemble, item.span.end)
	}
	var edits []layoutEdit
	var assembled bytes.Buffer
	for _, p := range copies {
		in, ok := instanceOf[*p.CopyOf]
		at, plateOK := closeOf[p.PlateID]
		if !ok || !plateOK {
			return nil, fmt.Errorf("template %d/%d or plate %d has no Bambu plate entry", p.CopyOf.ObjectID, p.CopyOf.InstanceID, p.PlateID)
		}
		open := in.openEnd - 1
		if raw[open-1] == '/' {
			return nil, fmt.Errorf("self-closing model_instance is unsupported")
		}
		ordinal := []byte(strconv.Itoa(p.InstanceID))
		text := bytes.Join([][]byte{raw[in.span.start:open], in.namespaces, raw[open:in.ordinal.start], ordinal, raw[in.ordinal.end:in.span.end]}, nil)
		identify++
		var replaced bool
		if text, replaced, err = replaceMetadataValue(text, "identify_id", strconv.Itoa(identify)); err != nil {
			return nil, err
		}
		if !replaced {
			identify--
		}
		edits = append(edits, layoutEdit{xmlSpan{at, at}, text})
		if item, ok := assembleOf[*p.CopyOf]; ok {
			tag := raw[item.span.start:item.span.end]
			if !bytes.HasSuffix(bytes.TrimSpace(tag), []byte("/>")) {
				return nil, fmt.Errorf("assemble_item with content is unsupported")
			}
			copied := bytes.Join([][]byte{raw[item.span.start:item.ordinal.start], ordinal, raw[item.ordinal.end:item.span.end]}, nil)
			if copied, err = setAttribute(copied, "transform", formatTransform(p.Transform)); err != nil {
				return nil, err
			}
			assembled.Write(copied)
		}
	}
	if assembled.Len() > 0 {
		edits = append(edits, layoutEdit{xmlSpan{lastAssemble, lastAssemble}, assembled.Bytes()})
	}
	return applyLayoutEdits(raw, edits)
}

func verifyInstancePlan(ctx context.Context, archive *ProjectArchive, edited []byte, before InstanceLayout, placements []PlannedInstance) (InstanceLayout, error) {
	q, err := OpenProjectArchive(edited)
	if err != nil {
		return InstanceLayout{}, err
	}
	if q.Sliced {
		return InstanceLayout{}, fmt.Errorf("slicing artifacts present")
	}
	if err = q.VerifyContext(ctx); err != nil {
		return InstanceLayout{}, err
	}
	after, err := inspectProjectInstances(ctx, edited, q)
	if err != nil {
		return after, err
	}
	planned := map[InstanceIdentity]PlannedInstance{}
	added := 0
	for _, p := range placements {
		planned[p.InstanceIdentity] = p
		if p.CopyOf != nil {
			added++
		}
	}
	if len(after.Instances) != len(before.Instances)+added || len(after.Plates) != len(before.Plates) {
		return after, fmt.Errorf("result has %d instances on %d plates", len(after.Instances), len(after.Plates))
	}
	previous := map[InstanceIdentity]ProjectInstance{}
	for _, in := range before.Instances {
		previous[in.InstanceIdentity] = in
	}
	for _, in := range after.Instances {
		if in.PlateID == nil {
			return after, fmt.Errorf("instance %d/%d has no plate", in.ObjectID, in.InstanceID)
		}
		if p, ok := planned[in.InstanceIdentity]; ok {
			if in.Transform != p.Transform || *in.PlateID != p.PlateID {
				return after, fmt.Errorf("instance %d/%d differs from the plan", in.ObjectID, in.InstanceID)
			}
			if p.CopyOf != nil && in.Printable != previous[*p.CopyOf].Printable {
				return after, fmt.Errorf("copy %d/%d lost the printable flag", in.ObjectID, in.InstanceID)
			}
			continue
		}
		old, ok := previous[in.InstanceIdentity]
		if !ok || old.Transform != in.Transform || old.PlateID == nil || *old.PlateID != *in.PlateID || old.Printable != in.Printable {
			return after, fmt.Errorf("unplanned instance %d/%d changed", in.ObjectID, in.InstanceID)
		}
	}
	return after, archive.verifyUnchangedMeshMembers(ctx, q)
}
