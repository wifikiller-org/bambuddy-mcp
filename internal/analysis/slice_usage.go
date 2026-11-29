package analysis

import (
	"fmt"
	"math"
)

type FilamentUsage struct {
	Grams         *float64 `json:"grams"`
	Millimeters   *float64 `json:"millimeters"`
	PositionGrams *float64 `json:"position_grams"`
	GramSource    string   `json:"gram_source"`
	Issues        []string `json:"issues"`
}

func nonnegative(value float64) bool {
	return value >= 0 && !math.IsNaN(value) && !math.IsInf(value, 0)
}

// Each row is a filament position on one plate. The plate weight is independent
// evidence and can include consumption that the per-position metadata omits.
func (r Report) filamentUsage() FilamentUsage {
	out := FilamentUsage{Issues: []string{}}
	var grams, millimeters, positionGrams float64
	weightComplete, lengthComplete := true, true
	positionWeightsComplete := true
	usedPlateWeight, usedPositions := false, false
	for _, p := range r.Plates {
		var plateGrams, plateMM float64
		gramsComplete, mmComplete := len(p.Filaments) > 0, len(p.Filaments) > 0
		seen := map[int]bool{}
		for _, f := range p.Filaments {
			if f.ID < 1 || seen[f.ID] {
				gramsComplete, mmComplete = false, false
			}
			seen[f.ID] = true
			if f.UsedGrams == nil || !nonnegative(*f.UsedGrams) {
				gramsComplete = false
			} else {
				plateGrams += *f.UsedGrams
			}
			if f.UsedMeters == nil || !nonnegative(*f.UsedMeters) {
				mmComplete = false
			} else {
				plateMM += *f.UsedMeters * 1000
			}
		}
		positionWeightsComplete = positionWeightsComplete && gramsComplete
		positionGrams += plateGrams
		if p.RecordedGrams != nil {
			grams += *p.RecordedGrams
			usedPlateWeight = true
			if gramsComplete && math.Abs(*p.RecordedGrams-plateGrams) > 0.005*float64(len(p.Filaments)+1)+1e-9 {
				out.Issues = append(out.Issues, fmt.Sprintf("plate %d weight differs from filament position sum", p.Index))
			}
		} else if gramsComplete {
			grams += plateGrams
			usedPositions = true
		} else {
			weightComplete = false
		}
		lengthComplete = lengthComplete && mmComplete
		millimeters += plateMM
	}
	if weightComplete && nonnegative(grams) {
		out.Grams = &grams
		out.GramSource = "filament_positions"
		if usedPlateWeight {
			out.GramSource = "plate_weight"
			if usedPositions {
				out.GramSource = "plate_weight_with_filament_position_fallback"
			}
		}
	}
	if positionWeightsComplete && nonnegative(positionGrams) {
		out.PositionGrams = &positionGrams
	}
	if lengthComplete && nonnegative(millimeters) {
		out.Millimeters = &millimeters
	}
	return out
}
