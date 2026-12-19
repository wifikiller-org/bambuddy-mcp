package analysis

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

type SliceExpectation struct {
	BambuLayout      bool                       `json:"bambu_layout"`
	RequestedPlate   int                        `json:"requested_plate"`
	Layout           InstanceLayout             `json:"layout"`
	Model            ModelSettings              `json:"model"`
	Settings         map[string]json.RawMessage `json:"settings"`
	EmbeddedSettings bool                       `json:"embedded_settings,omitempty"`
}

type SliceValidation struct {
	State                   string                              `json:"state"`
	ExpectedPlates          []int                               `json:"expected_plates"`
	ExpectedSliced          []int                               `json:"expected_sliced_plates"`
	ReportedSliced          []int                               `json:"reported_sliced_plates"`
	Failures                []string                            `json:"failures"`
	Unknown                 []string                            `json:"unknown"`
	DesiredBedType          string                              `json:"desired_bed_type,omitempty"`
	ActualBedTypes          map[int]string                      `json:"actual_bed_types,omitempty"`
	ExpectedBedTemperatures map[string][]float64                `json:"expected_bed_temperatures,omitempty"`
	GCodeTemperatures       map[int]map[string][]float64        `json:"gcode_temperature_commands,omitempty"`
	SourceObjectOverrides   map[string]map[string]string        `json:"source_object_overrides,omitempty"`
	ResultObjectOverrides   map[string]map[string]string        `json:"result_object_overrides,omitempty"`
	Parameters              map[string]ParameterDelta           `json:"parameters,omitempty"`
	SlicedObjects           map[int][]SlicedObject              `json:"sliced_objects,omitempty"`
	GCodeConfig             map[int]map[string]GCodeConfigCheck `json:"gcode_config,omitempty"`
	Evidence                map[string]string                   `json:"additional_evidence,omitempty"`
	SettingProvenance       []ScopedSettingEvidence             `json:"result_setting_provenance,omitempty"`
	Warnings                []string                            `json:"warnings,omitempty"`
	PathEvidence            map[string]LayerEvidence            `json:"path_evidence,omitempty"`
	SupportPaths            map[string]SupportPathEvidence      `json:"support_path_validation,omitempty"`
	ObjectOrder             map[int]GCodeObjectOrder            `json:"gcode_object_order,omitempty"`
}

type SlicedObject struct {
	IdentifyID string `json:"identify_id" xml:"identify_id,attr"`
	Name       string `json:"name" xml:"name,attr"`
	Skipped    bool   `json:"skipped" xml:"skipped,attr"`
}

// GCodeConfigCheck compares the slicer's CONFIG_BLOCK record with the value
// embedded in the submitted project.
type GCodeConfigCheck struct {
	Plate         int    `json:"plate"`
	Embedded      string `json:"project_embedded"`
	GCode         string `json:"gcode_config_block"`
	Matches       bool   `json:"matches"`
	Result        string `json:"result_embedded,omitempty"`
	ResultMatches *bool  `json:"result_matches,omitempty"`
	State         string `json:"state"`
}

type ParameterDelta struct {
	Requested             json.RawMessage `json:"requested,omitempty"`
	Source                json.RawMessage `json:"source_embedded,omitempty"`
	Result                json.RawMessage `json:"result_embedded,omitempty"`
	ProjectOverrideGroups []int           `json:"source_explicit_override_groups,omitempty"`
	Changed               bool            `json:"changed"`
}

// PrepareSlice validates plate metadata and the application marker before
// expanding geometry, so unsupported meshes cannot bypass the layout guard.
func PrepareSlice(data []byte, selected int) (*SliceExpectation, error) {
	archive, err := openProjectArchive(data)
	if err != nil {
		return nil, err
	}
	raw, err := archive.Read(ModelSettingsMember)
	if err != nil {
		return nil, err
	}
	var config struct {
		XMLName xml.Name     `xml:"config"`
		Plates  []ModelPlate `xml:"plate"`
	}
	if err := xml.Unmarshal(raw, &config); err != nil {
		return nil, err
	}
	plates := map[int]bool{}
	for _, plate := range config.Plates {
		settings, err := uniqueMetadata(plate.Metadata)
		if err != nil {
			return nil, err
		}
		id, err := parseCanonicalInt(settings["plater_id"], 1)
		if err != nil || plates[id] {
			return nil, fmt.Errorf("invalid or duplicate project plate ID %q", settings["plater_id"])
		}
		plates[id] = true
	}
	if len(plates) == 0 || selected != 0 && !plates[selected] {
		return nil, fmt.Errorf("requested project plates could not be established")
	}
	root, err := archive.Read("3D/3dmodel.model")
	if err != nil {
		return nil, err
	}
	marker, err := readBambuProjectMarker(root)
	if err != nil {
		return nil, err
	}
	if len(plates) > 1 && !marker.recognized() {
		return nil, fmt.Errorf("multi-plate source lacks a recognized Bambu Studio Application entry; use a Bambu Studio export or preview normalize_bambu_layout for a compatible project copy")
	}

	snapshot, err := SnapshotSlice(data, selected)
	if err != nil {
		return nil, err
	}
	if len(snapshot.Layout.Instances) == 0 || len(snapshot.Layout.Plates) != len(plates) {
		return nil, fmt.Errorf("project layout could not be established")
	}
	for _, instance := range snapshot.Layout.Instances {
		if instance.PlateID == nil || instance.PlatePosition == nil {
			return nil, fmt.Errorf("plate assignment or coordinates unresolved for build item %d", instance.BuildItem)
		}
	}
	return snapshot, nil
}

func SnapshotSlice(data []byte, plate int) (*SliceExpectation, error) {
	archive, err := openProjectArchive(data)
	if err != nil {
		return nil, err
	}
	layout, err := InspectProjectInstances(data, archive)
	if err != nil {
		return nil, err
	}
	model, err := ReadModelSettings(data)
	if err != nil {
		return nil, err
	}
	raw, err := archive.Read(ProjectSettingsMember)
	if err != nil {
		return nil, err
	}
	root, err := archive.Read("3D/3dmodel.model")
	if err != nil {
		return nil, err
	}
	marker, markerErr := readBambuProjectMarker(root)
	snapshot := &SliceExpectation{RequestedPlate: plate, Layout: layout, Model: model, BambuLayout: markerErr == nil && marker.recognized()}
	if err := json.Unmarshal(raw, &snapshot.Settings); err != nil {
		return nil, err
	}
	return snapshot, nil
}

func ValidateSlice(source *SliceExpectation, data []byte, report Report) SliceValidation {
	return ValidateSliceContext(context.Background(), source, data, report)
}

func ValidateSliceContext(ctx context.Context, source *SliceExpectation, data []byte, report Report) (out SliceValidation) {
	out = SliceValidation{ExpectedPlates: []int{}, ExpectedSliced: []int{}, ReportedSliced: []int{}, Failures: []string{}, Unknown: []string{}}
	defer func() {
		out.State = "validated"
		if len(out.Unknown) != 0 {
			out.State = "unknown"
		}
		if len(out.Failures) != 0 {
			out.State = "failed"
		}
	}()
	actual := map[int]bool{}
	for _, plate := range report.Plates {
		actual[plate.Index] = true
		out.ReportedSliced = append(out.ReportedSliced, plate.Index)
		for _, warning := range plate.Warnings {
			out.Warnings = append(out.Warnings, fmt.Sprintf("plate %d slicer warning %s (level %d): %s", plate.Index, warning.Code, warning.Level, warning.Message))
		}
	}
	report.AddLayerEvidence(ctx, data)
	out.PathEvidence, out.SupportPaths = report.PathEvidence, report.SupportPaths
	for _, check := range out.SupportPaths {
		out.Failures = append(out.Failures, check.Failures...)
	}
	if source == nil {
		out.Unknown = append(out.Unknown, "pre-slice project structure unavailable")
		return
	}
	out.GCodeTemperatures = map[int]map[string][]float64{}
	var gcodes = map[int][]byte{}
	occupied := map[int]bool{}
	for _, instance := range source.Layout.Instances {
		if instance.PlateID == nil {
			out.Unknown = append(out.Unknown, fmt.Sprintf("source plate unknown for build item %d", instance.BuildItem))
		} else if instance.Printable {
			occupied[*instance.PlateID] = true
		}
	}
	for _, plate := range source.Layout.Plates {
		if source.RequestedPlate != 0 && source.RequestedPlate != plate.ID {
			continue
		}
		out.ExpectedPlates = append(out.ExpectedPlates, plate.ID)
		if occupied[plate.ID] {
			out.ExpectedSliced = append(out.ExpectedSliced, plate.ID)
			if !actual[plate.ID] {
				out.Failures = append(out.Failures, fmt.Sprintf("plate %d missing from slice report", plate.ID))
			}
			gcode, err := Member(data, fmt.Sprintf("Metadata/plate_%d.gcode", plate.ID), 128<<20)
			if err != nil || len(bytes.TrimSpace(gcode)) == 0 {
				out.Failures = append(out.Failures, fmt.Sprintf("plate %d missing or unreadable G-code", plate.ID))
			} else {
				gcodes[plate.ID] = gcode
				if commands := gcodeTemperatures(gcode); len(commands) > 0 {
					out.GCodeTemperatures[plate.ID] = commands
				}
			}
		}
		delete(actual, plate.ID)
	}
	for _, index := range out.ReportedSliced {
		if actual[index] {
			out.Failures = append(out.Failures, fmt.Sprintf("unexpected sliced plate %d", index))
		}
	}
	if len(out.ExpectedPlates) == 0 {
		out.Unknown = append(out.Unknown, "requested plate identity unavailable")
	}
	result, err := SnapshotSlice(data, source.RequestedPlate)
	if err != nil {
		out.Unknown = append(out.Unknown, "result structure unreadable: "+err.Error())
		return
	}
	out.Parameters = CompareSliceParameters(source.Settings, result.Settings)
	resultPlates := map[int]ProjectPlate{}
	knownPlates := map[int]bool{}
	for _, plate := range source.Layout.Plates {
		knownPlates[plate.ID] = true
	}
	for _, plate := range result.Layout.Plates {
		resultPlates[plate.ID] = plate
		if !knownPlates[plate.ID] {
			out.Failures = append(out.Failures, fmt.Sprintf("unexpected project plate %d", plate.ID))
		}
	}
	for _, plate := range source.Layout.Plates {
		if source.RequestedPlate != 0 && source.RequestedPlate != plate.ID {
			continue
		}
		if resultPlate, ok := resultPlates[plate.ID]; !ok || resultPlate.Name != plate.Name {
			out.Failures = append(out.Failures, fmt.Sprintf("project plate %d missing or renamed", plate.ID))
		}
	}
	out.SourceObjectOverrides = sliceObjectOverrides(source.Model)
	out.ResultObjectOverrides = sliceObjectOverrides(result.Model)
	out.SettingProvenance = result.Model.SettingProvenance
	requested := map[string]string{}
	for key, delta := range out.Parameters {
		if source.EmbeddedSettings && slices.Contains(delta.ProjectOverrideGroups, 0) {
			delta.Requested = delta.Source
			out.Parameters[key] = delta
			requested[key] = configText(delta.Source)
		}
	}
	modelWarnings := ModelOverrideWarningsForPlate(source.Model, requested, source.RequestedPlate)
	out.Warnings = append(out.Warnings, modelWarnings...)
	if len(modelWarnings) > 0 {
		out.Unknown = append(out.Unknown, "explicit global settings are shadowed or unsupported at model scope; CONFIG_BLOCK is not per-object effective evidence")
	}
	out.Warnings = append(out.Warnings, result.Model.ConfigurationWarnings...)
	if len(result.Model.ConfigurationWarnings) > 0 {
		out.Unknown = append(out.Unknown, "support Z-gap rounding requires per-object effective slicer evidence")
	}
	out.Warnings = append(out.Warnings, "Configuration and G-code paths do not prove tree-support mechanical stability, adhesion or material compatibility.")
	compareSliceOccupancy(source, result, &out)
	compareSliceInstances(source, result, &out)
	out.Evidence = map[string]string{}
	compareSlicedObjects(source, data, &out)
	for _, plate := range out.ExpectedSliced {
		gcode := gcodes[plate]
		gcodeSequence := GCodeConfigBlock(gcode)["print_sequence"]
		sequence := gcodeSequence
		if gcodeSequence == "" {
			sequence = configText(result.Settings["print_sequence"])
			if sequence != "" {
				out.Unknown = append(out.Unknown, fmt.Sprintf("plate %d: G-code print_sequence unavailable; result project setting is not sufficient to establish the sliced sequence", plate))
			}
		}
		for _, modelPlate := range result.Model.Plates {
			if modelPlate.Settings["plater_id"] == strconv.Itoa(plate) && modelPlate.Settings["print_sequence"] != "" {
				recorded := modelPlate.Settings["print_sequence"]
				if gcodeSequence == "" {
					sequence = recorded
					if configText(result.Settings["print_sequence"]) == "" {
						out.Unknown = append(out.Unknown, fmt.Sprintf("plate %d: G-code print_sequence unavailable; result plate setting is not sufficient to establish the sliced sequence", plate))
					}
				} else if !SameProcessConfigValue("print_sequence", gcodeSequence, recorded) {
					out.Unknown = append(out.Unknown, fmt.Sprintf("plate %d: G-code print_sequence %q conflicts with result plate metadata %q", plate, gcodeSequence, recorded))
					if SameProcessConfigValue("print_sequence", recorded, "by object") {
						out.Evidence[fmt.Sprintf("plate_%d_sequential_collision_safety", plate)] = "unknown: conflicting plate and G-code sequence evidence does not establish collision clearance"
					}
				}
			}
		}
		if sequence == "" && source.EmbeddedSettings {
			sequence = configText(source.Settings["print_sequence"])
		}
		if SameProcessConfigValue("print_sequence", sequence, "by object") {
			out.Evidence[fmt.Sprintf("plate_%d_sequential_collision_safety", plate)] = "unknown: G-code configuration and successful slicing do not prove toolhead, gantry or rod clearance"
			out.Unknown = append(out.Unknown, fmt.Sprintf("plate %d: sequential collision safety is not independently verified", plate))
			if out.ObjectOrder == nil {
				out.ObjectOrder = map[int]GCodeObjectOrder{}
			}
			order := inspectGCodeObjectOrder(ctx, gcode, plate, result, out.SlicedObjects[plate])
			out.ObjectOrder[plate] = order
			switch order.State {
			case "interleaved":
				out.Failures = append(out.Failures, fmt.Sprintf("plate %d: G-code object markers return to a previous object", plate))
				if order.Reason != "" {
					out.Unknown = append(out.Unknown, fmt.Sprintf("plate %d: %s", plate, order.Reason))
				}
			case "unknown":
				out.Unknown = append(out.Unknown, fmt.Sprintf("plate %d: G-code object order unknown: %s", plate, order.Reason))
			}
		}
	}
	compareGCodeConfig(source, gcodes, &out)
	return
}

// compareSlicedObjects checks the object labels the slicer recorded per plate
// against the names of the project instances expected on that plate. Missing
// labels are reported as unavailable evidence.
func compareSlicedObjects(source *SliceExpectation, data []byte, out *SliceValidation) {
	out.Evidence["object_labels"] = "unavailable"
	labels, err := SlicedObjectLabels(data)
	if err != nil {
		return
	}
	names := map[string]string{}
	for _, object := range source.Model.Objects {
		names[object.ID] = object.Settings["name"]
	}
	out.SlicedObjects = labels
	checked := 0
	for _, plate := range out.ExpectedSliced {
		objects, ok := out.SlicedObjects[plate]
		if !ok {
			continue
		}
		checked++
		want := map[string]int{}
		// Bambu Studio omits printable=false instances from the slice report.
		for _, instance := range source.Layout.Instances {
			if instance.PlateID != nil && *instance.PlateID == plate && instance.Printable {
				want[names[strconv.Itoa(instance.ObjectID)]]++
			}
		}
		got := map[string]int{}
		for _, object := range objects {
			if !object.Skipped {
				got[object.Name]++
			}
		}
		for name, count := range got {
			if want[name] != count {
				out.Failures = append(out.Failures, fmt.Sprintf("plate %d: slice result contains %d %q object(s), project expects %d", plate, count, name, want[name]))
			}
		}
		for name, count := range want {
			if _, ok := got[name]; !ok {
				out.Failures = append(out.Failures, fmt.Sprintf("plate %d: expected %d %q object(s) missing from slice result", plate, count, name))
			}
		}
	}
	switch {
	case checked == len(out.ExpectedSliced) && checked > 0:
		out.Evidence["object_labels"] = "compared_for_all_sliced_plates"
	case checked > 0:
		out.Evidence["object_labels"] = "compared_for_some_sliced_plates"
	}
}

// gcodeConfigKeys are compared between the submitted project and the G-code
// CONFIG_BLOCK. In embedded-settings mode a mismatch means the slicer did not
// use the project's values.
var gcodeConfigKeys = []string{
	"raft_layers", "raft_expansion", "raft_contact_distance", "raft_first_layer_density", "raft_first_layer_expansion",
	"support_remove_small_overhang", "support_expansion", "support_critical_regions_only", "support_interface_not_for_body",
	"support_object_first_layer_gap", "support_interface_loop_pattern", "support_bottom_interface_spacing",
	"brim_type", "brim_width", "brim_object_gap",
	"layer_height", "wall_loops", "top_shell_layers", "bottom_shell_layers", "sparse_infill_density", "sparse_infill_pattern",
	"internal_solid_infill_pattern", "infill_wall_overlap", "enable_support", "enable_prime_tower", "support_type", "support_style", "support_threshold_angle",
	"support_top_z_distance", "support_bottom_z_distance", "support_interface_top_layers", "support_interface_bottom_layers",
	"support_interface_spacing", "support_interface_speed", "support_object_xy_distance", "support_base_pattern_spacing",
	"outer_wall_speed", "inner_wall_speed", "sparse_infill_speed", "support_speed", "bridge_speed",
	"overhang_1_4_speed", "overhang_2_4_speed", "overhang_3_4_speed", "overhang_4_4_speed", "overhang_totally_speed",
	"fan_min_speed", "fan_max_speed", "overhang_fan_speed", "overhang_fan_threshold", "enable_overhang_bridge_fan",
	"close_fan_the_first_x_layers", "full_fan_speed_layer", "slow_down_for_layer_cooling", "slow_down_layer_time", "slow_down_min_speed",
	"nozzle_temperature", "nozzle_temperature_initial_layer", "cool_plate_temp", "cool_plate_temp_initial_layer", "eng_plate_temp",
	"eng_plate_temp_initial_layer", "hot_plate_temp", "hot_plate_temp_initial_layer", "textured_plate_temp", "textured_plate_temp_initial_layer",
	"textured_cool_plate_temp", "textured_cool_plate_temp_initial_layer",
	"supertack_plate_temp", "supertack_plate_temp_initial_layer", "filament_max_volumetric_speed", "filament_flow_ratio",
	"curr_bed_type", "filament_settings_id", "print_settings_id", "printer_settings_id",
}

// compareGCodeConfig checks the CONFIG_BLOCK of every expected sliced plate,
// so a matching plate cannot hide different values on another plate. In
// embedded-settings mode, missing blocks or missing values stay unverified.
func compareGCodeConfig(source *SliceExpectation, gcodes map[int][]byte, out *SliceValidation) {
	out.Evidence["gcode_config_block"] = "unavailable"
	plateOverrides := map[int]map[string]string{}
	for _, plate := range source.Layout.Plates {
		overrides := map[string]string{}
		// Bambu Studio maps a plate's bed_type metadata to that plate's curr_bed_type.
		if bed := plate.Settings["bed_type"]; bed != "" && bed != "Default Plate" && source.Settings["curr_bed_type"] != nil {
			overrides["curr_bed_type"] = bed
		}
		if sequence := plate.Settings["print_sequence"]; sequence != "" {
			overrides["print_sequence"] = sequence
		}
		plateOverrides[plate.ID] = overrides
	}
	compared, missing := 0, []int{}
	for _, plate := range out.ExpectedSliced {
		if gcodes[plate] == nil {
			continue
		}
		config := GCodeConfigBlock(gcodes[plate])
		if len(config) == 0 {
			missing = append(missing, plate)
		} else {
			compared++
		}
		if out.GCodeConfig == nil {
			out.GCodeConfig = map[int]map[string]GCodeConfigCheck{}
		}
		checks := map[string]GCodeConfigCheck{}
		var absent []string
		for _, key := range sliceConfigKeys() {
			raw, embedded := source.Settings[key]
			value, plateOverride := plateOverrides[plate][key]
			if !embedded && !plateOverride {
				continue
			}
			if !plateOverride {
				value = configText(raw)
			}
			recorded, inGCode := config[key]
			check := GCodeConfigCheck{Plate: plate, Embedded: value, GCode: recorded, State: "unavailable"}
			if delta, ok := out.Parameters[key]; ok && delta.Result != nil && !plateOverride {
				check.Result = configText(delta.Result)
				matches := SameProcessConfigValue(key, value, check.Result)
				check.ResultMatches = &matches
				check.State = "result_only"
				if !matches {
					check.State = "mismatch"
					if source.EmbeddedSettings && !strings.HasSuffix(key, "_settings_id") {
						out.Failures = append(out.Failures, fmt.Sprintf("plate %d: result embeds %s = %s, source embeds %s", plate, key, check.Result, value))
					}
				}
			}
			if _, process := processRules[key]; process && !plateOverride && out.Parameters != nil && out.Parameters[key].Result == nil && source.EmbeddedSettings {
				out.Unknown = append(out.Unknown, fmt.Sprintf("plate %d: embedded %s unavailable in the result project", plate, key))
			}
			if !inGCode {
				// Profile names are informational and never decide the result.
				if !strings.HasSuffix(key, "_settings_id") {
					absent = append(absent, key)
				}
				checks[key] = check
				continue
			}
			check.Matches = SameProcessConfigValue(key, value, recorded)
			switch {
			case !check.Matches || check.ResultMatches != nil && !*check.ResultMatches:
				check.State = "mismatch"
			case check.ResultMatches != nil:
				check.State = "verified"
			default:
				check.State = "gcode_only"
			}
			checks[key] = check
			if !check.Matches && source.EmbeddedSettings && !strings.HasSuffix(key, "_settings_id") {
				out.Failures = append(out.Failures, fmt.Sprintf("plate %d: G-code was sliced with %s = %s, project embeds %s", plate, key, recorded, value))
			}
		}
		out.GCodeConfig[plate] = checks
		if len(absent) > 0 && source.EmbeddedSettings {
			out.Unknown = append(out.Unknown, fmt.Sprintf("plate %d: embedded %s missing from the G-code CONFIG_BLOCK", plate, strings.Join(absent, ", ")))
		}
	}
	if len(missing) > 0 && source.EmbeddedSettings {
		out.Unknown = append(out.Unknown, fmt.Sprintf("embedded settings unverified for plates %v without G-code CONFIG_BLOCK", missing))
	}
	if compared == 0 {
		return
	}
	mode := "compared_with_project_values"
	if !source.EmbeddedSettings {
		mode = "compared_for_information; presets mode applies selected profiles"
	}
	if len(missing) > 0 {
		mode += fmt.Sprintf("; no CONFIG_BLOCK on plates %v", missing)
	}
	out.Evidence["gcode_config_block"] = mode
}

// GCodeConfigBlock reads "; key = value" lines between the Bambu CONFIG_BLOCK markers.
func GCodeConfigBlock(gcode []byte) map[string]string {
	out := map[string]string{}
	inside := false
	for line := range bytes.SplitSeq(gcode, []byte{'\n'}) {
		text := strings.TrimSpace(string(line))
		switch text {
		case "; CONFIG_BLOCK_START":
			inside = true
			continue
		case "; CONFIG_BLOCK_END":
			return out
		}
		if !inside || !strings.HasPrefix(text, "; ") {
			continue
		}
		key, value, ok := strings.Cut(text[2:], " = ")
		if ok && len(out) < 10000 {
			out[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	return nil
}

// Unlike the comparison reader, this requires exactly one complete block
// and exposes repeated assignments so callers can reject ambiguous evidence.
func visitGCodeConfigValues(gcode []byte, target string, visit func(string)) bool {
	starts, ends := 0, 0
	complete := false
	for line := range bytes.SplitSeq(gcode, []byte{'\n'}) {
		text := strings.TrimSpace(string(line))
		switch text {
		case "; CONFIG_BLOCK_START":
			starts++
		case "; CONFIG_BLOCK_END":
			ends++
			complete = starts == 1 && ends == 1
		default:
			if starts <= ends || !strings.HasPrefix(text, "; ") {
				continue
			}
			key, value, ok := strings.Cut(text[2:], "=")
			if ok && strings.TrimSpace(key) == target {
				visit(strings.TrimSpace(value))
			}
		}
	}
	return complete && starts == 1 && ends == 1
}

// GCodeConfigSingleValue returns key only from exactly one complete CONFIG_BLOCK
// containing exactly one assignment for it.
func GCodeConfigSingleValue(gcode []byte, key string) (string, error) {
	values := []string{}
	if !visitGCodeConfigValues(gcode, key, func(value string) { values = append(values, value) }) {
		return "", fmt.Errorf("G-code does not contain exactly one complete CONFIG_BLOCK")
	}
	if len(values) != 1 {
		return "", fmt.Errorf("G-code CONFIG_BLOCK contains %d %s assignments, want exactly one", len(values), key)
	}
	return values[0], nil
}

func configText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return string(raw)
	}
	return string(raw)
}

func evidenceConfigText(key string, raw json.RawMessage) string {
	if strings.HasSuffix(key, "_gcode") {
		return string(raw) // Keep the JSON layer so a literal backslash is decoded only once.
	}
	return configText(raw)
}

// SameConfigValue compares Bambu config values, tolerating quoting, percentage units and single-element lists.
func SameConfigValue(a, b string) bool {
	return sameConfigValue(a, b, false)
}

// Percentage points without a suffix are equivalent only for percentage settings.
func SameProcessConfigValue(key, a, b string) bool {
	equal, _ := sameEvidenceConfigValue(key, a, b)
	return equal
}

func sameEvidenceConfigValue(key, a, b string) (bool, string) {
	if strings.HasSuffix(key, "_gcode") {
		return sameGCodeTemplateValue(a, b)
	}
	if sameConfigValue(a, b, processRules[key].unit == "%") {
		xa, aList := configValueList(a)
		yb, bList := configValueList(b)
		switch {
		case aList != bList && (len(xa) == 1 || len(yb) == 1):
			return true, "single_element_list_and_scalar"
		case aList && bList && len(xa) == len(yb) &&
			strings.HasPrefix(strings.TrimSpace(a), "[") != strings.HasPrefix(strings.TrimSpace(b), "["):
			return true, "json_array_and_delimited_list"
		}
		return true, ""
	}
	return false, ""
}

func sameGCodeTemplateValue(a, b string) (bool, string) {
	x, aList := gcodeTemplateValues(a)
	y, bList := gcodeTemplateValues(b)
	switch {
	case x == nil || y == nil || !slices.Equal(x, y):
		return false, ""
	case a == b:
		return true, ""
	case aList != bList:
		return true, "single_element_list_and_escaped_gcode_template"
	case aList && strings.HasPrefix(strings.TrimSpace(a), "[") != strings.HasPrefix(strings.TrimSpace(b), "["):
		return true, "json_array_and_delimited_list"
	default:
		return true, "escaped_newlines_in_gcode_template"
	}
}

func gcodeTemplateValues(value string) ([]string, bool) {
	trimmed := strings.TrimSpace(value)
	if entries, list := configValueList(trimmed); list {
		values := make([]string, len(entries))
		for i, entry := range entries {
			decoded, ok := decodeJSONTemplate(entry)
			if !ok {
				if strings.HasPrefix(trimmed, "[") && json.Valid([]byte(trimmed)) {
					return nil, true
				}
				// Raw commands can contain commas or semicolons. Only a
				// delimited list of quoted strings is unambiguous here.
				return []string{normalizeGCodeTemplate(gcodeTemplateEscapes.Replace(value))}, false
			}
			values[i] = normalizeGCodeTemplate(decoded)
		}
		return values, true
	}
	if decoded, ok := decodeJSONTemplate(trimmed); ok {
		return []string{normalizeGCodeTemplate(decoded)}, false
	}
	return []string{normalizeGCodeTemplate(gcodeTemplateEscapes.Replace(value))}, false
}

func decodeJSONTemplate(value string) (string, bool) {
	var decoded string
	if !strings.HasPrefix(value, `"`) || json.Unmarshal([]byte(value), &decoded) != nil {
		return "", false
	}
	return decoded, true
}

// Replace consumes each escape once, including an escaped literal backslash.
var gcodeTemplateEscapes = strings.NewReplacer(`\\`, `\`, `\n`, "\n", `\r`, "\r", `\"`, `"`)
var gcodeTemplateLineEndings = strings.NewReplacer("\r\n", "\n", "\r", "\n")

func normalizeGCodeTemplate(value string) string {
	return strings.TrimRight(gcodeTemplateLineEndings.Replace(value), " \t\n")
}

func sameConfigValue(a, b string, percentage bool) bool {
	equal := func(a, b string) bool { return sameConfigScalar(a, b, percentage) }
	x, xList := configValueList(a)
	y, yList := configValueList(b)
	if xList || yList {
		if xList && len(x) == 1 && !yList {
			return equal(x[0], b)
		}
		if yList && len(y) == 1 && !xList {
			return equal(a, y[0])
		}
		if !xList || !yList || len(x) != len(y) {
			return false
		}
		return slices.EqualFunc(x, y, equal)
	}
	return equal(a, b)
}

func configValueList(value string) ([]string, bool) {
	value = strings.TrimSpace(value)
	var list []json.RawMessage
	if strings.HasPrefix(value, "[") && json.Unmarshal([]byte(value), &list) == nil {
		out := make([]string, len(list))
		for i, entry := range list {
			out[i] = string(entry)
		}
		return out, true
	}
	var out []string
	start, quoted, escaped := 0, false, false
	for i, r := range value {
		switch {
		case escaped:
			escaped = false
		case quoted && r == '\\':
			escaped = true
		case r == '"':
			quoted = !quoted
		case !quoted && (r == ',' || r == ';'):
			out = append(out, strings.TrimSpace(value[start:i]))
			start = i + 1
		}
	}
	if len(out) == 0 {
		return nil, false
	}
	out = append(out, strings.TrimSpace(value[start:]))
	return out, true
}

func sameConfigScalar(a, b string, percentage bool) bool {
	decode := func(value string) string {
		value = strings.TrimSpace(value)
		var s string
		if json.Unmarshal([]byte(value), &s) == nil {
			return s
		}
		return strings.Trim(value, `"`)
	}
	p, q := decode(a), decode(b)
	if p == "true" {
		p = "1"
	} else if p == "false" {
		p = "0"
	}
	if q == "true" {
		q = "1"
	} else if q == "false" {
		q = "0"
	}
	if p == q {
		return true
	}
	m, e1 := strconv.ParseFloat(strings.TrimSuffix(p, "%"), 64)
	n, e2 := strconv.ParseFloat(strings.TrimSuffix(q, "%"), 64)
	return e1 == nil && e2 == nil && (percentage || strings.HasSuffix(p, "%") == strings.HasSuffix(q, "%")) && !math.IsInf(m, 0) && !math.IsInf(n, 0) && math.Abs(m-n) <= 1e-9
}

func compareSliceOccupancy(source, result *SliceExpectation, out *SliceValidation) {
	count := func(layout InstanceLayout) map[int]int {
		byPlate := map[int]int{}
		for _, instance := range layout.Instances {
			if instance.PlateID != nil {
				byPlate[*instance.PlateID]++
			}
		}
		return byPlate
	}
	expected, actual := count(source.Layout), count(result.Layout)
	for _, id := range out.ExpectedPlates {
		if expected[id] != actual[id] {
			out.Failures = append(out.Failures, fmt.Sprintf("plate %d has %d project instances, expected %d", id, actual[id], expected[id]))
		}
	}
}

func sliceInstanceIDs(model ModelSettings) map[InstanceIdentity]string {
	out := map[InstanceIdentity]string{}
	seen := map[string]int{}
	for _, plate := range model.Plates {
		for _, instance := range plate.Instances {
			object, e1 := strconv.Atoi(instance.Settings["object_id"])
			instanceID, e2 := strconv.Atoi(instance.Settings["instance_id"])
			identify := instance.Settings["identify_id"]
			id, e3 := strconv.Atoi(identify)
			if e1 == nil && e2 == nil && e3 == nil && id > 0 {
				out[InstanceIdentity{ObjectID: object, InstanceID: instanceID}] = identify
				seen[identify]++
			}
		}
	}
	for identity, id := range out {
		if seen[id] != 1 {
			delete(out, identity)
		}
	}
	return out
}

func compareSliceInstances(source, result *SliceExpectation, out *SliceValidation) {
	objects := func(model ModelSettings) map[int]ModelObject {
		index := map[int]ModelObject{}
		for _, object := range model.Objects {
			id, _ := strconv.Atoi(object.ID)
			index[id] = object
		}
		return index
	}
	before, after := objects(source.Model), objects(result.Model)
	beforeIDs, afterIDs := sliceInstanceIDs(source.Model), sliceInstanceIDs(result.Model)
	beforeCounts, afterCounts := map[int]int{}, map[int]int{}
	for _, instance := range source.Layout.Instances {
		beforeCounts[instance.ObjectID]++
	}
	for _, instance := range result.Layout.Instances {
		afterCounts[instance.ObjectID]++
	}
	matched := map[int]bool{}
	for _, original := range source.Layout.Instances {
		if original.PlateID == nil || source.RequestedPlate != 0 && *original.PlateID != source.RequestedPlate {
			continue
		}
		label := fmt.Sprintf("object %d instance %d", original.ObjectID, original.InstanceID)
		object := before[original.ObjectID]
		var candidates []int
		for i, instance := range result.Layout.Instances {
			if !sameSliceObject(object, after[instance.ObjectID]) {
				continue
			}
			a, b := beforeIDs[original.InstanceIdentity], afterIDs[instance.InstanceIdentity]
			if (a != "" && a == b) || (beforeCounts[original.ObjectID] == 1 && afterCounts[instance.ObjectID] == 1) {
				candidates = append(candidates, i)
			}
		}
		if len(candidates) != 1 || matched[candidates[0]] {
			out.Unknown = append(out.Unknown, label+": instance identity unresolved")
			continue
		}
		i := candidates[0]
		matched[i] = true
		instance := result.Layout.Instances[i]
		if instance.PlateID == nil || *instance.PlateID != *original.PlateID {
			out.Failures = append(out.Failures, label+": plate assignment changed")
		}
		if original.PlateBounds == nil || instance.PlateBounds == nil {
			out.Unknown = append(out.Unknown, label+": plate-relative bounds unavailable")
		} else if !closeXYZ(original.PlateBounds.Min, instance.PlateBounds.Min) || !closeXYZ(original.PlateBounds.Max, instance.PlateBounds.Max) {
			out.Failures = append(out.Failures, label+": plate-relative bounds changed")
		}
		for j := 0; j < 9; j++ {
			if math.Abs(original.Transform[j]-instance.Transform[j]) > 1e-5 {
				out.Failures = append(out.Failures, label+": instance linear transform changed")
				break
			}
		}
		if !reflect.DeepEqual(modelOverrides(object), modelOverrides(after[instance.ObjectID])) {
			out.Failures = append(out.Failures, label+": recorded overrides or filament assignment changed")
		}
	}
	for i, instance := range result.Layout.Instances {
		if !matched[i] && (source.RequestedPlate == 0 || instance.PlateID != nil && *instance.PlateID == source.RequestedPlate) {
			out.Unknown = append(out.Unknown, fmt.Sprintf("result build item %d has no verified source match", instance.BuildItem))
		}
	}
}

func sameSliceObject(a, b ModelObject) bool {
	if a.ID == "" || b.ID == "" {
		return false
	}
	// Stable part UUIDs can corroborate renumbering for a single-part object.
	if len(a.Parts) == 1 && len(b.Parts) == 1 && a.Parts[0].UUID != "" && b.Parts[0].UUID != "" {
		return a.Parts[0].UUID == b.Parts[0].UUID
	}
	return a.ID == b.ID && a.Settings["name"] != "" && a.Settings["name"] == b.Settings["name"]
}

func closeXYZ(a, b XYZ) bool {
	return math.Abs(a.X-b.X) <= 0.02 && math.Abs(a.Y-b.Y) <= 0.02 && math.Abs(a.Z-b.Z) <= 0.02
}

func modelOverrides(object ModelObject) map[string]string {
	out := map[string]string{}
	for key, value := range object.Settings {
		if SupportedModelOverride(ModelTarget{}, key) {
			out[key] = value
		}
	}
	partKeys := partOccurrenceKeys(object.Parts)
	for i, part := range object.Parts {
		for key, value := range part.Settings {
			if SupportedModelOverride(ModelTarget{PartID: part.ID}, key) && (key != "extruder" || object.Settings[key] != value) {
				out["part/"+partKeys[i]+"/"+key] = value
			}
		}
	}
	return out
}

func sliceObjectOverrides(model ModelSettings) map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, object := range model.Objects {
		if overrides := modelOverrides(object); len(overrides) > 0 {
			out[object.ID] = overrides
		}
	}
	return out
}

func CompareSliceParameters(source, result map[string]json.RawMessage) map[string]ParameterDelta {
	out := map[string]ParameterDelta{}
	var rawGroups []string
	_ = json.Unmarshal(source["different_settings_to_system"], &rawGroups)
	groups := make([]map[string]bool, len(rawGroups))
	for i, raw := range rawGroups {
		groups[i], _ = ProcessOverrideKeys(raw)
	}
	keys := []string{
		"raft_layers", "raft_expansion", "raft_contact_distance", "raft_first_layer_density", "raft_first_layer_expansion",
		"support_remove_small_overhang", "support_expansion", "support_critical_regions_only", "support_interface_not_for_body",
		"support_object_first_layer_gap", "support_interface_loop_pattern", "support_bottom_interface_spacing", "brim_object_gap",
		"curr_bed_type", "cool_plate_temp", "cool_plate_temp_initial_layer", "eng_plate_temp", "eng_plate_temp_initial_layer",
		"hot_plate_temp", "hot_plate_temp_initial_layer", "textured_plate_temp", "textured_plate_temp_initial_layer",
		"textured_cool_plate_temp", "textured_cool_plate_temp_initial_layer",
		"nozzle_temperature", "nozzle_temperature_initial_layer", "filament_flow_ratio", "filament_max_volumetric_speed",
		"fan_min_speed", "fan_max_speed", "overhang_fan_speed", "close_fan_the_first_x_layers", "slow_down_for_layer_cooling",
		"filament_retraction_length", "filament_retraction_speed", "retraction_length", "retraction_speed",
		"layer_height", "initial_layer_print_height", "brim_type", "brim_width", "enable_prime_tower", "filament_colour", "outer_wall_speed", "inner_wall_speed", "initial_layer_speed", "travel_speed",
		"default_acceleration", "outer_wall_acceleration", "inner_wall_acceleration", "initial_layer_acceleration",
		"enable_support", "support_type", "support_style", "support_threshold_angle", "support_filament", "support_interface_filament",
		"support_speed", "support_interface_speed", "support_top_z_distance", "support_object_xy_distance", "filament_settings_id",
		"wall_loops", "top_shell_layers", "bottom_shell_layers", "sparse_infill_density", "sparse_infill_pattern", "internal_solid_infill_pattern",
		"infill_wall_overlap", "sparse_infill_speed", "bridge_speed", "overhang_1_4_speed", "overhang_2_4_speed", "overhang_3_4_speed",
		"overhang_4_4_speed", "overhang_totally_speed", "support_bottom_z_distance", "support_interface_top_layers",
		"support_interface_bottom_layers", "support_interface_spacing", "support_base_pattern_spacing", "overhang_fan_threshold",
		"enable_overhang_bridge_fan", "full_fan_speed_layer", "slow_down_layer_time", "slow_down_min_speed",
		"supertack_plate_temp", "supertack_plate_temp_initial_layer",
	}
	keys = append(keys, ProcessSettingKeys()...)
	slices.Sort(keys)
	for _, key := range slices.Compact(keys) {
		a, b := source[key], result[key]
		if a != nil || b != nil {
			delta := ParameterDelta{Source: a, Result: b, Changed: !SameProcessConfigValue(key, string(a), string(b)) || (a == nil) != (b == nil)}
			for i, group := range groups {
				if group[key] {
					delta.ProjectOverrideGroups = append(delta.ProjectOverrideGroups, i)
				}

			}
			out[key] = delta
		}
	}
	return out
}

func sliceConfigKeys() []string {
	keys := slices.Clone(gcodeConfigKeys)
	for _, key := range ProcessSettingKeys() {
		if !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	return keys
}
