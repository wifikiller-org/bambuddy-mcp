package main

import (
	"context"
	"testing"
)

type inventoryCall struct {
	method, path string
	body         any
}
type fakeInventory struct {
	calls []inventoryCall
	rows  []any
}

func (f *fakeInventory) JSON(_ context.Context, method, path string, body any) (any, error) {
	f.calls = append(f.calls, inventoryCall{method, path, body})
	if method == "GET" {
		return f.rows, nil
	}
	return body, nil
}
func grams(v float64) *float64 { return &v }
func TestInventoryUsage(t *testing.T) {
	for _, x := range []struct{ gross, tare, used float64 }{{932, 220, 288}, {566, 251, 685}, {1148, 148, 0}, {666, 220, 554}, {735, 220, 485}} {
		got, e := usage(1000, x.tare, grams(x.gross), nil)
		if e != nil || got != x.used {
			t.Fatalf("got %v %v want %v", got, e, x.used)
		}
	}
	for _, v := range []float64{-1, 1001} {
		if _, e := usage(1000, 220, nil, grams(v)); e == nil {
			t.Fatal("invalid weight accepted")
		}
	}
	if _, e := usage(1000, 220, grams(500), grams(280)); e == nil {
		t.Fatal("ambiguous weights accepted")
	}
}
func TestInventoryDuplicate(t *testing.T) {
	f := &fakeInventory{rows: []any{map[string]any{"id": 7, "brand": "sunlu", "material": "PETG", "color_name": "Black"}}}
	in := SpoolCreateInput{SpoolFields: SpoolFields{Brand: "SUNLU", Material: "PETG", ColorName: "Black"}, LabelWeight: 1000, TareReference: "sunlu-gen3", GrossWeight: grams(666)}
	v, e := createInventory(context.Background(), f, in)
	if e != nil || len(f.calls) != 1 || v.(map[string]any)["created"] != false {
		t.Fatalf("duplicate guard failed: %v %v", v, e)
	}
	in.AllowDuplicate = true
	_, e = createInventory(context.Background(), f, in)
	if e != nil || len(f.calls) != 3 || f.calls[2].method != "POST" {
		t.Fatalf("create failed: %v", e)
	}
	p := f.calls[2].body.(map[string]any)
	if p["core_weight"] != 220 || p["weight_used"] != float64(554) {
		t.Fatalf("wrong payload: %v", p)
	}
}
