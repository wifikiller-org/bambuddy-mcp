package analysis

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/wifikiller-org/bambuddy-mcp/internal/limits"
	"io"
	"math"
	"path"
	"strconv"
	"strings"
)

const MaxEditable3MF = limits.DefaultArchive

func ArchiveLimit() int64 { return limits.Archive.Value() }

const ProjectSettingsMember = "Metadata/project_settings.config"

type ProjectArchive struct {
	zip     *zip.Reader
	members map[string]*zip.File
	Sliced  bool
}

func OpenProjectArchive(data []byte) (*ProjectArchive, error) {
	return openProjectArchive(data)
}

func readArchive(data []byte) (*ProjectArchive, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("empty 3MF archive")
	}
	if int64(len(data)) > ArchiveLimit() {
		return nil, limits.Archive.Error("compressed 3MF archive", uint64(len(data)))
	}
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	if len(r.File) > 4096 {
		return nil, fmt.Errorf("ZIP member count %d exceeds limit 4096", len(r.File))
	}
	p := &ProjectArchive{zip: r, members: map[string]*zip.File{}}
	seen := map[string]bool{}
	var total uint64
	for _, f := range r.File {
		name := strings.TrimSuffix(f.Name, "/")
		folded := strings.ToLower(name)
		if name == "" || name == "." || name == ".." || strings.HasPrefix(name, "../") || name != path.Clean(name) ||
			path.IsAbs(name) || strings.ContainsAny(name, "\\:\x00\r\n") || seen[folded] {
			return nil, fmt.Errorf("invalid or duplicate ZIP member %q", f.Name)
		}
		seen[folded] = true
		if (!f.Mode().IsRegular() && !f.FileInfo().IsDir()) || f.Flags&1 != 0 || (f.Method != zip.Store && f.Method != zip.Deflate) {
			return nil, fmt.Errorf("unsupported ZIP member %q", f.Name)
		}
		if f.UncompressedSize64 > uint64(limits.Entry.Value()) {
			return nil, limits.Entry.Error(f.Name, f.UncompressedSize64)
		}
		total += f.UncompressedSize64
		if total > uint64(limits.Expanded.Value()) {
			return nil, limits.Expanded.Error("expanded 3MF archive", total)
		}
		if strings.HasSuffix(folded, ".gcode") || strings.HasSuffix(folded, ".gcode.md5") || folded == "metadata/slice_info.config" || strings.HasSuffix(folded, ".gcode.gz") {
			p.Sliced = true
		}
		p.members[f.Name] = f
	}
	return p, nil
}

func openProjectArchive(data []byte) (*ProjectArchive, error) {
	p, err := readArchive(data)
	if err != nil {
		return nil, err
	}
	for _, required := range []string{"[Content_Types].xml", "3D/3dmodel.model", ProjectSettingsMember} {
		f := p.members[required]
		if f == nil || !f.Mode().IsRegular() || f.UncompressedSize64 == 0 {
			return nil, fmt.Errorf("missing required 3MF member %s", required)
		}
	}
	return p, nil
}

func (p *ProjectArchive) Read(name string) ([]byte, error) {
	f := p.members[name]
	if f == nil || f.UncompressedSize64 > 8<<20 || !f.Mode().IsRegular() {
		return nil, fmt.Errorf("missing or oversized %s", name)
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, (8<<20)+1))
	if err != nil || len(b) > 8<<20 {
		return nil, fmt.Errorf("invalid project member %s", name)
	}
	return b, nil
}

func (p *ProjectArchive) Verify() error {
	return p.VerifyContext(context.Background())
}

func (p *ProjectArchive) VerifyContext(ctx context.Context) error {
	for _, f := range p.zip.File {
		r, err := f.Open()
		if err != nil {
			return err
		}
		n, err := io.Copy(io.Discard, io.LimitReader(contextReader{ctx, r}, int64(f.UncompressedSize64)+1))
		r.Close()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || n != int64(f.UncompressedSize64) {
			return fmt.Errorf("invalid or corrupt 3MF member")
		}
	}
	return nil
}

func (p *ProjectArchive) verifyUnchangedMeshMembers(ctx context.Context, other *ProjectArchive) error {
	var left, right [32 << 10]byte
	for name, original := range p.members {
		if !strings.HasSuffix(strings.ToLower(name), ".model") || name == strings.TrimPrefix(rootModel, "/") {
			continue
		}
		copy := other.members[name]
		if copy == nil || original.CompressedSize64 != copy.CompressedSize64 ||
			original.UncompressedSize64 != copy.UncompressedSize64 || original.Method != copy.Method || original.CRC32 != copy.CRC32 {
			return fmt.Errorf("mesh resource %s changed", name)
		}
		a, err := original.OpenRaw()
		if err != nil {
			return fmt.Errorf("source mesh resource %s: %w", name, err)
		}
		b, err := copy.OpenRaw()
		if err != nil {
			return fmt.Errorf("edited mesh resource %s: %w", name, err)
		}
		for remaining := original.CompressedSize64; remaining > 0; {
			if err := ctx.Err(); err != nil {
				return err
			}
			n := min(remaining, uint64(len(left)))
			_, errA := io.ReadFull(a, left[:n])
			_, errB := io.ReadFull(b, right[:n])
			if errA != nil || errB != nil || !bytes.Equal(left[:n], right[:n]) {
				return fmt.Errorf("mesh resource %s changed or could not be compared", name)
			}
			remaining -= n
		}
	}
	return nil
}

func (p *ProjectArchive) Replace(name string, data []byte) ([]byte, error) {
	return p.replaceMembers(map[string][]byte{name: data}, nil)
}

func (p *ProjectArchive) ValidateSettingsReplacements(replacements map[string][]byte) error {
	for name := range replacements {
		if name != ProjectSettingsMember && name != ModelSettingsMember {
			return fmt.Errorf("not a settings member: %s", name)
		}
	}
	return p.validateMemberReplacements(replacements, false)
}

func (p *ProjectArchive) ReplaceSettings(replacements map[string][]byte) ([]byte, error) {
	if err := p.ValidateSettingsReplacements(replacements); err != nil {
		return nil, err
	}
	return p.writeValidatedMembers(replacements, nil)
}

func (p *ProjectArchive) replaceMembers(replace map[string][]byte, remove map[string]bool) ([]byte, error) {
	return p.writeMembers(replace, remove, false)
}

// writeMembers copies unchanged members byte-for-byte. allowSliced is only
// used by reconstruction, which verifies afterwards that no slicing artifact
// remains.
func (p *ProjectArchive) writeMembers(replace map[string][]byte, remove map[string]bool, allowSliced bool) ([]byte, error) {
	if err := p.validateMemberReplacements(replace, allowSliced); err != nil {
		return nil, err
	}
	return p.writeValidatedMembers(replace, remove)
}

func (p *ProjectArchive) validateMemberReplacements(replace map[string][]byte, allowSliced bool) error {
	if p.Sliced && !allowSliced {
		return fmt.Errorf("editing a sliced 3MF is unsupported; choose the source project")
	}
	for name, data := range replace {
		if p.members[name] == nil || len(data) > 8<<20 {
			return fmt.Errorf("invalid replacement member")
		}
	}
	for member := range p.members {
		if strings.HasPrefix(strings.ToLower(member), "_xmlsignatures/") {
			return fmt.Errorf("editing signed packages is unsupported")
		}
	}
	return nil
}

func (p *ProjectArchive) writeValidatedMembers(replace map[string][]byte, remove map[string]bool) ([]byte, error) {
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	if err := w.SetComment(p.zip.Comment); err != nil {
		return nil, err
	}
	for _, f := range p.zip.File {
		if remove[f.Name] {
			continue
		}
		data, changed := replace[f.Name]
		if !changed {
			if err := w.Copy(f); err != nil {
				return nil, err
			}
			continue
		}
		header := f.FileHeader
		header.CRC32 = 0
		header.CompressedSize64 = 0
		header.UncompressedSize64 = 0
		dst, err := w.CreateHeader(&header)
		if err != nil {
			return nil, err
		}
		if _, err = dst.Write(data); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	if int64(out.Len()) > ArchiveLimit() {
		return nil, limits.Archive.Error("edited 3MF archive", uint64(out.Len()))
	}
	return out.Bytes(), nil
}

type SettingChange struct {
	Key           string          `json:"key"`
	Before        json.RawMessage `json:"before"`
	After         json.RawMessage `json:"after"`
	OverrideAdded bool            `json:"explicit_override_added,omitempty"`
}

type settingRule struct {
	unit     string
	min, max float64
	integer  bool
	choices  string
	object   bool
	part     bool
}

var processRules = map[string]settingRule{
	"print_sequence":                     {choices: "by layer|by object"},
	"timelapse_type":                     {choices: "0 1"},
	"reduce_crossing_wall":               {unit: "bool"},
	"wall_generator":                     {choices: "classic arachne", object: true},
	"wall_sequence":                      {choices: "inner wall/outer wall|outer wall/inner wall|inner-outer-inner wall", object: true},
	"elefant_foot_compensation":          {unit: "mm", min: 0, max: math.MaxFloat64, object: true},
	"xy_contour_compensation":            {unit: "mm", min: -math.MaxFloat64, max: math.MaxFloat64, object: true},
	"xy_hole_compensation":               {unit: "mm", min: -math.MaxFloat64, max: math.MaxFloat64, object: true},
	"fuzzy_skin":                         {choices: "none external all allwalls disabled_fuzzy", object: true, part: true},
	"fuzzy_skin_point_distance":          {unit: "mm", min: 0, max: 5, object: true, part: true},
	"fuzzy_skin_thickness":               {unit: "mm", min: 0, max: 1, object: true, part: true},
	"raft_layers":                        {min: 0, max: 100, integer: true},
	"raft_expansion":                     {unit: "mm", min: 0, max: math.MaxFloat64},
	"raft_contact_distance":              {unit: "mm", min: 0, max: math.MaxFloat64},
	"raft_first_layer_density":           {unit: "%", min: 10, max: 100},
	"raft_first_layer_expansion":         {unit: "mm", min: -1, max: math.MaxFloat64},
	"support_remove_small_overhang":      {unit: "bool", object: true},
	"support_expansion":                  {unit: "mm", min: -math.MaxFloat64, max: math.MaxFloat64, object: true},
	"support_critical_regions_only":      {unit: "bool", object: true},
	"support_interface_not_for_body":     {unit: "bool"},
	"support_object_first_layer_gap":     {unit: "mm", min: 0, max: 10, object: true},
	"support_interface_loop_pattern":     {unit: "bool"},
	"layer_height":                       {unit: "mm", min: .05, max: .64},
	"initial_layer_print_height":         {unit: "mm", min: .05, max: .64},
	"wall_loops":                         {min: 0, max: 20, integer: true},
	"top_shell_layers":                   {min: 0, max: 50, integer: true},
	"bottom_shell_layers":                {min: 0, max: 50, integer: true},
	"sparse_infill_density":              {unit: "%", min: 0, max: 100},
	"sparse_infill_pattern":              {choices: "concentric zig-zag grid line cubic triangles tri-hexagon gyroid honeycomb adaptivecubic alignedrectilinear 3dhoneycomb hilbertcurve archimedeanchords octagramspiral supportcubic lightning crosshatch zigzag crosszag lockedzag 2dlattice"},
	"internal_solid_infill_pattern":      {choices: "concentric zig-zag monotonic monotonicline alignedrectilinear hilbertcurve archimedeanchords octagramspiral"},
	"infill_wall_overlap":                {unit: "%", min: 0, max: 100},
	"support_base_pattern_spacing":       {unit: "mm", min: 0, max: 10, object: true},
	"support_base_pattern":               {choices: "default rectilinear rectilinear-grid honeycomb lightning hollow", object: true},
	"support_line_width":                 {unit: "mm", min: 0, max: 10, object: true},
	"support_filament":                   {min: 0, max: math.MaxInt32, integer: true, object: true},
	"support_interface_filament":         {min: 0, max: math.MaxInt32, integer: true, object: true},
	"tree_support_branch_diameter":       {unit: "mm", min: 1, max: 10, object: true},
	"tree_support_wall_count":            {min: -1, max: 2, integer: true, object: true},
	"tree_support_branch_angle":          {unit: "degrees", min: 0, max: 60, object: true},
	"tree_support_branch_diameter_angle": {unit: "degrees", min: 0, max: 15, object: true},
	"tree_support_branch_distance":       {unit: "mm", min: 1, max: 10, object: true},
	"tree_support_tip_diameter":          {unit: "mm", min: .1, max: 10, object: true},
	"bridge_speed":                       {unit: "mm/s", min: 1, max: 500},
	"overhang_1_4_speed":                 {unit: "mm/s", min: 0, max: 500},
	"overhang_2_4_speed":                 {unit: "mm/s", min: 0, max: 500},
	"overhang_3_4_speed":                 {unit: "mm/s", min: 0, max: 500},
	"overhang_4_4_speed":                 {unit: "mm/s", min: 0, max: 500},
	"overhang_totally_speed":             {unit: "mm/s", min: 0, max: 500},
	"seam_position":                      {choices: "nearest aligned back random"},
	"initial_layer_speed":                {unit: "mm/s", min: 1, max: 500},
	"default_acceleration":               {unit: "mm/s²", min: 1, max: 20000},
	"brim_width":                         {unit: "mm", min: 0, max: 30},
	"brim_type":                          {choices: "auto_brim brim_ears no_brim outer_only inner_only outer_and_inner"},
	"enable_support":                     {unit: "bool", object: true},
	"enable_prime_tower":                 {unit: "bool"},
	"support_top_z_distance":             {unit: "mm", min: 0, max: 2, object: true},
	"support_type":                       {choices: "normal(auto) tree(auto) normal(manual) tree(manual)", object: true},
	"support_style":                      {choices: "default grid snug tree_slim tree_strong tree_hybrid tree_organic", object: true},
	"support_threshold_angle":            {unit: "°", min: 1, max: 90, integer: true, object: true},
	"support_object_xy_distance":         {unit: "mm", min: 0, max: 10, object: true},
	"support_bottom_z_distance":          {unit: "mm", min: 0, max: 2, object: true},
	"support_on_build_plate_only":        {unit: "bool", object: true},
	"support_interface_top_layers":       {min: 0, max: 20, integer: true, object: true},
	"support_interface_bottom_layers":    {min: -1, max: 20, integer: true, object: true},
	"support_interface_spacing":          {unit: "mm", min: 0, max: 10, object: true},
	"support_bottom_interface_spacing":   {unit: "mm", min: 0, max: 10, object: true},
	"support_interface_pattern":          {choices: "auto rectilinear concentric rectilinear_interlaced grid", object: true},
	"brim_object_gap":                    {unit: "mm", min: 0, max: 2},
	"initial_layer_infill_speed":         {unit: "mm/s", min: 1, max: 500},
	"outer_wall_speed":                   {unit: "mm/s", min: 1, max: 500},
	"inner_wall_speed":                   {unit: "mm/s", min: 1, max: 500},
	"sparse_infill_speed":                {unit: "mm/s", min: 1, max: 500},
	"internal_solid_infill_speed":        {unit: "mm/s", min: 1, max: 500},
	"top_surface_speed":                  {unit: "mm/s", min: 1, max: 500},
	"support_speed":                      {unit: "mm/s", min: 1, max: 500, object: true},
	"support_interface_speed":            {unit: "mm/s", min: 1, max: 500, object: true},
	"initial_layer_acceleration":         {unit: "mm/s²", min: 1, max: 20000},
	"outer_wall_acceleration":            {unit: "mm/s²", min: 1, max: 20000},
}

func settingChoices(rule settingRule) []string {
	if strings.Contains(rule.choices, "|") {
		return strings.Split(rule.choices, "|")
	}
	return strings.Fields(rule.choices)
}

// ProjectSettingValue preserves legacy scalar encodings and the Bambu Studio
// 2.8 single-entry speed/acceleration vectors. Multi-entry vectors have
// printer-specific axes, which a scalar edit cannot address unambiguously.
func ProjectSettingValue(key, value string, before json.RawMessage) (json.RawMessage, error) {
	var vector bool
	switch key {
	case "initial_layer_speed", "default_acceleration", "initial_layer_infill_speed",
		"outer_wall_speed", "inner_wall_speed", "sparse_infill_speed", "internal_solid_infill_speed",
		"top_surface_speed", "support_speed", "support_interface_speed",
		"initial_layer_acceleration", "outer_wall_acceleration", "bridge_speed",
		"overhang_1_4_speed", "overhang_2_4_speed", "overhang_3_4_speed", "overhang_4_4_speed", "overhang_totally_speed":
		vector = true
	}
	if before == nil {
		if vector {
			return json.Marshal([]string{value})
		}
		return json.Marshal(value)
	}
	var scalar *string
	if json.Unmarshal(before, &scalar) == nil && scalar != nil && (!vector || !strings.Contains(*scalar, ",")) {
		return json.Marshal(value)
	}
	var entries []*string
	if vector && json.Unmarshal(before, &entries) == nil && len(entries) == 1 && entries[0] != nil && !strings.Contains(*entries[0], ",") {
		return json.Marshal([]string{value})
	}
	return nil, fmt.Errorf("%s has an unsupported embedded representation; multi-entry vectors require explicit axis selection", key)
}

func EncodeProcessSetting(key string, raw json.RawMessage) (string, error) {
	r, ok := processRules[key]
	if !ok {
		switch key {
		case "tree_support_auto_brim":
			return "", fmt.Errorf("%s is not a Bambu Studio 02.09.01.70 configuration key; support brim is slicer-generated", key)
		case "tree_support_brim_width":
			return "", fmt.Errorf("%s is obsolete and ignored by Bambu Studio 02.09.01.70; no supported independent support-brim width", key)
		case "brim_filament":
			return "", fmt.Errorf("%s is not supported by Bambu Studio 02.09.01.70; inspect actual Brim feature tools instead", key)
		}
		if IsFilamentSetting(key) {
			return "", fmt.Errorf("%s is filament-scoped; use filament_changes with a filament position", key)
		}
		return "", fmt.Errorf("unsupported process setting %q", key)
	}
	if r.choices != "" {
		var choice string
		if json.Unmarshal(raw, &choice) == nil && choice != "" {
			for _, value := range settingChoices(r) {
				if choice == value {
					return choice, nil
				}
			}
		}
		return "", fmt.Errorf("%s requires one of %q", key, settingChoices(r))
	}
	if r.unit == "bool" {
		var b *bool
		if json.Unmarshal(raw, &b) != nil || b == nil {
			return "", fmt.Errorf("%s requires a boolean", key)
		}
		if *b {
			return "1", nil
		}
		return "0", nil
	}
	var n *float64
	if json.Unmarshal(raw, &n) != nil || n == nil || math.IsNaN(*n) || *n < r.min || *n > r.max || (r.integer && math.Trunc(*n) != *n) {
		return "", fmt.Errorf("%s requires a number in %g–%g %s", key, r.min, r.max, r.unit)
	}
	suffix := ""
	if r.unit == "%" {
		suffix = "%"
	}
	return strconv.FormatFloat(*n, 'f', -1, 64) + suffix, nil
}

func ReadProjectConfig(p *ProjectArchive) (map[string]json.RawMessage, error) {
	raw, err := p.Read(ProjectSettingsMember)
	if err != nil {
		return nil, err
	}
	return readJSONObject(raw)
}

func readJSONObject(raw []byte) (map[string]json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	first, err := decoder.Token()
	if err != nil || first != json.Delim('{') {
		return nil, fmt.Errorf("invalid project settings object")
	}
	cfg := map[string]json.RawMessage{}
	for decoder.More() {
		t, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		k := t.(string)
		if _, ok := cfg[k]; ok {
			return nil, fmt.Errorf("duplicate project setting %q", k)
		}
		var v json.RawMessage
		if err = decoder.Decode(&v); err != nil {
			return nil, err
		}
		cfg[k] = v
	}
	if _, err = decoder.Token(); err != nil {
		return nil, err
	}
	if _, err = decoder.Token(); err != io.EOF {
		return nil, fmt.Errorf("trailing project settings data")
	}
	return cfg, nil
}

func LayerHeightCompatible(cfg map[string]json.RawMessage, height string) bool {
	var nozzles []string
	if json.Unmarshal(cfg["nozzle_diameter"], &nozzles) != nil || len(nozzles) == 0 {
		return false
	}
	h, err := strconv.ParseFloat(height, 64)
	if err != nil {
		return false
	}
	for _, raw := range nozzles {
		d, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(d) || math.IsInf(d, 0) || h > d*.8+1e-9 {
			return false
		}
	}
	return true
}
