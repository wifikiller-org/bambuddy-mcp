package main

import (
	"context"
	"fmt"
	"maps"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type SpoolSupplierID struct {
	SpoolID    int `json:"spool_id" jsonschema:"exact native inventory spool ID"`
	SupplierID int `json:"supplier_id" jsonschema:"exact supplier master ID, not link ID"`
}

type SpoolSupplierInput struct {
	SpoolSupplierID
	ArticleNumber      *string  `json:"supplier_article_number,omitempty" jsonschema:"supplier SKU; empty string clears it"`
	QuotedPrice        *float64 `json:"quoted_price_per_kg,omitempty" jsonschema:"comparison quote in EUR/kg, not the actual purchase cost"`
	ClearQuotedPrice   bool     `json:"clear_quoted_price,omitempty" jsonschema:"explicitly clear the comparison quote"`
	IsPurchaseSource   *bool    `json:"is_purchase_source,omitempty" jsonschema:"whether this supplier sold this exact spool; cannot implicitly demote another supplier"`
	GrossPurchasePrice *string  `json:"gross_purchase_price_eur,omitempty" jsonschema:"confirmed gross EUR price for one spool including VAT and item discounts, decimal string such as 14.99; omit if unknown"`
}

type SpoolSuppliersBatch struct {
	Spools []SpoolSupplierInput `json:"spools" jsonschema:"1 to 32 entries with distinct spool IDs"`
	DryRun bool                 `json:"dry_run,omitempty"`
}

type spoolSupplierResult struct {
	SpoolSupplierID
	Status            string         `json:"status"`
	Error             string         `json:"error,omitempty"`
	AttemptedStep     string         `json:"attempted_step,omitempty"`
	VerifiedSteps     []string       `json:"verified_steps,omitempty"`
	ReadbackVerified  bool           `json:"readback_verified"`
	LinksChange       bool           `json:"links_change"`
	PriceChange       bool           `json:"price_change"`
	LabelWeight       *int           `json:"label_weight,omitempty"`
	PreviousCostPerKg *float64       `json:"previous_cost_per_kg"`
	CostPerKg         *float64       `json:"cost_per_kg"`
	GrossPriceEUR     *string        `json:"gross_purchase_price_eur,omitempty"`
	Supplier          map[string]any `json:"supplier,omitempty"`
	PlannedSupplier   map[string]any `json:"planned_supplier,omitempty"`
}

type supplierLinkSet map[int]map[string]any

type spoolSupplierState struct {
	path    string
	row     map[string]any
	rows    []map[string]any
	links   supplierLinkSet
	presets map[float64]map[string]any
}

var grossEURPattern = regexp.MustCompile(`^[0-9]+(\.[0-9]{1,2})?$`)

func purchaseCostPerKg(gross string, label int) (float64, error) {
	if !grossEURPattern.MatchString(gross) || label <= 0 {
		return 0, fmt.Errorf("gross purchase price must be a nonnegative EUR decimal string with at most two fractional digits and a positive nominal fill weight")
	}
	whole, fraction, _ := strings.Cut(gross, ".")
	fraction = (fraction + "00")[:2]
	cents, err := strconv.ParseInt(whole+fraction, 10, 64)
	if err != nil || cents > math.MaxInt64/1000 {
		return 0, fmt.Errorf("gross purchase price is outside the supported range")
	}
	numerator, denominator := cents*1000, int64(label)
	perKg, remainder := numerator/denominator, numerator%denominator
	if remainder >= denominator-remainder {
		perKg++
	}
	if perKg > 1<<52 {
		return 0, fmt.Errorf("calculated cost_per_kg is outside the supported range")
	}
	return float64(perKg) / 100, nil
}

func parseSupplierLinks(value any) ([]map[string]any, supplierLinkSet, error) {
	rows, err := profileRows(value)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid spool suppliers: %w", err)
	}
	links := make(supplierLinkSet, len(rows))
	purchaseSources := 0
	for _, row := range rows {
		supplierID, validID := supplierInteger(row["supplier_id"], 1)
		_, validLinkID := supplierInteger(row["id"], 1)
		_, validName := row["supplier_name"].(string)
		article, articlePresent := row["supplier_article_number"]
		_, validArticle := article.(string)
		quote, quotePresent := row["quoted_price_per_kg"]
		price, validQuote := quote.(float64)
		source, validSource := row["is_purchase_source"].(bool)
		if !validID || !validLinkID || !validName || links[supplierID] != nil || !articlePresent || (article != nil && !validArticle) ||
			!quotePresent || (quote != nil && (!validQuote || !finite(price) || price < 0)) || !validSource {
			return nil, nil, fmt.Errorf("invalid or duplicate supplier link")
		}
		if source {
			purchaseSources++
		}
		links[supplierID] = map[string]any{"supplier_id": row["supplier_id"], "supplier_article_number": article, "quoted_price_per_kg": quote, "is_purchase_source": source}
	}
	if purchaseSources > 1 {
		return nil, nil, fmt.Errorf("spool already has multiple purchase sources")
	}
	return rows, links, nil
}

func readSpoolSupplierState(ctx context.Context, c inventoryClient, id int) (spoolSupplierState, error) {
	path, row, err := activeSpool(ctx, c, id)
	if err != nil {
		return spoolSupplierState{}, err
	}
	if _, ok := row["archived_at"]; !ok || row["id"] != float64(id) {
		return spoolSupplierState{}, fmt.Errorf("invalid spool ID or archive state in response")
	}
	rows, links, err := parseSupplierLinks(row["suppliers"])
	if err != nil {
		return spoolSupplierState{}, err
	}
	presets, err := spoolFilamentPresetSnapshot(ctx, c, path)
	if err != nil {
		return spoolSupplierState{}, fmt.Errorf("read spool filament presets: %w", err)
	}
	return spoolSupplierState{path: path, row: row, rows: rows, links: links, presets: presets}, nil
}

func readSupplierSpoolCost(row map[string]any) (*float64, error) {
	raw, present := row["cost_per_kg"]
	if present && raw == nil {
		return nil, nil
	}
	price, ok := raw.(float64)
	if !ok || !finite(price) || price < 0 {
		return nil, fmt.Errorf("invalid cost_per_kg in spool response")
	}
	return &price, nil
}

type spoolSupplierPlan struct {
	before spoolSupplierState
	links  supplierLinkSet
}

func planSpoolSupplier(ctx context.Context, c inventoryClient, catalog supplierCatalog, in SpoolSupplierInput, operation string, result *spoolSupplierResult) (spoolSupplierPlan, error) {
	if _, err := catalog.get(in.SupplierID); err != nil {
		return spoolSupplierPlan{}, err
	}
	before, err := readSpoolSupplierState(ctx, c, in.SpoolID)
	if err != nil {
		return spoolSupplierPlan{}, fmt.Errorf("spool preflight: %w", err)
	}
	oldPrice, err := readSupplierSpoolCost(before.row)
	if err != nil {
		return spoolSupplierPlan{}, err
	}
	result.PreviousCostPerKg, result.CostPerKg = oldPrice, oldPrice
	label, validLabel := supplierInteger(before.row["label_weight"], 0)
	if !validLabel {
		return spoolSupplierPlan{}, fmt.Errorf("invalid nominal fill weight in spool response")
	}
	result.LabelWeight = &label
	links := maps.Clone(before.links)
	target, exists := links[in.SupplierID]
	switch {
	case operation == "remove":
		if !exists {
			return spoolSupplierPlan{}, fmt.Errorf("supplier %d is not assigned to this spool", in.SupplierID)
		}
		delete(links, in.SupplierID)
	default:
		if operation == "update" && !exists {
			return spoolSupplierPlan{}, fmt.Errorf("supplier %d is not assigned to this spool", in.SupplierID)
		}
		target = maps.Clone(target)
		if !exists {
			target = map[string]any{"supplier_id": float64(in.SupplierID), "supplier_article_number": nil, "quoted_price_per_kg": nil, "is_purchase_source": false}
		}
		if err := supplierText(target, "supplier_article_number", in.ArticleNumber, 100); err != nil {
			return spoolSupplierPlan{}, err
		}
		if in.QuotedPrice != nil {
			if in.ClearQuotedPrice || !finite(*in.QuotedPrice) || *in.QuotedPrice < 0 {
				return spoolSupplierPlan{}, fmt.Errorf("quoted_price_per_kg must be finite and nonnegative, and cannot be set and cleared together")
			}
			target["quoted_price_per_kg"] = *in.QuotedPrice
		} else if in.ClearQuotedPrice {
			target["quoted_price_per_kg"] = nil
		}
		if in.IsPurchaseSource != nil {
			target["is_purchase_source"] = *in.IsPurchaseSource
		}
		if target["is_purchase_source"] == true {
			for id, link := range links {
				if id != in.SupplierID && link["is_purchase_source"] == true {
					return spoolSupplierPlan{}, fmt.Errorf("supplier %d is the current purchase source; explicitly demote it before changing sources", id)
				}
			}
		}
		if in.GrossPurchasePrice != nil {
			if target["is_purchase_source"] != true {
				return spoolSupplierPlan{}, fmt.Errorf("a purchase price requires this supplier to be the spool's purchase source")
			}
			price, err := purchaseCostPerKg(*in.GrossPurchasePrice, label)
			if err != nil {
				return spoolSupplierPlan{}, err
			}
			result.CostPerKg, result.GrossPriceEUR = &price, in.GrossPurchasePrice
		}
		links[in.SupplierID] = target
	}
	result.PriceChange = !reflect.DeepEqual(oldPrice, result.CostPerKg)
	result.LinksChange = !reflect.DeepEqual(before.links, links)
	return spoolSupplierPlan{before: before, links: links}, nil
}

func sameSupplierSpool(before, after spoolSupplierState, changed string) bool {
	if !reflect.DeepEqual(before.presets, after.presets) {
		return false
	}
	a, b := maps.Clone(before.row), maps.Clone(after.row)
	if changed != "" {
		delete(a, "updated_at")
		delete(b, "updated_at")
		delete(a, changed)
		delete(b, changed)
	}
	// Link ordering is not part of the upstream contract. Compare full records
	// by supplier ID, except after the PUT that recreates link IDs.
	if changed != "suppliers" {
		index := func(rows []map[string]any) map[any]map[string]any {
			out := make(map[any]map[string]any, len(rows))
			for _, row := range rows {
				out[row["supplier_id"]] = row
			}
			return out
		}
		a["suppliers"], b["suppliers"] = index(before.rows), index(after.rows)
	}
	return reflect.DeepEqual(a, b)
}

func applySpoolSupplier(ctx context.Context, c inventoryClient, plan spoolSupplierPlan, result *spoolSupplierResult) error {
	state := plan.before
	write := func(method, path, field string, payload any, matches func(spoolSupplierState) bool) error {
		fresh, err := readSpoolSupplierState(ctx, c, result.SpoolID)
		if err != nil {
			return fmt.Errorf("%s recheck failed: %w", field, err)
		}
		if !sameSupplierSpool(state, fresh, "") {
			return fmt.Errorf("spool changed before %s write", field)
		}
		result.AttemptedStep = field
		if _, err := supplierWrite(ctx, c, method, path, payload); err != nil {
			return err
		}
		after, err := readSpoolSupplierState(ctx, c, result.SpoolID)
		if err != nil {
			return fmt.Errorf("%s write sent; readback failed: %w", field, err)
		}
		if !matches(after) || !sameSupplierSpool(fresh, after, field) {
			return fmt.Errorf("%s write sent; readback differs in requested data or protected spool metadata", field)
		}
		result.VerifiedSteps = append(result.VerifiedSteps, field)
		state = after
		return nil
	}
	if result.LinksChange {
		payload := make([]map[string]any, 0, len(plan.links))
		for _, id := range slices.Sorted(maps.Keys(plan.links)) {
			payload = append(payload, plan.links[id])
		}
		if err := write("PUT", state.path+"/suppliers", "suppliers", payload, func(after spoolSupplierState) bool {
			return reflect.DeepEqual(plan.links, after.links)
		}); err != nil {
			return err
		}
	}
	if result.PriceChange {
		if err := write("PATCH", state.path, "cost_per_kg", map[string]any{"cost_per_kg": *result.CostPerKg}, func(after spoolSupplierState) bool {
			return after.row["cost_per_kg"] == *result.CostPerKg
		}); err != nil {
			return err
		}
	}
	result.Status = "verified"
	if len(result.VerifiedSteps) == 0 {
		current, err := readSpoolSupplierState(ctx, c, result.SpoolID)
		if err != nil {
			return fmt.Errorf("unchanged spool recheck failed: %w", err)
		}
		if !sameSupplierSpool(state, current, "") {
			return fmt.Errorf("spool changed since preflight")
		}
		result.Status = "unchanged"
		state = current
	}
	for _, row := range state.rows {
		if row["supplier_id"] == float64(result.SupplierID) {
			result.Supplier = row
			break
		}
	}
	result.ReadbackVerified = true
	return nil
}

type spoolSuppliersBatchResult struct {
	Status string                `json:"status"`
	Spools []spoolSupplierResult `json:"spools"`
	Error  string                `json:"error,omitempty"`
}

func runSpoolSuppliers(ctx context.Context, c inventoryClient, in SpoolSuppliersBatch, operation string) spoolSuppliersBatchResult {
	out := spoolSuppliersBatchResult{Spools: []spoolSupplierResult{}}
	fail := func(index int, err error) spoolSuppliersBatchResult {
		if index >= 0 {
			item := &out.Spools[index]
			item.Status, item.Error, item.ReadbackVerified = "error", err.Error(), false
			err = fmt.Errorf("spool %d: %w", item.SpoolID, err)
		}
		out.Status, out.Error = "error", err.Error()
		return out
	}
	if len(in.Spools) == 0 || len(in.Spools) > 32 {
		return fail(-1, fmt.Errorf("provide 1 to 32 spool entries"))
	}
	out.Spools = make([]spoolSupplierResult, len(in.Spools))
	for i, entry := range in.Spools {
		out.Spools[i] = spoolSupplierResult{SpoolSupplierID: entry.SpoolSupplierID, Status: "not_processed"}
	}
	seen := map[int]bool{}
	for i, entry := range in.Spools {
		if !validSupplierInventoryID(entry.SpoolID) || !validSupplierInventoryID(entry.SupplierID) || seen[entry.SpoolID] {
			return fail(i, fmt.Errorf("positive supplier and spool IDs and distinct spool IDs are required"))
		}
		seen[entry.SpoolID] = true
	}
	catalog, err := readSuppliers(ctx, c)
	if err != nil {
		return fail(-1, err)
	}
	plans := make([]spoolSupplierPlan, len(in.Spools))
	for i, entry := range in.Spools {
		plan, err := planSpoolSupplier(ctx, c, catalog, entry, operation, &out.Spools[i])
		if err != nil {
			return fail(i, err)
		}
		plans[i] = plan
	}
	if in.DryRun {
		out.Status = "dry_run"
		for i := range out.Spools {
			out.Spools[i].Status = out.Status
			out.Spools[i].PlannedSupplier = plans[i].links[out.Spools[i].SupplierID]
		}
		return out
	}
	for i, plan := range plans {
		if err := applySpoolSupplier(ctx, c, plan, &out.Spools[i]); err != nil {
			return fail(i, err)
		}
	}
	out.Status = "verified"
	return out
}

func registerSpoolSuppliers(s *mcp.Server, c inventoryClient, writes *sync.Mutex) {
	mcp.AddTool(s, &mcp.Tool{Name: "list_spool_suppliers", Description: "List complete native supplier links for an exact spool, including archived spools (read-only)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in SpoolID) (*mcp.CallToolResult, Output, error) {
			if !validSupplierInventoryID(in.ID) {
				return nil, Output{}, fmt.Errorf("invalid spool ID")
			}
			path, err := spoolURL(in.ID)
			if err != nil {
				return nil, Output{}, err
			}
			raw, err := c.JSON(ctx, "GET", path, nil)
			if err != nil {
				return nil, Output{}, err
			}
			row, ok := raw.(map[string]any)
			if !ok || row["id"] != float64(in.ID) {
				return nil, Output{}, fmt.Errorf("unexpected spool ID in response")
			}
			rows, err := profileRows(row["suppliers"])
			return nil, Output{rows}, err
		})
	runOne := func(ctx context.Context, in SpoolSupplierInput, operation string) (*mcp.CallToolResult, Output, error) {
		writes.Lock()
		defer writes.Unlock()
		out := runSpoolSuppliers(ctx, c, SpoolSuppliersBatch{Spools: []SpoolSupplierInput{in}}, operation)
		item := out.Spools[0]
		if out.Status == "error" {
			item.Status, item.Error = "error", out.Error
		}
		return structuredToolResult(&mcp.CallToolResult{IsError: out.Status == "error"}, item)
	}
	mcp.AddTool(s, &mcp.Tool{Name: "assign_spool_supplier", Description: "Add or update one supplier link on an exact active spool, preserving other links. Optionally record a confirmed gross EUR purchase price."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in SpoolSupplierInput) (*mcp.CallToolResult, Output, error) {
			return runOne(ctx, in, "assign")
		})
	mcp.AddTool(s, &mcp.Tool{Name: "update_spool_supplier", Description: "Update explicit fields of an existing supplier link and optionally its spool purchase cost."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in SpoolSupplierInput) (*mcp.CallToolResult, Output, error) {
			return runOne(ctx, in, "update")
		})
	mcp.AddTool(s, &mcp.Tool{Name: "remove_spool_supplier", Description: "Remove only the specified supplier link from an active spool; keep the master, spool, other links and stored spool cost."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in SpoolSupplierID) (*mcp.CallToolResult, Output, error) {
			return runOne(ctx, SpoolSupplierInput{SpoolSupplierID: in}, "remove")
		})
	mcp.AddTool(s, &mcp.Tool{Name: "assign_spool_suppliers_batch", Description: "Preflight 1 to 32 active spools, then update supplier links and optional gross purchase prices in order. Dry-run available; stops on first error."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in SpoolSuppliersBatch) (*mcp.CallToolResult, Output, error) {
			writes.Lock()
			defer writes.Unlock()
			out := runSpoolSuppliers(ctx, c, in, "assign")
			return structuredToolResult(&mcp.CallToolResult{IsError: out.Status == "error"}, out)
		})
}
