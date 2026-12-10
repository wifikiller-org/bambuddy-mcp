package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type EditableProjectInput struct {
	SourceRef
	Selection       *analysis.ProjectSelection    `json:"selection,omitempty" jsonschema:"Optional exact instances or plates to keep, with layout and centering options; IDs are those of this source file"`
	Changes         map[string]any                `json:"changes,omitempty" jsonschema:"Optional allowlisted global process settings, as in preview_3mf_changes"`
	FilamentChanges []analysis.FilamentChange     `json:"filament_changes,omitempty" jsonschema:"Optional project-specific filament settings per filament position"`
	ModelChanges    []analysis.ModelSettingChange `json:"model_changes,omitempty" jsonschema:"Explicit object/part/plate setting changes or removals by exact source IDs; never remove overrides automatically"`
	Filename        string                        `json:"filename,omitempty" jsonschema:"Distinct unsliced .3mf filename; checked against the destination folder in preview"`
	FolderID        int                           `json:"folder_id,omitempty" jsonschema:"Exact destination version folder ID"`
}

type EditableProjectWrite struct {
	EditableProjectInput
	SourceSHA string `json:"expected_source_sha256" jsonschema:"Source SHA-256 returned by preview_editable_project"`
	ResultSHA string `json:"expected_result_sha256,omitempty" jsonschema:"Optional result SHA-256 from the preview; the write stops if the rebuilt project differs"`
}

// settingsDifferences lists keys whose embedded values differ.
func settingsDifferences(a, b map[string]json.RawMessage) []string {
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	var out []string
	for k := range keys {
		var x, y any
		json.Unmarshal(a[k], &x)
		json.Unmarshal(b[k], &y)
		if (a[k] == nil) != (b[k] == nil) || fmt.Sprint(x) != fmt.Sprint(y) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func remapSelectedPlateChanges(changes []analysis.ModelSettingChange, selection *analysis.SelectionResult) ([]analysis.ModelSettingChange, error) {
	if len(changes) == 0 || selection.Layout != "single_plate" {
		return changes, nil // keep_plates retains plate metadata and IDs, even on empty plates.
	}
	sourcePlates := map[string]string{}
	for _, kept := range selection.Kept {
		sourcePlates[strconv.Itoa(kept.SourcePlate)] = strconv.Itoa(kept.ResultPlate)
	}
	result := slices.Clone(changes)
	for i := range result {
		target := &result[i].Target
		if target.PlateID == "" {
			continue
		}
		plate, ok := sourcePlates[target.PlateID]
		if !ok {
			return nil, fmt.Errorf("model_changes source plate %q is not retained by single_plate selection", target.PlateID)
		}
		if len(sourcePlates) != 1 {
			return nil, fmt.Errorf("model_changes source plate %q cannot be edited when multiple source plates are merged into one", target.PlateID)
		}
		target.PlateID = plate
	}
	return result, nil
}

func buildEditableProject(data []byte, in EditableProjectInput) (map[string]any, []byte, error) {
	reconstruction, current, err := analysis.ReconstructProject(data)
	if err != nil {
		return nil, nil, err
	}
	plan := map[string]any{"source_sha256": digest(data), "reconstruction": reconstruction, "configuration_scope": "global_project_process; filament_changes per project position; model_changes at explicit exact targets", "validation": "passed"}
	if in.Selection != nil {
		if in.Selection.Empty() {
			return nil, nil, fmt.Errorf("selection is empty; omit it to keep every object")
		}
		p, err := analysis.OpenProjectArchive(current)
		if err != nil {
			return nil, nil, err
		}
		selection, selected, err := analysis.SelectProjectInstances(current, p, *in.Selection)
		if err != nil {
			return nil, nil, err
		}
		in.ModelChanges, err = remapSelectedPlateChanges(in.ModelChanges, selection)
		if err != nil {
			return nil, nil, err
		}
		plan["selection"], current = selection, selected
	}
	if len(in.Changes)+len(in.FilamentChanges)+len(in.ModelChanges) > 0 {
		settings, edited, err := prepareSettingsChanges(current, in.Changes, in.FilamentChanges, false, in.ModelChanges)
		if err != nil {
			return nil, nil, err
		}
		plan["settings"] = settings
		if edited != nil {
			current = edited
		}
	}
	result, err := analysis.OpenProjectArchive(current)
	if err == nil {
		err = result.Verify()
	}
	if err != nil || result.Sliced {
		return nil, nil, fmt.Errorf("result project could not be verified (sliced=%v): %v", result != nil && result.Sliced, err)
	}
	source, _ := analysis.OpenSourceArchive(data)
	before, err := analysis.ReadProjectConfig(source)
	if err != nil {
		return nil, nil, err
	}
	after, err := analysis.ReadProjectConfig(result)
	if err != nil {
		return nil, nil, err
	}
	changed := settingsDifferences(before, after)
	plan["settings_comparison"] = map[string]any{"source_keys": len(before), "result_keys": len(after), "changed_keys": changed,
		"unchanged_keys": len(before) - len(changed)}
	if _, err := analysis.PrepareSlice(current, 0); err != nil {
		plan["slice_preflight"] = map[string]any{"state": "failed", "reason": err.Error()}
	} else {
		plan["slice_preflight"] = map[string]any{"state": "passed", "scope": "package, plate assignments, coordinates and Bambu project marker; the slicer itself has not run"}
	}
	paint, _ := analysis.Paint(current)
	plan["painting"] = paint
	plan["result_sha256"], plan["result_size"], plan["requires_slicing"] = digest(current), len(current), true
	return plan, current, nil
}

func checkDestination(ctx context.Context, c *bambuddy.Client, in EditableProjectInput, sourceName string) map[string]any {
	if in.FolderID < 1 || in.Filename == "" {
		return map[string]any{"state": "not_checked", "reason": "supply filename and folder_id to check the destination"}
	}
	if err := validCopyName(sourceName, in.Filename); err != nil {
		return map[string]any{"state": "invalid", "reason": err.Error()}
	}
	folder := in.FolderID
	if err := writableTarget(ctx, c, &folder); err != nil {
		return map[string]any{"state": "invalid", "reason": err.Error()}
	}
	if err := checkFilename(ctx, c, in.Filename, &folder, 0); err != nil {
		return map[string]any{"state": "collision", "reason": err.Error()}
	}
	return map[string]any{"state": "available", "folder_id": folder, "filename": in.Filename}
}

func registerEditableProjects(s *mcp.Server, c *bambuddy.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "preview_editable_project", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}, Description: "Read-only preview that rebuilds a re-sliceable project from a sliced library 3MF, a 3MF with embedded G-code, a print archive or an editable library 3MF (explicit source_type). Removes only G-code, its checksums, the slice report and their references; keeps meshes, IDs, transforms, plates, settings, modifiers and painting. Optionally keeps only selected objects/instances or plates, can centre them on one plate, and applies process or filament changes. Returns source and result SHA-256 and slice preflight."}, func(ctx context.Context, _ *mcp.CallToolRequest, in EditableProjectInput) (*mcp.CallToolResult, Output, error) {
		data, meta, err := loadSource(ctx, c, in.SourceRef)
		if err != nil {
			return nil, Output{}, err
		}
		plan, _, err := buildEditableProject(data, in)
		if err != nil {
			return nil, Output{}, err
		}
		plan["source"] = meta
		plan["destination"] = checkDestination(ctx, c, in, meta.Filename)
		return nil, Output{plan}, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "create_editable_project", Annotations: &mcp.ToolAnnotations{DestructiveHint: new(bool)}, Description: "Save the previewed editable project as a new unsliced .3mf in an exact version folder. Requires the preview's source SHA-256, a distinct filename and no collision. Verifies stored bytes, folder and filename by readback and confirms the source is unchanged. Never overwrites, never slices or prints."}, func(ctx context.Context, _ *mcp.CallToolRequest, in EditableProjectWrite) (*mcp.CallToolResult, Output, error) {
		if in.FolderID < 1 || in.Filename == "" || in.SourceSHA == "" {
			return nil, Output{}, fmt.Errorf("filename, folder_id and expected_source_sha256 are required")
		}
		data, meta, err := loadSource(ctx, c, in.SourceRef)
		if err != nil {
			return nil, Output{}, err
		}
		if digest(data) != in.SourceSHA {
			return nil, Output{}, fmt.Errorf("source hash differs; preview again")
		}
		plan, edited, err := buildEditableProject(data, in.EditableProjectInput)
		if err != nil {
			return nil, Output{}, err
		}
		if in.ResultSHA != "" && in.ResultSHA != plan["result_sha256"] {
			return nil, Output{}, fmt.Errorf("rebuilt project differs from the preview; preview again")
		}
		if state, _ := plan["slice_preflight"].(map[string]any); state["state"] != "passed" {
			return nil, Output{}, fmt.Errorf("result would not pass slice preflight: %v", state["reason"])
		}
		uploadSource := 0
		if in.SourceType == "library" {
			uploadSource = in.SourceID
		}
		folder := in.FolderID
		copyResult, err := saveProjectCopy(ctx, c, uploadSource, meta.Filename, in.Filename, edited, &folder)
		if err != nil {
			return nil, Output{}, err
		}
		copyResult["source"] = meta
		after, _, err := loadSource(ctx, c, in.SourceRef)
		switch {
		case err != nil:
			return nil, Output{}, fmt.Errorf("copy saved as library file %v in folder %d, but the unchanged-source readback failed (%v); do not repeat the upload and verify %s %d before slicing",
				copyResult["file_id"], folder, err, in.SourceType, in.SourceID)
		case !bytes.Equal(after, data):
			return nil, Output{}, fmt.Errorf("copy saved as library file %v in folder %d, but %s %d changed during the write (SHA-256 now %s); do not repeat the upload and review the source before slicing",
				copyResult["file_id"], folder, in.SourceType, in.SourceID, digest(after))
		}
		original := map[string]any{"state": "unchanged", "sha256": digest(after)}
		return nil, Output{map[string]any{"copy": copyResult, "plan": plan, "original": original}}, nil
	})
}
