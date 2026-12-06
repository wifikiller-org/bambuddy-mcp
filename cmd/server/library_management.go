package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type FileRename struct {
	ID               int    `json:"id" jsonschema:"Exact positive library file ID"`
	ExpectedFilename string `json:"expected_filename" jsonschema:"Exact current filename"`
	NewFilename      string `json:"new_filename" jsonschema:"New basename with the original .3mf or .gcode.3mf suffix"`
	DryRun           bool   `json:"dry_run,omitempty" jsonschema:"Check visible conflicts without writing"`
}

func librarySuffix(name string) string {
	for _, suffix := range []string{".gcode.3mf", ".3mf"} {
		if strings.HasSuffix(strings.ToLower(name), suffix) {
			return suffix
		}
	}
	return ""
}

func validLibraryName(name, suffix string) bool {
	stem := name[:len(name)-len(librarySuffix(name))]
	return suffix != "" && librarySuffix(name) == suffix && validLibraryComponent(name) &&
		stem != "" && stem != "." && stem != ".." && strings.TrimSpace(stem) == stem
}

func validLibraryComponent(name string) bool {
	return name != "" && name != "." && name != ".." && utf8.ValidString(name) &&
		len(name) <= 255 && strings.TrimSpace(name) == name && !strings.HasSuffix(name, ".") &&
		!strings.ContainsAny(name, `<>:"/\|?*`) && strings.IndexFunc(name, unicode.IsControl) < 0
}

type filenameRecord struct {
	libraryFile
	FolderID *int            `json:"-"`
	FileSize *int64          `json:"file_size"`
	Type     string          `json:"file_type"`
	Path     string          `json:"file_path"`
	Project  json.RawMessage `json:"project_id"`
	Archive  json.RawMessage `json:"archive_id"`
	Metadata json.RawMessage `json:"metadata"`
}

func readFilenameRecord(ctx context.Context, c *bambuddy.Client, id int) (filenameRecord, error) {
	var f filenameRecord
	err := c.DecodeJSON(ctx, http.MethodGet, fmt.Sprintf("/library/files/%d", id), nil, &f)
	if err != nil {
		return f, err
	}
	if f.ID != id || f.Filename == "" || f.Type == "" || f.Path == "" || f.FileSize == nil || *f.FileSize < 0 ||
		json.Unmarshal(f.Folder, &f.FolderID) != nil || (f.FolderID != nil && *f.FolderID < 1) ||
		len(f.Metadata) == 0 || len(f.Project) == 0 {
		return f, fmt.Errorf("incomplete file metadata readback for %d", id)
	}
	return f, nil
}

func mutationState(err error) string {
	var response *bambuddy.HTTPError
	if errors.As(err, &response) {
		switch response.Status {
		case http.StatusUnauthorized:
			return "not_authenticated"
		case http.StatusForbidden:
			return "permission_denied"
		case http.StatusMethodNotAllowed, http.StatusNotImplemented:
			return "unsupported"
		case http.StatusNotFound:
			return "unavailable"
		}
	}
	return "unverified"
}

// Called under libraryWrites; the hook journals a named slice before its only PUT.
func updateLibraryFilename(ctx context.Context, c *bambuddy.Client, in FileRename, target *int, beforeWrite func() error) (map[string]any, error) {
	if in.ID < 1 || (in.NewFilename == "" && (!in.DryRun || target == nil)) ||
		(in.NewFilename != "" && (in.ExpectedFilename == "" || !validLibraryName(in.NewFilename, librarySuffix(in.ExpectedFilename)))) {
		return nil, fmt.Errorf("positive file ID, exact expected filename and valid new filename with unchanged suffix required")
	}
	f, err := readFilenameRecord(ctx, c, in.ID)
	if err != nil {
		return nil, err
	}
	if target == nil {
		target = f.FolderID
	}
	name := in.NewFilename
	if name == "" {
		name = f.Filename
	}
	out := map[string]any{"file_id": f.ID, "original_filename": f.Filename, "requested_filename": name,
		"original_folder_id": f.FolderID, "requested_folder_id": target, "filename": f.Filename, "folder_id": f.FolderID,
		"dry_run": in.DryRun, "permission": "unverified", "verified": false, "content_verification": "unverified",
		"renamed": false, "moved": false}
	block := func(state string, err error) (map[string]any, error) {
		out["state"], out["reason"] = state, err.Error()
		return out, nil
	}
	alreadyApplied := in.NewFilename != "" && f.Filename == in.NewFilename && sameFolder(f.Folder, target)
	if in.ExpectedFilename != "" && f.Filename != in.ExpectedFilename && !alreadyApplied {
		return block("precondition_failed", fmt.Errorf("expected filename does not match"))
	}
	if target != nil {
		if err := writableTarget(ctx, c, target); err != nil {
			return block(mutationState(err), err)
		}
	}
	if !sameFolder(f.Folder, target) {
		if err := writableTarget(ctx, c, f.FolderID); err != nil {
			return block(mutationState(err), err)
		}
	}
	managed, err := scopedLibraryFile(ctx, c, "", f.FolderID, f.ID)
	if err != nil {
		return block(mutationState(err), err)
	}
	if managed == nil || managed.Filename != f.Filename {
		return block("unverified", fmt.Errorf("source listing does not verify managed storage and filename"))
	}
	if err := checkFilename(ctx, c, name, target, f.ID); err != nil {
		var collision *filenameConflict
		if errors.As(err, &collision) {
			out["conflicting_file_id"] = collision.id
			return block("name_conflict", err)
		}
		return block(mutationState(err), err)
	}
	rename, move := f.Filename != name, !sameFolder(f.Folder, target)
	out["would_rename"], out["would_move"] = rename, move
	if !rename && !move {
		out["state"], out["verified"] = "already_applied", true
		return out, nil
	}
	if in.DryRun {
		out["state"] = "validated"
		return out, nil
	}
	var downloadedHash string
	if !validStoredHash(f.Hash) && *f.FileSize > 0 && *f.FileSize <= bambuddy.MaxFile {
		data, err := c.DownloadLimited(ctx, f.ID, *f.FileSize)
		if err != nil || int64(len(data)) != *f.FileSize {
			out["content_reason"] = fmt.Sprintf("pre-update byte readback unavailable (error %v)", err)
		} else {
			downloadedHash = digest(data)
		}
	}
	payload := map[string]any{}
	if rename {
		payload["filename"] = name
	}
	if move {
		payload["folder_id"] = *target
	}
	if beforeWrite != nil {
		if err := beforeWrite(); err != nil {
			return block("unverified", err)
		}
	}
	var ignored json.RawMessage
	if err := c.DecodeJSON(ctx, http.MethodPut, fmt.Sprintf("/library/files/%d", f.ID), payload, &ignored); err != nil {
		out["permission"] = mutationState(err)
		return block(mutationState(err), fmt.Errorf("file update not verified; inspect before retrying: %w", err))
	}
	out["permission"] = "available"
	stored, err := readFilenameRecord(ctx, c, f.ID)
	if err == nil {
		out["filename"], out["folder_id"] = stored.Filename, stored.FolderID
	}
	if err != nil || stored.Filename != name || !sameFolder(stored.Folder, target) ||
		*stored.FileSize != *f.FileSize || stored.Type != f.Type || stored.Path != f.Path || stored.Hash != f.Hash ||
		!reflect.DeepEqual(stored.Project, f.Project) || !reflect.DeepEqual(stored.Archive, f.Archive) ||
		!reflect.DeepEqual(stored.Metadata, f.Metadata) {
		return block("readback_unverified", fmt.Errorf("file update readback did not verify identity, placement and preserved metadata; inspect before retrying (error %v)", err))
	}
	out["filename"], out["folder_id"], out["state"] = stored.Filename, stored.FolderID, "updated"
	out["renamed"], out["moved"], out["verified"] = rename, move, true
	if validStoredHash(stored.Hash) {
		out["content_verification"], out["sha256"] = "stored_sha256_unchanged", stored.Hash
	} else if downloadedHash != "" {
		data, err := c.DownloadLimited(ctx, f.ID, *stored.FileSize)
		if err != nil || int64(len(data)) != *stored.FileSize || digest(data) != downloadedHash {
			out["verified"] = false
			return block("readback_unverified", fmt.Errorf("post-update byte readback did not verify the original SHA-256 (error %v)", err))
		}
		out["content_verification"], out["sha256"] = "downloaded_sha256_unchanged", downloadedHash
	} else if out["content_reason"] == nil {
		out["content_reason"] = "no stored SHA-256 and size outside the bounded byte readback range"
	}
	if err := checkFilename(ctx, c, name, target, f.ID); err != nil {
		out["verified"] = false
		return block("readback_unverified", fmt.Errorf("file updated but destination uniqueness is unconfirmed: %w", err))
	}
	return out, nil
}

func validStoredHash(value string) bool {
	hash, err := hex.DecodeString(value)
	return err == nil && len(hash) == 32
}

type filenameConflict struct {
	id   int
	name string
}

func (e *filenameConflict) Error() string {
	return fmt.Sprintf("destination already contains filename %q (file %d)", e.name, e.id)
}

func registerLibraryManagement(s *mcp.Server, c *bambuddy.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "rename_file", Description: "Rename one exact managed library file ID without changing bytes or suffix. Checks visible collisions and verifies by readback."}, func(ctx context.Context, _ *mcp.CallToolRequest, in FileRename) (*mcp.CallToolResult, Output, error) {
		libraryWrites.Lock()
		defer libraryWrites.Unlock()
		v, err := updateLibraryFilename(ctx, c, in, nil, nil)
		return nil, Output{v}, err
	})
	registerFolderManagement(s, c)
}
