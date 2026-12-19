package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type sliceState struct {
	Validation    *sliceValidationPlan     `json:"slice_validation,omitempty"`
	JobCreatedAt  string                   `json:"job_created_at,omitempty"`
	Active        int                      `json:"active_job_id"`
	Uncertain     bool                     `json:"uncertain_submission"`
	PendingSource int                      `json:"pending_source_id,omitempty"`
	PendingFolder *int                     `json:"pending_target_folder_id,omitempty"`
	PendingName   string                   `json:"pending_output_filename,omitempty"`
	Last          *completedPlacementState `json:"last_placement,omitempty"`
	Placement     *placementState          `json:"placement,omitempty"`
}

type placementState struct {
	Source       int    `json:"source_id"`
	SourceFolder *int   `json:"source_folder_id"`
	Target       int    `json:"target_folder_id"`
	Started      bool   `json:"move_may_have_started"`
	Filename     string `json:"requested_filename,omitempty"`
}

type completedPlacementState struct {
	Job               int            `json:"job_id"`
	Source            int            `json:"source_id"`
	Target            int            `json:"target_folder_id"`
	File              int            `json:"file_id"`
	Filename          string         `json:"filename"`
	CreatedAt         string         `json:"created_at"`
	Moved             bool           `json:"moved"`
	RequestedFilename string         `json:"requested_filename,omitempty"`
	NamingEvidence    map[string]any `json:"naming_evidence,omitempty"`
}

func validJournalTarget(target int, filename string) bool {
	return target >= 0 && (filename != "" || target > 0) &&
		(filename == "" || validLibraryName(filename, ".gcode.3mf"))
}

func loadSliceGate(path string) (*sliceGate, error) {
	g := &sliceGate{statePath: path}
	if path == "" {
		return g, nil
	}
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("MCP_SLICE_STATE_FILE must be absolute")
	}
	info, err := os.Stat(filepath.Dir(path))
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("slice state directory is unavailable")
	}
	// Fail at startup instead of at the first slice submission.
	probe, err := os.CreateTemp(filepath.Dir(path), ".slice-state-probe-")
	if err != nil {
		return nil, fmt.Errorf("slice state directory is not writable: %w", err)
	}
	probe.Close()
	os.Remove(probe.Name())
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return g, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read slice state: %w", err)
	}
	state, err := decodeSliceState(data)
	if err != nil {
		g.journalError = err.Error()
		return g, nil
	}
	applySliceState(g, state)
	return g, nil
}

func decodeSliceState(data []byte) (sliceState, error) {
	var state sliceState
	// The writer always emits both gate fields; null, {} or unrelated objects
	// carry no evidence about unresolved work and must not open the gate.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return state, fmt.Errorf("decode slice state: %w", err)
	}
	for _, key := range []string{"active_job_id", "uncertain_submission"} {
		if raw, ok := fields[key]; !ok || string(raw) == "null" {
			return state, fmt.Errorf("slice state is missing required field %s", key)
		}
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return state, fmt.Errorf("decode slice state: %w", err)
	}
	if state.Active < 0 || (state.Uncertain && (state.Active != 0 || state.PendingSource < 1)) || (!state.Uncertain && (state.PendingSource != 0 || state.PendingFolder != nil)) || (state.PendingFolder != nil && *state.PendingFolder < 1) {
		return state, fmt.Errorf("invalid slice state")
	}
	if state.PendingName != "" && (!state.Uncertain || !validLibraryName(state.PendingName, ".gcode.3mf")) {
		return state, fmt.Errorf("invalid pending slice filename")
	}
	if state.Active > 0 {
		if _, err := time.Parse(time.RFC3339Nano, state.JobCreatedAt); err != nil {
			return state, fmt.Errorf("persisted job creation time is invalid")
		}
		if state.Validation != nil && (state.Validation.Job != state.Active || state.Validation.CreatedAt != state.JobCreatedAt || state.Validation.Source < 1) {
			return state, fmt.Errorf("persisted slice validation identity does not match the active job")
		}
	} else if state.JobCreatedAt != "" {
		return state, fmt.Errorf("persisted job creation time has no active job")
	}
	if p := state.Placement; p != nil {
		if state.Active < 1 || p.Source < 1 || !validJournalTarget(p.Target, p.Filename) || (p.Target == 0 && p.SourceFolder != nil) || (p.SourceFolder != nil && *p.SourceFolder < 1) {
			return state, fmt.Errorf("invalid persisted slice placement")
		}
		if state.Validation != nil && state.Validation.Source != p.Source {
			return state, fmt.Errorf("persisted slice placement source does not match the active job")
		}
	}
	if p := state.Last; p != nil {
		if _, err := time.Parse(time.RFC3339Nano, p.CreatedAt); err != nil || p.Job < 1 || p.Source < 1 || !validJournalTarget(p.Target, p.RequestedFilename) || p.File < 1 || p.File == p.Source || p.Filename == "" ||
			(p.RequestedFilename != "" && (p.RequestedFilename != p.Filename || p.NamingEvidence == nil)) {
			return state, fmt.Errorf("invalid persisted completed placement")
		}
	}
	return state, nil
}

func applySliceState(g *sliceGate, state sliceState) {
	g.validation, g.jobCreatedAt = nil, ""
	g.active, g.uncertain, g.pendingSource = 0, false, 0
	g.pendingFolder, g.placement, g.lastPlacement = nil, nil, nil
	g.pendingName = ""
	g.validation = state.Validation
	g.active, g.uncertain, g.jobCreatedAt = state.Active, state.Uncertain, state.JobCreatedAt
	g.pendingSource, g.pendingFolder = state.PendingSource, state.PendingFolder
	g.pendingName = state.PendingName
	if p := state.Placement; p != nil {
		g.placement = &slicePlacement{job: state.Active, source: p.Source, target: p.Target, sourceFolder: p.SourceFolder, started: p.Started, filename: p.Filename}
	}
	if p := state.Last; p != nil {
		last := &slicePlacement{job: p.Job, source: p.Source, target: p.Target, createdAt: p.CreatedAt, filename: p.RequestedFilename}
		last.result = p.NamingEvidence
		if last.result == nil {
			last.result = map[string]any{}
		}
		last.result["file_id"], last.result["filename"], last.result["moved"], last.result["verified"] = p.File, p.Filename, p.Moved, true
		last.result["folder_id"] = p.Target
		if p.Target == 0 {
			last.result["folder_id"] = nil
		}
		g.lastPlacement = last
	}
}

// Persist before issuing a request with side effects. A process restart
// must keep an ambiguous POST blocked until an operator reconciles it.
func (g *sliceGate) persist() error {
	if g.statePath == "" {
		return nil
	}
	data, err := json.Marshal(g.snapshot())
	if err != nil {
		return err
	}
	if err := persistSliceJournal(g.statePath, data); err != nil {
		return fmt.Errorf("save slice state: %w", err)
	}
	return nil
}

func (g *sliceGate) snapshot() sliceState {
	state := sliceState{Validation: g.validation, JobCreatedAt: g.jobCreatedAt, Active: g.active, Uncertain: g.uncertain, PendingSource: g.pendingSource, PendingFolder: g.pendingFolder, PendingName: g.pendingName}
	if p := g.placement; p != nil {
		state.Placement = &placementState{Source: p.source, SourceFolder: p.sourceFolder, Target: p.target, Started: p.started, Filename: p.filename}
	}
	if p := g.lastPlacement; p != nil {
		state.Last = &completedPlacementState{Job: p.job, Source: p.source, Target: p.target, CreatedAt: p.createdAt,
			File: p.result["file_id"].(int), Filename: p.result["filename"].(string), Moved: p.result["moved"].(bool), RequestedFilename: p.filename}
		if p.filename != "" {
			state.Last.NamingEvidence = p.result
		}
	}
	return state
}
