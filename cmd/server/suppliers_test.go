package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type supplierHTTPFixture struct {
	mu       sync.Mutex
	masters  map[int]map[string]any
	spools   map[int]map[string]any
	writes   []string
	fault    string
	linkID   int
	masterID int
}

func newSupplierHTTPFixture(t *testing.T, fault string) (*bambuddy.Client, *supplierHTTPFixture) {
	t.Helper()
	f := &supplierHTTPFixture{masters: map[int]map[string]any{}, spools: map[int]map[string]any{}, fault: fault, linkID: 100, masterID: 3}
	for id, name := range []string{"Fixture Shop", "Alternate Shop", "Archive Shop"} {
		f.masters[id+1] = map[string]any{
			"id": id + 1, "name": name, "website": nil, "customer_number": nil, "note": nil, "created_at": "fixture",
		}
	}
	for id := 1; id <= 4; id++ {
		f.spools[id] = map[string]any{
			"id": id, "archived_at": nil, "label_weight": 1000, "core_weight": 180, "weight_used": 600,
			"weight_locked": true, "weight_used_baseline": 38, "cost_per_kg": 9.0,
			"note": "leave this spool note alone", "slicer_filament": "fixture-preset",
			"k_profiles": []any{map[string]any{"id": 5}}, "suppliers": []map[string]any{}, "updated_at": "before",
		}
	}
	f.spools[2]["label_weight"] = 800
	f.spools[4]["archived_at"] = "2024-01-01"
	f.spools[1]["suppliers"] = []map[string]any{f.link(2, "alternate-sku", 12.0, false)}
	f.spools[4]["suppliers"] = []map[string]any{f.link(3, nil, nil, true)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("X-API-Key") != "supplier-fixture" {
			t.Error("missing shared key")
		}
		method := r.Method
		path, _ := strings.CutPrefix(r.URL.Path, "/api/v1")
		w.Header().Set("Content-Type", "application/json")
		respond := func(value any) { _ = json.NewEncoder(w).Encode(value) }
		decode := func(out any) bool {
			if err := json.NewDecoder(r.Body).Decode(out); err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return false
			}
			return true
		}
		if method != "GET" {
			f.writes = append(f.writes, method+" "+path)
			if fault == "permission" || (fault == "price rejected" && method == "PATCH" && path == spoolPath+"/2") {
				w.WriteHeader(403)
				return
			}
		}
		switch {
		case path == supplierPath && method == "GET":
			if fault == "master readback" && len(f.writes) > 0 {
				w.WriteHeader(503)
				return
			}
			rows := []map[string]any{}
			for _, id := range slices.Sorted(maps.Keys(f.masters)) {
				row := maps.Clone(f.masters[id])
				row["spool_count"] = f.references(id)
				rows = append(rows, row)
			}
			respond(rows)
		case path == supplierPath && method == "POST":
			row := map[string]any{"website": nil, "customer_number": nil, "note": nil}
			if !decode(&row) {
				return
			}
			f.masterID++
			row["id"], row["created_at"] = f.masterID, "fixture"
			f.masters[f.masterID] = row
			respond(map[string]any{"id": f.masterID})
		case strings.HasPrefix(path, supplierPath+"/"):
			id, _ := strconv.Atoi(strings.TrimPrefix(path, supplierPath+"/"))
			row := f.masters[id]
			if row == nil {
				w.WriteHeader(404)
				return
			}
			switch method {
			case "PATCH":
				p := map[string]any{}
				if !decode(&p) {
					return
				}
				maps.Copy(row, p)
				row["updated_at"] = "after"
			case "DELETE":
				if f.references(id) != 0 {
					t.Error("MCP attempted to delete a referenced master")
					w.WriteHeader(409)
					return
				}
				delete(f.masters, id)
			default:
				t.Errorf("unexpected master route %s %s", method, path)
				w.WriteHeader(405)
				return
			}
			respond(map[string]any{})
		case strings.HasPrefix(path, spoolPath+"/"):
			rawID, subpath, _ := strings.Cut(strings.TrimPrefix(path, spoolPath+"/"), "/")
			id, _ := strconv.Atoi(rawID)
			row := f.spools[id]
			if row == nil {
				w.WriteHeader(404)
				return
			}
			switch {
			case method == "GET" && subpath == "":
				if fault == "spool readback" && id == 2 && slices.Contains(f.writes, "PUT "+spoolPath+"/2/suppliers") {
					w.WriteHeader(503)
					return
				}
				if fault == "concurrent edit" && id == 2 && len(f.writes) > 0 {
					row["cost_per_kg"] = 99.0
				}
				links := row["suppliers"].([]map[string]any)
				for _, link := range links {
					link["supplier_name"] = f.masters[link["supplier_id"].(int)]["name"]
				}
				respond(row)
			case method == "GET" && subpath == "filament-presets":
				respond([]map[string]any{{"id": 15, "slicer_filament": "keep-override"}})
			case method == "PUT" && subpath == "suppliers":
				var links []map[string]any
				if !decode(&links) {
					return
				}
				if links == nil {
					t.Error("empty native link list must be an array, not null")
				}
				next := []map[string]any{}
				for _, link := range links {
					sid := int(link["supplier_id"].(float64))
					if len(link) != 4 || f.masters[sid] == nil {
						t.Errorf("unexpected native link payload %v", link)
						w.WriteHeader(400)
						return
					}
					next = append(next, f.link(sid, link["supplier_article_number"], link["quoted_price_per_kg"], link["is_purchase_source"].(bool)))
				}
				row["suppliers"] = next
				if fault == "metadata changed" && id == 2 {
					row["note"] = "changed"
				}
				respond(map[string]any{})
			case method == "PATCH" && subpath == "":
				p := map[string]any{}
				if !decode(&p) {
					return
				}
				if _, ok := p["cost_per_kg"].(float64); !ok || len(p) != 1 {
					t.Errorf("unexpected spool patch: %v", p)
				}
				maps.Copy(row, p)
				row["updated_at"] = "after"
				respond(map[string]any{})
			default:
				t.Errorf("unexpected spool route %s %s", method, path)
				w.WriteHeader(405)
			}
		default:
			t.Errorf("unexpected route %s %s", method, path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(server.Close)
	return bambuddy.New(server.URL, "supplier-fixture"), f
}

func (f *supplierHTTPFixture) link(id int, article, quote any, source bool) map[string]any {
	f.linkID++
	return map[string]any{
		"id": f.linkID, "supplier_id": id, "supplier_name": f.masters[id]["name"],
		"supplier_article_number": article, "quoted_price_per_kg": quote, "is_purchase_source": source,
	}
}

func (f *supplierHTTPFixture) references(id int) int {
	count := 0
	for _, row := range f.spools {
		for _, link := range row["suppliers"].([]map[string]any) {
			if link["supplier_id"] == id {
				count++
			}
		}
	}
	return count
}

func (f *supplierHTTPFixture) assertWrites(t *testing.T, expected ...string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Equal(f.writes, expected) {
		t.Fatalf("writes = %v, want %v", f.writes, expected)
	}
}

func supplierToolCalls(t *testing.T, client *bambuddy.Client) func(string, map[string]any, string) any {
	t.Helper()
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	server, err := newMCPServer(client).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	session, err := mcp.NewClient(&mcp.Implementation{Name: "supplier-test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return func(name string, args map[string]any, wantError string) any {
		t.Helper()
		got, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || got.IsError != (wantError != "") {
			t.Fatalf("%s: %v %v", name, got, err)
		}
		if wantError != "" && !strings.Contains(fmt.Sprint(got.Content[0].(*mcp.TextContent).Text), wantError) {
			t.Fatalf("%s error %v does not contain %q", name, got.Content[0], wantError)
		}
		if got.StructuredContent == nil {
			return nil
		}
		return got.StructuredContent.(map[string]any)["data"]
	}
}

func TestSupplierMasters(t *testing.T) {
	client, f := newSupplierHTTPFixture(t, "")
	call := supplierToolCalls(t, client)
	id := func(n int) map[string]any { return map[string]any{"id": n} }
	if got := call("list_suppliers", nil, "").([]any); len(got) != 3 {
		t.Fatalf("catalog: %v", got)
	}
	if got := call("get_supplier", id(3), "").(map[string]any); got["spool_count"] != json.Number("1") {
		t.Fatalf("archive reference missing from supplier count: %v", got)
	}
	call("create_supplier", map[string]any{"name": "  fixture SHOP "}, "already exists (ID 1)")
	call("update_supplier", map[string]any{"id": 2, "name": "fixture SHOP"}, "already exists (ID 1)")
	call("delete_supplier", id(3), "1 spool references")
	dry := call("delete_supplier", map[string]any{"id": 2, "dry_run": true}, "").(map[string]any)
	if dry["can_delete"] != false {
		t.Fatalf("preview did not detect active reference: %v", dry)
	}
	f.assertWrites(t)
	created := call("create_supplier", map[string]any{"name": "  New Shop ", "website": "https://shop.example", "customer_number": "fixture-only"}, "").(map[string]any)
	if created["readback_verified"] != true || created["supplier"].(map[string]any)["id"] != json.Number("4") {
		t.Fatalf("create not verified: %v", created)
	}
	updated := call("update_supplier", map[string]any{"id": 2, "name": "Renamed Shop", "note": "new supplier note"}, "").(map[string]any)["supplier"].(map[string]any)
	if updated["name"] != "Renamed Shop" || updated["spool_count"] != json.Number("1") {
		t.Fatalf("rename lost reference: %v", updated)
	}
	cleared := call("update_supplier", map[string]any{"id": 4, "website": ""}, "").(map[string]any)["supplier"].(map[string]any)
	if cleared["website"] != nil || cleared["customer_number"] != "fixture-only" {
		t.Fatalf("unexpected master changes: %v", cleared)
	}
	call("delete_supplier", id(4), "")
	call("get_supplier", id(4), "not found")
	f.assertWrites(t, "POST "+supplierPath, "PATCH "+supplierPath+"/2", "PATCH "+supplierPath+"/4", "DELETE "+supplierPath+"/4")
}

func TestSpoolSuppliersLifecycle(t *testing.T) {
	client, f := newSupplierHTTPFixture(t, "")
	call := supplierToolCalls(t, client)
	archived := call("list_spool_suppliers", map[string]any{"id": 4}, "").([]any)
	if len(archived) != 1 || archived[0].(map[string]any)["supplier_name"] != "Archive Shop" {
		t.Fatalf("archive link readback: %v", archived)
	}
	call("assign_spool_supplier", map[string]any{"spool_id": 4, "supplier_id": 1}, "archived spool")
	call("update_spool_supplier", map[string]any{"spool_id": 1, "supplier_id": 3}, "not assigned")
	args := map[string]any{"spool_id": 1, "supplier_id": 1, "is_purchase_source": true, "gross_purchase_price_eur": "11.19", "supplier_article_number": "item-42"}
	first := call("assign_spool_supplier", args, "").(map[string]any)
	if first["cost_per_kg"] != json.Number("11.19") || first["previous_cost_per_kg"] != json.Number("9") || first["readback_verified"] != true ||
		first["supplier"].(map[string]any)["supplier_article_number"] != "item-42" {
		t.Fatalf("unexpected assignment: %v", first)
	}
	second := call("assign_spool_supplier", args, "").(map[string]any)
	if second["status"] != "unchanged" {
		t.Fatalf("not idempotent: %v", second)
	}
	f.assertWrites(t, "PUT "+spoolPath+"/1/suppliers", "PATCH "+spoolPath+"/1")
	call("assign_spool_supplier", map[string]any{"spool_id": 1, "supplier_id": 2, "is_purchase_source": true}, "current purchase source")
	call("update_spool_supplier", map[string]any{"spool_id": 1, "supplier_id": 1, "quoted_price_per_kg": 15.0}, "")
	call("remove_spool_supplier", map[string]any{"spool_id": 1, "supplier_id": 1}, "")
	rows := call("list_spool_suppliers", map[string]any{"id": 1}, "").([]any)
	alternate := rows[0].(map[string]any)
	if len(rows) != 1 || alternate["supplier_id"] != json.Number("2") || alternate["supplier_article_number"] != "alternate-sku" ||
		alternate["quoted_price_per_kg"] != json.Number("12") || alternate["is_purchase_source"] != false {
		t.Fatalf("other links changed: %v", rows)
	}
	call("remove_spool_supplier", map[string]any{"spool_id": 1, "supplier_id": 2}, "")
	call("get_supplier", map[string]any{"id": 1}, "")
	f.assertWrites(t, "PUT "+spoolPath+"/1/suppliers", "PATCH "+spoolPath+"/1",
		"PUT "+spoolPath+"/1/suppliers", "PUT "+spoolPath+"/1/suppliers", "PUT "+spoolPath+"/1/suppliers")
	f.mu.Lock()
	defer f.mu.Unlock()
	spool := f.spools[1]
	for field, want := range map[string]any{
		"cost_per_kg": 11.19, "weight_locked": true, "label_weight": 1000, "core_weight": 180, "weight_used": 600,
		"weight_used_baseline": 38, "note": "leave this spool note alone", "slicer_filament": "fixture-preset",
		"k_profiles": []any{map[string]any{"id": 5}}, "archived_at": nil,
	} {
		if !reflect.DeepEqual(spool[field], want) {
			t.Errorf("%s = %v, want %v", field, spool[field], want)
		}
	}
}

func TestSpoolSuppliersZeroNominalWeight(t *testing.T) {
	client, f := newSupplierHTTPFixture(t, "")
	f.mu.Lock()
	f.spools[3]["label_weight"] = 0
	f.mu.Unlock()
	call := supplierToolCalls(t, client)
	call("assign_spool_supplier", map[string]any{
		"spool_id": 3, "supplier_id": 1, "is_purchase_source": true, "gross_purchase_price_eur": "11.00",
	}, "positive nominal fill weight")
	f.assertWrites(t)
	link := call("assign_spool_supplier", map[string]any{"spool_id": 3, "supplier_id": 1}, "").(map[string]any)
	if link["label_weight"] != json.Number("0") || link["cost_per_kg"] != json.Number("9") || link["readback_verified"] != true {
		t.Fatalf("zero-weight link assignment: %v", link)
	}
	call("update_spool_supplier", map[string]any{"spool_id": 3, "supplier_id": 1, "supplier_article_number": "fixture-item"}, "")
	call("remove_spool_supplier", map[string]any{"spool_id": 3, "supplier_id": 1}, "")
	path := "PUT " + spoolPath + "/3/suppliers"
	f.assertWrites(t, path, path, path)
}

func TestSpoolSuppliersBatch(t *testing.T) {
	for _, tc := range []struct {
		name, fault, wantError string
		dryRun, duplicate      bool
		price                  string
		statuses               [3]string
		writes                 []string
	}{
		{name: "verified", statuses: [3]string{"verified", "verified", "verified"}, writes: []string{
			"PUT " + spoolPath + "/1/suppliers", "PUT " + spoolPath + "/2/suppliers", "PATCH " + spoolPath + "/2", "PUT " + spoolPath + "/3/suppliers"}},
		{name: "dry run", dryRun: true, statuses: [3]string{"dry_run", "dry_run", "dry_run"}},
		{name: "duplicate", duplicate: true, wantError: "distinct spool IDs", statuses: [3]string{"not_processed", "error", "not_processed"}},
		{name: "bad price at second", price: "-14.99", wantError: "nonnegative EUR", statuses: [3]string{"not_processed", "error", "not_processed"}},
		{name: "concurrent edit", fault: "concurrent edit", wantError: "spool changed", statuses: [3]string{"verified", "error", "not_processed"}, writes: []string{
			"PUT " + spoolPath + "/1/suppliers"}},
		{name: "price rejected", fault: "price rejected", wantError: "HTTP 403", statuses: [3]string{"verified", "error", "not_processed"}, writes: []string{
			"PUT " + spoolPath + "/1/suppliers", "PUT " + spoolPath + "/2/suppliers", "PATCH " + spoolPath + "/2"}},
		{name: "readback failed", fault: "spool readback", wantError: "readback failed", statuses: [3]string{"verified", "error", "not_processed"}, writes: []string{
			"PUT " + spoolPath + "/1/suppliers", "PUT " + spoolPath + "/2/suppliers"}},
		{name: "protected metadata changed", fault: "metadata changed", wantError: "protected spool metadata", statuses: [3]string{"verified", "error", "not_processed"}, writes: []string{
			"PUT " + spoolPath + "/1/suppliers", "PUT " + spoolPath + "/2/suppliers"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, f := newSupplierHTTPFixture(t, tc.fault)
			call := supplierToolCalls(t, client)
			secondID := 2
			if tc.duplicate {
				secondID = 1
			}
			price := "14.99"
			if tc.price != "" {
				price = tc.price
			}
			data := call("assign_spool_suppliers_batch", map[string]any{"dry_run": tc.dryRun, "spools": []map[string]any{
				{"spool_id": 1, "supplier_id": 1},
				{"spool_id": secondID, "supplier_id": 1, "is_purchase_source": true, "gross_purchase_price_eur": price, "supplier_article_number": "fixture-item"},
				{"spool_id": 3, "supplier_id": 1},
			}}, tc.wantError).(map[string]any)
			rows := data["spools"].([]any)
			for i, want := range tc.statuses {
				row := rows[i].(map[string]any)
				if row["status"] != want || row["readback_verified"] != (want == "verified") {
					t.Fatalf("item %d: %v, want %s", i, row, want)
				}
			}
			row := rows[1].(map[string]any)
			if tc.wantError == "" && (row["cost_per_kg"] != json.Number("18.74") || row["label_weight"] != json.Number("800")) {
				t.Fatalf("wrong price per kg: %v", row)
			}
			if tc.dryRun {
				link := row["planned_supplier"].(map[string]any)
				if link["supplier_article_number"] != "fixture-item" || link["is_purchase_source"] != true {
					t.Fatalf("missing planned link: %v", row)
				}
			}
			if tc.fault == "price rejected" && (row["attempted_step"] != "cost_per_kg" || !reflect.DeepEqual(row["verified_steps"], []any{"suppliers"})) {
				t.Fatalf("missing partial execution evidence: %v", row)
			}
			f.assertWrites(t, tc.writes...)
		})
	}
}

func TestSupplierMasterWriteFailures(t *testing.T) {
	for fault, wantError := range map[string]string{"permission": "HTTP 403", "master readback": "readback failed"} {
		t.Run(fault, func(t *testing.T) {
			client, f := newSupplierHTTPFixture(t, fault)
			supplierToolCalls(t, client)("create_supplier", map[string]any{"name": "Separate Shop"}, wantError)
			f.assertWrites(t, "POST "+supplierPath)
		})
	}
}

func TestSupplierPriceRounding(t *testing.T) {
	for _, tc := range []struct {
		price string
		label int
		want  float64
	}{
		{"0", 1000, 0}, {"1", 1000, 1}, {"1.2", 1000, 1.2}, {"1.01", 2000, .51}, {"14.99", 800, 18.74},
	} {
		if got, err := purchaseCostPerKg(tc.price, tc.label); err != nil || got != tc.want {
			t.Errorf("%q at %d g = %v, %v; want %v", tc.price, tc.label, got, err, tc.want)
		}
	}
	for _, price := range []string{"14,99", "2.003", "1e2", "", "100000000000000000000", "-1"} {
		if _, err := purchaseCostPerKg(price, 1000); err == nil {
			t.Error("accepted invalid price", price)
		}
	}
}
