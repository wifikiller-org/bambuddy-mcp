package analysis

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ArrangeOptions are the geometric allowances shared by the duplication and
// auto-arrange tools. Omitted values take the documented defaults; the plan
// records the normalized values.
type ArrangeOptions struct {
	MinSpacingMM      *float64 `json:"min_spacing_mm,omitempty" jsonschema:"Minimum XY gap in millimetres between neighbouring footprints, measured after brim and support allowances. Default 3, range 0–50."`
	EdgeMarginMM      *float64 `json:"edge_margin_mm,omitempty" jsonschema:"Millimetres kept free along the printable-area edge and around bed exclusion areas. Default 5, range 0–50."`
	Brim              string   `json:"brim,omitempty" jsonschema:"auto (default): project and per-object brim_type, brim_width and brim_object_gap; none; or explicit (brim_mm)"`
	BrimMM            *float64 `json:"brim_mm,omitempty" jsonschema:"Brim allowance in millimetres around each footprint when brim is explicit, range 0–30"`
	Support           string   `json:"support,omitempty" jsonschema:"auto (default): 2 mm allowance when supports are enabled plus raft_expansion when a raft is enabled; none; or explicit (support_margin_mm)"`
	SupportMarginMM   *float64 `json:"support_margin_mm,omitempty" jsonschema:"Support and raft allowance in millimetres around each footprint when support is explicit, range 0–30"`
	PrimeTower        string   `json:"prime_tower,omitempty" jsonschema:"auto (default): reserve the tower when it is enabled and the project defines more than one filament; reserve; or ignore"`
	PrimeTowerDepthMM *float64 `json:"prime_tower_depth_mm,omitempty" jsonschema:"Reserved prime tower depth in millimetres (Y). Default prime_tower_width; the slicer determines the real depth."`
	ResolutionMM      *float64 `json:"resolution_mm,omitempty" jsonschema:"Contour band height in millimetres. Default 0.25, range 0.1–2. Smaller values are more precise and slower."`
}

type Rect struct {
	MinX float64 `json:"min_x"`
	MinY float64 `json:"min_y"`
	MaxX float64 `json:"max_x"`
	MaxY float64 `json:"max_y"`
}

func (r Rect) width() float64  { return r.MaxX - r.MinX }
func (r Rect) height() float64 { return r.MaxY - r.MinY }

// ArrangeArea is the resolved usable plate area and all reserved regions in
// plate-local millimetres.
type ArrangeArea struct {
	Sequential        bool               `json:"sequential_preview_only,omitempty"`
	PrinterSettingsID string             `json:"printer_settings_id"`
	AreaSource        string             `json:"area_source"`
	PrintableArea     Rect               `json:"printable_area_mm"`
	UsableArea        Rect               `json:"usable_area_mm"`
	PrintableHeightMM *float64           `json:"printable_height_mm"`
	Exclusions        []Rect             `json:"exclusion_areas_mm"`
	PrimeTower        *Rect              `json:"prime_tower_reserve_mm"`
	ObjectAllowanceMM map[string]float64 `json:"object_allowance_mm"`
	Notes             []string           `json:"notes"`
}

func optionValue(p **float64, def, lo, hi float64, name string) error {
	if *p == nil {
		*p = &def
		return nil
	}
	v := **p
	if math.IsNaN(v) || v < lo || v > hi {
		return fmt.Errorf("%s must be between %g and %g", name, lo, hi)
	}
	return nil
}

// Normalize fills defaults and validates ranges.
func (o ArrangeOptions) Normalize() (ArrangeOptions, error) {
	clone := func(p *float64) *float64 {
		if p == nil {
			return nil
		}
		v := *p
		return &v
	}
	out := o
	out.MinSpacingMM, out.EdgeMarginMM, out.BrimMM = clone(o.MinSpacingMM), clone(o.EdgeMarginMM), clone(o.BrimMM)
	out.SupportMarginMM, out.PrimeTowerDepthMM, out.ResolutionMM = clone(o.SupportMarginMM), clone(o.PrimeTowerDepthMM), clone(o.ResolutionMM)
	for _, check := range []struct {
		p           **float64
		def, lo, hi float64
		name        string
	}{
		{&out.MinSpacingMM, 3, 0, 50, "min_spacing_mm"},
		{&out.EdgeMarginMM, 5, 0, 50, "edge_margin_mm"},
		{&out.ResolutionMM, 0.25, 0.1, 2, "resolution_mm"},
	} {
		if err := optionValue(check.p, check.def, check.lo, check.hi, check.name); err != nil {
			return out, err
		}
	}
	for _, mode := range []struct {
		value    *string
		explicit **float64
		name     string
		field    string
		choices  string
	}{
		{&out.Brim, &out.BrimMM, "brim", "brim_mm", "auto none explicit"},
		{&out.Support, &out.SupportMarginMM, "support", "support_margin_mm", "auto none explicit"},
	} {
		if *mode.value == "" {
			*mode.value = "auto"
		}
		if !strings.Contains(" "+mode.choices+" ", " "+*mode.value+" ") {
			return out, fmt.Errorf("%s must be one of %s", mode.name, mode.choices)
		}
		if (*mode.value == "explicit") != (*mode.explicit != nil) {
			return out, fmt.Errorf("%s is required with %s explicit and not allowed otherwise", mode.field, mode.name)
		}
		if v := *mode.explicit; v != nil && (math.IsNaN(*v) || *v < 0 || *v > 30) {
			return out, fmt.Errorf("%s allowance must be between 0 and 30 mm", mode.name)
		}
	}
	if out.PrimeTower == "" {
		out.PrimeTower = "auto"
	}
	if out.PrimeTower != "auto" && out.PrimeTower != "reserve" && out.PrimeTower != "ignore" {
		return out, fmt.Errorf("prime_tower must be auto, reserve or ignore")
	}
	if v := out.PrimeTowerDepthMM; v != nil && (math.IsNaN(*v) || *v < 1 || *v > 300) {
		return out, fmt.Errorf("prime_tower_depth_mm must be between 1 and 300")
	}
	return out, nil
}

// configText reads a Bambu config value stored as a string or as a string
// array; index selects the per-plate or per-extruder entry when present.
func configEntry(cfg map[string]json.RawMessage, key string, index int) (string, bool) {
	raw, ok := cfg[key]
	if !ok {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, true
	}
	var list []string
	if json.Unmarshal(raw, &list) != nil || len(list) == 0 {
		return "", false
	}
	if index >= 0 && index < len(list) {
		return list[index], true
	}
	return list[0], true
}

func configFloat(cfg map[string]json.RawMessage, key string, index int) (float64, bool) {
	s, ok := configEntry(cfg, key, index)
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(s), "%"), 64)
	return v, err == nil && !math.IsNaN(v) && !math.IsInf(v, 0)
}

func enabled(value string) bool { return value == "1" || value == "true" }

// ResolveArrangeArea derives the usable plate area from the printer settings
// embedded in the project, which embedded-settings slicing uses. A non-empty
// printerProfile must equal the embedded printer_settings_id. objects lists
// the object IDs whose allowances are needed.
func ResolveArrangeArea(archive *ProjectArchive, opts ArrangeOptions, printerProfile string, plateID int, objects []int) (ArrangeArea, error) {
	return resolveArrangeArea(archive, opts, printerProfile, plateID, objects, false)
}

func resolveArrangeArea(archive *ProjectArchive, opts ArrangeOptions, printerProfile string, plateID int, objects []int, allowSequentialPreview bool) (ArrangeArea, error) {
	area := ArrangeArea{ObjectAllowanceMM: map[string]float64{}, Exclusions: []Rect{}, Notes: []string{}}
	cfg, err := ReadProjectConfig(archive)
	if err != nil {
		return area, err
	}
	seq, _ := configEntry(cfg, "print_sequence", 0)
	if archive.members[ModelSettingsMember] != nil {
		raw, err := archive.Read(ModelSettingsMember)
		if err != nil {
			return area, err
		}
		model, err := ParseModelSettings(raw)
		if err != nil {
			return area, err
		}
		for _, plate := range model.Plates {
			if plate.Settings["plater_id"] == strconv.Itoa(plateID) {
				if value := plate.Settings["print_sequence"]; value != "" {
					seq = value
				}
			}
		}
	}
	switch seq {
	case "", "by layer":
	case "by object":
		area.Sequential = true
		if !allowSequentialPreview {
			return area, fmt.Errorf("sequential (by object) printing is unsupported for this operation: toolhead and gantry collision safety is not verified")
		}
		area.Notes = append(area.Notes, "Sequential preview only: XY placement is not a toolhead, gantry or rod collision check; the plan cannot be written.")
	default:
		return area, fmt.Errorf("plate %d has unsupported print_sequence %q", plateID, seq)
	}
	area.PrinterSettingsID, _ = configEntry(cfg, "printer_settings_id", 0)
	if printerProfile != "" && printerProfile != area.PrinterSettingsID {
		return area, fmt.Errorf("printer_profile %q differs from the project's embedded printer_settings_id %q; use a project prepared for that printer", printerProfile, area.PrinterSettingsID)
	}
	source := cfg
	area.AreaSource = "embedded_project_printer_settings"
	bed, ok := rectangularBed(source["printable_area"])
	if !ok {
		return area, fmt.Errorf("a rectangular printable_area is required in the embedded printer settings")
	}
	area.PrintableArea = Rect{bed.Min.X, bed.Min.Y, bed.Max.X, bed.Max.Y}
	if h, ok := positiveConfigNumber(source["printable_height"]); ok {
		area.PrintableHeightMM = &h
	}
	margin := *opts.EdgeMarginMM
	area.UsableArea = Rect{bed.Min.X + margin, bed.Min.Y + margin, bed.Max.X - margin, bed.Max.Y - margin}
	if area.UsableArea.width() <= 0 || area.UsableArea.height() <= 0 {
		return area, fmt.Errorf("edge margin leaves no usable plate area")
	}
	exclusions, known := bedExclusions(source["bed_exclude_area"])
	if _, present := source["bed_exclude_area"]; present && !known {
		return area, fmt.Errorf("unsupported bed_exclude_area representation")
	}
	if !known {
		area.Notes = append(area.Notes, "bed_exclude_area is not recorded; no excluded bed regions are assumed")
	}
	for _, e := range exclusions {
		area.Exclusions = append(area.Exclusions, Rect{e.Min.X, e.Min.Y, e.Max.X, e.Max.Y})
	}
	wrappingEnabled, wrappingKnown := wrappingDetection(cfg)
	if !wrappingKnown {
		return area, fmt.Errorf("wrapping detection flag is unreadable")
	}
	if wrappingEnabled {
		wrapping, ok := bedExclusions(cfg["wrapping_exclude_area"])
		if !ok {
			return area, fmt.Errorf("wrapping detection is enabled but wrapping_exclude_area is unreadable")
		}
		for _, e := range wrapping {
			area.Exclusions = append(area.Exclusions, Rect{e.Min.X, e.Min.Y, e.Max.X, e.Max.Y})
		}
	}
	if err := resolvePrimeTower(cfg, opts, plateID, &area); err != nil {
		return area, err
	}
	model, err := readModelSettingsArchive(archive)
	if err != nil {
		return area, err
	}
	for _, id := range objects {
		allowance, notes := objectAllowance(cfg, model[strconv.Itoa(id)], opts)
		area.ObjectAllowanceMM[strconv.Itoa(id)] = allowance
		for _, n := range notes {
			area.Notes = appendUnique(area.Notes, n)
		}
	}
	area.Notes = append(area.Notes, "brim, support, raft and prime tower allowances are pre-slicing estimates; slice the result and validate the slice report")
	return area, nil
}

func stringValue(cfg map[string]json.RawMessage, key string) string {
	s, _ := configEntry(cfg, key, 0)
	return s
}

func appendUnique(list []string, s string) []string {
	for _, v := range list {
		if v == s {
			return list
		}
	}
	return append(list, s)
}

const (
	maxTowerMM     = 300.0
	maxTowerBrimMM = 50.0
)

func resolvePrimeTower(cfg map[string]json.RawMessage, opts ArrangeOptions, plateID int, area *ArrangeArea) error {
	if opts.PrimeTower == "ignore" {
		area.Notes = append(area.Notes, "prime tower reservation ignored by request")
		return nil
	}
	enabledValue, present := configEntry(cfg, "enable_prime_tower", 0)
	towerEnabled := !present || enabled(enabledValue)
	var colours []string
	_ = json.Unmarshal(cfg["filament_colour"], &colours)
	if opts.PrimeTower == "auto" && (!towerEnabled || len(colours) < 2) {
		if towerEnabled {
			area.Notes = append(area.Notes, "prime tower not reserved: the project defines a single filament")
		} else {
			area.Notes = append(area.Notes, "prime tower disabled in project settings")
		}
		return nil
	}
	x, okX := configFloat(cfg, "wipe_tower_x", plateID-1)
	y, okY := configFloat(cfg, "wipe_tower_y", plateID-1)
	if !okX || !okY {
		return fmt.Errorf("prime tower reservation requires wipe_tower_x and wipe_tower_y in the project settings")
	}
	if !boundedXYZ(XYZ{X: x, Y: y}, 1e4) {
		return fmt.Errorf("wipe_tower_x and wipe_tower_y must be within ±10000 mm")
	}
	width, ok := configFloat(cfg, "prime_tower_width", 0)
	if !ok {
		width = 35
		area.Notes = append(area.Notes, "prime_tower_width not recorded; 35 mm assumed")
	}
	if width <= 0 || width > maxTowerMM {
		return fmt.Errorf("prime_tower_width must be greater than 0 and at most %g mm", maxTowerMM)
	}
	brim, ok := configFloat(cfg, "prime_tower_brim_width", 0)
	if !ok {
		brim = 3
	}
	if brim < 0 || brim > maxTowerBrimMM {
		return fmt.Errorf("prime_tower_brim_width must be between 0 and %g mm", maxTowerBrimMM)
	}
	depth := width
	if opts.PrimeTowerDepthMM != nil {
		depth = *opts.PrimeTowerDepthMM
	}
	// Only the part on the bed matters; clipping bounds the rasterized rows.
	bed := area.PrintableArea
	tower := Rect{math.Max(x-brim, bed.MinX), math.Max(y-brim, bed.MinY), math.Min(x+width+brim, bed.MaxX), math.Min(y+depth+brim, bed.MaxY)}
	if tower.MinX >= tower.MaxX || tower.MinY >= tower.MaxY {
		area.Notes = append(area.Notes, "the recorded prime tower position is outside the printable area; no tower reserve applied")
		return nil
	}
	area.PrimeTower = &tower
	area.Notes = append(area.Notes, fmt.Sprintf("prime tower reserved at the project position with %.1f mm depth estimate; the slicer determines the real tower size", depth))
	return nil
}

func readModelSettingsArchive(archive *ProjectArchive) (map[string]ModelObject, error) {
	out := map[string]ModelObject{}
	if archive.members[ModelSettingsMember] == nil {
		return out, nil
	}
	raw, err := archive.Read(ModelSettingsMember)
	if err != nil {
		return nil, err
	}
	doc, err := parseModelSettings(raw)
	if err != nil {
		return nil, err
	}
	for _, o := range doc.Objects {
		out[o.ID] = o
	}
	return out, nil
}

func objectAllowance(cfg map[string]json.RawMessage, object ModelObject, opts ArrangeOptions) (float64, []string) {
	value := func(key string) (string, bool) {
		if v, ok := object.Settings[key]; ok {
			return v, true
		}
		return configEntry(cfg, key, 0)
	}
	number := func(key string, def float64) float64 {
		s, ok := value(key)
		if !ok {
			return def
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil || math.IsNaN(v) || v < 0 || v > 100 {
			return def
		}
		return v
	}
	var notes []string
	var brim float64
	switch opts.Brim {
	case "explicit":
		brim = *opts.BrimMM
	case "auto":
		kind, ok := value("brim_type")
		if !ok {
			kind = "auto_brim"
			notes = append(notes, "brim_type not recorded; Bambu Studio default auto_brim assumed")
		}
		// inner_only is reserved like an outer brim: it fills through-holes,
		// where the contour planner lets other parts nest.
		switch kind {
		case "no_brim":
		default:
			brim = number("brim_width", 5) + number("brim_object_gap", 0.1)
			if kind == "auto_brim" {
				notes = append(notes, "auto_brim: Bambu Studio decides per object while slicing; the full brim width is reserved")
			}
		}
	}
	var support float64
	switch opts.Support {
	case "explicit":
		support = *opts.SupportMarginMM
	case "auto":
		if s, _ := value("enable_support"); enabled(s) {
			support = 2
			notes = append(notes, "supports enabled: 2 mm support allowance reserved; support footprints are only known after slicing")
		}
		if layers := number("raft_layers", 0); layers > 0 {
			support += number("raft_expansion", 1.5)
			notes = append(notes, "raft enabled: raft_expansion reserved")
		}
	}
	return brim + support, notes
}
