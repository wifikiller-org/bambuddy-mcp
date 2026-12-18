package analysis

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"
)

type GCodeObjectOrder struct {
	State  string               `json:"state"`
	Order  []GCodeOrderedObject `json:"order,omitempty"`
	Reason string               `json:"reason,omitempty"`
	Scope  string               `json:"scope"`
}

type GCodeOrderedObject struct {
	IdentifyID string `json:"identify_id"`
	InstanceIdentity
}

// Object markers establish the order of slicer-generated blocks, not the
// correctness of arbitrary custom G-code or physical collision clearance.
func inspectGCodeObjectOrder(ctx context.Context, gcode []byte, plate int, result *SliceExpectation, labels []SlicedObject) GCodeObjectOrder {
	out := GCodeObjectOrder{State: "unknown", Scope: "OBJECT_ID marker blocks only; custom G-code, extrusion and collision safety are not verified"}
	unknown := func(reason string) GCodeObjectOrder { out.Reason = reason; return out }
	if len(gcode) == 0 || result == nil || len(labels) == 0 {
		return unknown("G-code, result instance metadata or slice object labels missing")
	}
	expected := map[InstanceIdentity]bool{}
	for _, instance := range result.Layout.Instances {
		if instance.Printable && instance.PlateID != nil && *instance.PlateID == plate {
			expected[instance.InstanceIdentity] = true
		}
	}
	byID := map[string]InstanceIdentity{}
	seenInstances := map[InstanceIdentity]bool{}
	for _, p := range result.Model.Plates {
		if p.Settings["plater_id"] != strconv.Itoa(plate) {
			continue
		}
		for _, in := range p.Instances {
			object, e1 := parseCanonicalInt(in.Settings["object_id"], 1)
			instance, e2 := parseCanonicalInt(in.Settings["instance_id"], 0)
			id, e3 := parseCanonicalInt(in.Settings["identify_id"], 1)
			identity := InstanceIdentity{ObjectID: object, InstanceID: instance}
			if e1 != nil || e2 != nil {
				return unknown("invalid result instance identity")
			}
			if !expected[identity] {
				continue
			}
			key := strconv.Itoa(id)
			if e3 != nil || seenInstances[identity] {
				return unknown("missing or ambiguous result identify_id")
			}
			if _, exists := byID[key]; exists {
				return unknown("duplicate result identify_id")
			}
			byID[key], seenInstances[identity] = identity, true
		}
	}
	if len(expected) == 0 || len(byID) != len(expected) {
		return unknown("not every printable instance has an unambiguous identify_id")
	}
	labelIDs := map[string]bool{}
	for _, label := range labels {
		if label.Skipped {
			continue
		}
		id, err := parseCanonicalInt(label.IdentifyID, 1)
		key := strconv.Itoa(id)
		if err != nil || labelIDs[key] {
			return unknown("missing or duplicate slice object identify_id")
		}
		if _, ok := byID[key]; !ok {
			return unknown("slice object identify_id does not match result instance metadata")
		}
		labelIDs[key] = true
	}
	if len(labelIDs) != len(byID) {
		return unknown("slice labels do not cover all printable instances")
	}
	scanner := bufio.NewScanner(bytes.NewReader(gcode))
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	seen := map[string]bool{}
	last, interleaved, lines := "", false, 0
	for scanner.Scan() {
		lines++
		if lines%4096 == 0 && ctx.Err() != nil {
			return unknown(ctx.Err().Error())
		}
		line := strings.TrimSpace(scanner.Text())
		const marker = "; OBJECT_ID:"
		if !strings.HasPrefix(line, marker) {
			continue
		}
		id, err := parseCanonicalInt(strings.TrimSpace(strings.TrimPrefix(line, marker)), 1)
		if err != nil {
			return unknown("malformed OBJECT_ID marker")
		}
		key := strconv.Itoa(id)
		identity, ok := byID[key]
		if !ok {
			return unknown(fmt.Sprintf("OBJECT_ID %s has no unambiguous plate instance", key))
		}
		if key != last {
			if seen[key] {
				interleaved = true
			} else {
				out.Order = append(out.Order, GCodeOrderedObject{IdentifyID: key, InstanceIdentity: identity})
				seen[key] = true
			}
			last = key
		}
	}
	if err := scanner.Err(); err != nil {
		return unknown("G-code marker scan failed: " + err.Error())
	}
	if len(seen) != len(byID) {
		return unknown("OBJECT_ID markers do not cover all printable instances")
	}
	if interleaved {
		out.State = "interleaved"
	} else {
		out.State = "contiguous_marker_blocks"
	}
	return out
}
