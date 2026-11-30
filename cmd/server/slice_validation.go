package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"time"

	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type sliceValidationPlan struct {
	Job              int                        `json:"job"`
	SourceSHA        string                     `json:"source_sha256,omitempty"`
	FilamentProfiles []sliceProfileEvidence     `json:"filament_profiles,omitempty"`
	ProcessProfile   sliceProfileEvidence       `json:"process_profile"`
	Source           int                        `json:"source"`
	Expectation      *analysis.SliceExpectation `json:"expectation,omitempty"`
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
		if resolved, err := effectiveFilament(ctx, c, filament.Reference.Source, filament.Reference.ID); err == nil {
			if raw, err := json.Marshal(resolved["values"]); err == nil {
				var values map[string]json.RawMessage
				if json.Unmarshal(raw, &values) == nil {
					evidence.State = "resolved"
					evidence.Values = values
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
	}
	validation = analysis.ValidateSlice(expectation, data, report)
	if plan != nil && len(validation.ExpectedSliced) > 0 && len(plan.Filaments) > 0 {
		validateResolvedSlice(data, plan.Filaments, expectation.RequestedPlate, report, &validation)
	}
}

func validateResolvedSlice(data []byte, expected []resolvedSpool, plate int, report analysis.Report, out *analysis.SliceValidation) {
	settings, err := projectSettings(data)
	if err != nil {
		out.Unknown = append(out.Unknown, "result filament profiles unavailable")
		if out.State == "validated" {
			out.State = "unknown"
		}
		return
	}
	var names []string
	if json.Unmarshal(settings["filament_settings_id"], &names) != nil {
		out.Unknown = append(out.Unknown, "result filament profile names unavailable")
		if out.State == "validated" {
			out.State = "unknown"
		}
		return
	}
	if plate == 0 && len(names) != len(expected) {
		out.Failures = append(out.Failures, "resolved filament position count changed")
		out.State = "failed"
		return
	}
	used := map[int]bool{}
	for _, sliced := range report.Plates {
		for _, filament := range sliced.Filaments {
			if filament.Grams > 0 || filament.Meters > 0 {
				used[filament.ID] = true
			}
		}
	}
	if plate != 0 && len(used) == 0 {
		out.Unknown = append(out.Unknown, "used filament positions unavailable for the selected plate")
		if out.State == "validated" {
			out.State = "unknown"
		}
		return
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

func usageDiffers(raw any, computed *float64, tolerance float64) *bool {
	upstream, ok := raw.(float64)
	if !ok || computed == nil {
		return nil
	}
	different := math.Abs(upstream-*computed) > tolerance
	return &different
}
