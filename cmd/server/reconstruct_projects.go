package main

import (
	"context"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type reconstructInput struct {
	Geometry      mergeProjectSource              `json:"geometry_source" jsonschema:"Editable 3MF that is authoritative for meshes, paint, instances, modifiers and sidecars"`
	Settings      SourceRef                       `json:"settings_source" jsonschema:"Historical G-code 3MF or print archive whose stored global settings are taken verbatim"`
	Filaments     []int                           `json:"filament_mapping,omitempty" jsonschema:"Per geometry filament position the historical filament position (0 = unused); required unless full profiles match uniquely"`
	Objects       []analysis.ObjectMapping        `json:"object_mapping,omitempty" jsonschema:"Explicit historical identify/object ID to geometry object pairs; automatic mapping requires corroborated slice_info, G-code and plate JSON evidence plus one unique selected geometry name"`
	AcceptObjects bool                            `json:"accept_untransferred_object_overrides,omitempty" jsonschema:"Acknowledge that historical object-level overrides are not transferred"`
	Plates        []analysis.MergePlateAssignment `json:"target_plates,omitempty"`
	Filename      string                          `json:"filename" jsonschema:"Distinct unsliced .3mf filename"`
	FolderID      int                             `json:"folder_id" jsonschema:"Exact managed destination version folder ID"`
	ProjectID     int                             `json:"project_id,omitempty" jsonschema:"Optional existing native project to associate with the result"`
	ArchiveIDs    []int                           `json:"link_archive_ids,omitempty" jsonschema:"Optional exact successful archive IDs to associate without copying; requires project_id"`
}

type reconstructWrite struct {
	reconstructInput
	SourceSHA []string `json:"expected_source_sha256" jsonschema:"Exactly two hashes from preview: geometry source first, settings source second"`
	ResultSHA string   `json:"expected_result_sha256" jsonschema:"Expected deterministic result SHA-256 from preview"`
}

func (in reconstructInput) asMerge() mergeProjectsInput {
	return mergeProjectsInput{Sources: []mergeProjectSource{in.Geometry, {SourceRef: in.Settings}}, Filename: in.Filename, FolderID: in.FolderID, ProjectID: in.ProjectID, ArchiveIDs: in.ArchiveIDs}
}

func planReconstruct(ctx context.Context, c *bambuddy.Client, in reconstructInput, expected []string) (map[string]any, []loadedSource, []byte, error) {
	if expected != nil && len(expected) != 2 {
		return nil, nil, nil, fmt.Errorf("exactly two source hashes are required: geometry, settings")
	}
	if in.Geometry.SourceType == in.Settings.SourceType && in.Geometry.SourceID == in.Settings.SourceID {
		return nil, nil, nil, fmt.Errorf("geometry_source and settings_source must be different sources")
	}
	refs := []SourceRef{in.Geometry.SourceRef, in.Settings}
	data := make([][]byte, 2)
	sources := make([]loadedSource, 2)
	var total int64
	for i, ref := range refs {
		d, meta, err := loadSource(ctx, c, ref)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%s source: %w", [...]string{"geometry", "settings"}[i], err)
		}
		if expected != nil && expected[i] != meta.SHA256 {
			return nil, nil, nil, fmt.Errorf("source %d SHA-256 differs from preview; preview again", i+1)
		}
		if total += int64(len(d)); total > analysis.ArchiveLimit() {
			return nil, nil, nil, fmt.Errorf("combined compressed sources exceed the 3MF archive limit")
		}
		data[i], sources[i] = d, meta
	}
	plan, result, err := analysis.ReconstructProjectWithSettings(analysis.ReconstructRequest{
		Geometry: analysis.MergeInput{Data: data[0], Selection: in.Geometry.Selection}, Settings: data[1],
		Filaments: in.Filaments, Objects: in.Objects, PlateNames: in.Plates, AcceptObject: in.AcceptObjects,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	out := map[string]any{"sources": sources, "reconstruction": plan, "requires_slicing": true, "state": "blocked"}
	if result != nil {
		out["result_sha256"], out["result_size"] = digest(result), len(result)
	}
	merge := in.asMerge()
	if err := mergeProjectDestination(ctx, c, merge, sources); err != nil {
		out["destination"] = map[string]any{"state": "blocked", "reason": err.Error()}
		return out, sources, nil, nil
	}
	out["destination"] = map[string]any{"state": "available", "folder_id": in.FolderID, "filename": in.Filename}
	if err := mergeProjectAssociations(ctx, c, merge); err != nil {
		out["association"] = map[string]any{"state": "blocked", "reason": err.Error()}
		return out, sources, nil, nil
	}
	if in.ProjectID > 0 {
		out["association"] = map[string]any{"state": "read_preconditions_passed", "project_id": in.ProjectID, "archive_ids": in.ArchiveIDs}
	}
	if result != nil {
		out["state"] = "ready"
	}
	return out, sources, result, nil
}

type compareGCodeInput struct {
	Historical SourceRef `json:"historical_source"`
	Candidate  SourceRef `json:"candidate_source"`
	HistPlate  int       `json:"historical_plate" jsonschema:"1-based plate of the historical G-code"`
	CandPlate  int       `json:"candidate_plate" jsonschema:"1-based plate of the re-sliced G-code"`
}

func plateGCode(ctx context.Context, c *bambuddy.Client, ref SourceRef, plate int) ([]byte, loadedSource, error) {
	if plate < 1 || plate > 999 {
		return nil, loadedSource{}, fmt.Errorf("plate must be between 1 and 999")
	}
	data, meta, err := loadSource(ctx, c, ref)
	if err != nil {
		return nil, meta, err
	}
	g, err := analysis.Member(data, fmt.Sprintf("Metadata/plate_%d.gcode", plate), 256<<20)
	return g, meta, err
}

func registerReconstructProjects(s *mcp.Server, c *bambuddy.Client) {
	registerProjectTool(s, "preview_reconstruct_3mf_project", "Read-only preview of reconstructing an editable Bambu Studio project from an editable geometry source and a historical G-code 3MF settings source. Settings are taken verbatim; geometry, paint and sidecars are preserved. Reports settings evidence, filament and object mappings, blockers, hashes, slice preflight and destination. Never slices or writes.", true, false, func(ctx context.Context, in reconstructInput) (any, error) {
		plan, _, _, err := planReconstruct(ctx, c, in, nil)
		return plan, err
	})
	registerProjectTool(s, "compare_sliced_gcode", "Read-only semantic comparison of the embedded plate G-code of two 3MF sources (historical vs re-slice). Classifies byte_identical, semantically_equivalent, deviating or not_fully_verifiable with documented normalisation rules.", true, false, func(ctx context.Context, in compareGCodeInput) (any, error) {
		hist, hm, err := plateGCode(ctx, c, in.Historical, in.HistPlate)
		if err != nil {
			return nil, fmt.Errorf("historical: %w", err)
		}
		cand, cm, err := plateGCode(ctx, c, in.Candidate, in.CandPlate)
		if err != nil {
			return nil, fmt.Errorf("candidate: %w", err)
		}
		return map[string]any{"historical": hm, "candidate": cm, "comparison": analysis.CompareGCode(ctx, hist, cand)}, nil
	})
	write := func(ctx context.Context, in reconstructWrite) (any, error) {
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		if len(in.SourceSHA) != 2 || in.ResultSHA == "" {
			return nil, fmt.Errorf("both source hashes and the expected result hash from preview are required")
		}
		plan, sources, result, err := planReconstruct(ctx, c, in.reconstructInput, in.SourceSHA)
		if err != nil {
			return nil, err
		}
		if result == nil {
			return plan, nil
		}
		if digest(result) != in.ResultSHA {
			return nil, fmt.Errorf("result SHA-256 differs from preview; preview again")
		}
		merge := in.asMerge()
		sourceIDs := map[int]bool{}
		for _, src := range sources {
			if src.Type == "library" {
				sourceIDs[src.ID] = true
			}
		}
		libraryWrites.Lock()
		defer libraryWrites.Unlock()
		copy, err := uploadVerifiedLocked(ctx, c, sourceIDs, in.Filename, result, &in.FolderID, func() error {
			if err := mergeProjectAssociations(ctx, c, merge); err != nil {
				return err
			}
			return verifyMergeSources(ctx, c, merge.Sources, sources)
		})
		if err != nil {
			return nil, err
		}
		fileID := copy["file_id"].(int)
		uncertain := func(err error) (any, error) {
			return nil, fmt.Errorf("reconstruction saved and verified as library file %d in folder %d, but follow-up did not complete; do not repeat the upload: %w", fileID, in.FolderID, err)
		}
		if err := verifyMergeSources(ctx, c, merge.Sources, sources); err != nil {
			return uncertain(err)
		}
		if in.ProjectID > 0 {
			if err := mergeProjectAssociationsAfterUpload(ctx, c, merge, fileID); err != nil {
				return uncertain(err)
			}
			plan["association"] = map[string]any{"state": "verified", "project_id": in.ProjectID, "archive_ids": in.ArchiveIDs}
		}
		plan["state"], plan["copy"], plan["originals"] = "verified", copy, "unchanged"
		return plan, nil
	}
	mcp.AddTool(s, &mcp.Tool{
		Name: "reconstruct_3mf_project", Annotations: &mcp.ToolAnnotations{DestructiveHint: new(bool)},
		Description: "Rebuild exactly the previewed reconstruction with geometry, settings and result SHA-256 preconditions. Create only a new library file, verify bytes, name and folder independently, prove both sources unchanged and optionally link it to an existing native project. Never slices or prints.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in reconstructWrite) (*mcp.CallToolResult, Output, error) {
		result, err := write(ctx, in)
		return nil, Output{result}, err
	})
}
