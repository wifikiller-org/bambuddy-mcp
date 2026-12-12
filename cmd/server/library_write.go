package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

// BamBuddy 1.3.2 has no conditional create or move. Serialize this server's
// library writes through their checks and readbacks.
var libraryWrites sync.Mutex

type FolderTarget struct {
	FolderID *int `json:"folder_id,omitempty" jsonschema:"Exact positive destination library folder ID"`
}

type FolderCreate struct {
	Name     string `json:"name" jsonschema:"Exact project or version folder name"`
	ParentID *int   `json:"parent_id,omitempty" jsonschema:"Exact positive parent folder ID; omit for a project at root"`
}

type FileMove struct {
	ID               int    `json:"id" jsonschema:"Exact positive library file ID"`
	FolderID         int    `json:"folder_id" jsonschema:"Exact positive destination folder ID"`
	ExpectedFilename string `json:"expected_filename,omitempty"`
	NewFilename      string `json:"new_filename,omitempty"`
	DryRun           bool   `json:"dry_run,omitempty"`
}

type libraryFolder struct {
	ID        int             `json:"id"`
	Name      string          `json:"name"`
	Parent    json.RawMessage `json:"parent_id"`
	External  *bool           `json:"is_external"`
	CanWrite  *bool           `json:"can_write"`
	CanRename *bool           `json:"can_rename"`
	CanDelete *bool           `json:"can_delete"`
	FileCount *int            `json:"file_count"`
	Project   *int            `json:"project_id"`
	Archive   *int            `json:"archive_id"`
	Children  []libraryFolder `json:"children"`
}

type libraryFile struct {
	ID       int             `json:"id"`
	Filename string          `json:"filename"`
	Folder   json.RawMessage `json:"folder_id"`
	Size     int64           `json:"file_size"`
	Hash     string          `json:"file_hash"`
	Metadata struct {
		SliceSource int `json:"sliced_from_library_file_id"`
	} `json:"metadata"`
}

func sameFolder(raw json.RawMessage, id *int) bool {
	var actual *int
	return json.Unmarshal(raw, &actual) == nil &&
		((actual == nil && id == nil) || (actual != nil && id != nil && *actual == *id))
}

func readFolder(ctx context.Context, c *bambuddy.Client, id int) (libraryFolder, error) {
	var f libraryFolder
	if id < 1 {
		return f, fmt.Errorf("invalid folder ID")
	}
	err := c.DecodeJSON(ctx, http.MethodGet, fmt.Sprintf("/library/folders/%d", id), nil, &f)
	if err == nil && (f.ID != id || f.Name == "" || len(f.Parent) == 0) {
		err = fmt.Errorf("invalid readback for folder %d", id)
	}
	return f, err
}

func writableTarget(ctx context.Context, c *bambuddy.Client, id *int) error {
	if id == nil {
		return nil
	}
	f, err := readFolder(ctx, c, *id)
	if err != nil {
		return err
	}
	if f.External == nil || *f.External || (f.CanWrite != nil && !*f.CanWrite) {
		return fmt.Errorf("folder %d must be writable managed storage", *id)
	}
	return nil
}

func matchingFolder(ctx context.Context, c *bambuddy.Client, in FolderCreate) (int, error) {
	var tree []libraryFolder
	if err := c.DecodeJSON(ctx, http.MethodGet, "/library/folders", nil, &tree); err != nil {
		return 0, err
	}
	if tree == nil {
		return 0, fmt.Errorf("invalid folder tree")
	}
	matches := 0
	var find func([]libraryFolder, int) error
	find = func(rows []libraryFolder, depth int) error {
		if depth > 128 {
			return fmt.Errorf("folder tree nesting limit exceeded")
		}
		for _, f := range rows {
			if f.ID < 1 || f.Name == "" || len(f.Parent) == 0 {
				return fmt.Errorf("invalid folder tree entry")
			}
			if sameFolder(f.Parent, in.ParentID) && strings.EqualFold(f.Name, in.Name) {
				if matches != 0 || f.Name != in.Name {
					return fmt.Errorf("ambiguous or differently cased folder %q", in.Name)
				}
				matches = f.ID
			}
			if err := find(f.Children, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	err := find(tree, 0)
	return matches, err
}

func ensureFolder(ctx context.Context, c *bambuddy.Client, in FolderCreate) (any, error) {
	if in.Name == "" || len([]rune(in.Name)) > 200 || in.Name != strings.TrimSpace(in.Name) || in.Name == "." || in.Name == ".." ||
		strings.ContainsAny(in.Name, `/\`) || strings.IndexFunc(in.Name, unicode.IsControl) >= 0 {
		return nil, fmt.Errorf("invalid folder name")
	}
	libraryWrites.Lock()
	defer libraryWrites.Unlock()
	if err := writableTarget(ctx, c, in.ParentID); err != nil {
		return nil, err
	}
	id, err := matchingFolder(ctx, c, in)
	if err != nil {
		return nil, err
	}
	reused := id != 0
	if !reused {
		var f libraryFolder
		err = c.DecodeJSON(ctx, http.MethodPost, "/library/folders", in, &f)
		if err != nil || f.ID < 1 {
			return nil, fmt.Errorf("folder creation outcome unconfirmed; inspect the folder tree before retrying (response ID %d, error %v)", f.ID, err)
		}
		id = f.ID
	}
	f, err := readFolder(ctx, c, id)
	if err != nil || f.Name != in.Name || !sameFolder(f.Parent, in.ParentID) || f.External == nil || *f.External || (f.CanWrite != nil && !*f.CanWrite) {
		return nil, fmt.Errorf("folder %d readback did not verify the requested managed folder; inspect the tree before retrying (error %v)", id, err)
	}
	if !reused {
		found, err := matchingFolder(ctx, c, in)
		if err != nil || found != id {
			return nil, fmt.Errorf("folder %d was created but tree readback is unconfirmed; inspect before retrying (error %v)", id, err)
		}
	}
	return map[string]any{"folder_id": id, "parent_id": in.ParentID, "name": f.Name, "reused": reused, "verified": true}, nil
}

func readLibraryFile(ctx context.Context, c *bambuddy.Client, id int) (libraryFile, error) {
	var f libraryFile
	if id < 1 {
		return f, fmt.Errorf("invalid file ID")
	}
	err := c.DecodeJSON(ctx, http.MethodGet, fmt.Sprintf("/library/files/%d", id), nil, &f)
	if err == nil && (f.ID != id || f.Filename == "" || len(f.Folder) == 0) {
		err = fmt.Errorf("invalid readback for library file %d", id)
	}
	return f, err
}

func checkFilename(ctx context.Context, c *bambuddy.Client, name string, folder *int, except int) error {
	_, err := scopedLibraryFile(ctx, c, name, folder, except)
	return err
}

func scopedLibraryFile(ctx context.Context, c *bambuddy.Client, name string, folder *int, except int) (*libraryFile, error) {
	path := "/library/files?include_root=true&recursive=false"
	if folder != nil {
		path = fmt.Sprintf("/library/files?folder_id=%d&include_root=false&recursive=false", *folder)
	}
	var rows []struct {
		libraryFile
		External *bool `json:"is_external"`
	}
	if err := c.DecodeJSON(ctx, http.MethodGet, path, nil, &rows); err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, fmt.Errorf("invalid library listing")
	}
	var found *libraryFile
	for _, f := range rows {
		if f.ID < 1 || f.Filename == "" || !sameFolder(f.Folder, folder) {
			return nil, fmt.Errorf("invalid destination listing")
		}
		if f.ID != except && strings.EqualFold(f.Filename, name) {
			return nil, &filenameConflict{f.ID, name}
		}
		if f.ID == except && f.External != nil && !*f.External {
			if found != nil {
				return nil, fmt.Errorf("ambiguous library listing for file %d", except)
			}
			found = &f.libraryFile
		}
	}
	return found, nil
}

func uploadVerified(ctx context.Context, c *bambuddy.Client, sourceID int, name string, data []byte, folder *int) (map[string]any, error) {
	libraryWrites.Lock()
	defer libraryWrites.Unlock()
	return uploadVerifiedLocked(ctx, c, map[int]bool{sourceID: true}, name, data, folder, nil)
}

func uploadVerifiedLocked(ctx context.Context, c *bambuddy.Client, sourceIDs map[int]bool, name string, data []byte, folder *int, beforePost func() error) (map[string]any, error) {
	if err := writableTarget(ctx, c, folder); err != nil {
		return nil, err
	}
	if err := checkFilename(ctx, c, name, folder, 0); err != nil {
		return nil, err
	}
	if beforePost != nil {
		if err := beforePost(); err != nil {
			return nil, err
		}
	}
	v, err := c.UploadToFolder(ctx, name, data, folder)
	if err != nil {
		return nil, fmt.Errorf("upload outcome unconfirmed; inspect the library before retrying: %w", err)
	}
	result, err := profileObject(v)
	if err != nil {
		return nil, fmt.Errorf("invalid upload result; inspect the library before retrying")
	}
	n, ok := result["id"].(float64)
	if !ok || n < 1 || n > 2147483647 || n != float64(int(n)) || sourceIDs[int(n)] {
		return nil, fmt.Errorf("upload returned no distinct valid file ID; inspect the library before retrying")
	}
	id := int(n)
	f, err := readLibraryFile(ctx, c, id)
	if err != nil || f.Filename != name || !sameFolder(f.Folder, folder) {
		return nil, fmt.Errorf("file %d upload metadata readback unconfirmed; inspect before retrying (error %v)", id, err)
	}
	stored, err := c.DownloadLimited(ctx, id, int64(len(data)))
	if err != nil || !bytes.Equal(stored, data) {
		return nil, fmt.Errorf("file %d upload byte readback unconfirmed; inspect before retrying (error %v)", id, err)
	}
	result["file_id"], result["filename"], result["folder_id"], result["sha256"], result["verified"] = id, name, folder, digest(stored), true
	return result, nil
}

func moveLibraryFile(ctx context.Context, c *bambuddy.Client, in FileMove) (any, error) {
	if in.FolderID < 1 {
		return nil, fmt.Errorf("positive destination folder ID required")
	}
	libraryWrites.Lock()
	defer libraryWrites.Unlock()
	if in.NewFilename != "" || in.ExpectedFilename != "" || in.DryRun {
		return updateLibraryFilename(ctx, c, FileRename{in.ID, in.ExpectedFilename, in.NewFilename, in.DryRun}, &in.FolderID, nil)
	}
	f, err := readLibraryFile(ctx, c, in.ID)
	if err != nil {
		return nil, err
	}
	return moveVerified(ctx, c, f, in.FolderID)
}

// Called under libraryWrites. Verify the exact file and destination even if the
// file is already there, and never repeat a failed POST.
func moveVerified(ctx context.Context, c *bambuddy.Client, f libraryFile, target int) (map[string]any, error) {
	return moveVerifiedWithPreflight(ctx, c, f, target, nil)
}

func moveVerifiedWithPreflight(ctx context.Context, c *bambuddy.Client, f libraryFile, target int, beforePost func() error) (map[string]any, error) {
	if err := writableTarget(ctx, c, &target); err != nil {
		return nil, err
	}
	if err := checkFilename(ctx, c, f.Filename, &target, f.ID); err != nil {
		return nil, err
	}
	if sameFolder(f.Folder, &target) {
		return map[string]any{"file_id": f.ID, "filename": f.Filename, "folder_id": target, "moved": false, "verified": true}, nil
	}
	var moved struct {
		Status  string `json:"status"`
		Moved   int    `json:"moved"`
		Skipped *int   `json:"skipped"`
	}
	payload := struct {
		Files  []int `json:"file_ids"`
		Folder int   `json:"folder_id"`
	}{[]int{f.ID}, target}
	if beforePost != nil {
		if err := beforePost(); err != nil {
			return nil, err
		}
	}
	err := c.DecodeJSON(ctx, http.MethodPost, "/library/files/move", payload, &moved)
	if err != nil || moved.Status != "success" || moved.Moved != 1 || moved.Skipped == nil || *moved.Skipped != 0 {
		return nil, fmt.Errorf("move of file %d to folder %d is unconfirmed; inspect before retrying (error %v)", f.ID, target, err)
	}
	stored, err := readLibraryFile(ctx, c, f.ID)
	if err != nil || stored.Filename != f.Filename || !sameFolder(stored.Folder, &target) || stored.Size != f.Size || (f.Hash != "" && stored.Hash != f.Hash) {
		return nil, fmt.Errorf("move readback for file %d is unconfirmed; inspect before retrying (error %v)", f.ID, err)
	}
	return map[string]any{"file_id": f.ID, "filename": f.Filename, "folder_id": target, "moved": true, "verified": true}, nil
}

func registerLibraryWrites(s *mcp.Server, c *bambuddy.Client) {
	registerLibraryManagement(s, c)
	mcp.AddTool(s, &mcp.Tool{Name: "create_folder", Description: "Create or reuse an exact-name managed project folder or version subfolder under an exact parent ID. Verify the folder and stop on ambiguity.", Annotations: &mcp.ToolAnnotations{DestructiveHint: new(bool)}}, func(ctx context.Context, _ *mcp.CallToolRequest, in FolderCreate) (*mcp.CallToolResult, Output, error) {
		v, e := ensureFolder(ctx, c, in)
		return nil, Output{v}, e
	})
	mcp.AddTool(s, &mcp.Tool{Name: "move_file", Description: "Move one exact library file ID to an exact managed folder ID. Optionally supply expected_filename and new_filename together for a combined native metadata update, or dry_run to preview. Reject visible collisions and verify by readback."}, func(ctx context.Context, _ *mcp.CallToolRequest, in FileMove) (*mcp.CallToolResult, Output, error) {
		v, e := moveLibraryFile(ctx, c, in)
		return nil, Output{v}, e
	})
}
