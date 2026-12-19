package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

func sequentialValidationFixtures(t *testing.T, collisionWarning bool, twoPlates bool) ([]byte, []byte) {
	t.Helper()
	instances := []testfixtures.ArrangeInstance{{X: 40, Y: 40, Plate: 1}, {X: 70, Y: 40, Plate: 1}}
	plateCount := 1
	if twoPlates {
		plateCount = 2
		instances[1].Plate = 2
	}
	members := testfixtures.ArrangeProject(
		[]testfixtures.ArrangeObject{{Name: "part", Parts: []testfixtures.Prism{testfixtures.Box(-5, -5, 5, 5, 10)}}},
		instances, plateCount, map[string]string{"print_sequence": `"by object"`})
	if twoPlates {
		members[analysis.ModelSettingsMember] = strings.Replace(members[analysis.ModelSettingsMember],
			`<metadata key="plater_id" value="2"/>`,
			`<metadata key="plater_id" value="2"/><metadata key="print_sequence" value="by layer"/>`, 1)
	}
	source := testfixtures.Zip(members)
	resultMembers := map[string]string{}
	for name, content := range members {
		resultMembers[name] = content
	}
	var report, gcode strings.Builder
	report.WriteString("<config>")
	for plate := 1; plate <= plateCount; plate++ {
		fmt.Fprintf(&report, `<plate><metadata key="index" value="%d"/><metadata key="prediction" value="60"/><metadata key="weight" value="1"/>`, plate)
		fmt.Fprintf(&gcode, "; CONFIG_BLOCK_START\n; print_sequence = by object\n; CONFIG_BLOCK_END\n")
		if twoPlates && plate == 2 {
			gcode.Reset()
			gcode.WriteString("; CONFIG_BLOCK_START\n; print_sequence = by layer\n; CONFIG_BLOCK_END\n")
		}
		if plate == 1 && collisionWarning {
			report.WriteString(`<warning msg="Sequential collision detected: gantry clearance violation" level="1" error_code="SEQ_COLLISION"/>`)
		}
		for i, instance := range instances {
			if instance.Plate == plate {
				fmt.Fprintf(&report, `<object identify_id="%d" name="part"/>`, 101+i)
				fmt.Fprintf(&gcode, "\n; OBJECT_ID: %d\n", 101+i)
			}
		}
		report.WriteString("</plate>")
		resultMembers[fmt.Sprintf("Metadata/plate_%d.gcode", plate)] = gcode.String()
		gcode.Reset()
	}
	report.WriteString("</config>")
	resultMembers["Metadata/slice_info.config"] = report.String()
	return source, testfixtures.Zip(resultMembers)
}

func sequentialValidationSession(t *testing.T, source, result []byte) *mcp.ClientSession {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/library/files/328/download":
			_, _ = w.Write(source)
		case "GET /api/v1/library/files/334/download":
			_, _ = w.Write(result)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return reviewMCPSession(t, newMCPServer(bambuddy.New(server.URL, "test")))
}

func sequentialValidationWithoutSequence(t *testing.T, extraCollisionPlate bool) ([]byte, []byte) {
	t.Helper()
	members := testfixtures.ArrangeProject(
		[]testfixtures.ArrangeObject{{Name: "part", Parts: []testfixtures.Prism{testfixtures.Box(-5, -5, 5, 5, 10)}}},
		[]testfixtures.ArrangeInstance{{X: 40, Y: 40, Plate: 1}}, 1, nil)
	source := testfixtures.Zip(members)
	report := `<config><plate><metadata key="index" value="1"/><metadata key="prediction" value="60"/><metadata key="weight" value="1"/><object identify_id="101" name="part"/></plate>`
	resultMembers := map[string]string{}
	for name, content := range members {
		resultMembers[name] = content
	}
	resultMembers["Metadata/plate_1.gcode"] = "; CONFIG_BLOCK_START\n; layer_height = 0.2\n; CONFIG_BLOCK_END\n; OBJECT_ID: 101\n"
	if extraCollisionPlate {
		report += `<plate><metadata key="index" value="2"/><metadata key="prediction" value="60"/><metadata key="weight" value="1"/><warning msg="Sequential collision detected on an unmatched plate" level="1" error_code="SEQ_COLLISION"/></plate>`
		resultMembers["Metadata/plate_2.gcode"] = "; CONFIG_BLOCK_START\n; layer_height = 0.2\n; CONFIG_BLOCK_END\n"
	}
	report += "</config>"
	resultMembers["Metadata/slice_info.config"] = report
	return source, testfixtures.Zip(resultMembers)
}

func TestValidateSequentialPrintReportsUnknownCollisionAndObservedMarkers(t *testing.T) {
	source, result := sequentialValidationFixtures(t, false, false)
	client := sequentialValidationSession(t, source, result)
	out, failed := callData(t, client, "validate_sequential_print", map[string]any{
		"source_id": 328, "result_id": 334, "requested_sequence": "by object",
	})
	if out == nil || failed == nil || failed.IsError {
		t.Fatalf("validator failed: %v", errorText(failed))
	}
	if out["requested_sequence_status"] != "verified" {
		t.Fatalf("requested sequence not matched: %v", out["requested_sequence_status"])
	}
	if out["native_collision_check"].(map[string]any)["state"] != "unknown" ||
		out["geometric_clearance_check"].(map[string]any)["state"] != "unknown" {
		t.Fatalf("missing collision evidence was treated as safe: %v", out)
	}
	if out["checks"].(map[string]any)["source_to_result_comparison"].(map[string]any)["state"] != "verified" {
		t.Fatalf("collision uncertainty changed source/result comparison: %v", out["checks"])
	}
	plates := out["plates"].([]any)
	plate := plates[0].(map[string]any)
	if plate["gcode_sequence"] != "by object" ||
		plate["object_marker_order"].(map[string]any)["state"] != "contiguous_marker_blocks" ||
		plate["sequence_consistency"].(map[string]any)["state"] != "verified" {
		t.Fatalf("sequence or marker evidence missing: %v", plate)
	}
}

func TestValidateSequentialPrintResultOnly(t *testing.T) {
	source, result := sequentialValidationFixtures(t, false, false)
	_ = source
	client := sequentialValidationSession(t, source, result)
	out, failed := callData(t, client, "validate_sequential_print", map[string]any{
		"result_id": 334, "requested_sequence": "by object",
	})
	if out == nil || failed == nil || failed.IsError {
		t.Fatalf("result-only validator failed: %v", errorText(failed))
	}
	if out["validation_status"] != "partial" ||
		out["requested_sequence_status"] != "verified" ||
		len(out["plates"].([]any)) != 1 {
		t.Fatalf("unexpected result-only validation: %v", out)
	}
	plate := out["plates"].([]any)[0].(map[string]any)
	if plate["gcode_sequence"] != "by object" ||
		plate["object_marker_order"].(map[string]any)["state"] != "contiguous_marker_blocks" ||
		plate["native_collision_check"].(map[string]any)["state"] != "unknown" ||
		plate["geometric_clearance_check"].(map[string]any)["state"] != "unknown" {
		t.Fatalf("result-only evidence incomplete: %v", plate)
	}
	if out["checks"].(map[string]any)["source_inspection"].(map[string]any)["state"] != "not_applicable" {
		t.Fatalf("source-only check not marked not_applicable: %v", out["checks"])
	}
	if out["checks"].(map[string]any)["source_to_result_comparison"].(map[string]any)["state"] != "not_applicable" {
		t.Fatalf("source comparison was marked from result-only evidence: %v", out["checks"])
	}
	if _, hasSourceOverrides := plate["source_object_overrides"]; hasSourceOverrides {
		t.Fatalf("result-only call leaked source_object_overrides: %v", plate["source_object_overrides"])
	}
	if plate["result_object_overrides"] == nil {
		t.Fatalf("result-only call omitted result_object_overrides: %v", plate)
	}
}

func TestValidateSequentialPrintUnavailableSourceDoesNotInvalidateResultSequence(t *testing.T) {
	_, result := sequentialValidationFixtures(t, false, false)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/library/files/328/download":
			http.Error(w, "unavailable", http.StatusBadGateway)
		case "/api/v1/library/files/334/download":
			_, _ = w.Write(result)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	client := reviewMCPSession(t, newMCPServer(bambuddy.New(server.URL, "test")))
	out, failed := callData(t, client, "validate_sequential_print", map[string]any{
		"source_id": 328, "result_id": 334, "requested_sequence": "by object",
	})
	if out == nil || failed == nil || failed.IsError {
		t.Fatalf("validator failed: %v", errorText(failed))
	}
	if out["requested_sequence_status"] != "verified" {
		t.Fatalf("unavailable source changed result sequence status: %v", out)
	}
	if out["checks"].(map[string]any)["source_inspection"].(map[string]any)["state"] != "invalid_input" ||
		out["checks"].(map[string]any)["source_to_result_comparison"].(map[string]any)["state"] != "unknown" {
		t.Fatalf("unavailable source not isolated: %v", out["checks"])
	}
}

func TestValidateSequentialPrintResultOnlyPreservesIndependentResultFailures(t *testing.T) {
	source, result := sequentialValidationWithoutSequence(t, true)
	_ = source
	client := sequentialValidationSession(t, source, result)
	out, failed := callData(t, client, "validate_sequential_print", map[string]any{
		"result_id": 334,
	})
	if out == nil || failed == nil || failed.IsError {
		t.Fatalf("result-only validator failed: %v", errorText(failed))
	}
	if out["validation_status"] == "complete" {
		t.Fatalf("result-only independent failures were ignored: %v", out)
	}
	missing := out["missing_or_conflicting_information"].([]any)
	if len(missing) == 0 {
		t.Fatalf("independent result failure was omitted: %v", out)
	}
}

func TestValidateSequentialPrintReportsNativeWarningAndPlateOverride(t *testing.T) {
	source, result := sequentialValidationFixtures(t, true, true)
	client := sequentialValidationSession(t, source, result)
	out, failed := callData(t, client, "validate_sequential_print", map[string]any{
		"source_id": 328, "result_id": 334, "requested_sequence": "by object",
	})
	if out == nil || failed == nil || failed.IsError {
		t.Fatalf("validator failed: %v", errorText(failed))
	}
	if out["native_collision_check"].(map[string]any)["state"] != "collision_detected" ||
		out["geometric_clearance_check"].(map[string]any)["state"] != "unknown" {
		t.Fatalf("explicit native warning was not separated from geometric validation: %v", out)
	}
	if out["requested_sequence_status"] != "unknown" {
		t.Fatalf("plate override did not contradict requested project sequence: %v", out["requested_sequence_status"])
	}
	plates := out["plates"].([]any)
	if len(plates) != 2 || plates[1].(map[string]any)["result_plate_override"] != "by layer" ||
		plates[1].(map[string]any)["native_collision_check"].(map[string]any)["state"] != "not_applicable" {
		t.Fatalf("per-plate sequence override missing: %v", plates)
	}
	warnings := out["slicer_warnings"].([]any)
	if len(warnings) != 1 || !strings.Contains(warnings[0].(string), "SEQ_COLLISION") {
		t.Fatalf("slicer warning not reported: %v", warnings)
	}
}

func TestValidateSequentialPrintByLayerIsNotApplicable(t *testing.T) {
	members := testfixtures.ArrangeProject(
		[]testfixtures.ArrangeObject{{Name: "part", Parts: []testfixtures.Prism{testfixtures.Box(-5, -5, 5, 5, 10)}}},
		[]testfixtures.ArrangeInstance{{X: 40, Y: 40, Plate: 1}}, 1, map[string]string{"print_sequence": `"by layer"`})
	source := testfixtures.Zip(members)
	members["Metadata/slice_info.config"] = `<config><plate><metadata key="index" value="1"/><metadata key="prediction" value="60"/><metadata key="weight" value="1"/></plate></config>`
	members["Metadata/plate_1.gcode"] = "; CONFIG_BLOCK_START\n; print_sequence = by layer\n; CONFIG_BLOCK_END\n"
	client := sequentialValidationSession(t, source, testfixtures.Zip(members))
	out, failed := callData(t, client, "validate_sequential_print", map[string]any{
		"source_id": 328, "result_id": 334, "requested_sequence": "by layer",
	})
	if out == nil || failed == nil || failed.IsError ||
		out["native_collision_check"].(map[string]any)["state"] != "not_applicable" ||
		out["geometric_clearance_check"].(map[string]any)["state"] != "not_applicable" {
		t.Fatalf("by-layer sequence should not claim a sequential check: %v, %s", out, errorText(failed))
	}
}

func TestValidateSequentialPrintDoesNotAcceptSlicedSourceAsUnsliced(t *testing.T) {
	source, result := sequentialValidationFixtures(t, false, false)
	withMember := func(name, content string) []byte {
		r, err := zip.NewReader(bytes.NewReader(source), int64(len(source)))
		if err != nil {
			t.Fatal(err)
		}
		members := map[string]string{name: content}
		for _, f := range r.File {
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			b, err := io.ReadAll(rc)
			rc.Close()
			if err != nil {
				t.Fatal(err)
			}
			members[f.Name] = string(b)
		}
		return testfixtures.Zip(members)
	}
	for name, sliced := range map[string][]byte{
		"full sliced result":            result,
		"plate G-code without metadata": withMember("Metadata/plate_1.gcode", "; CONFIG_BLOCK_START\n; print_sequence = by object\n; CONFIG_BLOCK_END\n"),
		"G-code checksum only":          withMember("Metadata/plate_1.gcode.md5", "0"),
		"oversized slice metadata":      withMember("Metadata/slice_info.config", strings.Repeat(" ", 8<<20+1)),
	} {
		t.Run(name, func(t *testing.T) {
			client := sequentialValidationSession(t, sliced, result)
			out, failed := callData(t, client, "validate_sequential_print", map[string]any{
				"source_id": 328, "result_id": 334, "requested_sequence": "by object",
			})
			if out == nil || failed == nil || failed.IsError ||
				out["native_collision_check"].(map[string]any)["state"] != "unknown" ||
				out["geometric_clearance_check"].(map[string]any)["state"] != "unknown" {
				t.Fatalf("sliced source was not rejected as unknown: %v, %s", out, errorText(failed))
			}
			missing := out["missing_or_conflicting_information"].([]any)
			if !containsString(missing, "source file contains sliced artifacts and is not suitable as an unsliced baseline") {
				t.Fatalf("sliced source limitation missing: %v", missing)
			}
		})
	}
}

func TestValidateSequentialPrintMissingSequenceIsUnknownAndExtraCollisionWarningIsKept(t *testing.T) {
	source, result := sequentialValidationWithoutSequence(t, false)
	client := sequentialValidationSession(t, source, result)
	out, failed := callData(t, client, "validate_sequential_print", map[string]any{
		"source_id": 328, "result_id": 334,
	})
	if out == nil || failed == nil || failed.IsError ||
		out["native_collision_check"].(map[string]any)["state"] != "unknown" ||
		out["geometric_clearance_check"].(map[string]any)["state"] != "unknown" ||
		out["plates"].([]any)[0].(map[string]any)["native_collision_check"].(map[string]any)["state"] != "unknown" {
		t.Fatalf("missing sequence evidence was treated as not applicable: %v, %s", out, errorText(failed))
	}

	source, result = sequentialValidationWithoutSequence(t, true)
	client = sequentialValidationSession(t, source, result)
	out, failed = callData(t, client, "validate_sequential_print", map[string]any{
		"source_id": 328, "result_id": 334,
	})
	if out == nil || failed == nil || failed.IsError ||
		out["native_collision_check"].(map[string]any)["state"] != "collision_detected" {
		t.Fatalf("unmatched result-plate warning did not take precedence: %v, %s", out, errorText(failed))
	}
	warnings := out["slicer_warnings"].([]any)
	if len(warnings) != 1 || !strings.Contains(warnings[0].(string), "plate 2") {
		t.Fatalf("warning from unmatched result plate was omitted: %v", warnings)
	}
	missing := out["missing_or_conflicting_information"].([]any)
	if !containsString(missing, "slice report contains result plate 2 with no matching source plate") {
		t.Fatalf("unmatched result plate was not recorded: %v", missing)
	}
	if out["checks"].(map[string]any)["source_to_result_comparison"].(map[string]any)["state"] != "mismatch" {
		t.Fatalf("structural plate mismatch was reported as verified: %v", out["checks"])
	}
}

func TestValidateSequentialPrintRejectsAmbiguousGCodeSequence(t *testing.T) {
	for name, block := range map[string]string{
		"repeated assignment": "; CONFIG_BLOCK_START\n; print_sequence = by object\n; print_sequence = by layer\n; CONFIG_BLOCK_END\n",
		"second block":        "; CONFIG_BLOCK_START\n; print_sequence = by layer\n; CONFIG_BLOCK_END\n; CONFIG_BLOCK_START\n; print_sequence = by object\n; CONFIG_BLOCK_END\n",
		"incomplete block":    "; CONFIG_BLOCK_START\n; print_sequence = by layer\n",
	} {
		t.Run(name, func(t *testing.T) {
			members := testfixtures.ArrangeProject(
				[]testfixtures.ArrangeObject{{Name: "part", Parts: []testfixtures.Prism{testfixtures.Box(-5, -5, 5, 5, 10)}}},
				[]testfixtures.ArrangeInstance{{X: 40, Y: 40, Plate: 1}}, 1, map[string]string{"print_sequence": `"by layer"`})
			source := testfixtures.Zip(members)
			resultMembers := map[string]string{}
			for member, content := range members {
				resultMembers[member] = content
			}
			resultMembers["Metadata/plate_1.gcode"] = block + "; OBJECT_ID: 101\n"
			resultMembers["Metadata/slice_info.config"] = `<config><plate><metadata key="index" value="1"/><metadata key="prediction" value="60"/><metadata key="weight" value="1"/><object identify_id="101" name="part"/></plate></config>`
			client := sequentialValidationSession(t, source, testfixtures.Zip(resultMembers))
			out, failed := callData(t, client, "validate_sequential_print", map[string]any{
				"source_id": 328, "result_id": 334, "requested_sequence": "by layer",
			})
			if out == nil || failed == nil || failed.IsError ||
				out["requested_sequence_status"] == "verified" ||
				out["native_collision_check"].(map[string]any)["state"] != "unknown" ||
				out["geometric_clearance_check"].(map[string]any)["state"] != "unknown" ||
				out["checks"].(map[string]any)["gcode_configuration"].(map[string]any)["state"] != "unknown" {
				t.Fatalf("ambiguous G-code sequence was accepted: %v, %s", out, errorText(failed))
			}
		})
	}
}

func TestExplicitSequentialCollisionWarning(t *testing.T) {
	for _, tc := range []struct {
		message string
		want    bool
	}{
		{message: "Sequential collision detected: gantry clearance violation", want: true},
		{message: "STRING_EXCEPT_OBJECT_COLLISION_IN_SEQ_PRINT", want: true},
		{message: "No collision detected", want: false},
		{message: "Sequential print completed", want: false},
	} {
		if got := explicitSequentialCollisionWarning(tc.message); got != tc.want {
			t.Errorf("explicitSequentialCollisionWarning(%q) = %t, want %t", tc.message, got, tc.want)
		}
	}
}

func containsString(values []any, expected string) bool {
	for _, value := range values {
		if value == expected {
			return true
		}
	}
	return false
}
