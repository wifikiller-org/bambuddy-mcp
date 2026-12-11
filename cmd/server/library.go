package main

import (
	"context"
	"fmt"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type FolderFilter struct {
	FolderID *int `json:"folder_id,omitempty" jsonschema:"optional positive folder ID; omitted means all visible folders"`
}

func folderIDs(v any) ([]int, error) {
	seen := map[int]bool{}
	ids := []int{}
	var walk func(any, int) error
	walk = func(v any, depth int) error {
		if depth > 128 {
			return fmt.Errorf("folder nesting limit exceeded")
		}
		arr, ok := v.([]any)
		if !ok {
			return fmt.Errorf("invalid folder response")
		}
		for _, entry := range arr {
			m, ok := entry.(map[string]any)
			if !ok {
				return fmt.Errorf("invalid folder entry")
			}
			n, ok := m["id"].(float64)
			if !ok || n < 1 || n > 2147483647 || n != float64(int(n)) {
				return fmt.Errorf("invalid folder ID")
			}
			id := int(n)
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
			if len(ids) > 1000 {
				return fmt.Errorf("folder count limit exceeded")
			}
			if child := m["children"]; child != nil {
				if e := walk(child, depth+1); e != nil {
					return e
				}
			}
		}
		return nil
	}
	e := walk(v, 0)
	return ids, e
}

func allLibraryFiles(ctx context.Context, c *bambuddy.Client, filter FolderFilter) (any, error) {
	if filter.FolderID != nil {
		if *filter.FolderID < 1 {
			return nil, fmt.Errorf("invalid folder ID")
		}
		return c.JSON(ctx, "GET", fmt.Sprintf("/library/files?folder_id=%d&recursive=true&include_root=false", *filter.FolderID), nil)
	}
	folders, e := c.JSON(ctx, "GET", "/library/folders", nil)
	if e != nil {
		return nil, e
	}
	ids, e := folderIDs(folders)
	if e != nil {
		return nil, e
	}
	result := []any{}
	seen := map[int]bool{}
	add := func(path string) error {
		raw, e := c.JSON(ctx, "GET", path, nil)
		if e != nil {
			return e
		}
		entries, ok := raw.([]any)
		if !ok {
			return fmt.Errorf("invalid file list")
		}
		for _, entry := range entries {
			m, ok := entry.(map[string]any)
			if !ok {
				return fmt.Errorf("invalid file entry")
			}
			n, ok := m["id"].(float64)
			if !ok || n < 1 || n > 2147483647 || n != float64(int(n)) {
				return fmt.Errorf("invalid file ID")
			}
			id := int(n)
			if !seen[id] {
				seen[id] = true
				result = append(result, entry)
			}
			if len(result) > 10000 {
				return fmt.Errorf("file count limit exceeded")
			}
		}
		return nil
	}
	if e = add("/library/files?include_root=true&recursive=false"); e != nil {
		return nil, e
	}
	for _, id := range ids {
		if e = add(fmt.Sprintf("/library/files?folder_id=%d&include_root=false&recursive=false", id)); e != nil {
			return nil, fmt.Errorf("folder %d: %w", id, e)
		}
	}
	return result, nil
}

func registerLibrary(s *mcp.Server, c *bambuddy.Client) {
	registerDeleteFile(s, c)
	registerLibraryWrites(s, c)
	mcp.AddTool(s, &mcp.Tool{Name: "list_files", Description: "List all visible library files including nested folders, or filter by folder ID."}, func(ctx context.Context, _ *mcp.CallToolRequest, in FolderFilter) (*mcp.CallToolResult, Output, error) {
		v, e := allLibraryFiles(ctx, c, in)
		return nil, Output{v}, e
	})
	mcp.AddTool(s, &mcp.Tool{Name: "list_folders", Description: "Read visible library folder tree with IDs and parent IDs."}, func(ctx context.Context, _ *mcp.CallToolRequest, _ Empty) (*mcp.CallToolResult, Output, error) {
		v, e := c.JSON(ctx, "GET", "/library/folders", nil)
		return nil, Output{v}, e
	})
}
