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
	SourceID          int    `json:"source_id,omitempty" jsonschema:"Optional exact source library file ID; result-only validation is supported"`
	ResultID          int    `json:"result_id" jsonschema:"Exact sliced result library file ID"`
	RequestedSequence string `json:"requested_sequence,omitempty" jsonschema:"Optional requested print_sequence: by layer or by object"`
}

type sequentialCheck struct {
	State    string `json:"state"`
	Evidence string `json:"evidence"`
}

type sequentialPlateEvidence struct {
	PlateID                int                          `json:"plate_id"`
	ObjectCount            int                          `json:"object_count,omitempty"`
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
	ValidationStatus        string                     `json:"validation_status"`
	SourceID                int                        `json:"source_id"`
	ResultID                int                        `json:"result_id"`
	SourceSHA256            string                     `json:"source_sha256,omitempty"`
	ResultSHA256            string                     `json:"result_sha256,omitempty"`
	RequestedSequence       string                     `json:"requested_sequence"`
	RequestedSequenceStatus string                     `json:"requested_sequence_status"`
	SlicerVersion           string                     `json:"slicer_version,omitempty"`
	Plates                  []sequentialPlateEvidence  `json:"plates"`
	NativeCollisionCheck    sequentialCheck            `json:"native_collision_check"`
	GeometricClearanceCheck sequentialCheck            `json:"geometric_clearance_check"`
	MissingOrConflicting    []string                   `json:"missing_or_conflicting_information"`
	SlicerWarnings          []string                   `json:"slicer_warnings"`
	Limitations             []string                   `json:"limitations"`
	Checks                  map[string]sequentialCheck `json:"checks,omitempty"`
}

func registerSequentialValidation(s *mcp.Server, c *bambuddy.Client) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "validate_sequential_print",
		Description: "Read-only validation of an independently inspectable sliced result, optionally compared with a source library 3MF. Reports requested, embedded, G-code and OBJECT_ID-marker evidence, plate/object overrides and slicer warnings. Sliced sources and missing sources do not stop result validation. Explicit collision warnings can report collision_detected; missing warnings and successful slicing never prove clearance.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in ValidateSequentialPrintInput) (*mcp.CallToolResult, Output, error) {
		if in.ResultID < 1 || in.SourceID < 0 || in.SourceID == in.ResultID ||
			(in.RequestedSequence != "" && in.RequestedSequence != "by layer" && in.RequestedSequence != "by object") {
			return nil, Output{}, fmt.Errorf("result_id must be a positive library file ID; optional source_id must be positive and distinct; requested_sequence must be by layer or by object")
		}
		sourceID := in.SourceID
		var source []byte
		sourceDownloadErr := error(nil)
		if sourceID > 0 {
			source, sourceDownloadErr = c.Download(ctx, sourceID)
		}
		result, err := c.Download(ctx, in.ResultID)
		if err != nil {
			return nil, Output{}, err
		}
		out := sequentialValidationOutput{
			ValidationStatus: "partial", SourceID: sourceID, ResultID: in.ResultID, ResultSHA256: digest(result),
			RequestedSequence: in.RequestedSequence, RequestedSequenceStatus: "unknown",
			Plates: []sequentialPlateEvidence{}, MissingOrConflicting: []string{}, SlicerWarnings: []string{},
			Limitations: []string{
				"No native collision result is persisted in the 3MF or exposed by the current BamBuddy API.",
				"Geometry-only spacing does not model the complete toolhead, gantry, rod, finished-object, support/brim/raft, prime-tower or between-object travel envelope.",
				"G-code OBJECT_ID markers establish marker-block ordering only; they do not prove extrusion order for arbitrary custom G-code or physical collision freedom.",
			},
			Checks: map[string]sequentialCheck{},
		}

		var sourcePlan *analysis.SliceExpectation
		if sourceID == 0 {
			out.Checks["source_inspection"] = sequentialCheck{State: "not_applicable", Evidence: "no source_id was supplied"}
		} else if sourceDownloadErr != nil {
			out.SourceSHA256 = ""
			out.Checks["source_inspection"] = sequentialCheck{State: "invalid_input", Evidence: "source file could not be downloaded: " + sourceDownloadErr.Error()}
			out.MissingOrConflicting = append(out.MissingOrConflicting, "source file unavailable: "+sourceDownloadErr.Error())
		} else {
			out.SourceSHA256 = digest(source)
			archive, archiveErr := analysis.OpenProjectArchive(source)
			if archiveErr == nil && archive.Sliced {
				out.Checks["source_inspection"] = sequentialCheck{State: "unknown", Evidence: "source contains slicing artifacts; historical project information may be usable only for suitable embedded settings"}
				out.MissingOrConflicting = append(out.MissingOrConflicting, "source file contains sliced artifacts and is not suitable as an unsliced baseline")
			} else if archiveErr != nil {
				out.Checks["source_inspection"] = sequentialCheck{State: "invalid_input", Evidence: "source archive could not be classified: " + archiveErr.Error()}
				out.MissingOrConflicting = append(out.MissingOrConflicting, "source archive could not be classified: "+archiveErr.Error())
			} else {
				out.Checks["source_inspection"] = sequentialCheck{State: "verified", Evidence: "source archive established as unsliced"}
				var sourceErr error
				sourcePlan, sourceErr = analysis.PrepareSlice(source, 0)
				if sourceErr != nil {
					out.Checks["source_project_configuration"] = sequentialCheck{State: "unknown", Evidence: "source project configuration unavailable: " + sourceErr.Error()}
					out.MissingOrConflicting = append(out.MissingOrConflicting, "source project configuration unavailable: "+sourceErr.Error())
					sourcePlan = nil
				} else {
					out.Checks["source_project_configuration"] = sequentialCheck{State: "verified", Evidence: "source project layout and embedded configuration were read"}
				}
			}
		}

		report, reportErr := analysis.Parse(result)
		if reportErr != nil {
			out.MissingOrConflicting = append(out.MissingOrConflicting, "sliced result report unavailable: "+reportErr.Error())
			out.Checks["result_inspection"] = sequentialCheck{State: "invalid_input", Evidence: "sliced result report unavailable: " + reportErr.Error()}
			out.NativeCollisionCheck = sequentialCheck{State: "unknown", Evidence: "sliced metadata and warnings could not be read"}
			out.GeometricClearanceCheck = sequentialCheck{State: "unknown", Evidence: "result layout could not be compared"}
			out.ValidationStatus = "failed"
			return nil, Output{Data: out}, nil
		}
		out.Checks["result_inspection"] = sequentialCheck{State: "verified", Evidence: "slice report and result SHA-256 were read"}
		out.SlicerVersion = report.Version
		if out.SlicerVersion == "" {
			out.MissingOrConflicting = append(out.MissingOrConflicting, "slicer version is not recorded in the sliced result")
		}
		resultPlan, resultErr := analysis.PrepareSlice(result, 0)
		if resultErr != nil {
			out.MissingOrConflicting = append(out.MissingOrConflicting, "sliced result layout unavailable: "+resultErr.Error())
			out.Checks["result_project_configuration"] = sequentialCheck{State: "unknown", Evidence: "result project layout unavailable: " + resultErr.Error()}
		} else {
			out.Checks["result_project_configuration"] = sequentialCheck{State: "verified", Evidence: "result project layout and embedded configuration were read"}
		}
		var validation analysis.SliceValidation
		var markerValidation analysis.SliceValidation
		sourceComparisonMismatch, sourceComparisonUnknown := false, false
		if resultErr == nil {
			markerValidation = analysis.ValidateSliceContext(ctx, resultPlan, result, report)
			for _, failure := range markerValidation.Failures {
				out.MissingOrConflicting = appendUniqueValidationMessage(out.MissingOrConflicting, failure)
			}
			for _, unknown := range markerValidation.Unknown {
				out.MissingOrConflicting = appendUniqueValidationMessage(out.MissingOrConflicting, unknown)
			}
			if sourcePlan != nil {
				validation = analysis.ValidateSliceContext(ctx, sourcePlan, result, report)
				if len(validation.Failures) > 0 {
					sourceComparisonMismatch = true
				}
				for _, unknown := range validation.Unknown {
					if isComparisonSpecificUnknown(unknown) {
						sourceComparisonUnknown = true
					}
				}
			}
			for _, unknown := range validation.Unknown {
				out.MissingOrConflicting = appendUniqueValidationMessage(out.MissingOrConflicting, unknown)
			}
			for _, failure := range validation.Failures {
				out.MissingOrConflicting = appendUniqueValidationMessage(out.MissingOrConflicting, failure)
			}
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
		sourcePlateIDs := map[int]bool{}
		if sourcePlan != nil {
			for _, plate := range sourcePlan.Layout.Plates {
				sourcePlateIDs[plate.ID] = true
			}
		}
		resultPlateIDsForObjects := map[int]int{}
		if labels, labelsErr := analysis.SlicedObjectLabels(result); labelsErr == nil {
			for plateID, objects := range labels {
				count := 0
				for _, object := range objects {
					if !object.Skipped {
						count++
					}
				}
				resultPlateIDsForObjects[plateID] = count
			}
		}
		hasSequential, allResultPlatesByLayer, allRequestedMatch := false, len(report.Plates) > 0, in.RequestedSequence != ""
		gcodeConfigComplete := true
		for _, reportPlate := range report.Plates {
			plateID := reportPlate.Index
			sourceEmbedded, sourceOverride, sourceEffective := "", "", ""
			if sourcePlan != nil {
				sourceEmbedded = decodeSequence(sourcePlan.Settings["print_sequence"])
				for _, sourcePlate := range sourcePlan.Layout.Plates {
					if sourcePlate.ID == plateID {
						sourceOverride = sourcePlate.Settings["print_sequence"]
					}
				}
				sourceEffective = sourceEmbedded
				if sourceOverride != "" {
					sourceEffective = sourceOverride
				}
			}
			resultEmbedded, resultOverride, resultEffective := "", "", ""
			if resultPlan != nil {
				resultEmbedded = decodeSequence(resultPlan.Settings["print_sequence"])
				for _, resultPlate := range resultPlan.Model.Plates {
					if resultPlate.Settings["plater_id"] == strconv.Itoa(plateID) {
						resultOverride = resultPlate.Settings["print_sequence"]
					}
				}
				resultEffective = resultEmbedded
				if resultOverride != "" {
					resultEffective = resultOverride
				}
			}
			gcode, gcodeErr := analysis.PlateGcode(result, plateID)
			gcodeConfig := map[string]string(nil)
			gcodeSequence := ""
			gcodeSequenceReadable := false
			if gcodeErr == nil {
				gcodeConfig = analysis.GCodeConfigBlock(gcode)
				var sequenceErr error
				if gcodeSequence, sequenceErr = analysis.GCodeConfigSingleValue(gcode, "print_sequence"); sequenceErr != nil {
					out.MissingOrConflicting = append(out.MissingOrConflicting, fmt.Sprintf("plate %d: G-code print_sequence is ambiguous: %v", plateID, sequenceErr))
				} else if gcodeSequence != "" {
					gcodeSequenceReadable = true
				}
			} else {
				out.MissingOrConflicting = append(out.MissingOrConflicting, fmt.Sprintf("plate %d: G-code unavailable: %v", plateID, gcodeErr))
			}
			if !gcodeSequenceReadable {
				gcodeConfigComplete = false
				if sourcePlan != nil {
					sourceComparisonUnknown = true
				}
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
			allResultPlatesByLayer = allResultPlatesByLayer && isLayered
			consistency := sequentialCheck{State: "unknown", Evidence: "requested, embedded and G-code sequence values are incomplete or inconsistent"}
			if !isSequential && isLayered {
				consistency = sequentialCheck{State: "not_applicable", Evidence: "plate is configured by layer"}
			} else if in.RequestedSequence != "" && gcodeSequence != "" && analysis.SameProcessConfigValue("print_sequence", in.RequestedSequence, gcodeSequence) {
				consistency = sequentialCheck{State: "verified", Evidence: "explicit requested sequence matches this plate's G-code CONFIG_BLOCK"}
				if sourceEffective != "" && !analysis.SameProcessConfigValue("print_sequence", sourceEffective, gcodeSequence) {
					out.MissingOrConflicting = append(out.MissingOrConflicting, fmt.Sprintf("plate %d: source effective sequence %q differs from G-code sequence %q", plateID, sourceEffective, gcodeSequence))
					consistency = sequentialCheck{State: "unknown", Evidence: "requested sequence matches G-code, but source sequence conflicts"}
					sourceComparisonMismatch = true
				}
				if resultEffective != "" && !analysis.SameProcessConfigValue("print_sequence", resultEffective, gcodeSequence) {
					out.MissingOrConflicting = append(out.MissingOrConflicting, fmt.Sprintf("plate %d: result effective sequence %q differs from G-code sequence %q", plateID, resultEffective, gcodeSequence))
					consistency = sequentialCheck{State: "unknown", Evidence: "requested sequence matches G-code, but result plate/project metadata conflicts"}
					sourceComparisonMismatch = true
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
			if order, ok := markerValidation.ObjectOrder[plateID]; ok {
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
			if value, ok := plates[plateID]; ok {
				warnings = value.Warnings
				for _, warning := range warnings {
					if explicitSequentialCollisionWarning(warning.Message) {
						native = sequentialCheck{State: "collision_detected", Evidence: fmt.Sprintf("slicer warning %s: %s", warning.Code, warning.Message)}
						clearance = sequentialCheck{State: "unknown", Evidence: "explicit slicer collision warning is not a geometric clearance calculation"}
					}
				}
			} else {
				out.MissingOrConflicting = append(out.MissingOrConflicting, fmt.Sprintf("plate %d: no slice report entry", plateID))
			}
			plateEvidence := sequentialPlateEvidence{
				PlateID: plateID, ObjectCount: resultPlateIDsForObjects[plateID],
				EmbeddedSequence: sourceEmbedded, ResultEmbeddedSequence: resultEmbedded,
				SourcePlateOverride: sourceOverride, ResultPlateOverride: resultOverride,
				EffectiveSequence: effective, GCodeSequence: gcodeSequence, GCodeSettings: gcodeConfig,
				ObjectMarkerOrder: markerOrder, SequenceConsistency: consistency,
				NativeCollision: native, GeometricClearance: clearance, SlicerWarnings: warnings,
			}
			if sourcePlan != nil && validation.SourceObjectOverrides != nil {
				plateEvidence.SourceOverrides = validation.SourceObjectOverrides
			}
			if markerValidation.ResultObjectOverrides != nil {
				plateEvidence.ResultOverrides = markerValidation.ResultObjectOverrides
			} else if validation.ResultObjectOverrides != nil {
				plateEvidence.ResultOverrides = validation.ResultObjectOverrides
			}
			out.Plates = append(out.Plates, plateEvidence)
		}
		for plateID := range resultPlateIDs {
			if !sourcePlateIDs[plateID] {
				if sourcePlan != nil {
					allRequestedMatch = false
					sourceComparisonMismatch = true
					out.MissingOrConflicting = append(out.MissingOrConflicting, fmt.Sprintf("slice report contains result plate %d with no matching source plate", plateID))
				}
			}
		}
		switch {
		case collisionWarningFound:
			out.NativeCollisionCheck = sequentialCheck{State: "collision_detected", Evidence: "at least one result plate contains an explicit slicer collision warning"}
			out.GeometricClearanceCheck = sequentialCheck{State: "unknown", Evidence: "a native warning reports collision, but no separate geometry clearance computation was performed"}
		case allResultPlatesByLayer:
			out.NativeCollisionCheck = sequentialCheck{State: "not_applicable", Evidence: "all result plates are positively established as by-layer"}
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
		if gcodeConfigComplete {
			out.Checks["gcode_configuration"] = sequentialCheck{State: "verified", Evidence: "G-code CONFIG_BLOCK values were inspected independently for every result plate"}
		} else {
			out.Checks["gcode_configuration"] = sequentialCheck{State: "unknown", Evidence: "at least one result plate lacks readable, unambiguous G-code CONFIG_BLOCK print_sequence evidence"}
		}
		out.Checks["gcode_object_markers"] = sequentialCheck{State: "unknown", Evidence: "OBJECT_ID marker coverage was checked; marker blocks do not prove extrusion or collision safety"}
		out.Checks["slicer_warnings"] = sequentialCheck{State: "verified", Evidence: "result slice report warnings were inspected"}
		out.Checks["source_to_result_comparison"] = sequentialCheck{
			State:    "not_applicable",
			Evidence: "no source_id was supplied",
		}
		if sourceID > 0 {
			if sourcePlan == nil {
				out.Checks["source_to_result_comparison"] = sequentialCheck{State: "unknown", Evidence: "source evidence is unavailable or unsuitable for source-to-result comparison"}
			} else if resultErr != nil {
				out.Checks["source_to_result_comparison"] = sequentialCheck{State: "unknown", Evidence: "result project structure is unavailable for source-to-result comparison"}
			} else if sourceComparisonMismatch {
				out.Checks["source_to_result_comparison"] = sequentialCheck{State: "mismatch", Evidence: "usable source and result comparison evidence conflicts"}
			} else if sourceComparisonUnknown {
				out.Checks["source_to_result_comparison"] = sequentialCheck{State: "unknown", Evidence: "source-to-result comparison is limited by unreadable G-code configuration"}
			} else {
				out.Checks["source_to_result_comparison"] = sequentialCheck{State: "verified", Evidence: "usable source and result comparison evidence agrees"}
			}
		}
		out.Checks["native_collision_check"] = out.NativeCollisionCheck
		out.Checks["geometric_clearance_check"] = out.GeometricClearanceCheck
		if out.NativeCollisionCheck.State == "collision_detected" {
			out.ValidationStatus = "partial"
		} else if out.RequestedSequenceStatus == "verified" && out.GeometricClearanceCheck.State == "unknown" {
			out.ValidationStatus = "partial"
		} else if out.RequestedSequenceStatus == "verified" && len(out.MissingOrConflicting) == 0 {
			out.ValidationStatus = "complete"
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

func appendUniqueValidationMessage(messages []string, message string) []string {
	for _, existing := range messages {
		if existing == message {
			return messages
		}
	}
	return append(messages, message)
}

func isComparisonSpecificUnknown(message string) bool {
	lower := strings.ToLower(message)
	return !strings.Contains(lower, "sequential collision safety") &&
		!strings.Contains(lower, "collision safety")
}
