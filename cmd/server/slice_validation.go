package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type sliceValidationPlan struct {
	ProcessOverrides map[string]string          `json:"process_overrides,omitempty"`
	Job              int                        `json:"job"`
	SourceSHA        string                     `json:"source_sha256,omitempty"`
	FilamentProfiles []sliceProfileEvidence     `json:"filament_profiles,omitempty"`
	ProcessProfile   sliceProfileEvidence       `json:"process_profile"`
	Source           int                        `json:"source"`
	Expectation      *analysis.SliceExpectation `json:"expectation,omitempty"`
	DesiredBedType   string                     `json:"desired_bed_type,omitempty"`
	Warnings         []string                   `json:"warnings,omitempty"`
	CreatedAt        string                     `json:"created_at,omitempty"`
	Filaments        []resolvedSpool            `json:"resolved_filaments,omitempty"`
}

type sliceProfileEvidence struct {
	State          string                     `json:"state"`
	Reference      Preset                     `json:"reference"`
	Values         map[string]json.RawMessage `json:"resolved_values,omitempty"`
	LocalOverrides map[string]json.RawMessage `json:"local_preset_values,omitempty"`
}

func readSliceProcessProfile(ctx context.Context, c *bambuddy.Client, ref Preset) sliceProfileEvidence {
	out := sliceProfileEvidence{State: "unavailable", Reference: ref}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	query := url.Values{"source": {ref.Source}, "id": {ref.ID}, "slot": {"process"}}
	var reply struct {
		Resolved bool                       `json:"resolved"`
		Values   map[string]json.RawMessage `json:"values"`
	}
	if err := c.DecodeJSON(ctx, "GET", "/slicer/preset-values?"+query.Encode(), nil, &reply); err == nil && reply.Resolved {
		out.State = "resolved"
		out.Values = map[string]json.RawMessage{}
		for key, delta := range analysis.CompareSliceParameters(nil, reply.Values) {
			out.Values[key] = delta.Result
		}
	}
	return out
}

func readSliceFilamentProfiles(ctx context.Context, c *bambuddy.Client, filaments []resolvedSpool) []sliceProfileEvidence {
	out := make([]sliceProfileEvidence, 0, len(filaments))
	if len(filaments) == 0 {
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	local := map[int]map[string]json.RawMessage{}
	for _, filament := range filaments {
		evidence := sliceProfileEvidence{State: "flattened_values_unavailable", Reference: filament.Reference}
		if id := filament.LocalPresetID; id > 0 {
			if _, seen := local[id]; !seen {
				local[id] = nil
				var reply struct {
					Setting map[string]json.RawMessage `json:"setting"`
				}
				if err := c.DecodeJSON(ctx, "GET", fmt.Sprintf("/local-presets/%d", id), nil, &reply); err == nil && len(reply.Setting) > 0 {
					local[id] = map[string]json.RawMessage{}
					for key, delta := range analysis.CompareSliceParameters(nil, reply.Setting) {
						local[id][key] = delta.Result
					}
				}
			}
			evidence.LocalOverrides = local[id]
		}
		if evidence.LocalOverrides != nil {
			evidence.State = "stored_local_preset"
		} else if filament.Reference.Source != "local" {
			if resolved, err := effectiveFilament(ctx, c, filament.Reference.Source, filament.Reference.ID); err == nil {
				if raw, err := json.Marshal(resolved["values"]); err == nil {
					var values map[string]json.RawMessage
					if json.Unmarshal(raw, &values) == nil {
						evidence.State = "resolved"
						evidence.Values = values
					}
				}
			}
		}
		out = append(out, evidence)
	}
	return out
}

func attachSliceEvidence(ctx context.Context, c *bambuddy.Client, value any, plan *sliceValidationPlan) {
	job, ok := value.(map[string]any)
	if !ok || job["status"] != "completed" {
		return
	}
	job["technical_status"] = "completed"
	validation := analysis.SliceValidation{State: "unknown"}
	job["result_validation"] = &validation
	defer func() {
		switch validation.State {
		case "validated":
			job["successful"] = true
		case "failed":
			job["successful"] = false
		default:
			job["successful"] = nil
		}
	}()
	result, ok := job["result"].(map[string]any)
	id, validID := result["library_file_id"].(float64)
	if !ok || !validID || id < 1 || id > math.MaxInt32 || id != math.Trunc(id) || id == job["source_id"] {
		validation.Unknown = []string{"distinct library result ID unavailable"}
		return
	}
	raw := map[string]any{"grams": result["filament_used_g"], "millimeters": result["filament_used_mm"]}
	result["bam_buddy_reported_filament_usage"] = raw
	// Preserve the values explicitly as upstream evidence even if readback fails.
	result["filament_used_g"], result["filament_used_mm"] = nil, nil
	if plan != nil && (plan.CreatedAt == "" || job["created_at"] != plan.CreatedAt || job["source_id"] != float64(plan.Source) || job["job_id"] != float64(plan.Job) || job["kind"] != "library_file") {
		validation.Unknown = []string{"job identity does not match pre-slice evidence"}
		return
	}
	data, err := c.Download(ctx, int(id))
	if err != nil {
		validation.Unknown = []string{"result readback failed: " + err.Error()}
		return
	}
	report, err := analysis.Parse(data)
	if err != nil {
		validation.State = "failed"
		validation.Failures = []string{"result slice report unreadable: " + err.Error()}
		return
	}
	result["filament_usage"] = report.Usage
	result["filament_used_g"], result["filament_used_mm"] = report.Usage.Grams, report.Usage.Millimeters
	result["filament_usage_discrepancies"] = map[string]*bool{
		"grams":       usageDiffers(raw["grams"], report.Usage.Grams, 0.01),
		"millimeters": usageDiffers(raw["millimeters"], report.Usage.Millimeters, 0.5),
	}
	var expectation *analysis.SliceExpectation
	if plan != nil {
		expectation = plan.Expectation
		job["source_sha256"] = plan.SourceSHA
		job["process_profile"] = plan.ProcessProfile
		job["filament_profiles"] = plan.FilamentProfiles
		if len(plan.Filaments) > 0 {
			job["resolved_filaments"] = plan.Filaments
		}
		if plan.DesiredBedType != "" {
			job["desired_bed_type"] = plan.DesiredBedType
		}
		if len(plan.Warnings) > 0 {
			job["warnings"] = plan.Warnings
		}
	}
	validation = analysis.ValidateSliceContext(ctx, expectation, data, report)
	if plan != nil {
		validateSelectedSequence(data, plan, &validation)
		if validation.Parameters == nil {
			validation.Parameters = map[string]analysis.ParameterDelta{}
		}
		for key, requested := range plan.ProcessOverrides {
			delta := validation.Parameters[key]
			delta.Requested, _ = json.Marshal(requested)
			if expectation != nil {
				delta.Source = expectation.Settings[key]
			}
			validation.Parameters[key] = delta
		}
		if expectation != nil {
			modelWarnings := analysis.ModelOverrideWarningsForPlate(expectation.Model, plan.ProcessOverrides, expectation.RequestedPlate)
			validation.Warnings = append(validation.Warnings, modelWarnings...)
			if len(modelWarnings) > 0 {
				markSliceUnknown(&validation, "requested global overrides are shadowed at object scope; per-object effective slice settings unavailable")
			}
		}
	}
	if plan != nil && len(validation.ExpectedSliced) > 0 && (len(plan.Filaments) > 0 || len(plan.ProcessOverrides) > 0) {
		validateResolvedPlateSettings(data, plan, report, &validation)
		if expectation != nil && len(plan.Filaments) > 0 {
			validateResolvedSlice(data, plan, expectation.RequestedPlate, report, &validation)
		}
	}
}

// A selected preset is a request, not evidence that the slicer used it.
func validateSelectedSequence(data []byte, plan *sliceValidationPlan, out *analysis.SliceValidation) {
	expected := plan.ProcessOverrides["print_sequence"]
	if expected == "" && plan.ProcessProfile.State == "resolved" {
		raw := plan.ProcessProfile.Values["print_sequence"]
		if len(raw) != 0 {
			value, err := analysis.EncodeProcessSetting("print_sequence", raw)
			if err != nil {
				markSliceUnknown(out, "selected process print_sequence is unreadable: "+err.Error())
				return
			}
			expected = value
		}
	}
	if expected == "" {
		return
	}
	for _, plate := range out.ExpectedSliced {
		gcode, err := analysis.Member(data, fmt.Sprintf("Metadata/plate_%d.gcode", plate), 128<<20)
		if err == nil && strings.TrimSpace(analysis.GCodeConfigBlock(gcode)["print_sequence"]) != "" {
			continue
		}
		markSliceUnknown(out, fmt.Sprintf("plate %d: G-code print_sequence unavailable; selected process sequence %q is not verified", plate, expected))
		if expected == "by object" {
			if out.Evidence == nil {
				out.Evidence = map[string]string{}
			}
			out.Evidence[fmt.Sprintf("plate_%d_sequential_collision_safety", plate)] = "unknown: selected process sequence does not establish toolhead, gantry or rod clearance"
		}
	}
}

func verifyProcessOverrides(config map[string]string, expected map[string]string, plate int, out *analysis.SliceValidation) {
	keys := make([]string, 0, len(expected))
	for key := range expected {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := strings.TrimSpace(config[key])
		if value == "" {
			markSliceUnknown(out, fmt.Sprintf("plate %d: explicit process value %s unavailable in G-code", plate, key))
			continue
		}
		if !analysis.SameProcessConfigValue(key, expected[key], value) {
			out.Failures = append(out.Failures, fmt.Sprintf("plate %d: G-code %s=%q, expected %q", plate, key, value, expected[key]))
			out.State = "failed"
		}
	}
	if expected["print_sequence"] == "by object" && config["print_sequence"] == "" {
		markSliceUnknown(out, fmt.Sprintf("plate %d: sequential collision safety and object-wise toolpath order are not independently verified", plate))
	}
}

func validateResolvedSlice(data []byte, plan *sliceValidationPlan, plate int, report analysis.Report, out *analysis.SliceValidation) {
	expected := plan.Filaments
	settings, err := projectSettings(data)
	if err != nil {
		markSliceUnknown(out, "result filament profiles unavailable")
		return
	}
	var names []string
	if json.Unmarshal(settings["filament_settings_id"], &names) != nil {
		markSliceUnknown(out, "result filament profile names unavailable")
		return
	}
	if plate == 0 && len(names) != len(expected) {
		out.Failures = append(out.Failures, "resolved filament position count changed")
		out.State = "failed"
		return
	}
	used := map[int]bool{}
	if plate != 0 {
		positions, usageKnown := usedFilamentPositions(report, plate, len(expected))
		if !usageKnown {
			markSliceUnknown(out, "used filament positions unavailable for the selected plate")
			return
		}
		for _, position := range positions {
			used[position] = true
		}
	}
	for i, profile := range expected {
		if plate != 0 && !used[i+1] {
			continue
		}
		if i >= len(names) || names[i] != profile.Name {
			out.Failures = append(out.Failures, fmt.Sprintf("filament position %d does not record the resolved profile", i+1))
			out.State = "failed"
		}
	}
}

func validateResolvedPlateSettings(data []byte, plan *sliceValidationPlan, report analysis.Report, out *analysis.SliceValidation) {
	bedType := plan.DesiredBedType
	if bedType == "" && len(plan.ProcessOverrides) == 0 {
		return
	}
	configs := map[int]map[string]string{}
	for _, plate := range out.ExpectedSliced {
		gcode, err := analysis.Member(data, fmt.Sprintf("Metadata/plate_%d.gcode", plate), 128<<20)
		if err != nil {
			verifyProcessOverrides(nil, plan.ProcessOverrides, plate, out)
			continue
		}
		config := analysis.GCodeConfigBlock(gcode)
		configs[plate] = config
		verifyProcessOverrides(config, plan.ProcessOverrides, plate, out)
		if bedType == "" {
			continue
		}
		recordedType := config["curr_bed_type"]
		if recordedType == "" {
			markSliceUnknown(out, fmt.Sprintf("plate %d: G-code bed type unavailable", plate))
		} else {
			out.ActualBedTypes = ensurePlateStrings(out.ActualBedTypes)
			out.ActualBedTypes[plate] = recordedType
			normalized, err := normalizeSliceBedType(recordedType)
			if err != nil || normalized != bedType {
				out.Failures = append(out.Failures, fmt.Sprintf("plate %d: G-code bed type %q differs from desired %q", plate, recordedType, bedType))
				out.State = "failed"
			}
		}
	}
	if bedType == "" {
		return
	}
	temperatureKeys := map[string][2]string{
		"Cool Plate":          {"cool_plate_temp", "cool_plate_temp_initial_layer"},
		"Engineering Plate":   {"eng_plate_temp", "eng_plate_temp_initial_layer"},
		"High Temp Plate":     {"hot_plate_temp", "hot_plate_temp_initial_layer"},
		"Textured PEI Plate":  {"textured_plate_temp", "textured_plate_temp_initial_layer"},
		"Supertack Plate":     {"supertack_plate_temp", "supertack_plate_temp_initial_layer"},
		"Textured Cool Plate": {"textured_cool_plate_temp", "textured_cool_plate_temp_initial_layer"},
	}
	keys, ok := temperatureKeys[bedType]
	if !ok {
		markSliceUnknown(out, fmt.Sprintf("expected bed-temperature fields unknown for %s", bedType))
		return
	}
	out.DesiredBedType = bedType
	expected := map[string][]float64{}
	temperatureEvidence := true
	for _, evidence := range plan.FilamentProfiles {
		values := evidence.LocalOverrides
		if len(values) == 0 {
			values = evidence.Values
		}
		for _, key := range keys {
			parsed := []float64{}
			for _, value := range storedTemperatureValues(values[key]) {
				n, err := strconv.ParseFloat(value, 64)
				if err != nil {
					temperatureEvidence = false
					break
				}
				parsed = append(parsed, n)
			}
			if len(parsed) == 0 || !allEqual(parsed) {
				temperatureEvidence = false
				continue
			}
			expected[key] = append(expected[key], parsed[0])
		}
	}
	if !temperatureEvidence || len(expected[keys[0]]) != len(plan.FilamentProfiles) || len(expected[keys[1]]) != len(plan.FilamentProfiles) {
		markSliceUnknown(out, fmt.Sprintf("expected %s bed temperatures unavailable from all selected filament profiles", bedType))
		return
	}
	out.ExpectedBedTemperatures = expected
	for _, plate := range out.ExpectedSliced {
		config := configs[plate]
		for _, key := range keys {
			recorded, err := parseGCodeTemperatures(config[key])
			switch {
			case err != nil:
				markSliceUnknown(out, fmt.Sprintf("plate %d: G-code %s unavailable", plate, key))
			case len(recorded) != len(expected[key]) && !(len(recorded) == 1 && allEqual(expected[key])):
				markSliceUnknown(out, fmt.Sprintf("plate %d: G-code %s position layout is ambiguous", plate, key))
			case !temperatureListsMatch(recorded, expected[key]):
				out.Failures = append(out.Failures, fmt.Sprintf("plate %d: G-code %s %v °C differs from selected-profile values %v", plate, key, recorded, expected[key]))
				out.State = "failed"
			}
		}
		used, usageKnown := usedFilamentPositions(report, plate, len(plan.FilamentProfiles))
		if !usageKnown {
			markSliceUnknown(out, fmt.Sprintf("plate %d: used filament positions unavailable for bed-temperature command validation", plate))
			continue
		}
		if len(used) == 0 {
			markSliceUnknown(out, fmt.Sprintf("plate %d: no used filament positions recorded for bed-temperature command validation", plate))
			continue
		}
		commands := out.GCodeTemperatures[plate]
		for _, key := range keys {
			need := make([]float64, 0, len(used))
			for _, position := range used {
				need = append(need, expected[key][position-1])
			}
			found := make(map[float64]bool, len(need))
			for command, values := range commands {
				if command != "M140 S" && command != "M140 R" && command != "M190 S" && command != "M190 R" {
					continue
				}
				for _, wanted := range need {
					found[wanted] = found[wanted] || slices.Contains(values, wanted)
				}
			}
			allFound := true
			for _, wanted := range need {
				allFound = allFound && found[wanted]
			}
			if !allFound {
				out.Failures = append(out.Failures, fmt.Sprintf("plate %d: G-code bed-temperature commands do not contain expected %s %v °C", plate, key, need))
				out.State = "failed"
			}
		}
	}
}

func usedFilamentPositions(report analysis.Report, plate, filaments int) ([]int, bool) {
	var found *analysis.Plate
	for i := range report.Plates {
		if report.Plates[i].Index == plate {
			if found != nil {
				return nil, false
			}
			found = &report.Plates[i]
		}
	}
	if found == nil || len(found.Filaments) == 0 {
		return nil, false
	}
	seen := map[int]bool{}
	used := []int{}
	for _, filament := range found.Filaments {
		if filament.ID < 1 || filament.ID > filaments || seen[filament.ID] {
			return nil, false
		}
		if filament.UsedGrams == nil && filament.UsedMeters == nil {
			return nil, false
		}
		seen[filament.ID] = true
		if filament.Grams > 0 || filament.Meters > 0 {
			used = append(used, filament.ID)
		}
	}
	slices.Sort(used)
	return used, true
}

func markSliceUnknown(out *analysis.SliceValidation, message string) {
	out.Unknown = append(out.Unknown, message)
	if out.State != "failed" {
		out.State = "unknown"
	}
}

func parseGCodeTemperatures(value string) ([]float64, error) {
	if strings.TrimSpace(value) == "" {
		return nil, fmt.Errorf("missing")
	}
	parts := strings.Split(value, ",")
	out := make([]float64, 0, len(parts))
	for _, part := range parts {
		n, err := strconv.ParseFloat(strings.Trim(strings.TrimSpace(part), `"`), 64)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

func temperatureListsMatch(gcode, expected []float64) bool {
	if len(gcode) == 1 && allEqual(expected) {
		return gcode[0] == expected[0]
	}
	return slices.Equal(gcode, expected)
}

func allEqual(values []float64) bool {
	if len(values) == 0 {
		return false
	}
	for _, value := range values[1:] {
		if value != values[0] {
			return false
		}
	}
	return true
}

func storedTemperatureValues(raw json.RawMessage) []string {
	var values []string
	if json.Unmarshal(raw, &values) == nil {
		return values
	}
	var value string
	if json.Unmarshal(raw, &value) == nil {
		return []string{value}
	}
	return nil
}

func ensurePlateStrings(values map[int]string) map[int]string {
	if values == nil {
		return map[int]string{}
	}
	return values
}

func usageDiffers(raw any, computed *float64, tolerance float64) *bool {
	upstream, ok := raw.(float64)
	if !ok || computed == nil {
		return nil
	}
	different := math.Abs(upstream-*computed) > tolerance
	return &different
}
