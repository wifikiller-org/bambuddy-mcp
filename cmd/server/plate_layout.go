package main

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type PlateChangeInput struct {
	ID     int                  `json:"id"`
	Change analysis.PlateChange `json:"change"`
}

type PlateChangeWrite struct {
	PlateChangeInput
	Name      string `json:"filename" jsonschema:"Distinct unsliced 3MF filename"`
	SourceSHA string `json:"expected_source_sha256" jsonschema:"Exact source SHA-256 from preview"`
	Folder    int    `json:"folder_id" jsonschema:"Exact destination version folder ID"`
}

type GeometryValidationInput struct {
	ID        int     `json:"id"`
	Clearance float64 `json:"minimum_xy_clearance_mm,omitempty" jsonschema:"Report instance bounding boxes within this XY distance on the same plate"`
}

func preparePlateChange(data []byte, p *analysis.ProjectArchive, change analysis.PlateChange) (map[string]any, []byte, error) {
	edited, before, after, err := analysis.ChangeProjectPlate(data, p, change)
	if err != nil {
		return nil, nil, err
	}
	// Name, identity, plate-local positions and all resulting workspace shifts
	// are included in the machine-readable plan.
	plan := map[string]any{"source_sha256": digest(data), "change": change, "before": before, "after": after, "requires_slicing": true}
	if change.Operation == "normalize_bambu_layout" {
		plan["model_metadata_change"] = "add the Bambu Studio layout marker using the embedded project version"
	}
	return plan, edited, nil
}

func registerPlateLayout(s *mcp.Server, c *bambuddy.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "preview_project_plate_change", Description: "Preview adding or renaming a Bambu plate or moving one exact instance between plates. Adding can also move a specified instance onto the new plate. normalize_bambu_layout previews the Slicer identification marker for a compatible multi-plate project.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, _ *mcp.CallToolRequest, in PlateChangeInput) (*mcp.CallToolResult, Output, error) {
		data, p, err := readEditableLayout(ctx, c, in.ID)
		if err != nil {
			return nil, Output{}, err
		}
		plan, _, err := preparePlateChange(data, p, in.Change)
		return nil, Output{plan}, err
	})
	mcp.AddTool(s, &mcp.Tool{Name: "patch_project_plate", Description: "Save a previewed plate change as a distinct unsliced project in an exact version folder. Requires the source hash and verifies stored bytes.", Annotations: &mcp.ToolAnnotations{DestructiveHint: new(bool)}}, func(ctx context.Context, _ *mcp.CallToolRequest, in PlateChangeWrite) (*mcp.CallToolResult, Output, error) {
		if in.Folder < 1 {
			return nil, Output{}, fmt.Errorf("positive destination folder ID required")
		}
		data, p, err := readEditableLayout(ctx, c, in.ID)
		if err != nil {
			return nil, Output{}, err
		}
		if in.SourceSHA != digest(data) {
			return nil, Output{}, fmt.Errorf("source hash differs; preview again")
		}
		plan, edited, err := preparePlateChange(data, p, in.Change)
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
		return nil, Output{map[string]any{"copy": stored, "plan": plan}}, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "validate_project_geometry", Description: "Evaluate plate bounds, build height, exclusion rectangles, same-plate bounding-box proximity and available wipe-tower footprints. Unsupported conditions are reported as unknown.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, _ *mcp.CallToolRequest, in GeometryValidationInput) (*mcp.CallToolResult, Output, error) {
		data, p, err := readEditableLayout(ctx, c, in.ID)
		if err != nil {
			return nil, Output{}, err
		}
		layout, err := analysis.InspectProjectInstances(data, p)
		if err != nil {
			return nil, Output{}, err
		}
		result, err := analysis.ValidateProjectLayout(layout, p, in.Clearance)
		return nil, Output{result}, err
	})
}
