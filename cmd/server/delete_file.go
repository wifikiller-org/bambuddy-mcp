package main

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type DeleteFileInput struct {
	ID       int    `json:"id" jsonschema:"positive library file ID (not a job or folder ID)"`
	Filename string `json:"filename" jsonschema:"exact current filename including extension; case sensitive"`
}
type DeleteFileResult struct {
	ID       int    `json:"id"`
	Filename string `json:"filename"`
	Verified bool   `json:"verified"`
	Status   string `json:"status"`
}

func deleteLibraryFile(ctx context.Context, c *bambuddy.Client, in DeleteFileInput) (DeleteFileResult, error) {
	result := DeleteFileResult{ID: in.ID, Filename: in.Filename}
	if in.ID < 1 || in.ID > 2147483647 || strings.TrimSpace(in.Filename) == "" {
		return result, fmt.Errorf("positive file ID and exact filename required")
	}
	path := fmt.Sprintf("/library/files/%d", in.ID)
	raw, e := c.JSON(ctx, "GET", path, nil)
	if e != nil {
		return result, fmt.Errorf("pre-delete lookup failed: %w", e)
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return result, fmt.Errorf("invalid file metadata")
	}
	id, ok := m["id"].(float64)
	if !ok || id != float64(in.ID) {
		return result, fmt.Errorf("file ID mismatch")
	}
	name, ok := m["filename"].(string)
	if !ok || name != in.Filename {
		return result, fmt.Errorf("filename mismatch; no deletion performed")
	}
	external, ok := m["is_external"].(bool)
	if !ok || external {
		return result, fmt.Errorf("only managed internal library files may be moved to trash")
	}
	// The detail endpoint can default is_external to false; confirm it in the listing.
	raw, e = c.JSON(ctx, "GET", "/library/files?include_root=false", nil)
	if e != nil {
		return result, fmt.Errorf("pre-delete listing failed; no deletion performed: %w", e)
	}
	entries, ok := raw.([]any)
	if !ok {
		return result, fmt.Errorf("invalid pre-delete file list; no deletion performed")
	}
	found := false
	for _, entry := range entries {
		f, ok := entry.(map[string]any)
		if !ok {
			return result, fmt.Errorf("invalid pre-delete file entry; no deletion performed")
		}
		id, ok := f["id"].(float64)
		if !ok {
			return result, fmt.Errorf("invalid pre-delete file ID; no deletion performed")
		}
		if id != float64(in.ID) {
			continue
		}
		name, ok := f["filename"].(string)
		if !ok || name != in.Filename {
			return result, fmt.Errorf("listing filename mismatch; no deletion performed")
		}
		external, ok := f["is_external"].(bool)
		if !ok || external {
			return result, fmt.Errorf("listing must explicitly confirm a managed internal file; no deletion performed")
		}
		found = true
		break
	}
	if !found {
		return result, fmt.Errorf("file not found in active library; no deletion performed")
	}
	if _, e = c.JSON(ctx, "DELETE", path, nil); e != nil {
		return result, fmt.Errorf("DELETE outcome uncertain; inspect library and trash before retrying: %w", e)
	}
	// include_root=false without a folder ID selects all active files, per the API.
	raw, e = c.JSON(ctx, "GET", "/library/files?include_root=false", nil)
	if e != nil {
		return result, fmt.Errorf("DELETE accepted but verification failed; inspect trash before retrying: %w", e)
	}
	entries, ok = raw.([]any)
	if !ok {
		return result, fmt.Errorf("DELETE accepted but active library response invalid; inspect trash")
	}
	for _, entry := range entries {
		f, ok := entry.(map[string]any)
		if !ok {
			return result, fmt.Errorf("DELETE accepted but verification response invalid")
		}
		id, ok := f["id"].(float64)
		if !ok {
			return result, fmt.Errorf("DELETE accepted but verification ID invalid")
		}
		if id == float64(in.ID) {
			return result, fmt.Errorf("DELETE accepted but file still in active library; inspect trash")
		}
	}
	result.Verified = true
	result.Status = "removed_from_active_library"
	return result, nil
}

func registerDeleteFile(s *mcp.Server, c *bambuddy.Client) {
	var mu sync.Mutex
	mcp.AddTool(s, &mcp.Tool{Name: "delete_file", Description: "Move one explicitly requested managed library file to BamBuddy trash. Requires exact file ID and filename. Never purges trash or deletes folders; verifies removal from active library."}, func(ctx context.Context, _ *mcp.CallToolRequest, in DeleteFileInput) (*mcp.CallToolResult, DeleteFileResult, error) {
		mu.Lock()
		defer mu.Unlock()
		v, e := deleteLibraryFile(ctx, c, in)
		return nil, v, e
	})
}
