package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type weightFixture struct {
	mu       sync.Mutex
	spools   map[int]map[string]any
	faults   map[int]string
	gets     map[int]int
	patchIDs []int
	bodies   []map[string]any
}

func newWeightFixture(t *testing.T, faults map[int]string) (*bambuddy.Client, *weightFixture) {
	t.Helper()
	f := &weightFixture{spools: map[int]map[string]any{}, faults: faults, gets: map[int]int{}}
	for id := 1; id <= 3; id++ {
		f.spools[id] = map[string]any{
			"id": id, "archived_at": nil, "brand": "Fixture", "material": "PETG", "color_name": "Orange",
			"label_weight": 750, "core_weight": 200, "weight_used": 150, "weight_used_baseline": 30,
			"weight_locked": id != 1, "last_scale_weight": 720, "last_weighed_at": "2026-01-02T03:04:05",
			"slicer_filament": "fixture-preset", "k_profiles": []any{map[string]any{"id": 8, "k_value": "0.025"}},
			"storage_location": "fixture shelf",
		}
		switch faults[id] {
		case "archived":
			f.spools[id]["archived_at"] = "2026-01-01"
		case "legacy negative usage":
			f.spools[id]["weight_used"] = -20
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("X-API-Key") != "fixture" {
			t.Error("missing shared key")
		}
		path, ok := strings.CutPrefix(r.URL.Path, "/api/v1"+spoolPath+"/")
		idPart, subpath, _ := strings.Cut(path, "/")
		id, _ := strconv.Atoi(idPart)
		row := f.spools[id]
		if !ok || row == nil {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fault := f.faults[id]
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && subpath == "filament-presets":
			preset := "override"
			if fault == "preset changed" && f.gets[id] > 2 {
				preset = "changed"
			}
			_ = json.NewEncoder(w).Encode([]any{map[string]any{"id": 9, "slicer_filament": preset}})
		case r.Method == http.MethodGet && subpath == "":
			f.gets[id]++
			if fault == "concurrent" && f.gets[id] == 2 {
				row["weight_used"] = 175
			}
			if fault == "readback" && f.gets[id] > 2 {
				http.Error(w, "readback unavailable", http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(row)
		case r.Method == http.MethodPatch && subpath == "":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.patchIDs = append(f.patchIDs, id)
			f.bodies = append(f.bodies, body)
			for key := range body {
				if key != "weight_used" && key != "core_weight" {
					t.Errorf("unexpected PATCH field %q", key)
				}
			}
			if fault == "write" {
				http.Error(w, "update rejected", http.StatusConflict)
				return
			}
			for k, v := range body {
				row[k] = v
			}
			row["updated_at"] = "2026-02-01"
			row["weight_locked"] = fault != "unlocked"
			if fault == "response lost" {
				http.Error(w, "upstream response lost", http.StatusBadGateway)
				return
			}
			switch fault {
			case "weight differs":
				row["weight_used"] = 300
			case "tare differs":
				row["core_weight"] = 250
			case "baseline changed":
				row["weight_used_baseline"] = 0
			case "calibration changed":
				row["k_profiles"] = []any{}
			case "slicer reference changed":
				row["slicer_filament"] = "changed"
			}
			fmt.Fprint(w, `{}`) // Only the fresh GET is readback evidence.
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(server.Close)
	return bambuddy.New(server.URL, "fixture"), f
}

func (f *weightFixture) assertPatches(t *testing.T, ids ...int) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if !reflect.DeepEqual(f.patchIDs, ids) {
		t.Fatalf("PATCH IDs = %v, want %v", f.patchIDs, ids)
	}
}

func TestInventoryWeightRepeatedWeighing(t *testing.T) {
	client, f := newWeightFixture(t, nil)
	tare := 180
	for i, tc := range []struct {
		in                SpoolWeightMeasurement
		before, net, core float64
	}{
		{SpoolWeightMeasurement{ID: 1, GrossWeight: grams(700), ExpectedRemainingWeight: grams(600)}, 600, 500, 200},
		{SpoolWeightMeasurement{ID: 1, RemainingWeight: grams(525)}, 500, 525, 200},
		{SpoolWeightMeasurement{ID: 1, GrossWeight: grams(670), CoreWeight: &tare, AccessoryWeight: grams(20)}, 525, 470, 180},
		{SpoolWeightMeasurement{ID: 1, RemainingWeight: grams(400.5)}, 470, 400.5, 180},
	} {
		got, err := updateInventoryWeight(context.Background(), client, SpoolWeightInput{SpoolWeightMeasurement: tc.in})
		if err != nil || got.Status != "verified" || !got.ReadbackVerified || got.WeightLockedBefore != (i != 0) ||
			got.WeightLockedAfter == nil || !*got.WeightLockedAfter || got.ReadbackRemainingWeight == nil || *got.ReadbackRemainingWeight != tc.net ||
			got.PreviousRemainingWeight != tc.before || got.NewRemainingWeight != tc.net || got.Difference != tc.net-tc.before || got.CoreWeight != tc.core {
			t.Fatalf("weighing %d: %+v, %v", i, got, err)
		}
	}
	f.assertPatches(t, 1, 1, 1, 1)
	f.mu.Lock()
	defer f.mu.Unlock()
	if !reflect.DeepEqual(f.bodies, []map[string]any{
		{"weight_used": 250.0}, {"weight_used": 225.0}, {"weight_used": 280.0, "core_weight": 180.0}, {"weight_used": 349.5},
	}) || f.spools[1]["weight_used_baseline"] != 30 || f.spools[1]["last_scale_weight"] != 720 {
		t.Fatalf("unexpected payloads or final state: %v / %v", f.bodies, f.spools[1])
	}
}

func TestInventoryWeightPreflight(t *testing.T) {
	badTare := -1
	for _, tc := range []struct {
		name string
		in   SpoolWeightMeasurement
	}{
		{"negative net", SpoolWeightMeasurement{ID: 1, RemainingWeight: grams(-1)}},
		{"negative gross", SpoolWeightMeasurement{ID: 1, GrossWeight: grams(-1)}},
		{"tare exceeds gross", SpoolWeightMeasurement{ID: 1, GrossWeight: grams(199)}},
		{"above label", SpoolWeightMeasurement{ID: 1, RemainingWeight: grams(751)}},
		{"nonfinite", SpoolWeightMeasurement{ID: 1, GrossWeight: grams(math.Inf(1))}},
		{"negative tare", SpoolWeightMeasurement{ID: 1, RemainingWeight: grams(40), CoreWeight: &badTare}},
		{"accessory with net", SpoolWeightMeasurement{ID: 1, RemainingWeight: grams(40), AccessoryWeight: grams(1)}},
		{"negative accessory", SpoolWeightMeasurement{ID: 1, GrossWeight: grams(500), AccessoryWeight: grams(-1)}},
		{"two weights", SpoolWeightMeasurement{ID: 1, RemainingWeight: grams(40), GrossWeight: grams(240)}},
		{"missing weight", SpoolWeightMeasurement{ID: 1}},
		{"archived", SpoolWeightMeasurement{ID: 2, RemainingWeight: grams(40)}},
		{"stale expected weight", SpoolWeightMeasurement{ID: 1, RemainingWeight: grams(40), ExpectedRemainingWeight: grams(599)}},
		{"change after preflight", SpoolWeightMeasurement{ID: 3, RemainingWeight: grams(40), ExpectedRemainingWeight: grams(600)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, f := newWeightFixture(t, map[int]string{2: "archived", 3: "concurrent"})
			got, err := updateInventoryWeight(context.Background(), client, SpoolWeightInput{SpoolWeightMeasurement: tc.in})
			if err == nil || got.Status != "error" || got.WriteAttempted {
				t.Fatalf("invalid measurement accepted: %+v, %v", got, err)
			}
			f.assertPatches(t)
		})
	}
}

func TestInventoryWeightWriteAndReadbackFailures(t *testing.T) {
	tare := 185
	for _, fault := range []string{"write", "response lost", "readback", "unlocked", "weight differs", "tare differs", "baseline changed", "calibration changed", "slicer reference changed", "preset changed"} {
		t.Run(fault, func(t *testing.T) {
			client, f := newWeightFixture(t, map[int]string{2: fault})
			got, err := updateInventoryWeight(context.Background(), client, SpoolWeightInput{
				SpoolWeightMeasurement: SpoolWeightMeasurement{ID: 2, RemainingWeight: grams(300), CoreWeight: &tare},
			})
			if err == nil || got.Status != "error" || got.ReadbackVerified || !got.WriteAttempted {
				t.Fatalf("unverified write reported success: %+v, %v", got, err)
			}
			if fault == "write" && (got.WeightLockedAfter == nil || !*got.WeightLockedAfter || *got.ReadbackRemainingWeight != 600) {
				t.Fatalf("rejected PATCH did not preserve the locked spool: %+v", got)
			}
			if fault == "response lost" && (got.WeightLockedAfter == nil || !*got.WeightLockedAfter || *got.ReadbackRemainingWeight != 300) {
				t.Fatalf("failed response did not report the observed state: %+v", got)
			}
			if fault == "readback" && got.WeightLockedAfter != nil {
				t.Fatalf("reported lock without readback: %+v", got)
			}
			f.assertPatches(t, 2)
		})
	}
}

func TestInventoryWeightBatch(t *testing.T) {
	for _, tc := range []struct {
		name, faultAtSecond string
		dryRun, duplicate   bool
		statuses            [3]string
		patchIDs            []int
	}{
		{name: "verified", statuses: [3]string{"verified", "verified", "verified"}, patchIDs: []int{1, 2, 3}},
		{name: "legacy correction", faultAtSecond: "legacy negative usage", statuses: [3]string{"verified", "verified", "verified"}, patchIDs: []int{1, 2, 3}},
		{name: "dry run", dryRun: true, statuses: [3]string{"dry_run", "dry_run", "dry_run"}},
		{name: "duplicate", duplicate: true, statuses: [3]string{"not_processed", "error", "not_processed"}},
		{name: "preflight failed", faultAtSecond: "archived", statuses: [3]string{"not_processed", "error", "not_processed"}},
		{name: "concurrent change", faultAtSecond: "concurrent", statuses: [3]string{"verified", "error", "not_processed"}, patchIDs: []int{1}},
		{name: "write failed", faultAtSecond: "write", statuses: [3]string{"verified", "error", "not_processed"}, patchIDs: []int{1, 2}},
		{name: "readback failed", faultAtSecond: "readback", statuses: [3]string{"verified", "error", "not_processed"}, patchIDs: []int{1, 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, f := newWeightFixture(t, map[int]string{2: tc.faultAtSecond})
			in := SpoolWeightsBatchInput{DryRun: tc.dryRun}
			for id := 1; id <= 3; id++ {
				in.Spools = append(in.Spools, SpoolWeightMeasurement{ID: id, RemainingWeight: grams(400)})
			}
			if tc.duplicate {
				in.Spools[1].ID = 1
			}
			if tc.faultAtSecond == "legacy negative usage" {
				in.Spools[1].ExpectedRemainingWeight = grams(770)
			}
			got, err := updateInventoryWeightsBatch(context.Background(), client, in)
			failed := tc.statuses[1] == "error"
			if (err != nil) != failed || (got.Status == "error") != failed || len(got.Spools) != 3 {
				t.Fatalf("unexpected batch result: %+v, %v", got, err)
			}
			for i, want := range tc.statuses {
				if got.Spools[i].ID != in.Spools[i].ID || got.Spools[i].Status != want || got.Spools[i].ReadbackVerified != (want == "verified") {
					t.Fatalf("spool %d: %+v, want %s", i, got.Spools[i], want)
				}
			}
			if tc.faultAtSecond == "legacy negative usage" {
				spool := got.Spools[1]
				if spool.PreviousRemainingWeight != 770 || spool.ReadbackRemainingWeight == nil || *spool.ReadbackRemainingWeight != 400 {
					t.Fatalf("legacy weight was not corrected: %+v", spool)
				}
			}
			f.assertPatches(t, tc.patchIDs...)
		})
	}
}

func TestInventoryWeightMCPResults(t *testing.T) {
	ctx := context.Background()
	client, f := newWeightFixture(t, map[int]string{2: "archived"})
	server := newMCPServer(client)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "weight-test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	single, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "update_spool_weight", Arguments: map[string]any{
		"id": 1, "gross_weight": 650.5, "accessory_weight": 12.5, "core_weight": 190, "expected_remaining_weight": 600, "dry_run": true,
	}})
	if err != nil || single.IsError {
		t.Fatalf("single dry run: %v %v", single, err)
	}
	data := single.StructuredContent.(map[string]any)["data"].(map[string]any)
	for k, want := range map[string]any{
		"id": json.Number("1"), "status": "dry_run", "brand": "Fixture", "material": "PETG", "color_name": "Orange",
		"previous_remaining_weight": json.Number("600"), "new_remaining_weight": json.Number("448"), "core_weight": json.Number("190"), "gross_weight": json.Number("650.5"),
		"accessory_weight": json.Number("12.5"), "difference": json.Number("-152"), "readback_verified": false, "weight_locked_before": false,
		"weight_locked_after": nil, "write_attempted": false,
	} {
		if got, ok := data[k]; !ok || got != want {
			t.Errorf("dry-run %s = %v, want %v", k, got, want)
		}
	}
	failed, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "update_spool_weight", Arguments: map[string]any{
		"id": 2, "remaining_weight": 400,
	}})
	if err != nil || !failed.IsError {
		t.Fatalf("single error: %v %v", failed, err)
	}
	data = failed.StructuredContent.(map[string]any)["data"].(map[string]any)
	if data["id"] != json.Number("2") || data["status"] != "error" ||
		!strings.Contains(data["error"].(string), "archived") || !strings.Contains(errorText(failed), "archived") {
		t.Fatalf("missing single failure details: %+v", data)
	}
	batch, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "update_spool_weights_batch", Arguments: map[string]any{
		"spools": []map[string]any{{"id": 1, "remaining_weight": 400}, {"id": 2, "remaining_weight": 500}},
	}})
	if err != nil || !batch.IsError {
		t.Fatalf("batch error: %v %v", batch, err)
	}
	if !strings.Contains(errorText(batch), "not_processed") || !strings.Contains(errorText(batch), "archived") {
		t.Fatalf("missing text batch failure: %s", errorText(batch))
	}
	data = batch.StructuredContent.(map[string]any)["data"].(map[string]any)
	items := data["spools"].([]any)
	if data["status"] != "error" || items[0].(map[string]any)["status"] != "not_processed" || items[1].(map[string]any)["status"] != "error" {
		t.Fatalf("missing structured batch failure: %+v", data)
	}
	f.assertPatches(t)
}
