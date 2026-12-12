package main

import (
	"context"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type mergeProjectSource struct {
	SourceRef
	Selection analysis.MergeSelection `json:"selection,omitempty"`
}

type mergeProjectsInput struct {
	Sources     []mergeProjectSource              `json:"sources" jsonschema:"Ordered list of 2 to 8 explicit 3MF sources"`
	Plates      []analysis.MergePlateAssignment   `json:"target_plates,omitempty"`
	Resolutions []analysis.MergeSettingResolution `json:"process_resolutions,omitempty"`
	Filename    string                            `json:"filename" jsonschema:"Distinct unsliced .3mf filename"`
	FolderID    int                               `json:"folder_id" jsonschema:"Exact managed destination version folder ID"`
	ProjectID   int                               `json:"project_id,omitempty" jsonschema:"Optional existing native project to associate with the result"`
	ArchiveIDs  []int                             `json:"link_archive_ids,omitempty" jsonschema:"Optional exact successfully completed archive IDs to associate without copying; requires project_id"`
}

type mergeProjectsWrite struct {
	mergeProjectsInput
	SourceSHA []string `json:"expected_source_sha256" jsonschema:"One SHA-256 per source in request order from preview"`
	ResultSHA string   `json:"expected_result_sha256" jsonschema:"Expected deterministic result SHA-256 from preview"`
}

func mergeProjectDestination(ctx context.Context, c *bambuddy.Client, in mergeProjectsInput, sources []loadedSource) error {
	if in.FolderID < 1 || in.Filename == "" {
		return fmt.Errorf("filename and a positive destination folder_id are required")
	}
	for _, source := range sources {
		if err := validCopyName(source.Filename, in.Filename); err != nil {
			return fmt.Errorf("source %s %d: %w", source.Type, source.ID, err)
		}
	}
	if err := writableTarget(ctx, c, &in.FolderID); err != nil {
		return err
	}
	return checkFilename(ctx, c, in.Filename, &in.FolderID, 0)
}

func mergeProjectAssociations(ctx context.Context, c *bambuddy.Client, in mergeProjectsInput) error {
	if in.ProjectID == 0 && len(in.ArchiveIDs) == 0 {
		return nil
	}
	if in.ProjectID < 1 || len(in.ArchiveIDs) > 16 {
		return fmt.Errorf("linking requires a positive project_id and at most 16 archives")
	}
	if _, err := projectGet(ctx, c, in.ProjectID); err != nil {
		return err
	}
	folder, err := readFolder(ctx, c, in.FolderID)
	if err != nil {
		return err
	}
	if folder.Project != nil && *folder.Project != in.ProjectID {
		return fmt.Errorf("destination folder belongs to a different native project")
	}
	seen := map[int]bool{}
	for _, id := range in.ArchiveIDs {
		if id < 1 || seen[id] {
			return fmt.Errorf("invalid or duplicate archive ID %d", id)
		}
		seen[id] = true
		row, err := projectRead(ctx, c, archivePath(id), id)
		if err != nil {
			return err
		}
		projectID, err := projectNullableID(row, "project_id")
		if err != nil || projectID != 0 && projectID != in.ProjectID {
			return fmt.Errorf("archive %d has an unresolved association or belongs to a different project", id)
		}
		if projectValue[string](row, "status") != "completed" && projectValue[int](row, "successful_run_count") == 0 {
			return fmt.Errorf("archive %d has no recorded successful print", id)
		}
	}
	return nil
}

func planMergeProjects(ctx context.Context, c *bambuddy.Client, in mergeProjectsInput, expected []string) (map[string]any, []loadedSource, []byte, error) {
	if len(in.Sources) < 2 || len(in.Sources) > analysis.MaxMergeSources || expected != nil && len(expected) != len(in.Sources) {
		return nil, nil, nil, fmt.Errorf("provide 2–%d sources and, for a write, one preview hash per source", analysis.MaxMergeSources)
	}
	inputs := make([]analysis.MergeInput, len(in.Sources))
	sources := make([]loadedSource, len(in.Sources))
	var total int64
	for i, source := range in.Sources {
		data, meta, err := loadSource(ctx, c, source.SourceRef)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("source %d: %w", i+1, err)
		}
		if expected != nil && expected[i] != meta.SHA256 {
			return nil, nil, nil, fmt.Errorf("source %d SHA-256 differs from preview; preview again", i+1)
		}
		total += int64(len(data))
		if total > analysis.ArchiveLimit() {
			return nil, nil, nil, fmt.Errorf("combined compressed sources exceed the 3MF archive limit")
		}
		inputs[i], sources[i] = analysis.MergeInput{Data: data, Selection: source.Selection}, meta
	}
	plan, result, err := analysis.BuildMergedProject(inputs, in.Plates, in.Resolutions)
	if err != nil {
		return nil, nil, nil, err
	}
	out := map[string]any{"sources": sources, "merge": plan, "requires_slicing": true, "state": "blocked"}
	if result != nil {
		out["result_sha256"], out["result_size"] = digest(result), len(result)
	}
	if err := mergeProjectDestination(ctx, c, in, sources); err != nil {
		out["destination"] = map[string]any{"state": "blocked", "reason": err.Error()}
		return out, sources, nil, nil
	}
	out["destination"] = map[string]any{"state": "available", "folder_id": in.FolderID, "filename": in.Filename}
	if err := mergeProjectAssociations(ctx, c, in); err != nil {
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

func verifyMergeSources(ctx context.Context, c *bambuddy.Client, refs []mergeProjectSource, original []loadedSource) error {
	for i, source := range refs {
		_, current, err := loadSource(ctx, c, source.SourceRef)
		if err != nil {
			return fmt.Errorf("source %d readback failed: %w", i+1, err)
		}
		if current.SHA256 != original[i].SHA256 || current.Filename != original[i].Filename {
			return fmt.Errorf("source %d changed since planning; preview again", i+1)
		}
	}
	return nil
}

func mergeProjectAssociationsAfterUpload(ctx context.Context, c *bambuddy.Client, in mergeProjectsInput, fileID int) error {
	if err := mergeProjectAssociations(ctx, c, in); err != nil {
		return err
	}
	folder, err := readFolder(ctx, c, in.FolderID)
	if err != nil {
		return err
	}
	link := func(id int, path string) error {
		row, err := projectRead(ctx, c, path, id)
		if err != nil {
			return err
		}
		current, err := projectNullableID(row, "project_id")
		if err != nil || current != 0 && current != in.ProjectID {
			return fmt.Errorf("%s has a conflicting or unresolved project association: %v", path, err)
		}
		if current == in.ProjectID {
			return nil
		}
		result, err := projectAssociation(ctx, c, in.ProjectID, id, path, "add")
		if err != nil {
			return err
		}
		if evidence, ok := result.(map[string]any); !ok || evidence["state"] != "verified" {
			return fmt.Errorf("%s association unconfirmed: %v", path, result)
		}
		return nil
	}
	if folder.Project == nil || *folder.Project != in.ProjectID {
		if err := link(fileID, libraryProjectPath("files", fileID)); err != nil {
			return err
		}
	}
	if _, err := projectFileRead(ctx, c, projectFile{projectID: projectID{ProjectID: in.ProjectID}, FileID: fileID}); err != nil {
		return err
	}
	for _, id := range in.ArchiveIDs {
		if err := link(id, archivePath(id)); err != nil {
			return err
		}
	}
	return nil
}

func registerMergeProjects(s *mcp.Server, c *bambuddy.Client) {
	registerProjectTool(s, "preview_merge_3mf_projects", "Read-only preview of a Bambu Studio 3MF merge from explicitly selected library and archive sources. Preserves separate plates by default, reports compatibility, mappings, hashes, geometry and destination. Never slices or writes.", true, false, func(ctx context.Context, in mergeProjectsInput) (any, error) {
		plan, _, _, err := planMergeProjects(ctx, c, in, nil)
		return plan, err
	})
	write := func(ctx context.Context, in mergeProjectsWrite) (any, error) {
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		if len(in.SourceSHA) == 0 || in.ResultSHA == "" {
			return nil, fmt.Errorf("the ordered source hashes and expected result hash from preview are required")
		}
		plan, sources, result, err := planMergeProjects(ctx, c, in.mergeProjectsInput, in.SourceSHA)
		if err != nil {
			return nil, err
		}
		if result == nil {
			return plan, nil
		}
		if digest(result) != in.ResultSHA {
			return nil, fmt.Errorf("result SHA-256 differs from preview; preview again")
		}
		sourceIDs := map[int]bool{}
		for _, src := range sources {
			if src.Type == "library" {
				sourceIDs[src.ID] = true
			}
		}
		libraryWrites.Lock()
		defer libraryWrites.Unlock()
		copy, err := uploadVerifiedLocked(ctx, c, sourceIDs, in.Filename, result, &in.FolderID, func() error {
			if err := mergeProjectAssociations(ctx, c, in.mergeProjectsInput); err != nil {
				return err
			}
			return verifyMergeSources(ctx, c, in.Sources, sources)
		})
		if err != nil {
			return nil, err
		}
		fileID := copy["file_id"].(int)
		uncertain := func(err error) (any, error) {
			return nil, fmt.Errorf("merge saved and verified as library file %d in folder %d, but follow-up did not complete; do not repeat the upload: %w", fileID, in.FolderID, err)
		}
		if err := verifyMergeSources(ctx, c, in.Sources, sources); err != nil {
			return uncertain(err)
		}
		if in.ProjectID > 0 {
			if err := mergeProjectAssociationsAfterUpload(ctx, c, in.mergeProjectsInput, fileID); err != nil {
				return uncertain(err)
			}
			plan["association"] = map[string]any{"state": "verified", "project_id": in.ProjectID, "archive_ids": in.ArchiveIDs}
		}
		plan["state"], plan["copy"], plan["originals"] = "verified", copy, "unchanged"
		return plan, nil
	}
	mcp.AddTool(s, &mcp.Tool{
		Name: "merge_3mf_projects", Annotations: &mcp.ToolAnnotations{DestructiveHint: new(bool)},
		Description: "Rebuild exactly the previewed Bambu Studio merge with ordered source and result SHA-256 preconditions. Create only a new library file, verify bytes, name and folder independently and optionally link it and successful archives to an existing native project. Never slices or prints.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mergeProjectsWrite) (*mcp.CallToolResult, Output, error) {
		result, err := write(ctx, in)
		return nil, Output{result}, err
	})
}
