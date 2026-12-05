package main

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type TransformInput struct {
	ID     int                       `json:"id"`
	Target analysis.InstanceIdentity `json:"target"`
	Motion analysis.InstanceMotion   `json:"motion"`
}

type TransformWrite struct {
	TransformInput
	Name      string `json:"filename" jsonschema:"Distinct unsliced 3MF filename"`
	SourceSHA string `json:"expected_source_sha256" jsonschema:"Exact source SHA-256 from preview"`
	Folder    int    `json:"folder_id" jsonschema:"Exact destination version folder ID"`
}

func readEditableLayout(ctx context.Context, c *bambuddy.Client, id int) ([]byte, *analysis.ProjectArchive, error) {
	data, err := c.DownloadLimited(ctx, id, analysis.ArchiveLimit())
	if err != nil {
		return nil, nil, err
	}
	archive, err := analysis.OpenProjectArchive(data)
	if err == nil {
		err = archive.Verify()
	}
	return data, archive, err
}

func prepareInstanceTransform(data []byte, archive *analysis.ProjectArchive, in TransformInput) (map[string]any, []byte, error) {
	edited, before, after, err := analysis.TransformProjectInstance(data, archive, in.Target, in.Motion)
	if err != nil {
		return nil, nil, err
	}
	return map[string]any{
		"source_sha256": digest(data), "before": before, "after": after, "requires_slicing": true,
	}, edited, nil
}

func registerInstanceLayout(s *mcp.Server, c *bambuddy.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "inspect_project_instances", Description: "Inspect exact object/instance IDs, workspace transforms, millimetre bounds and available Bambu plate assignments and plate coordinates.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, _ *mcp.CallToolRequest, in ID) (*mcp.CallToolResult, Output, error) {
		data, archive, err := readEditableLayout(ctx, c, in.ID)
		if err != nil {
			return nil, Output{}, err
		}
		layout, err := analysis.InspectProjectInstances(data, archive)
		return nil, Output{layout}, err
	})
	mcp.AddTool(s, &mcp.Tool{Name: "preview_instance_transform", Description: "Preview a translation or rotation of one identified 3MF instance, with before/after bounds and the required source SHA-256.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, _ *mcp.CallToolRequest, in TransformInput) (*mcp.CallToolResult, Output, error) {
		data, archive, err := readEditableLayout(ctx, c, in.ID)
		if err != nil {
			return nil, Output{}, err
		}
		plan, _, err := prepareInstanceTransform(data, archive, in)
		return nil, Output{plan}, err
	})
	mcp.AddTool(s, &mcp.Tool{Name: "patch_instance_transform", Description: "Apply one previewed transform to an unsliced 3MF copy in a version folder. Requires the exact source hash and verifies the stored copy.", Annotations: &mcp.ToolAnnotations{DestructiveHint: new(bool)}}, func(ctx context.Context, _ *mcp.CallToolRequest, in TransformWrite) (*mcp.CallToolResult, Output, error) {
		if in.Folder < 1 {
			return nil, Output{}, fmt.Errorf("positive destination folder ID required")
		}
		data, archive, err := readEditableLayout(ctx, c, in.ID)
		if err != nil {
			return nil, Output{}, err
		}
		if in.SourceSHA != digest(data) {
			return nil, Output{}, fmt.Errorf("source hash differs; preview again")
		}
		plan, edited, err := prepareInstanceTransform(data, archive, in.TransformInput)
		if err != nil {
			return nil, Output{}, err
		}
		sourceName, err := exportName(ctx, c, in.ID)
		if err != nil {
			return nil, Output{}, err
		}
		stored, err := saveProjectCopy(ctx, c, in.ID, sourceName, in.Name, edited, &in.Folder)
		if err != nil {
			return nil, Output{}, err
		}
		return nil, Output{map[string]any{"copy": stored, "change": plan}}, nil
	})
}
