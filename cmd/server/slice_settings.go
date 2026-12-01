package main

import (
	"encoding/json"
	"fmt"
)

// BamBuddy applies bed_type to the resolved process preset before handing it to
// the slicer. The embedded-settings path uses the project's value directly.
func projectSliceBedType(settings []byte) (string, error) {
	var cfg struct {
		BedType string `json:"curr_bed_type"`
	}
	if err := json.Unmarshal(settings, &cfg); err != nil {
		return "", fmt.Errorf("invalid embedded project bed type: %w", err)
	}
	return normalizeSliceBedType(cfg.BedType)
}

func normalizeSliceBedType(value string) (string, error) {
	switch value {
	case "", "Cool Plate", "Engineering Plate", "High Temp Plate", "Textured PEI Plate", "Supertack Plate", "Textured Cool Plate":
		return value, nil
	case "Smooth PEI Plate":
		return "High Temp Plate", nil
	case "Cool Plate (SuperTack)":
		return "Supertack Plate", nil
	default:
		return "", fmt.Errorf("bed type %q is not supported by the BamBuddy slicing API", value)
	}
}
