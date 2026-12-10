package main

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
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

func validateSliceSupportFilaments(source *analysis.SliceExpectation, profile map[string]json.RawMessage, overrides map[string]string, selectedCount int) error {
	check := func(key, value string) error {
		if err := analysis.ValidateSupportFilament(key, value, source.Settings); err != nil {
			return err
		}
		position, err := strconv.Atoi(value)
		if err != nil || position > selectedCount {
			return fmt.Errorf("%s=%s does not fit the selected filament vector", key, value)
		}
		return nil
	}
	carrySupport := sourceSupportEnabled(source.Settings["enable_support"])
	for _, key := range []string{"support_filament", "support_interface_filament"} {
		if value, ok := overrides[key]; ok {
			if err := check(key, value); err != nil {
				return err
			}
		} else {
			raw, origin := profile[key], "selected profile"
			if carried := source.Settings[key]; carrySupport && carried != nil {
				raw, origin = carried, "source project carry-over"
			}
			if raw != nil {
				var value json.Number
				if err := json.Unmarshal(raw, &value); err != nil {
					return fmt.Errorf("%s %s has an unsupported value: %w", origin, key, err)
				}
				if err := check(key, value.String()); err != nil {
					return fmt.Errorf("%s: %w", origin, err)
				}
			}
		}
		for _, object := range source.Model.Objects {
			if value, ok := object.Settings[key]; ok {
				if err := check(key, value); err != nil {
					return fmt.Errorf("object %s: %w", object.ID, err)
				}
			}
		}
	}
	return nil
}

// Match BamBuddy's one-way support carry-over; MCP does not send design overrides.
func sourceSupportEnabled(raw json.RawMessage) bool {
	if raw == nil {
		return false
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return true // Conservatively validate carry-over on an unrecognized value.
	}
	switch value {
	case nil, false, float64(0), "0", "false", "False", "":
		return false
	default:
		return true
	}
}
