package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type bomFields struct {
	QuantityNeeded *int     `json:"quantity_needed,omitempty"`
	UnitPrice      *float64 `json:"unit_price,omitempty" jsonschema:"On update, 0 clears the unit price"`
	SourcingURL    *string  `json:"sourcing_url,omitempty" jsonschema:"Empty string clears the sourcing URL on update"`
	ArchiveID      *int     `json:"archive_id,omitempty" jsonschema:"Existing archive ID; 0 clears the association"`
	STLFilename    *string  `json:"stl_filename,omitempty" jsonschema:"Empty string clears the filename on update"`
	Remarks        *string  `json:"remarks,omitempty" jsonschema:"Empty string clears remarks on update"`
}
type bomCreate struct {
	projectID
	bomFields
	Name string `json:"name"`
}
type bomID struct {
	projectID
	ItemID int `json:"item_id"`
}
type bomUpdate struct {
	bomID
	bomFields
	Name             *string `json:"name,omitempty"`
	QuantityAcquired *int    `json:"quantity_acquired,omitempty"`
}
type projectTemplateInput struct {
	TemplateID int     `json:"template_id"`
	Name       *string `json:"name,omitempty" jsonschema:"Optional name for the new project"`
}
type projectTimelineInput struct {
	projectID
	Limit int `json:"limit,omitempty" jsonschema:"Maximum events, default 50, at most 100"`
}
type projectRunInput struct {
	projectPrint
	Limit  int `json:"limit,omitempty" jsonschema:"Maximum runs, default 50, at most 100"`
	Offset int `json:"offset,omitempty"`
}

func bomRead(ctx context.Context, c *bambuddy.Client, project, item int) (projectRecord, error) {
	if project < 1 || item < 1 {
		return nil, fmt.Errorf("project_id and item_id must be positive")
	}
	rows, err := projectRows(ctx, c, nativePath(project)+"/bom")
	if err != nil {
		return nil, err
	}
	var found projectRecord
	for _, row := range rows {
		if projectValue[int](row, "id") != item {
			continue
		}
		if found != nil || projectValue[int](row, "project_id") != project {
			return nil, fmt.Errorf("ambiguous BOM item identity")
		}
		found = row
	}
	return found, nil
}

func verifyBOM(ctx context.Context, c *bambuddy.Client, project, item int, expected map[string]any, writeErr error) (any, error) {
	got, err := bomRead(ctx, c, project, item)
	if err == nil {
		if got == nil {
			err = fmt.Errorf("BOM item is missing")
		} else {
			err = projectMatches(got, expected)
		}
	}
	return projectEvidence(item, got, errors.Join(writeErr, err)), nil
}

func registerProjectExtras(s *mcp.Server, c *bambuddy.Client) {
	registerProjectTool(s, "list_project_bom", "List the native project's bill of materials, acquired quantities, prices and completion.", true, false, func(ctx context.Context, in projectRelatedList) (any, error) {
		return relatedList(ctx, c, in, nativePath(in.ProjectID)+"/bom", false)
	})
	registerProjectTool(s, "add_project_bom_item", "Create a bill of materials item and verify supplied fields.", false, false, func(ctx context.Context, in bomCreate) (any, error) {
		if in.ProjectID < 1 || strings.TrimSpace(in.Name) == "" {
			return nil, fmt.Errorf("positive project_id and name required")
		}
		input, err := projectObject(in)
		if err != nil {
			return nil, err
		}
		delete(input, "project_id")
		var ack projectRecord
		if err = c.DecodeJSON(ctx, "POST", nativePath(in.ProjectID)+"/bom", input, &ack); err != nil {
			return projectEvidence(0, nil, err), nil
		}
		if input["archive_id"] == float64(0) {
			input["archive_id"] = nil
		}
		return verifyBOM(ctx, c, in.ProjectID, projectValue[int](ack, "id"), input, nil)
	})
	registerProjectTool(s, "update_project_bom_item", "Patch supplied BOM fields including acquired quantity. Use zero or empty values as documented to clear optional fields.", false, true, func(ctx context.Context, in bomUpdate) (any, error) {
		if in.ProjectID < 1 || in.ItemID < 1 {
			return nil, fmt.Errorf("project_id and item_id must be positive")
		}
		if in.Name != nil && strings.TrimSpace(*in.Name) == "" {
			return nil, fmt.Errorf("name must not be blank")
		}
		payload, err := projectObject(in)
		if err != nil {
			return nil, err
		}
		delete(payload, "project_id")
		delete(payload, "item_id")
		if len(payload) == 0 {
			return nil, fmt.Errorf("no BOM fields supplied")
		}
		path := fmt.Sprintf("%s/bom/%d", nativePath(in.ProjectID), in.ItemID)
		_, writeErr := c.JSON(ctx, "PATCH", path, payload)
		for _, field := range []string{"unit_price", "archive_id", "sourcing_url", "stl_filename", "remarks"} {
			if payload[field] == float64(0) || payload[field] == "" {
				payload[field] = nil
			}
		}
		return verifyBOM(ctx, c, in.ProjectID, in.ItemID, payload, writeErr)
	})
	registerProjectTool(s, "delete_project_bom_item", "Delete a BOM item by exact project and item IDs. Verify absence separately.", false, true, func(ctx context.Context, in bomID) (any, error) {
		before, err := bomRead(ctx, c, in.ProjectID, in.ItemID)
		if err != nil {
			return nil, err
		}
		if before == nil {
			return nil, fmt.Errorf("BOM item not found")
		}
		_, writeErr := c.JSON(ctx, "DELETE", fmt.Sprintf("%s/bom/%d", nativePath(in.ProjectID), in.ItemID), nil)
		after, err := bomRead(ctx, c, in.ProjectID, in.ItemID)
		if err == nil && after != nil {
			err = fmt.Errorf("BOM item still exists")
		}
		return projectEvidence(in.ItemID, after, errors.Join(writeErr, err)), nil
	})
	registerProjectTool(s, "list_project_templates", "Page through native project templates.", true, false, func(ctx context.Context, in projectPage) (any, error) {
		limit, offset, err := in.bounds()
		if err != nil {
			return nil, err
		}
		rows, err := projectRows(ctx, c, projectsPath+"/templates")
		if err != nil {
			return nil, err
		}
		return projectResults(rows, limit, offset, false), nil
	})
	registerProjectTool(s, "create_project_template", "Create a template from a project's reusable fields and BOM.", false, false, func(ctx context.Context, in projectID) (any, error) {
		source, err := projectGet(ctx, c, in.ProjectID)
		if err != nil {
			return nil, err
		}
		expected := templateFields(source)
		expected["name"] = projectValue[string](source, "name") + " (Template)"
		expected["is_template"] = true
		expected["template_source_id"] = in.ProjectID
		return createTemplateCopy(ctx, c, in.ProjectID, nativePath(in.ProjectID)+"/create-template", expected)
	})
	registerProjectTool(s, "create_project_from_template", "Create a project from a template by exact template ID, copying reusable fields and BOM.", false, false, func(ctx context.Context, in projectTemplateInput) (any, error) {
		source, err := projectGet(ctx, c, in.TemplateID)
		if err != nil {
			return nil, err
		}
		if !projectValue[bool](source, "is_template") {
			return nil, fmt.Errorf("source is not a template")
		}
		path := fmt.Sprintf("%s/from-template/%d", projectsPath, in.TemplateID)
		expected := templateFields(source)
		expected["name"] = strings.ReplaceAll(projectValue[string](source, "name"), " (Template)", "")
		if in.Name != nil {
			if strings.TrimSpace(*in.Name) == "" {
				return nil, fmt.Errorf("name must not be blank")
			}
			path += "?name=" + url.QueryEscape(*in.Name)
			expected["name"] = *in.Name
		}
		expected["is_template"] = false
		expected["template_source_id"] = in.TemplateID
		return createTemplateCopy(ctx, c, in.TemplateID, path, expected)
	})
	registerProjectTool(s, "get_project_timeline", "Read recent project timeline events. This tool only reads existing events.", true, false, func(ctx context.Context, in projectTimelineInput) (any, error) {
		if in.ProjectID < 1 {
			return nil, fmt.Errorf("project_id must be positive")
		}
		if in.Limit == 0 {
			in.Limit = 50
		}
		if in.Limit < 1 || in.Limit > 100 {
			return nil, fmt.Errorf("invalid limit")
		}
		return projectRows(ctx, c, fmt.Sprintf("%s/timeline?limit=%d", nativePath(in.ProjectID), in.Limit))
	})
	registerProjectTool(s, "get_project_print_runs", "Read historical runs for an archive currently associated with the project.", true, false, func(ctx context.Context, in projectRunInput) (any, error) {
		if in.ProjectID < 1 {
			return nil, fmt.Errorf("project_id must be positive")
		}
		if in.Limit == 0 {
			in.Limit = 50
		}
		if in.Limit < 1 || in.Limit > 100 || in.Offset < 0 {
			return nil, fmt.Errorf("invalid limit or offset")
		}
		path := fmt.Sprintf("/archives/%d", in.ArchiveID)
		archive, err := projectRead(ctx, c, path, in.ArchiveID)
		if err != nil {
			return nil, err
		}
		if projectValue[int](archive, "project_id") != in.ProjectID {
			return nil, fmt.Errorf("archive does not belong to project")
		}
		var runs struct {
			Items []projectRecord `json:"items"`
			Total int             `json:"total"`
		}
		if err = c.DecodeJSON(ctx, "GET", path+"/runs", nil, &runs); err != nil {
			return nil, err
		}
		if runs.Items == nil || runs.Total != len(runs.Items) {
			return nil, fmt.Errorf("unexpected archive runs response")
		}
		return projectResults(runs.Items, in.Limit, in.Offset, false), nil
	})
	registerProjectTransfers(s, c)
}

func templateFields(source projectRecord) map[string]any {
	expected := map[string]any{}
	for _, field := range []string{"description", "color", "target_count", "target_parts_count", "target_sets", "notes", "tags", "priority", "budget", "url"} {
		expected[field] = projectValue[any](source, field)
	}
	return expected
}

func createTemplateCopy(ctx context.Context, c *bambuddy.Client, source int, path string, expected map[string]any) (any, error) {
	bom, err := projectRows(ctx, c, nativePath(source)+"/bom")
	if err != nil {
		return nil, err
	}
	var ack projectRecord
	if err = c.DecodeJSON(ctx, "POST", path, nil, &ack); err != nil {
		return projectEvidence(0, nil, err), nil
	}
	id := projectValue[int](ack, "id")
	got, err := projectGet(ctx, c, id)
	if err == nil {
		err = projectMatches(got, expected)
	}
	if err == nil {
		wants := make([]map[string]any, 0, len(bom))
		for _, row := range bom {
			item := map[string]any{"quantity_acquired": 0, "archive_id": nil}
			for _, k := range []string{"name", "quantity_needed", "unit_price", "sourcing_url", "stl_filename", "remarks"} {
				item[k] = projectValue[any](row, k)
			}
			wants = append(wants, item)
		}
		err = verifyImportedBOM(ctx, c, id, wants)
	}
	return projectEvidence(id, got, err), nil
}
