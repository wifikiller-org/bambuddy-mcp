package main

import (
	"context"
	"fmt"
	"maps"
	"math"
	"reflect"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const supplierPath = "/inventory/suppliers"

type SupplierID struct {
	ID int `json:"id" jsonschema:"exact supplier master ID"`
}

type SupplierFields struct {
	Website        *string `json:"website,omitempty" jsonschema:"supplier website; empty string clears it"`
	CustomerNumber *string `json:"customer_number,omitempty" jsonschema:"your customer number at the supplier; empty string clears it"`
	Note           *string `json:"note,omitempty" jsonschema:"supplier note; empty string clears it"`
}

type SupplierCreate struct {
	Name string `json:"name"`
	SupplierFields
}

type SupplierUpdate struct {
	SupplierID
	Name *string `json:"name,omitempty"`
	SupplierFields
}

type SupplierDelete struct {
	SupplierID
	DryRun bool `json:"dry_run,omitempty"`
}

func supplierInteger(value any, minimum int) (int, bool) {
	n, ok := value.(float64)
	if !ok || !finite(n) || n < float64(minimum) || n > (1<<53)-1 || math.Trunc(n) != n {
		return 0, false
	}
	return int(n), true
}

func validSupplierInventoryID(id int) bool {
	return id > 0 && uint64(id) < 1<<53
}

type supplierCatalog struct {
	rows []map[string]any
	byID map[int]map[string]any
}

func readSuppliers(ctx context.Context, c inventoryClient) (supplierCatalog, error) {
	rows, err := readProfileRows(ctx, c, supplierPath)
	if err != nil {
		return supplierCatalog{}, fmt.Errorf("read supplier catalog: %w", err)
	}
	out := supplierCatalog{rows: rows, byID: make(map[int]map[string]any, len(rows))}
	for _, row := range rows {
		id, validID := supplierInteger(row["id"], 1)
		_, validCount := supplierInteger(row["spool_count"], 0)
		name, validName := row["name"].(string)
		if !validID || !validCount || !validName || strings.TrimSpace(name) == "" || out.byID[id] != nil {
			return supplierCatalog{}, fmt.Errorf("invalid or duplicate supplier record")
		}
		out.byID[id] = row
	}
	return out, nil
}

func (s supplierCatalog) get(id int) (map[string]any, error) {
	if !validSupplierInventoryID(id) {
		return nil, fmt.Errorf("invalid supplier ID")
	}
	if row := s.byID[id]; row != nil {
		return row, nil
	}
	return nil, fmt.Errorf("supplier %d not found", id)
}

func (s supplierCatalog) checkName(name string, exceptID int) error {
	key := strings.ToLower(strings.TrimSpace(name))
	for _, row := range s.rows {
		if row["id"] != float64(exceptID) && strings.ToLower(strings.TrimSpace(textField(row, "name"))) == key {
			return fmt.Errorf("supplier name already exists (ID %.0f); reuse the exact supplier ID", row["id"])
		}
	}
	return nil
}

func supplierText(payload map[string]any, key string, value *string, maxLength int) error {
	if value == nil {
		return nil
	}
	s := strings.TrimSpace(*value)
	if utf8.RuneCountInString(s) > maxLength {
		return fmt.Errorf("%s exceeds %d characters", key, maxLength)
	}
	if s == "" {
		payload[key] = nil
	} else {
		payload[key] = s
	}
	return nil
}

func supplierPayload(name *string, fields SupplierFields) (map[string]any, error) {
	p := map[string]any{}
	if name != nil {
		s := strings.TrimSpace(*name)
		if s == "" || strings.Contains(s, ";") || utf8.RuneCountInString(s) > 200 {
			return nil, fmt.Errorf("supplier name must contain 1 to 200 characters and no semicolon")
		}
		p["name"] = s
	}
	for _, field := range []struct {
		key   string
		value *string
		max   int
	}{
		{"website", fields.Website, 500},
		{"customer_number", fields.CustomerNumber, 100},
		{"note", fields.Note, 500},
	} {
		if err := supplierText(p, field.key, field.value, field.max); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func supplierWrite(ctx context.Context, c inventoryClient, method, path string, payload any) (any, error) {
	response, err := c.JSON(ctx, method, path, payload)
	if err != nil {
		return nil, fmt.Errorf("supplier operation %s failed; check current state before retrying: %w", method, err)
	}
	return response, nil
}

func createSupplier(ctx context.Context, c inventoryClient, in SupplierCreate) (any, error) {
	payload, err := supplierPayload(&in.Name, in.SupplierFields)
	if err != nil {
		return nil, err
	}
	before, err := readSuppliers(ctx, c)
	if err != nil {
		return nil, err
	}
	if err := before.checkName(textField(payload, "name"), 0); err != nil {
		return nil, err
	}
	raw, err := supplierWrite(ctx, c, "POST", supplierPath, payload)
	if err != nil {
		return nil, err
	}
	row, ok := raw.(map[string]any)
	id, valid := supplierInteger(row["id"], 1)
	if !ok || !valid || before.byID[id] != nil {
		return nil, fmt.Errorf("supplier creation sent; response has no new exact supplier ID")
	}
	expected := map[string]any{"name": nil, "website": nil, "customer_number": nil, "note": nil, "spool_count": float64(0)}
	maps.Copy(expected, payload)
	return verifySupplier(ctx, c, id, expected)
}

func updateSupplier(ctx context.Context, c inventoryClient, in SupplierUpdate) (any, error) {
	payload, err := supplierPayload(in.Name, in.SupplierFields)
	if err != nil {
		return nil, err
	}
	if len(payload) == 0 {
		return nil, fmt.Errorf("provide at least one supplier field")
	}
	before, err := readSuppliers(ctx, c)
	if err != nil {
		return nil, err
	}
	row, err := before.get(in.ID)
	if err != nil {
		return nil, err
	}
	if in.Name != nil {
		if err := before.checkName(textField(payload, "name"), in.ID); err != nil {
			return nil, err
		}
	}
	if _, err := supplierWrite(ctx, c, "PATCH", fmt.Sprintf("%s/%d", supplierPath, in.ID), payload); err != nil {
		return nil, err
	}
	expected := maps.Clone(row)
	delete(expected, "updated_at")
	maps.Copy(expected, payload)
	return verifySupplier(ctx, c, in.ID, expected)
}

func verifySupplier(ctx context.Context, c inventoryClient, id int, expected map[string]any) (any, error) {
	after, err := readSuppliers(ctx, c)
	if err != nil {
		return nil, fmt.Errorf("supplier write sent; readback failed: %w", err)
	}
	row, err := after.get(id)
	if err != nil {
		return nil, fmt.Errorf("supplier write sent; readback failed: %w", err)
	}
	for key, value := range expected {
		if got, ok := row[key]; !ok || !reflect.DeepEqual(got, value) {
			return nil, fmt.Errorf("supplier write sent; readback differs in %s", key)
		}
	}
	return map[string]any{"supplier": row, "readback_verified": true}, nil
}

func deleteSupplier(ctx context.Context, c inventoryClient, in SupplierDelete) (any, error) {
	before, err := readSuppliers(ctx, c)
	if err != nil {
		return nil, err
	}
	row, err := before.get(in.ID)
	if err != nil {
		return nil, err
	}
	count, _ := supplierInteger(row["spool_count"], 0) // Validated by readSuppliers.
	if in.DryRun {
		return map[string]any{"supplier": row, "dry_run": true, "can_delete": count == 0}, nil
	}
	if count != 0 {
		return nil, fmt.Errorf("supplier %d has %d spool references; no deletion attempted", in.ID, count)
	}
	if _, err := supplierWrite(ctx, c, "DELETE", fmt.Sprintf("%s/%d", supplierPath, in.ID), nil); err != nil {
		return nil, err
	}
	after, err := readSuppliers(ctx, c)
	if err != nil {
		return nil, fmt.Errorf("supplier deletion sent; readback failed: %w", err)
	}
	if after.byID[in.ID] != nil {
		return nil, fmt.Errorf("supplier deletion sent; supplier %d still exists", in.ID)
	}
	return map[string]any{"id": in.ID, "deleted": true, "readback_verified": true}, nil
}

func registerSupplierWrite[T any](s *mcp.Server, tool *mcp.Tool, c inventoryClient, writes *sync.Mutex, fn func(context.Context, inventoryClient, T) (any, error)) {
	mcp.AddTool(s, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in T) (*mcp.CallToolResult, Output, error) {
		writes.Lock()
		defer writes.Unlock()
		v, err := fn(ctx, c, in)
		return nil, Output{v}, err
	})
}

func registerSuppliers(s *mcp.Server, c inventoryClient, writes *sync.Mutex) {
	mcp.AddTool(s, &mcp.Tool{Name: "list_suppliers", Description: "List native BamBuddy supplier masters and their active/archived spool reference counts."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ Empty) (*mcp.CallToolResult, Output, error) {
			catalog, err := readSuppliers(ctx, c)
			return nil, Output{catalog.rows}, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "get_supplier", Description: "Get a native BamBuddy supplier by exact master ID."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in SupplierID) (*mcp.CallToolResult, Output, error) {
			catalog, err := readSuppliers(ctx, c)
			if err != nil {
				return nil, Output{}, err
			}
			row, err := catalog.get(in.ID)
			return nil, Output{row}, err
		})
	registerSupplierWrite(s, &mcp.Tool{Name: "create_supplier", Description: "Create a distinct native supplier master and verify it by readback. An existing name is rejected with its exact ID."}, c, writes, createSupplier)
	registerSupplierWrite(s, &mcp.Tool{Name: "update_supplier", Description: "Update only explicit supplier master fields by ID; leaves spool references unchanged."}, c, writes, updateSupplier)
	registerSupplierWrite(s, &mcp.Tool{Name: "delete_supplier", Description: "Delete an unreferenced supplier with readback, or preview with dry_run. Active and archived references block deletion."}, c, writes, deleteSupplier)
	registerSpoolSuppliers(s, c, writes)
}
