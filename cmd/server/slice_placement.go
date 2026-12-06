package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type slicePlacement struct {
	job, source, target int
	sourceFolder        *int
	started             bool
	createdAt           string
	result              map[string]any
	filename            string
}

func (p *slicePlacement) destination() *int {
	if p.target == 0 {
		return nil
	}
	return &p.target
}

func (p *slicePlacement) targetValue() any {
	if p.target == 0 {
		return nil
	}
	return p.target
}

type sliceNaming struct {
	filename, strategy string
	plate              int
}

func (n sliceNaming) resolve(source string) (string, error) {
	if n.strategy != "" && n.strategy != "plate" {
		return "", fmt.Errorf("unknown slice output naming strategy %q", n.strategy)
	}
	name := n.filename
	if name == "" && n.strategy == "plate" {
		if n.plate < 1 {
			return "", fmt.Errorf("plate output naming requires an explicit positive plate")
		}
		stem := source[:len(source)-len(librarySuffix(source))]
		name = fmt.Sprintf("%s_P%02d.gcode.3mf", stem, n.plate)
	}
	if name != "" && !validLibraryName(name, ".gcode.3mf") {
		return "", fmt.Errorf("invalid output filename; a valid .gcode.3mf basename is required")
	}
	return name, nil
}

func planSlicePlacement(ctx context.Context, c *bambuddy.Client, source int, target *int, naming sliceNaming) (*slicePlacement, error) {
	f, err := readLibraryFile(ctx, c, source)
	if err != nil {
		return nil, err
	}
	var sourceFolder *int
	if !sameFolder(f.Folder, nil) {
		sourceFolder = new(int)
		if err := json.Unmarshal(f.Folder, sourceFolder); err != nil || *sourceFolder < 1 {
			return nil, fmt.Errorf("invalid source folder readback")
		}
	}
	if err := writableTarget(ctx, c, sourceFolder); err != nil {
		return nil, err
	}
	if target == nil {
		target = sourceFolder
	}
	if err := writableTarget(ctx, c, target); err != nil {
		return nil, err
	}
	name, err := naming.resolve(f.Filename)
	if err != nil {
		return nil, err
	}
	if name != "" {
		if err := checkFilename(ctx, c, name, target, 0); err != nil {
			return nil, fmt.Errorf("slice output preflight: %w", err)
		}
	}
	p := &slicePlacement{source: source, sourceFolder: sourceFolder, filename: name}
	if target != nil {
		p.target = *target
	}
	return p, nil
}

func (g *sliceGate) status(ctx context.Context, c *bambuddy.Client, id int) (value any, resultErr error) {
	v, err := c.JSON(ctx, http.MethodGet, fmt.Sprintf("/slice-jobs/%d", id), nil)
	if err != nil {
		return nil, err
	}
	g.mu.Lock()
	plan := g.validation
	if plan != nil && plan.Job != id {
		plan = nil
	}
	defer func() {
		g.mu.Unlock()
		if resultErr == nil {
			attachSliceEvidence(ctx, c, value, plan)
		}
	}()
	if last := g.lastPlacement; last != nil && last.job == id && g.active != id {
		job, ok := v.(map[string]any)
		if !ok || job["job_id"] != float64(id) || job["source_id"] != float64(last.source) || job["status"] != "completed" || (last.createdAt != "" && job["created_at"] != last.createdAt) {
			return nil, fmt.Errorf("slice job %d identity readback failed", id)
		}
		jobResult, ok := job["result"].(map[string]any)
		fileID := last.result["file_id"].(int)
		if !ok || jobResult["library_file_id"] != float64(fileID) {
			return nil, fmt.Errorf("slice job %d result identity changed", id)
		}
		file, err := readLibraryFile(ctx, c, fileID)
		if err != nil || file.Metadata.SliceSource != last.source || file.Filename != last.result["filename"] || !sameFolder(file.Folder, last.destination()) {
			if last.filename != "" {
				job["placement"] = map[string]any{"file_id": fileID, "state": "readback_unverified", "requested_filename": last.filename,
					"requested_folder_id": last.destination(), "reason": fmt.Sprintf("completed placement no longer verified (error %v)", err)}
				return job, nil
			}
			return nil, fmt.Errorf("slice file %d placement can no longer be verified (error %v)", fileID, err)
		}
		job["target_folder_id"] = last.targetValue()
		job["placement"] = last.result
		return job, nil
	}
	if g.active == id && g.jobCreatedAt != "" {
		job, ok := v.(map[string]any)
		if !ok || job["created_at"] != g.jobCreatedAt {
			return nil, fmt.Errorf("slice job %d creation time changed; reconcile in BamBuddy", id)
		}
	}
	p := g.placement
	if p == nil || p.job != id {
		return v, nil
	}
	job, ok := v.(map[string]any)
	if !ok || job["job_id"] != float64(id) || job["source_id"] != float64(p.source) || job["kind"] != "library_file" {
		return nil, fmt.Errorf("slice job %d identity readback failed; inspect BamBuddy", id)
	}
	job["target_folder_id"] = p.targetValue()
	if p.filename != "" {
		job["requested_filename"] = p.filename
	}
	switch job["status"] {
	case "queued", "running":
		return job, nil
	case "failed":
		if err := g.finishPlacement(p, false); err != nil {
			return nil, err
		}
		return job, nil
	case "completed":
		result, err := g.placeSliceResult(ctx, c, p, job["result"])
		if err != nil {
			if p.filename != "" {
				if result == nil {
					result = map[string]any{"state": "unverified", "requested_filename": p.filename, "requested_folder_id": p.destination()}
				}
				result["reason"] = err.Error()
				job["placement"] = result
				return job, nil
			}
			return nil, err
		}
		p.result = result
		if err := g.finishPlacement(p, true); err != nil {
			if p.filename != "" {
				job["placement"] = result
				job["placement_journal_error"] = err.Error()
				return job, nil
			}
			return nil, err
		}
		job["placement"] = p.result
		return job, nil
	default:
		return nil, fmt.Errorf("unexpected status for slice job %d", id)
	}
}

func (g *sliceGate) finishPlacement(p *slicePlacement, completed bool) error {
	previousTime := g.jobCreatedAt
	p.createdAt = previousTime
	previousLast := g.lastPlacement
	if completed {
		g.lastPlacement = p
	}
	g.active, g.placement, g.jobCreatedAt = 0, nil, ""
	if err := g.persist(); err != nil {
		g.active, g.placement, g.jobCreatedAt = p.job, p, previousTime
		g.lastPlacement = previousLast
		return fmt.Errorf("slice job %d terminal state could not be persisted: %w", p.job, err)
	}
	return nil
}

func (g *sliceGate) placeSliceResult(ctx context.Context, c *bambuddy.Client, p *slicePlacement, raw any) (map[string]any, error) {
	result, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("slice job %d returned no result; inspect BamBuddy", p.job)
	}
	n, ok := result["library_file_id"].(float64)
	if !ok || n < 1 || n > 2147483647 || n != float64(int(n)) || int(n) == p.source {
		return nil, fmt.Errorf("slice job %d returned no distinct library file ID; inspect BamBuddy", p.job)
	}
	id := int(n)
	libraryWrites.Lock()
	defer libraryWrites.Unlock()
	f, err := readLibraryFile(ctx, c, id)
	if p.filename != "" {
		evidence := map[string]any{"file_id": id, "requested_filename": p.filename, "requested_folder_id": p.destination(), "state": "unverified", "verified": false}
		if err != nil || f.Metadata.SliceSource != p.source {
			return evidence, fmt.Errorf("cannot verify job %d result %d source identity (error %v)", p.job, id, err)
		}
		evidence["actual_filename"], evidence["actual_folder_id"] = f.Filename, f.Folder
		evidence["original_filename"], evidence["original_folder_id"] = result["name"], p.sourceFolder
		if p.result != nil && f.Filename == p.filename && sameFolder(f.Folder, p.destination()) {
			return p.result, nil
		}
		if p.started {
			evidence["state"] = "readback_unverified"
			return evidence, fmt.Errorf("named placement write may already have been attempted; reconcile job %d in BamBuddy before taking further action", p.job)
		}
		if !sameFolder(f.Folder, p.sourceFolder) || result["name"] != f.Filename || librarySuffix(f.Filename) != ".gcode.3mf" {
			return evidence, fmt.Errorf("cannot verify original name and source folder for job %d result %d", p.job, id)
		}
		updated, err := updateLibraryFilename(ctx, c, FileRename{ID: id, ExpectedFilename: f.Filename, NewFilename: p.filename}, p.destination(), func() error {
			p.started = true
			if err := g.persist(); err != nil {
				p.started = false
				return err
			}
			return nil
		})
		if err != nil {
			return evidence, err
		}
		if updated["verified"] != true {
			reason, _ := updated["reason"].(string)
			return updated, fmt.Errorf("named placement not verified: %s", reason)
		}
		return updated, nil
	}
	if err != nil || f.Metadata.SliceSource != p.source || (!sameFolder(f.Folder, p.sourceFolder) && !sameFolder(f.Folder, &p.target)) ||
		!strings.HasSuffix(strings.ToLower(f.Filename), ".gcode.3mf") || result["name"] != f.Filename {
		return nil, fmt.Errorf("slice job %d result file %d could not be verified in its source folder; inspect before moving (error %v)", p.job, id, err)
	}
	if p.started && !sameFolder(f.Folder, &p.target) {
		return nil, fmt.Errorf("slice job %d result %d has uncertain placement; inspect BamBuddy before retrying a move", p.job, id)
	}
	placed, err := moveVerifiedWithPreflight(ctx, c, f, p.target, func() error {
		p.started = true
		if err := g.persist(); err != nil {
			p.started = false
			return err
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("slice job %d produced file %d; destination placement failed: %w", p.job, id, err)
	}
	return placed, nil
}
