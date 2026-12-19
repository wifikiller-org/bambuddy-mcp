package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type ValidateSequentialPrintInput struct {
	SourceID          int    `json:"source_id" jsonschema:"Exact unsliced source library file ID"`
	ResultID          int    `json:"result_id" jsonschema:"Exact sliced result library file ID"`
	RequestedSequence string `json:"requested_sequence,omitempty" jsonschema:"Optional requested print_sequence: by layer or by object"`
}

type sequentialCheck struct {
	State    string `json:"state"`
	Evidence string `json:"evidence"`
}

type sequentialPlateEvidence struct {
	PlateID                int                          `json:"plate_id"`
	EmbeddedSequence       string                       `json:"embedded_sequence"`
	ResultEmbeddedSequence string                       `json:"result_embedded_sequence,omitempty"`
	SourcePlateOverride    string                       `json:"source_plate_override,omitempty"`
	ResultPlateOverride    string                       `json:"result_plate_override,omitempty"`
	EffectiveSequence      string                       `json:"effective_sequence"`
	GCodeSequence          string                       `json:"gcode_sequence"`
	GCodeSettings          map[string]string            `json:"gcode_settings,omitempty"`
	ObjectMarkerOrder      analysis.GCodeObjectOrder    `json:"object_marker_order"`
	SequenceConsistency    sequentialCheck              `json:"sequence_consistency"`
	NativeCollision        sequentialCheck              `json:"native_collision_check"`
	GeometricClearance     sequentialCheck              `json:"geometric_clearance_check"`
	SlicerWarnings         []analysis.Warning           `json:"slicer_warnings"`
	SourceOverrides        map[string]map[string]string `json:"source_object_overrides,omitempty"`
	ResultOverrides        map[string]map[string]string `json:"result_object_overrides,omitempty"`
}

type sequentialValidationOutput struct {
	SourceID                int                       `json:"source_id"`
	ResultID                int                       `json:"result_id"`
	SourceSHA256            string                    `json:"source_sha256,omitempty"`
	ResultSHA256            string                    `json:"result_sha256,omitempty"`
	RequestedSequence       string                    `json:"requested_sequence"`
	RequestedSequenceStatus string                    `json:"requested_sequence_status"`
	SlicerVersion           string                    `json:"slicer_version,omitempty"`
	Plates                  []sequentialPlateEvidence `json:"plates"`
	NativeCollisionCheck    sequentialCheck           `json:"native_collision_check"`
	GeometricClearanceCheck sequentialCheck           `json:"geometric_clearance_check"`
	MissingOrConflicting    []string                  `json:"missing_or_conflicting_information"`
	SlicerWarnings          []string                  `json:"slicer_warnings"`
	Limitations             []string                  `json:"limitations"`
}

func registerSequentialValidation(s *mcp.Server, c *bambuddy.Client) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "validate_sequential_print",
		Description: "Read-only comparison of an unsliced and sliced library 3MF. Reports requested, embedded, G-code and OBJECT_ID-marker sequence evidence, plate/object overrides and slicer warnings. An explicit slicer collision warning can report collision_detected; it never verifies clearance. Missing warnings and successful slicing do not prove safety.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in ValidateSequentialPrintInput) (*mcp.CallToolResult, Output, error) {
		if in.SourceID < 1 || in.ResultID < 1 || in.SourceID == in.ResultID ||
			(in.RequestedSequence != "" && in.RequestedSequence != "by layer" && in.RequestedSequence != "by object") {
			return nil, Output{}, fmt.Errorf("source_id and result_id must be distinct positive library file IDs; requested_sequence must be by layer or by object")
		}
		source, err := c.Download(ctx, in.SourceID)
		if err != nil {
			return nil, Output{}, err
		}
		result, err := c.Download(ctx, in.ResultID)
		if err != nil {
			return nil, Output{}, err
		}
		out := sequentialValidationOutput{
			SourceID: in.SourceID, ResultID: in.ResultID, SourceSHA256: digest(source), ResultSHA256: digest(result),
			RequestedSequence: in.RequestedSequence, RequestedSequenceStatus: "unknown",
			Plates: []sequentialPlateEvidence{}, MissingOrConflicting: []string{}, SlicerWarnings: []string{},
			Limitations: []string{
				"No native collision result is persisted in the 3MF or exposed by the current BamBuddy API.",
				"Geometry-only spacing does not model the complete toolhead, gantry, rod, finished-object, support/brim/raft, prime-tower or between-object travel envelope.",
				"G-code OBJECT_ID markers establish marker-block ordering only; they do not prove extrusion order for arbitrary custom G-code or physical collision freedom.",
			},
		}
		sourcePlan, sourceErr := analysis.PrepareSlice(source, 0)
		if sourceErr != nil {
			out.MissingOrConflicting = append(out.MissingOrConflicting, "unsliced source layout unavailable: "+sourceErr.Error())
			out.NativeCollisionCheck = sequentialCheck{State: "unknown", Evidence: "source layout could not be established"}
			out.GeometricClearanceCheck = sequentialCheck{State: "unknown", Evidence: "source geometry or machine inputs are unavailable"}
			return nil, Output{Data: out}, nil
		}
		if archive, err := analysis.OpenProjectArchive(source); err != nil || archive.Sliced {
			reason := "source file contains sliced artifacts (G-code, G-code checksum or slice metadata) and cannot be established as an unsliced project"
			if err != nil {
				reason = "source archive could not be classified as unsliced: " + err.Error()
			}
			out.MissingOrConflicting = append(out.MissingOrConflicting, reason)
			out.NativeCollisionCheck = sequentialCheck{State: "unknown", Evidence: "source file is not established as unsliced"}
			out.GeometricClearanceCheck = sequentialCheck{State: "unknown", Evidence: "source file is not established as unsliced"}
			return nil, Output{Data: out}, nil
		}
		if len(sourcePlan.Layout.Plates) == 0 {
			out.MissingOrConflicting = append(out.MissingOrConflicting, "unsliced source has no identifiable plates")
			out.NativeCollisionCheck = sequentialCheck{State: "unknown", Evidence: "source plate layout is unavailable"}
			out.GeometricClearanceCheck = sequentialCheck{State: "unknown", Evidence: "source plate layout is unavailable"}
			return nil, Output{Data: out}, nil
		}
		report, reportErr := analysis.Parse(result)
		if reportErr != nil {
			out.MissingOrConflicting = append(out.MissingOrConflicting, "sliced result report unavailable: "+reportErr.Error())
			out.NativeCollisionCheck = sequentialCheck{State: "unknown", Evidence: "sliced metadata and warnings could not be read"}
			out.GeometricClearanceCheck = sequentialCheck{State: "unknown", Evidence: "result layout could not be compared"}
			return nil, Output{Data: out}, nil
		}
		out.SlicerVersion = report.Version
		if out.SlicerVersion == "" {
			out.MissingOrConflicting = append(out.MissingOrConflicting, "slicer version is not recorded in the sliced result")
		}
		resultPlan, resultErr := analysis.PrepareSlice(result, 0)
		if resultErr != nil {
			out.MissingOrConflicting = append(out.MissingOrConflicting, "sliced result layout unavailable: "+resultErr.Error())
		}
		var validation analysis.SliceValidation
		if resultErr == nil {
			validation = analysis.ValidateSliceContext(ctx, sourcePlan, result, report)
			out.MissingOrConflicting = append(out.MissingOrConflicting, validation.Unknown...)
			out.MissingOrConflicting = append(out.MissingOrConflicting, validation.Failures...)
		}
		plates := make(map[int]analysis.Plate, len(report.Plates))
		resultPlateIDs := make(map[int]bool, len(report.Plates))
		collisionWarningFound := false
		for _, plate := range report.Plates {
			plates[plate.Index] = plate
			if resultPlateIDs[plate.Index] {
				out.MissingOrConflicting = append(out.MissingOrConflicting, fmt.Sprintf("slice report contains duplicate plate %d entries", plate.Index))
			}
			resultPlateIDs[plate.Index] = true
			for _, warning := range plate.Warnings {
				out.SlicerWarnings = append(out.SlicerWarnings, fmt.Sprintf("plate %d warning %s (level %d): %s", plate.Index, warning.Code, warning.Level, warning.Message))
				if explicitSequentialCollisionWarning(warning.Message) {
					collisionWarningFound = true
				}
			}
		}
		sourcePlateIDs := make(map[int]bool, len(sourcePlan.Layout.Plates))
		hasSequential, allSourcePlatesByLayer, allRequestedMatch := false, len(sourcePlan.Layout.Plates) > 0, in.RequestedSequence != ""
		for _, plate := range sourcePlan.Layout.Plates {
			sourcePlateIDs[plate.ID] = true
			sourceEmbedded := decodeSequence(sourcePlan.Settings["print_sequence"])
			sourceOverride := plate.Settings["print_sequence"]
			sourceEffective := sourceEmbedded
			if sourceOverride != "" {
				sourceEffective = sourceOverride
			}
			resultEmbedded := ""
			resultOverride := ""
			resultEffective := ""
			if resultPlan != nil {
				resultEmbedded = decodeSequence(resultPlan.Settings["print_sequence"])
				for _, resultPlate := range resultPlan.Model.Plates {
					if resultPlate.Settings["plater_id"] == strconv.Itoa(plate.ID) {
						resultOverride = resultPlate.Settings["print_sequence"]
					}
				}
				resultEffective = resultEmbedded
				if resultOverride != "" {
					resultEffective = resultOverride
				}
			}
			gcode, gcodeErr := analysis.PlateGcode(result, plate.ID)
			gcodeConfig := map[string]string(nil)
			gcodeSequence := ""
			if gcodeErr == nil {
				gcodeConfig = analysis.GCodeConfigBlock(gcode)
				var sequenceErr error
				if gcodeSequence, sequenceErr = analysis.GCodeConfigSingleValue(gcode, "print_sequence"); sequenceErr != nil {
					out.MissingOrConflicting = append(out.MissingOrConflicting, fmt.Sprintf("plate %d: G-code print_sequence is ambiguous: %v", plate.ID, sequenceErr))
				}
			} else {
				out.MissingOrConflicting = append(out.MissingOrConflicting, fmt.Sprintf("plate %d: G-code unavailable: %v", plate.ID, gcodeErr))
			}
			effective := gcodeSequence
			if effective == "" {
				effective = resultEffective
			}
			if effective == "" {
				effective = sourceEffective
			}
			isSequential := effective == "by object" || sourceEffective == "by object" || resultEffective == "by object"
			isLayered := gcodeSequence == "by layer" && sourceEffective != "by object" && resultEffective != "by object"
			hasSequential = hasSequential || isSequential
			allSourcePlatesByLayer = allSourcePlatesByLayer && isLayered
			consistency := sequentialCheck{State: "unknown", Evidence: "requested, embedded and G-code sequence values are incomplete or inconsistent"}
			if !isSequential && isLayered {
				consistency = sequentialCheck{State: "not_applicable", Evidence: "plate is configured by layer"}
			} else if in.RequestedSequence != "" && gcodeSequence != "" && analysis.SameProcessConfigValue("print_sequence", in.RequestedSequence, gcodeSequence) {
				consistency = sequentialCheck{State: "verified", Evidence: "explicit requested sequence matches this plate's G-code CONFIG_BLOCK"}
				if sourceEffective != "" && !analysis.SameProcessConfigValue("print_sequence", sourceEffective, gcodeSequence) {
					out.MissingOrConflicting = append(out.MissingOrConflicting, fmt.Sprintf("plate %d: source effective sequence %q differs from G-code sequence %q", plate.ID, sourceEffective, gcodeSequence))
					consistency = sequentialCheck{State: "unknown", Evidence: "requested sequence matches G-code, but source sequence conflicts"}
				}
				if resultEffective != "" && !analysis.SameProcessConfigValue("print_sequence", resultEffective, gcodeSequence) {
					out.MissingOrConflicting = append(out.MissingOrConflicting, fmt.Sprintf("plate %d: result effective sequence %q differs from G-code sequence %q", plate.ID, resultEffective, gcodeSequence))
					consistency = sequentialCheck{State: "unknown", Evidence: "requested sequence matches G-code, but result plate/project metadata conflicts"}
				}
			}
			if in.RequestedSequence != "" && gcodeSequence != "" && analysis.SameProcessConfigValue("print_sequence", in.RequestedSequence, gcodeSequence) {
				if resultEffective != "" && resultEffective != gcodeSequence || sourceEffective != "" && sourceEffective != gcodeSequence {
					allRequestedMatch = false
				}
			} else if in.RequestedSequence != "" {
				allRequestedMatch = false
			}

			markerOrder := analysis.GCodeObjectOrder{State: "unknown", Scope: "OBJECT_ID marker blocks only; custom G-code, extrusion and collision safety are not verified", Reason: "marker evidence unavailable"}
			if order, ok := validation.ObjectOrder[plate.ID]; ok {
				markerOrder = order
			}
			native := sequentialCheck{State: "unknown", Evidence: "sequence evidence is insufficient to determine whether sequential collision validation applies"}
			clearance := sequentialCheck{State: "unknown", Evidence: "sequence evidence is insufficient to determine whether sequential clearance validation applies"}
			if isLayered {
				native = sequentialCheck{State: "not_applicable", Evidence: "plate is positively configured by layer"}
				clearance = sequentialCheck{State: "not_applicable", Evidence: "plate is positively configured by layer"}
			}
			if isSequential {
				native = sequentialCheck{State: "unknown", Evidence: "no native collision result is stored in this 3MF or returned by the BamBuddy job API"}
				clearance = sequentialCheck{State: "unknown", Evidence: "complete machine geometry and toolpath-dependent clearance are not available to this check"}
			}
			warnings := []analysis.Warning{}
			if value, ok := plates[plate.ID]; ok {
				warnings = value.Warnings
				for _, warning := range warnings {
					if explicitSequentialCollisionWarning(warning.Message) {
						native = sequentialCheck{State: "collision_detected", Evidence: fmt.Sprintf("slicer warning %s: %s", warning.Code, warning.Message)}
						clearance = sequentialCheck{State: "unknown", Evidence: "explicit slicer collision warning is not a geometric clearance calculation"}
					}
				}
			} else {
				out.MissingOrConflicting = append(out.MissingOrConflicting, fmt.Sprintf("plate %d: no slice report entry", plate.ID))
			}
			plateEvidence := sequentialPlateEvidence{
				PlateID: plate.ID, EmbeddedSequence: sourceEmbedded, ResultEmbeddedSequence: resultEmbedded,
				SourcePlateOverride: sourceOverride, ResultPlateOverride: resultOverride,
				EffectiveSequence: effective, GCodeSequence: gcodeSequence, GCodeSettings: gcodeConfig,
				ObjectMarkerOrder: markerOrder, SequenceConsistency: consistency,
				NativeCollision: native, GeometricClearance: clearance, SlicerWarnings: warnings,
			}
			if validation.SourceObjectOverrides != nil {
				plateEvidence.SourceOverrides = validation.SourceObjectOverrides
			}
			if validation.ResultObjectOverrides != nil {
				plateEvidence.ResultOverrides = validation.ResultObjectOverrides
			}
			out.Plates = append(out.Plates, plateEvidence)
		}
		for plateID := range resultPlateIDs {
			if !sourcePlateIDs[plateID] {
				allSourcePlatesByLayer = false
				allRequestedMatch = false
				out.MissingOrConflicting = append(out.MissingOrConflicting, fmt.Sprintf("slice report contains result plate %d with no matching source plate", plateID))
			}
		}
		switch {
		case collisionWarningFound:
			out.NativeCollisionCheck = sequentialCheck{State: "collision_detected", Evidence: "at least one result plate contains an explicit slicer collision warning"}
			out.GeometricClearanceCheck = sequentialCheck{State: "unknown", Evidence: "a native warning reports collision, but no separate geometry clearance computation was performed"}
		case allSourcePlatesByLayer:
			out.NativeCollisionCheck = sequentialCheck{State: "not_applicable", Evidence: "all source plates are positively established as by-layer"}
			out.GeometricClearanceCheck = sequentialCheck{State: "not_applicable", Evidence: "sequential by-object clearance does not apply to the established by-layer plates"}
		case !hasSequential:
			out.NativeCollisionCheck = sequentialCheck{State: "unknown", Evidence: "sequence evidence is incomplete; absence of by-object evidence does not establish by-layer printing"}
			out.GeometricClearanceCheck = sequentialCheck{State: "unknown", Evidence: "sequence evidence is incomplete; clearance applicability is unknown"}
		default:
			out.NativeCollisionCheck = sequentialCheck{State: "unknown", Evidence: "G-code sequence and successful slicing are not native collision-clearance evidence"}
			out.GeometricClearanceCheck = sequentialCheck{State: "unknown", Evidence: "no complete geometric clearance evaluation is available"}
		}
		if in.RequestedSequence == "" {
			out.RequestedSequenceStatus = "unknown"
			out.MissingOrConflicting = append(out.MissingOrConflicting, "requested print sequence was not supplied")
		} else if allRequestedMatch {
			out.RequestedSequenceStatus = "verified"
		} else {
			out.RequestedSequenceStatus = "unknown"
			out.MissingOrConflicting = append(out.MissingOrConflicting, "the requested sequence is not consistently established on every plate")
		}
		if out.SlicerWarnings == nil {
			out.SlicerWarnings = []string{}
		}
		return nil, Output{Data: out}, nil
	})
}

func decodeSequence(raw json.RawMessage) string {
	var value string
	if len(raw) != 0 && json.Unmarshal(raw, &value) == nil {
		return value
	}
	return ""
}

func explicitSequentialCollisionWarning(message string) bool {
	lower := strings.ToLower(strings.TrimSpace(message))
	normalized := strings.Join(strings.Fields(strings.NewReplacer("_", " ", "-", " ").Replace(lower)), " ")
	if strings.Contains(normalized, "no collision") || strings.Contains(normalized, "not detected") {
		return false
	}
	return strings.Contains(normalized, "sequential collision detected") ||
		strings.Contains(normalized, "object collision in sequential print") ||
		strings.Contains(normalized, "object collision in seq print") ||
		strings.Contains(normalized, "collides with a previously printed object")
}

func anyPlateCollisionState(plates []sequentialPlateEvidence, state string) bool {
	for _, plate := range plates {
		if plate.NativeCollision.State == state {
			return true
		}
	}
	return false
}
