package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

const projectsPath = "/projects"

type projectID struct {
	ProjectID int `json:"project_id" jsonschema:"Exact native project ID"`
}
type projectPage struct {
	Limit  int `json:"limit,omitempty" jsonschema:"Page size, default 20, maximum 100"`
	Offset int `json:"offset,omitempty" jsonschema:"Zero-based result offset"`
}
type projectListInput struct {
	projectPage
	Search     string `json:"search,omitempty" jsonschema:"Case-insensitive substring in name, description or tags"`
	Status     string `json:"status,omitempty" jsonschema:"active, completed or archived"`
	Sort       string `json:"sort,omitempty" jsonschema:"id, name or created_at, default id"`
	Descending bool   `json:"descending,omitempty"`
	ParentID   *int   `json:"parent_id,omitempty" jsonschema:"Filter by parent; 0 selects top-level projects"`
}

type projectFields struct {
	Description      *string  `json:"description,omitempty"`
	Color            *string  `json:"color,omitempty"`
	TargetCount      *int     `json:"target_count,omitempty" jsonschema:"Target plates"`
	TargetPartsCount *int     `json:"target_parts_count,omitempty" jsonschema:"Target printed parts"`
	TargetSets       *int     `json:"target_sets,omitempty" jsonschema:"Copies per file"`
	Notes            *string  `json:"notes,omitempty"`
	Tags             *string  `json:"tags,omitempty" jsonschema:"Comma-separated tags"`
	DueDate          *string  `json:"due_date,omitempty" jsonschema:"ISO 8601 datetime with optional timezone"`
	Priority         *string  `json:"priority,omitempty" jsonschema:"low, normal, high or urgent"`
	Budget           *float64 `json:"budget,omitempty"`
	ParentID         *int     `json:"parent_id,omitempty" jsonschema:"Parent project ID; use 0 on update to unlink"`
	URL              *string  `json:"url,omitempty" jsonschema:"HTTP or HTTPS project link"`
}
type projectCreate struct {
	Name string `json:"name"`
	projectFields
}
type projectUpdate struct {
	projectID
	projectFields
	Name        *string  `json:"name,omitempty"`
	Status      *string  `json:"status,omitempty" jsonschema:"active, completed or archived"`
	ClearFields []string `json:"clear_fields,omitempty" jsonschema:"Clear description, color, notes, target_sets, tags, due_date, budget, parent_id or url"`
}
type projectDelete struct {
	projectID
	Confirm bool `json:"confirm" jsonschema:"Confirm deletion of this exact project and its BOM and detachment of associated records"`
}

type projectRecord map[string]json.RawMessage

func projectNullableID(record projectRecord, key string) (int, error) {
	raw, ok := record[key]
	var id *int
	if !ok || json.Unmarshal(raw, &id) != nil {
		return 0, fmt.Errorf("missing or invalid %s", key)
	}
	if id == nil {
		return 0, nil
	}
	if *id < 1 {
		return 0, fmt.Errorf("invalid %s", key)
	}
	return *id, nil
}

func projectValue[T any](record projectRecord, key string) (value T) {
	_ = json.Unmarshal(record[key], &value)
	return
}

func nativePath(id int) string { return fmt.Sprintf("%s/%d", projectsPath, id) }

func registerProjectTool[I any](s *mcp.Server, name, description string, readOnly, destructive bool, run func(context.Context, I) (any, error), configure ...func(*mcp.Tool)) {
	tool := &mcp.Tool{Name: name, Description: description, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly, DestructiveHint: &destructive}}
	for _, option := range configure {
		option(tool)
	}
	mcp.AddTool(s, tool, func(ctx context.Context, _ *mcp.CallToolRequest, input I) (*mcp.CallToolResult, Output, error) {
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		if !readOnly {
			libraryWrites.Lock()
			defer libraryWrites.Unlock()
			if err := ctx.Err(); err != nil {
				return nil, Output{}, err
			}
		}
		value, err := run(ctx, input)
		var httpErr *bambuddy.HTTPError
		if errors.As(err, &httpErr) {
			return nil, Output{map[string]any{"state": "api_error", "http_status": httpErr.Status, "message": err.Error()}}, nil
		}
		return nil, Output{value}, err
	})
}

func projectRead(ctx context.Context, c *bambuddy.Client, path string, id int) (projectRecord, error) {
	if id < 1 {
		return nil, fmt.Errorf("ID must be positive")
	}
	var record projectRecord
	if err := c.DecodeJSON(ctx, "GET", path, nil, &record); err != nil {
		return nil, err
	}
	if projectValue[int](record, "id") != id {
		return nil, fmt.Errorf("readback returned a different or missing ID for %d", id)
	}
	return record, nil
}

func projectGet(ctx context.Context, c *bambuddy.Client, id int) (projectRecord, error) {
	return projectRead(ctx, c, nativePath(id), id)
}

func (p projectPage) bounds() (int, int, error) {
	if p.Limit == 0 {
		p.Limit = 20
	}
	if p.Limit < 1 || p.Limit > 100 || p.Offset < 0 || p.Offset > int(^uint(0)>>1)-101 {
		return 0, 0, fmt.Errorf("invalid limit or offset")
	}
	return p.Limit, p.Offset, nil
}

func projectResults(rows []projectRecord, limit, offset int, upstreamPaged bool) any {
	start := 0
	if !upstreamPaged {
		start = min(offset, len(rows))
	}
	end := min(start+limit, len(rows))
	var next *int
	if end < len(rows) {
		n := offset + limit
		next = &n
	}
	return map[string]any{"items": append([]projectRecord{}, rows[start:end]...), "offset": offset, "next_offset": next}
}

func projectRows(ctx context.Context, c *bambuddy.Client, path string) ([]projectRecord, error) {
	var rows []projectRecord
	if err := c.DecodeJSON(ctx, "GET", path, nil, &rows); err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, fmt.Errorf("expected an array from BamBuddy")
	}
	return rows, nil
}

func projectObject(value any) (map[string]any, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var payload map[string]any
	err = json.Unmarshal(data, &payload)
	return payload, err
}

func projectStatusValid(value string) bool {
	return slices.Contains([]string{"active", "completed", "archived"}, value)
}

func projectPayload(fields projectFields, value any) (map[string]any, error) {
	if fields.Priority != nil && !slices.Contains([]string{"low", "normal", "high", "urgent"}, *fields.Priority) {
		return nil, fmt.Errorf("invalid priority")
	}
	if fields.DueDate != nil {
		if _, err := projectDate(*fields.DueDate); err != nil {
			return nil, err
		}
	}
	payload, err := projectObject(value)
	if err != nil {
		return nil, err
	}
	if fields.DueDate != nil {
		date, _ := projectDate(*fields.DueDate)
		payload["due_date"] = date.UTC().Format("2006-01-02T15:04:05.000000")
	}
	if fields.URL != nil {
		link := strings.TrimSpace(*fields.URL)
		if link != "" && !strings.HasPrefix(strings.ToLower(link), "http://") && !strings.HasPrefix(strings.ToLower(link), "https://") {
			return nil, fmt.Errorf("url must start with http:// or https://")
		}
		if link == "" {
			payload["url"] = nil
		} else {
			payload["url"] = link
		}
	}
	if fields.ParentID != nil && *fields.ParentID < 0 {
		return nil, fmt.Errorf("invalid parent_id")
	}
	return payload, nil
}

func projectDate(value string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02"} {
		if date, err := time.Parse(layout, value); err == nil {
			return date, nil
		}
	}
	return time.Time{}, fmt.Errorf("expected an ISO 8601 datetime")
}

func projectMatches(observed projectRecord, expected map[string]any) error {
	for field, want := range expected {
		raw, exists := observed[field]
		var got any
		if !exists || json.Unmarshal(raw, &got) != nil {
			return fmt.Errorf("missing readback field %s", field)
		}
		encoded, err := json.Marshal(want)
		if err != nil {
			return fmt.Errorf("invalid expected readback field %s: %w", field, err)
		}
		var normalized any
		if err := json.Unmarshal(encoded, &normalized); err != nil {
			return fmt.Errorf("invalid expected readback field %s: %w", field, err)
		}
		want = normalized
		if field == "due_date" && got != nil && want != nil {
			gotDate, _ := got.(string)
			wantDate, _ := want.(string)
			g, e1 := projectDate(gotDate)
			w, e2 := projectDate(wantDate)
			if e1 == nil && e2 == nil && g.Equal(w) {
				continue
			}
		}
		if !reflect.DeepEqual(got, want) {
			return fmt.Errorf("readback differs for %s", field)
		}
	}
	return nil
}

func projectEvidence(id int, observed any, err error) map[string]any {
	result := map[string]any{"id": id, "state": "verified", "observed": observed}
	if err != nil {
		result["state"] = "unverified"
		result["message"] = err.Error()
		var api *bambuddy.HTTPError
		if errors.As(err, &api) {
			result["http_status"] = api.Status
		}
	}
	return result
}

func projectCreated(ctx context.Context, c *bambuddy.Client, path string, input any, expected map[string]any) (any, error) {
	var response projectRecord
	if err := c.DecodeJSON(ctx, "POST", path, input, &response); err != nil {
		return projectEvidence(0, nil, err), nil
	}
	id := projectValue[int](response, "id")
	got, err := projectGet(ctx, c, id)
	if err == nil {
		err = projectMatches(got, expected)
	}
	return projectEvidence(id, got, err), nil
}

var projectNullableFields = []string{"target_sets", "tags", "due_date", "budget", "parent_id", "url"}

func (in *projectUpdate) UnmarshalJSON(data []byte) error {
	type plain projectUpdate
	if err := json.Unmarshal(data, (*plain)(in)); err != nil {
		return err
	}
	var fields projectRecord
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for _, field := range projectNullableFields {
		if string(fields[field]) == "null" {
			in.ClearFields = append(in.ClearFields, field)
		}
	}
	return nil
}

func projectUpdateSchema(tool *mcp.Tool) {
	schema, err := jsonschema.For[projectUpdate](nil)
	if err != nil {
		panic(err)
	}
	for field, property := range schema.Properties {
		nullable := slices.Contains(projectNullableFields, field)
		hasNull := slices.Contains(property.Types, "null")
		if nullable && !hasNull {
			property.Types = []string{property.Type, "null"}
			property.Type = ""
		} else if !nullable && hasNull {
			property.Types = slices.DeleteFunc(property.Types, func(kind string) bool { return kind == "null" })
			if len(property.Types) == 1 {
				property.Type = property.Types[0]
				property.Types = nil
			}
		}
	}
	tool.InputSchema = schema
}

func projectDeleted(err error) bool {
	var api *bambuddy.HTTPError
	return errors.As(err, &api) && api.Status == 404
}

func registerNativeProjects(s *mcp.Server, c *bambuddy.Client) {
	registerProjectTool(s, "list_projects", "List native BamBuddy projects. Filter by status, parent or text and page the sorted results.", true, false, func(ctx context.Context, in projectListInput) (any, error) {
		limit, offset, err := in.bounds()
		if err != nil {
			return nil, err
		}
		if in.Status != "" && !projectStatusValid(in.Status) {
			return nil, fmt.Errorf("invalid status")
		}
		if in.Sort != "" && !slices.Contains([]string{"id", "name", "created_at"}, in.Sort) {
			return nil, fmt.Errorf("invalid sort")
		}
		if in.ParentID != nil && *in.ParentID < 0 {
			return nil, fmt.Errorf("invalid parent_id")
		}
		path := projectsPath + "/"
		if in.Status != "" {
			path += "?status=" + url.QueryEscape(in.Status)
		}
		rows, err := projectRows(ctx, c, path)
		if err != nil {
			return nil, err
		}
		query := strings.ToLower(strings.TrimSpace(in.Search))
		rows = slices.DeleteFunc(rows, func(row projectRecord) bool {
			if in.ParentID != nil && projectValue[int](row, "parent_id") != *in.ParentID {
				return true
			}
			for _, field := range []string{"name", "description", "tags"} {
				if strings.Contains(strings.ToLower(projectValue[string](row, field)), query) {
					return false
				}
			}
			return true
		})
		slices.SortFunc(rows, func(a, b projectRecord) int {
			order := 0
			if in.Sort == "name" || in.Sort == "created_at" {
				order = strings.Compare(projectValue[string](a, in.Sort), projectValue[string](b, in.Sort))
			}
			if order == 0 {
				order = cmp.Compare(projectValue[int](a, "id"), projectValue[int](b, "id"))
			}
			if in.Descending {
				return -order
			}
			return order
		})
		return projectResults(rows, limit, offset, false), nil
	})
	registerProjectTool(s, "get_project", "Read a native project by ID, including metadata, cover reference, children, progress, costs and statistics.", true, false, func(ctx context.Context, in projectID) (any, error) { return projectGet(ctx, c, in.ProjectID) })
	registerProjectTool(s, "create_project", "Create a native project and verify its supplied fields with a separate read.", false, false, func(ctx context.Context, in projectCreate) (any, error) {
		if strings.TrimSpace(in.Name) == "" {
			return nil, fmt.Errorf("name is required")
		}
		payload, err := projectPayload(in.projectFields, in)
		if err != nil {
			return nil, err
		}
		if in.ParentID != nil && *in.ParentID < 1 {
			return nil, fmt.Errorf("parent_id must be positive on create")
		}
		expected := map[string]any{"status": "active", "priority": "normal"}
		for field, value := range payload {
			expected[field] = value
		}
		return projectCreated(ctx, c, projectsPath+"/", payload, expected)
	})
	registerProjectTool(s, "update_project", "Patch supplied native project fields. Empty text is preserved. Use clear_fields for fields that support clearing.", false, true, func(ctx context.Context, in projectUpdate) (any, error) {
		if in.ProjectID < 1 {
			return nil, fmt.Errorf("project_id must be positive")
		}
		if in.Name != nil && strings.TrimSpace(*in.Name) == "" {
			return nil, fmt.Errorf("name must not be blank")
		}
		if in.Status != nil && !projectStatusValid(*in.Status) {
			return nil, fmt.Errorf("invalid status")
		}
		payload, err := projectPayload(in.projectFields, in)
		if err != nil {
			return nil, err
		}
		delete(payload, "project_id")
		delete(payload, "clear_fields")
		for _, field := range in.ClearFields {
			if _, ok := payload[field]; ok {
				return nil, fmt.Errorf("field %s is both set and cleared", field)
			}
			switch field {
			case "description", "color", "notes":
				payload[field] = ""
			case "target_sets", "tags", "due_date", "budget", "url":
				payload[field] = nil
			case "parent_id":
				payload[field] = 0
			default:
				return nil, fmt.Errorf("field %s cannot be cleared", field)
			}
		}
		if len(payload) == 0 {
			return nil, fmt.Errorf("no project fields supplied")
		}
		path := nativePath(in.ProjectID)
		_, writeErr := c.JSON(ctx, "PATCH", path, payload)
		if payload["parent_id"] == 0 || payload["parent_id"] == float64(0) {
			payload["parent_id"] = nil
		}
		got, err := projectGet(ctx, c, in.ProjectID)
		if err == nil {
			err = projectMatches(got, payload)
		}
		return projectEvidence(in.ProjectID, got, errors.Join(writeErr, err)), nil
	}, projectUpdateSchema)
	registerProjectTool(s, "delete_project", "Delete a project by exact ID and confirm=true. BOM rows are deleted, child projects are reparented and associated records are detached.", false, true, func(ctx context.Context, in projectDelete) (any, error) {
		if !in.Confirm {
			return nil, fmt.Errorf("confirm must be true")
		}
		if _, err := projectGet(ctx, c, in.ProjectID); err != nil {
			return nil, err
		}
		_, writeErr := c.JSON(ctx, "DELETE", nativePath(in.ProjectID), nil)
		after, err := projectGet(ctx, c, in.ProjectID)
		if projectDeleted(err) {
			return projectEvidence(in.ProjectID, map[string]bool{"exists": false}, writeErr), nil
		}
		if err == nil {
			err = fmt.Errorf("project still exists")
		}
		return projectEvidence(in.ProjectID, after, errors.Join(writeErr, err)), nil
	})
	registerProjectMedia(s, c)
	registerProjectLinks(s, c)
	registerProjectExtras(s, c)
}
