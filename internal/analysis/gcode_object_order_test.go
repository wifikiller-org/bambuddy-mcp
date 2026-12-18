package analysis

import (
	"context"
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

func TestGCodeObjectMarkerOrder(t *testing.T) {
	data, _ := arrangeFixture(t, []testfixtures.ArrangeObject{box("part", 10, 10)},
		[]testfixtures.ArrangeInstance{{X: 30, Y: 30, Plate: 1}, {X: 70, Y: 30, Plate: 1}}, 1, nil)
	result, err := SnapshotSlice(data, 1)
	if err != nil {
		t.Fatal(err)
	}

	labels := []SlicedObject{{IdentifyID: "101"}, {IdentifyID: "102"}}
	for _, tc := range []struct {
		name, gcode, state, reason string
		labels                     []SlicedObject
	}{
		{"contiguous", "; OBJECT_ID: 102\nG1 X1 E1\n; OBJECT_ID: 102\n; OBJECT_ID: 101\nG1 X2 E1\n", "contiguous_marker_blocks", "", labels},
		{"interleaved", "; OBJECT_ID: 101\n; OBJECT_ID: 102\n; OBJECT_ID: 101\n", "interleaved", "", labels},
		{"missing marker", "; OBJECT_ID: 101\n", "unknown", "do not cover", labels},
		{"foreign marker", "; OBJECT_ID: 103\n", "unknown", "no unambiguous", labels},
		{"bad marker", "; OBJECT_ID: abc\n", "unknown", "malformed", labels},
		{"duplicate labels", "; OBJECT_ID: 101\n; OBJECT_ID: 102\n", "unknown", "duplicate", []SlicedObject{{IdentifyID: "101"}, {IdentifyID: "101"}}},
		{"skipped label", "; OBJECT_ID: 101\n", "unknown", "do not cover", []SlicedObject{{IdentifyID: "101"}, {IdentifyID: "102", Skipped: true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := inspectGCodeObjectOrder(context.Background(), []byte(tc.gcode), 1, result, tc.labels)
			if got.State != tc.state || !strings.Contains(got.Reason, tc.reason) {
				t.Fatalf("got %+v", got)
			}

			if tc.name == "contiguous" && (len(got.Order) != 2 || got.Order[0].InstanceID != 1 || got.Order[1].InstanceID != 0) {
				t.Fatalf("wrong instance order: %+v", got)
			}
		})
	}
}

func TestGCodeOrderAmbiguousInstancesAndOtherPlates(t *testing.T) {
	data, _ := arrangeFixture(t, []testfixtures.ArrangeObject{box("part", 10, 10)},
		[]testfixtures.ArrangeInstance{{X: 30, Y: 30, Plate: 1}, {X: 70, Y: 30, Plate: 1}, {X: 30, Y: 30, Plate: 2}}, 2, nil)
	result, err := SnapshotSlice(data, 0)
	if err != nil {
		t.Fatal(err)
	}
	labels := []SlicedObject{{IdentifyID: "101"}, {IdentifyID: "102"}}
	gcode := []byte("; OBJECT_ID: 101\n; OBJECT_ID: 102\n")
	if got := inspectGCodeObjectOrder(context.Background(), gcode, 1, result, labels); got.State != "contiguous_marker_blocks" {
		t.Fatalf("another plate affected evidence: %+v", got)
	}
	result.Model.Plates[0].Instances[1].Settings["identify_id"] = "101"
	if got := inspectGCodeObjectOrder(context.Background(), gcode, 1, result, labels); got.State != "unknown" || !strings.Contains(got.Reason, "duplicate") {
		t.Fatalf("duplicate identity accepted: %+v", got)
	}
}
