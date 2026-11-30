package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type projectRelatedList struct {
	projectID
	projectPage
}
type projectFileList struct {
	projectRelatedList
	Scope string `json:"scope,omitempty" jsonschema:"folder (default) or direct. Direct offset pages through visible library candidates and can yield an empty page with a next_offset."`
}

type projectFolder struct {
	projectID
	FolderID int `json:"folder_id"`
}
type projectFile struct {
	projectID
	FileID int `json:"file_id"`
}
type projectPrint struct {
	projectID
	ArchiveID int `json:"archive_id" jsonschema:"Exact existing print archive ID"`
}
type projectFileUpdate struct {
	projectFile
	Filename    *string `json:"filename,omitempty"`
	Notes       *string `json:"notes,omitempty" jsonschema:"Empty string clears notes"`
	ExternalURL *string `json:"external_url,omitempty" jsonschema:"HTTP or HTTPS link; empty string clears it"`
}

func relatedList(ctx context.Context, c *bambuddy.Client, in projectRelatedList, path string, serverPaged bool) (any, error) {
	limit, offset, err := in.bounds()
	if err != nil {
		return nil, err
	}
	if in.ProjectID < 1 {
		return nil, fmt.Errorf("project_id must be positive")
	}
	if serverPaged {
		path += fmt.Sprintf("?limit=%d&offset=%d", limit+1, offset)
	}
	rows, err := projectRows(ctx, c, path)
	if err != nil {
		return nil, err
	}
	return projectResults(rows, limit, offset, serverPaged), nil
}

func libraryProjectPath(kind string, id int) string { return fmt.Sprintf("/library/%s/%d", kind, id) }

func projectAssociation(ctx context.Context, c *bambuddy.Client, id, member int, path, operation string) (any, error) {
	if _, err := projectGet(ctx, c, id); err != nil {
		return nil, err
	}
	before, err := projectRead(ctx, c, path, member)
	if err != nil {
		return nil, err
	}
	current, err := projectNullableID(before, "project_id")
	if err != nil {
		return nil, err
	}
	adding := operation == "add"
	if adding && current != 0 || !adding && current != id {
		return nil, fmt.Errorf("unexpected existing project association %d", current)
	}
	var writeErr error
	var expected any
	if adding {
		expected = id
	}
	if strings.HasPrefix(path, "/archives/") {
		var ack struct {
			Count int `json:"count"`
		}
		writeErr = c.DecodeJSON(ctx, "POST", nativePath(id)+"/"+operation+"-archives", map[string][]int{"archive_ids": {member}}, &ack)
		if writeErr == nil && ack.Count != 1 {
			writeErr = fmt.Errorf("upstream acknowledged %d changed archive rows", ack.Count)
		}
	} else {
		target := 0
		if adding {
			target = id
		}
		_, writeErr = c.JSON(ctx, "PUT", path, map[string]int{"project_id": target})
	}

	after, err := projectRead(ctx, c, path, member)
	if err == nil {
		err = projectMatches(after, map[string]any{"project_id": expected})
	}
	return projectEvidence(member, after, errors.Join(writeErr, err)), nil
}

func projectFileRead(ctx context.Context, c *bambuddy.Client, in projectFile) (projectRecord, error) {
	if in.ProjectID < 1 {
		return nil, fmt.Errorf("project_id must be positive")
	}
	row, err := projectRead(ctx, c, libraryProjectPath("files", in.FileID), in.FileID)
	if err != nil {
		return nil, err
	}
	if projectValue[int](row, "project_id") == in.ProjectID {
		return row, nil
	}
	folder := projectValue[int](row, "folder_id")
	if folder > 0 {
		parent, err := projectRead(ctx, c, libraryProjectPath("folders", folder), folder)
		if err != nil {
			return nil, err
		}
		if projectValue[int](parent, "project_id") == in.ProjectID {
			return row, nil
		}
	}
	return nil, fmt.Errorf("file has no direct or folder association with project %d", in.ProjectID)
}

func registerProjectLinks(s *mcp.Server, c *bambuddy.Client) {
	registerProjectTool(s, "list_project_folders", "List library folders explicitly linked to a native project.", true, false, func(ctx context.Context, in projectRelatedList) (any, error) {
		return relatedList(ctx, c, in, fmt.Sprintf("/library/folders/by-project/%d", in.ProjectID), false)
	})
	registerProjectTool(s, "add_project_folder", "Associate an existing unlinked library folder and its direct contents with a native project.", false, false, func(ctx context.Context, in projectFolder) (any, error) {
		return projectAssociation(ctx, c, in.ProjectID, in.FolderID, libraryProjectPath("folders", in.FolderID), "add")
	})
	registerProjectTool(s, "remove_project_folder", "Detach a library folder from its current project by exact IDs. Files stay in the folder.", false, true, func(ctx context.Context, in projectFolder) (any, error) {
		return projectAssociation(ctx, c, in.ProjectID, in.FolderID, libraryProjectPath("folders", in.FolderID), "remove")
	})
	registerProjectTool(s, "list_project_files", "List files from explicitly linked folders (scope=folder) or enumerate direct links (scope=direct). Follow next_offset even if a direct page has no matches.", true, false, func(ctx context.Context, in projectFileList) (any, error) {
		switch in.Scope {
		case "", "folder":
			return relatedList(ctx, c, in.projectRelatedList, fmt.Sprintf("/library/files?project_id=%d", in.ProjectID), false)
		case "direct":
			return listDirectProjectFiles(ctx, c, in.projectRelatedList)
		default:
			return nil, fmt.Errorf("scope must be folder or direct")
		}
	})
	registerProjectTool(s, "get_project_file", "Read a library file linked directly or by its containing folder to a native project.", true, false, func(ctx context.Context, in projectFile) (any, error) { return projectFileRead(ctx, c, in) })
	registerProjectTool(s, "add_project_file", "Directly associate an existing unlinked library file by exact IDs. Its folder and bytes stay in place.", false, false, func(ctx context.Context, in projectFile) (any, error) {
		return projectAssociation(ctx, c, in.ProjectID, in.FileID, libraryProjectPath("files", in.FileID), "add")
	})
	registerProjectTool(s, "remove_project_file", "Remove a direct project association by exact IDs. The original file and folder membership remain.", false, true, func(ctx context.Context, in projectFile) (any, error) {
		return projectAssociation(ctx, c, in.ProjectID, in.FileID, libraryProjectPath("files", in.FileID), "remove")
	})
	registerProjectTool(s, "update_project_file", "Update filename, notes or external URL on the original associated library file.", false, true, func(ctx context.Context, in projectFileUpdate) (any, error) {
		before, err := projectFileRead(ctx, c, in.projectFile)
		if err != nil {
			return nil, err
		}
		payload := map[string]any{}
		if in.Filename != nil {
			if !projectSafeName(*in.Filename) {
				return nil, fmt.Errorf("invalid filename")
			}
			folderID, err := projectNullableID(before, "folder_id")
			if err != nil {
				return nil, err
			}
			var folder *int
			if folderID != 0 {
				folder = &folderID
			}
			if err := checkFilename(ctx, c, *in.Filename, folder, in.FileID); err != nil {
				return nil, err
			}
			payload["filename"] = *in.Filename
		}
		if in.Notes != nil {
			payload["notes"] = *in.Notes
		}
		if in.ExternalURL != nil {
			link := strings.TrimSpace(*in.ExternalURL)
			if link != "" && !strings.HasPrefix(strings.ToLower(link), "http://") && !strings.HasPrefix(strings.ToLower(link), "https://") {
				return nil, fmt.Errorf("external_url must start with http:// or https://")
			}
			payload["external_url"] = link
		}
		if len(payload) == 0 {
			return nil, fmt.Errorf("no file fields supplied")
		}
		_, writeErr := c.JSON(ctx, "PUT", libraryProjectPath("files", in.FileID), payload)
		for _, field := range []string{"notes", "external_url"} {
			if payload[field] == "" {
				payload[field] = nil
			}
		}
		after, err := projectFileRead(ctx, c, in.projectFile)
		if err == nil {
			err = projectMatches(after, payload)
		}
		return projectEvidence(in.FileID, after, errors.Join(writeErr, err)), nil
	})
	registerProjectTool(s, "download_project_file", "Download a project library file up to 64 MiB. Returns SHA-256, an authenticated download path and base64 up to 4 MiB.", true, false, func(ctx context.Context, in projectFile) (any, error) {
		row, err := projectFileRead(ctx, c, in)
		if err != nil {
			return nil, err
		}
		data, err := c.Download(ctx, in.FileID)
		if err != nil {
			return nil, err
		}
		out := projectBinary(data, projectValue[string](row, "filename"), "application/octet-stream")
		out["authenticated_http_path"] = fmt.Sprintf("%s/files/%d/download", nativePath(in.ProjectID), in.FileID)
		return out, nil
	})
	registerProjectTool(s, "list_project_prints", "Page through existing archived prints associated with the project, including available time and filament usage.", true, false, func(ctx context.Context, in projectRelatedList) (any, error) {
		return relatedList(ctx, c, in, nativePath(in.ProjectID)+"/archives", true)
	})
	registerProjectTool(s, "add_project_print", "Associate one existing unassigned print archive by exact IDs.", false, false, func(ctx context.Context, in projectPrint) (any, error) {
		return projectAssociation(ctx, c, in.ProjectID, in.ArchiveID, fmt.Sprintf("/archives/%d", in.ArchiveID), "add")
	})
	registerProjectTool(s, "remove_project_print", "Detach one existing archive from this project. The historical record remains.", false, true, func(ctx context.Context, in projectPrint) (any, error) {
		return projectAssociation(ctx, c, in.ProjectID, in.ArchiveID, fmt.Sprintf("/archives/%d", in.ArchiveID), "remove")
	})
	registerProjectTool(s, "get_project_file_progress", "List completed print-run counts for library files with recorded runs in this project.", true, false, func(ctx context.Context, in projectRelatedList) (any, error) {
		return relatedList(ctx, c, in, nativePath(in.ProjectID)+"/file-progress", false)
	})
}

// The upstream bulk list projects folder membership and omits direct project_id.
// Scan a bounded page of candidate IDs and read each detail to establish membership.
func listDirectProjectFiles(ctx context.Context, c *bambuddy.Client, in projectRelatedList) (any, error) {
	limit, offset, err := in.bounds()
	if err != nil {
		return nil, err
	}
	limit = min(limit, 20)
	if _, err = projectGet(ctx, c, in.ProjectID); err != nil {
		return nil, err
	}
	rows, err := projectRows(ctx, c, "/library/files?include_root=false")
	if err != nil {
		return nil, err
	}
	slices.SortFunc(rows, func(a, b projectRecord) int {
		return cmp.Compare(projectValue[int](a, "id"), projectValue[int](b, "id"))
	})
	start := min(offset, len(rows))
	end := min(start+limit, len(rows))
	items := []projectRecord{}
	for i := start; i < end; i++ {
		id := projectValue[int](rows[i], "id")
		if i > 0 && projectValue[int](rows[i-1], "id") == id {
			return nil, fmt.Errorf("duplicate library file ID %d", id)
		}
		file, err := projectRead(ctx, c, libraryProjectPath("files", id), id)
		if err != nil {
			return nil, err
		}
		linked, err := projectNullableID(file, "project_id")
		if err != nil {
			return nil, err
		}
		if linked == in.ProjectID {
			items = append(items, file)
		}
	}
	var next *int
	if end < len(rows) {
		next = &end
	}
	return map[string]any{"items": items, "offset": offset, "next_offset": next, "scanned": end - start}, nil
}
