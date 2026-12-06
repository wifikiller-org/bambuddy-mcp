package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

const emptyDeleteReason = "BamBuddy has no verified atomic empty-only delete; the known native endpoint deletes recursively and permanently"

type FolderDelete struct {
	ID               int    `json:"id" jsonschema:"Exact positive folder ID"`
	ExpectedName     string `json:"expected_name"`
	ExpectedParentID *int   `json:"expected_parent_id,omitempty" jsonschema:"Exact parent folder ID; zero means library root"`
	DryRun           bool   `json:"dry_run,omitempty"`
}

type FolderRename struct {
	ID           int    `json:"id"`
	ExpectedName string `json:"expected_name"`
	NewName      string `json:"new_name"`
	DryRun       bool   `json:"dry_run,omitempty"`
}

type FolderCleanup struct {
	RootFolderID int  `json:"root_folder_id" jsonschema:"Exact positive ID of the protected root of the preview"`
	Recursive    bool `json:"recursive,omitempty"`
}

type folderEntry struct {
	libraryFolder
	path []string
}

func readFolderIndex(ctx context.Context, c *bambuddy.Client) (map[int]folderEntry, error) {
	var tree []libraryFolder
	if err := c.DecodeJSON(ctx, http.MethodGet, "/library/folders", nil, &tree); err != nil {
		return nil, err
	}
	out := map[int]folderEntry{}
	var walk func([]libraryFolder, *int, []string) error
	walk = func(rows []libraryFolder, parent *int, path []string) error {
		for _, f := range rows {
			if len(path) > 128 || len(out) >= 10000 || f.ID < 1 || f.Name == "" || out[f.ID].ID != 0 || !sameFolder(f.Parent, parent) {
				return fmt.Errorf("ambiguous or invalid folder tree at ID %d", f.ID)
			}
			p := append(append([]string(nil), path...), f.Name)
			out[f.ID] = folderEntry{f, p}
			if err := walk(f.Children, &f.ID, p); err != nil {
				return err
			}
		}
		return nil
	}
	if tree == nil {
		return nil, fmt.Errorf("missing folder tree")
	}
	return out, walk(tree, nil, nil)
}

func folderPermission(flag *bool) string {
	if flag != nil && !*flag {
		return "permission_denied"
	}
	return "unverified"
}

func folderCleanupEvidence(f folderEntry) map[string]any {
	reasons := []string{emptyDeleteReason}
	if f.External == nil || *f.External {
		reasons = append(reasons, "not verified as managed storage")
	}
	if f.Project != nil || f.Archive != nil {
		reasons = append(reasons, "visible project or archive link")
	}
	if f.CanDelete != nil && !*f.CanDelete {
		reasons = append(reasons, "backend reports a delete blocker")
	}
	state := "unverified"
	if f.FileCount != nil && *f.FileCount >= 0 {
		switch {
		case *f.FileCount > 0:
			state = "has_visible_files"
		case len(f.Children) > 0:
			state = "has_visible_children"
		default:
			state = "visibly_empty"
		}
	}
	return map[string]any{"id": f.ID, "name": f.Name, "path": strings.Join(f.path, "/"), "parent_id": f.Parent,
		"visible_files": f.FileCount, "visible_children": len(f.Children), "project_id": f.Project, "archive_id": f.Archive,
		"permission": folderPermission(f.CanDelete), "occupancy": state, "deletable": false, "reasons": reasons}
}

func deleteEmptyFolder(ctx context.Context, c *bambuddy.Client, in FolderDelete) (any, error) {
	if in.ID < 1 || in.ExpectedName == "" || (in.ExpectedParentID != nil && *in.ExpectedParentID < 0) {
		return nil, fmt.Errorf("positive folder ID, expected name and valid optional parent required")
	}
	tree, err := readFolderIndex(ctx, c)
	if err != nil {
		return map[string]any{"state": mutationState(err), "reason": err.Error(), "deleted": false}, nil
	}
	f, ok := tree[in.ID]
	if !ok {
		return map[string]any{"state": "not_visible", "reason": "folder is absent from the visible tree; absence is not verified", "deleted": false}, nil
	}
	out := folderCleanupEvidence(f)
	out["state"], out["dry_run"], out["deleted"] = "unsupported", in.DryRun, false
	parent := in.ExpectedParentID
	if parent != nil && *parent == 0 {
		parent = nil
	}
	switch {
	case f.Name != in.ExpectedName || (in.ExpectedParentID != nil && !sameFolder(f.Parent, parent)):
		out["state"] = "precondition_failed"
	case f.External == nil || *f.External || f.Project != nil || f.Archive != nil:
		out["state"] = "not_deletable"
	case (f.FileCount != nil && *f.FileCount > 0) || len(f.Children) > 0:
		out["state"] = "not_empty"
	case f.CanDelete != nil && !*f.CanDelete:
		out["state"] = "not_deletable"
	}
	return out, nil
}

func previewFolderCleanup(ctx context.Context, c *bambuddy.Client, in FolderCleanup) (any, error) {
	if in.RootFolderID < 1 {
		return nil, fmt.Errorf("positive preview root ID required")
	}
	tree, err := readFolderIndex(ctx, c)
	if err != nil {
		return nil, err
	}
	root, ok := tree[in.RootFolderID]
	if !ok {
		return nil, fmt.Errorf("preview root %d is not visible", in.RootFolderID)
	}
	rows := []map[string]any{}
	var add func(libraryFolder, bool) bool
	add = func(f libraryFolder, include bool) bool {
		empty := f.FileCount != nil && *f.FileCount == 0 && f.External != nil && !*f.External && f.Project == nil && f.Archive == nil
		i := len(rows)
		if include {
			rows = append(rows, folderCleanupEvidence(tree[f.ID]))
		}
		for _, child := range f.Children {
			empty = add(child, include && in.Recursive) && empty
		}
		if include {
			rows[i]["could_be_visibly_empty_after_children_removed"] = empty && len(f.Children) > 0
		}
		return empty
	}
	for _, child := range root.Children {
		add(child, true)
	}
	return map[string]any{"root_folder_id": root.ID, "folders": rows, "state": "available", "visibility": "visible active objects and links only; not proof of emptiness or deletion permission"}, nil
}

func visibleFolderFiles(ctx context.Context, c *bambuddy.Client, id int) (map[int]libraryFile, error) {
	var rows []libraryFile
	path := fmt.Sprintf("/library/files?folder_id=%d&include_root=false&recursive=true", id)
	if err := c.DecodeJSON(ctx, http.MethodGet, path, nil, &rows); err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, fmt.Errorf("missing folder file listing")
	}
	files := make(map[int]libraryFile, len(rows))
	for _, f := range rows {
		var folder int
		if f.ID < 1 || f.Filename == "" || json.Unmarshal(f.Folder, &folder) != nil || folder < 1 || files[f.ID].ID != 0 {
			return nil, fmt.Errorf("invalid recursive file listing")
		}
		files[f.ID] = f
	}
	return files, nil
}

func renameFolder(ctx context.Context, c *bambuddy.Client, in FolderRename) (any, error) {
	if in.ID < 1 || !validLibraryComponent(in.NewName) || in.ExpectedName == "" {
		return nil, fmt.Errorf("positive folder ID, expected name and valid new name required")
	}
	libraryWrites.Lock()
	defer libraryWrites.Unlock()
	tree, err := readFolderIndex(ctx, c)
	if err != nil {
		return nil, err
	}
	f, ok := tree[in.ID]
	if !ok || (f.Name != in.ExpectedName && f.Name != in.NewName) {
		return nil, fmt.Errorf("folder not visible or expected name does not match")
	}
	out := map[string]any{"folder_id": in.ID, "parent_id": f.Parent, "original_name": f.Name, "requested_name": in.NewName,
		"dry_run": in.DryRun, "permission": folderPermission(f.CanRename), "verified": false}
	check := func(tree map[int]folderEntry) error {
		for id, sibling := range tree {
			if id != f.ID && string(sibling.Parent) == string(f.Parent) && strings.EqualFold(sibling.Name, in.NewName) {
				return fmt.Errorf("visible sibling name collision with folder %d", id)
			}
		}
		return nil
	}
	if f.External == nil || *f.External || f.CanRename == nil || !*f.CanRename {
		out["state"], out["reason"] = "not_renamable", "managed storage and folder rename access not confirmed"
		return out, nil
	}
	if err := check(tree); err != nil {
		out["state"], out["reason"] = "name_conflict", err.Error()
		return out, nil
	}
	if f.Name == in.NewName {
		out["state"], out["verified"] = "already_applied", true
		return out, nil
	}
	if in.DryRun {
		out["state"] = "validated"
		return out, nil
	}
	files, err := visibleFolderFiles(ctx, c, in.ID)
	if err != nil {
		return nil, err
	}
	var ignored json.RawMessage
	if err := c.DecodeJSON(ctx, http.MethodPut, fmt.Sprintf("/library/folders/%d", in.ID), map[string]string{"name": in.NewName}, &ignored); err != nil {
		out["state"], out["reason"] = mutationState(err), "folder update not verified; inspect before retrying: "+err.Error()
		return out, nil
	}
	after, err := readFolderIndex(ctx, c)
	afterFiles, fileErr := visibleFolderFiles(ctx, c, in.ID)
	expected := f.libraryFolder
	expected.Name = in.NewName
	if err != nil || fileErr != nil || !reflect.DeepEqual(files, afterFiles) || !reflect.DeepEqual(after[in.ID].libraryFolder, expected) || check(after) != nil {
		out["state"], out["reason"] = "readback_unverified", "folder or visible subtree readback did not match; inspect before retrying"
		return out, nil
	}
	out["state"], out["verified"], out["permission"] = "updated", true, "available"
	return out, nil
}

func registerFolderManagement(s *mcp.Server, c *bambuddy.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "delete_folder", Description: "Check the exact folder, expected name, optional parent and visible blockers. Returns unsupported for otherwise eligible folders; never invokes recursive native deletion."}, func(ctx context.Context, _ *mcp.CallToolRequest, in FolderDelete) (*mcp.CallToolResult, Output, error) {
		v, err := deleteEmptyFolder(ctx, c, in)
		return nil, Output{v}, err
	})
	mcp.AddTool(s, &mcp.Tool{Name: "preview_empty_folder_cleanup", Description: "List visible occupancy and blockers in an exact folder subtree. This does not prove emptiness and never deletes.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, _ *mcp.CallToolRequest, in FolderCleanup) (*mcp.CallToolResult, Output, error) {
		v, err := previewFolderCleanup(ctx, c, in)
		return nil, Output{v}, err
	})
	mcp.AddTool(s, &mcp.Tool{Name: "rename_folder", Description: "Rename an exact managed folder without moving it or changing links. Checks visible sibling conflicts and verifies the visible subtree."}, func(ctx context.Context, _ *mcp.CallToolRequest, in FolderRename) (*mcp.CallToolResult, Output, error) {
		v, err := renameFolder(ctx, c, in)
		return nil, Output{v}, err
	})
}
