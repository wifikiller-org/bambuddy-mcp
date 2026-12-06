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
	var state sliceState
	if err = json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("decode slice state: %w", err)
	}
	if state.Active < 0 || (state.Uncertain && (state.Active != 0 || state.PendingSource < 1)) || (!state.Uncertain && (state.PendingSource != 0 || state.PendingFolder != nil)) || (state.PendingFolder != nil && *state.PendingFolder < 1) {
		return nil, fmt.Errorf("invalid slice state")
	}
	if state.PendingName != "" && (!state.Uncertain || !validLibraryName(state.PendingName, ".gcode.3mf")) {
		return nil, fmt.Errorf("invalid pending slice filename")
	}
	if state.Active > 0 {
		if _, err := time.Parse(time.RFC3339Nano, state.JobCreatedAt); err != nil {
			return nil, fmt.Errorf("persisted job creation time is invalid")
		}
	} else if state.JobCreatedAt != "" {
		return nil, fmt.Errorf("persisted job creation time has no active job")
	}
	g.validation = state.Validation
	g.active, g.uncertain, g.jobCreatedAt = state.Active, state.Uncertain, state.JobCreatedAt
	g.pendingSource, g.pendingFolder = state.PendingSource, state.PendingFolder
	g.pendingName = state.PendingName
	if p := state.Placement; p != nil {
		if state.Active < 1 || p.Source < 1 || !validJournalTarget(p.Target, p.Filename) || (p.Target == 0 && p.SourceFolder != nil) || (p.SourceFolder != nil && *p.SourceFolder < 1) {
			return nil, fmt.Errorf("invalid persisted slice placement")
		}
		g.placement = &slicePlacement{job: state.Active, source: p.Source, target: p.Target, sourceFolder: p.SourceFolder, started: p.Started, filename: p.Filename}
	}
	if p := state.Last; p != nil {
		if _, err := time.Parse(time.RFC3339Nano, p.CreatedAt); err != nil || p.Job < 1 || p.Source < 1 || !validJournalTarget(p.Target, p.RequestedFilename) || p.File < 1 || p.File == p.Source || p.Filename == "" ||
			(p.RequestedFilename != "" && (p.RequestedFilename != p.Filename || p.NamingEvidence == nil)) {
			return nil, fmt.Errorf("invalid persisted completed placement")
		}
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
	return g, nil
}

// Persist before issuing a request with side effects. A process restart
// must keep an ambiguous POST blocked until an operator reconciles it.
func (g *sliceGate) persist() error {
	if g.statePath == "" {
		return nil
	}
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
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	dir := filepath.Dir(g.statePath)
	f, err := os.CreateTemp(dir, ".slice-state-")
	if err != nil {
		return fmt.Errorf("create slice state: %w", err)
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), g.statePath)
	}
	if err != nil {
		return fmt.Errorf("save slice state: %w", err)
	}
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open slice state directory: %w", err)
	}
	defer d.Close()
	if err = d.Sync(); err != nil {
		return fmt.Errorf("sync slice state directory: %w", err)
	}
	return nil
}
