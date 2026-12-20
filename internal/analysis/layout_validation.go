package analysis

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
)

type InstanceGeometryCheck struct {
	InstanceIdentity
	PlateID            *int   `json:"plate_id"`
	PlateXY            string `json:"plate_xy"`
	BuildZ             string `json:"build_z"`
	PrintableZ         string `json:"printable_parts_z,omitempty"`
	ModifierBelowPlate bool   `json:"nonprinting_parts_below_plate,omitempty"`
	Exclusions         string `json:"exclusion_areas"`
	PrimeTower         string `json:"prime_tower"`
}

type NearbyInstances struct {
	PlateID   int              `json:"plate_id"`
	First     InstanceIdentity `json:"first"`
	Second    InstanceIdentity `json:"second"`
	Distance  float64          `json:"xy_bbox_distance_mm"`
	Overlap3D bool             `json:"possible_overlap_3d"`
}

type LayoutValidation struct {
	Method       string                  `json:"method"`
	Collision    string                  `json:"mesh_collision"`
	PairCoverage string                  `json:"pair_coverage"`
	Checks       []InstanceGeometryCheck `json:"instances"`
	Nearby       []NearbyInstances       `json:"nearby_instances"`
}

const layoutEpsilon = 1e-6

func ValidateProjectLayout(layout InstanceLayout, p *ProjectArchive, clearance float64) (LayoutValidation, error) {
	out := LayoutValidation{Method: "triangulated mesh axis-aligned bounding boxes", Collision: "unknown", PairCoverage: "complete",
		Checks: []InstanceGeometryCheck{}, Nearby: []NearbyInstances{}}
	if math.IsNaN(clearance) || clearance < 0 || clearance > 100 {
		return out, fmt.Errorf("clearance must be between 0 and 100 mm")
	}
	cfg, err := ReadProjectConfig(p)
	if err != nil {
		return out, err
	}
	bed, bedKnown := rectangularBed(cfg["printable_area"])
	height, heightKnown := positiveConfigNumber(cfg["printable_height"])
	exclusions, excludeKnown := bedExclusions(cfg["bed_exclude_area"])
	wrappingEnabled, wrappingFlagKnown := wrappingDetection(cfg)
	if !wrappingFlagKnown {
		excludeKnown = false
	}
	if wrappingEnabled {
		wrapping, known := bedExclusions(cfg["wrapping_exclude_area"])
		exclusions = append(exclusions, wrapping...)
		excludeKnown = excludeKnown && known && len(wrapping) > 0
	}
	towers := map[int]*Bounds3D{}
	for _, plate := range layout.Plates {
		towers[plate.ID] = recordedTowerBounds(p, plate.ID)
	}
	if len(layout.Instances) > 256 {
		out.PairCoverage = "unknown: more than 256 instances"
	}
	for i, in := range layout.Instances {
		check := InstanceGeometryCheck{InstanceIdentity: in.InstanceIdentity, PlateID: in.PlateID,
			PlateXY: "unknown", BuildZ: "unknown", Exclusions: "unknown", PrimeTower: "unknown"}
		if heightKnown && in.Bounds.Min.Z >= -layoutEpsilon && in.Bounds.Max.Z <= height+layoutEpsilon {
			check.BuildZ = "inside"
		}
		if in.Bounds.Min.Z < -layoutEpsilon || (heightKnown && in.Bounds.Max.Z > height+layoutEpsilon) {
			check.BuildZ = "outside"
		}
		if in.PlateBounds != nil {
			b := *in.PlateBounds
			if bedKnown {
				check.PlateXY = "inside"
				if b.Min.X < bed.Min.X-layoutEpsilon || b.Min.Y < bed.Min.Y-layoutEpsilon || b.Max.X > bed.Max.X+layoutEpsilon || b.Max.Y > bed.Max.Y+layoutEpsilon {
					check.PlateXY = "outside"
				}
			}
			if excludeKnown {
				check.Exclusions = "clear_by_bbox"
			}
			for _, excluded := range exclusions {
				if footprintDistance(b, excluded) <= layoutEpsilon {
					check.Exclusions = "possible_conflict"
					break
				}
			}
			tower := towers[*in.PlateID]
			if tower != nil {
				check.PrimeTower = "clear_of_recorded_first_layer_bbox"
				if footprintDistance(b, *tower) <= layoutEpsilon {
					check.PrimeTower = "possible_conflict_with_recorded_first_layer_bbox"
				}
			} else if string(cfg["enable_prime_tower"]) == `"0"` || string(cfg["enable_prime_tower"]) == "false" {
				check.PrimeTower = "disabled_in_project"
			}
			if len(layout.Instances) <= 256 {
				for _, other := range layout.Instances[:i] {
					if other.PlateBounds == nil || *other.PlateID != *in.PlateID {
						continue
					}
					c := *other.PlateBounds
					distance := footprintDistance(b, c)
					if distance <= clearance+layoutEpsilon {
						overlap := math.Min(b.Max.X, c.Max.X)-math.Max(b.Min.X, c.Min.X) > layoutEpsilon &&
							math.Min(b.Max.Y, c.Max.Y)-math.Max(b.Min.Y, c.Min.Y) > layoutEpsilon &&
							math.Min(b.Max.Z, c.Max.Z)-math.Max(b.Min.Z, c.Min.Z) > layoutEpsilon
						out.Nearby = append(out.Nearby, NearbyInstances{*in.PlateID, other.InstanceIdentity, in.InstanceIdentity, distance, overlap})
					}
				}
			}
		} else if len(layout.Instances) <= 256 {
			out.PairCoverage = "partial: unresolved plate coordinates"
		}
		out.Checks = append(out.Checks, check)
	}
	return out, nil
}

func wrappingDetection(cfg map[string]json.RawMessage) (bool, bool) {
	raw, present := cfg["enable_wrapping_detection"]
	if !present {
		return false, true
	}
	switch string(bytes.TrimSpace(raw)) {
	case `true`, `"true"`, `"1"`:
		return true, true
	case `false`, `"false"`, `"0"`:
		return false, true
	}
	var values []*string
	if json.Unmarshal(raw, &values) == nil && len(values) == 1 && values[0] != nil {
		switch *values[0] {
		case "1", "true":
			return true, true
		case "0", "false":
			return false, true
		}
	}
	return false, false
}

func footprintDistance(a, b Bounds3D) float64 {
	x := math.Max(0, math.Max(a.Min.X-b.Max.X, b.Min.X-a.Max.X))
	y := math.Max(0, math.Max(a.Min.Y-b.Max.Y, b.Min.Y-a.Max.Y))
	return math.Hypot(x, y)
}

func positiveConfigNumber(raw json.RawMessage) (float64, bool) {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		s = string(raw)
	}
	n, err := strconv.ParseFloat(s, 64)
	return n, err == nil && n > 0 && n <= 1e4
}

func bedExclusions(raw json.RawMessage) ([]Bounds3D, bool) {
	var points []string
	if json.Unmarshal(raw, &points) != nil || points == nil {
		return nil, false
	}
	if len(points) == 1 && points[0] == "0x0" {
		return nil, true
	}
	if len(points)%4 != 0 {
		return nil, false
	}
	var areas []Bounds3D
	for i := 0; i < len(points); i += 4 {
		box, _ := json.Marshal(points[i : i+4])
		b, ok := rectangularBed(box)
		if !ok {
			return nil, false
		}
		areas = append(areas, b)
	}
	return areas, true
}

func recordedTowerBounds(p *ProjectArchive, plate int) *Bounds3D {
	if !p.Sliced {
		return nil
	}
	name := fmt.Sprintf("Metadata/plate_%d.json", plate)
	raw, err := p.Read(name)
	if err != nil {
		return nil
	}
	var doc struct {
		Objects []struct {
			ID     int       `json:"id"`
			Name   string    `json:"name"`
			Bounds []float64 `json:"bbox"`
		} `json:"bbox_objects"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	var found *Bounds3D
	for _, obj := range doc.Objects {
		if obj.Name != "wipe_tower" || obj.ID != 999+plate {
			continue
		}
		v := obj.Bounds
		if found != nil || len(v) != 4 || v[2] <= v[0] || v[3] <= v[1] {
			return nil
		}
		lo, hi := XYZ{X: v[0], Y: v[1]}, XYZ{X: v[2], Y: v[3]}
		if !boundedXYZ(lo, 1e4) || !boundedXYZ(hi, 1e4) {
			return nil
		}
		found = &Bounds3D{lo, hi}
	}
	return found
}
