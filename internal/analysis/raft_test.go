package analysis

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

func TestRaftConfigEvidence(t *testing.T) {
	settings := map[string]json.RawMessage{}
	for key, value := range map[string]string{
		"raft_layers": `"3"`, "raft_expansion": `"3"`, "raft_contact_distance": `"0.1"`,
		"raft_first_layer_density": `"90%"`, "raft_first_layer_expansion": `"-1"`,
		"support_remove_small_overhang": `"0"`, "support_expansion": `"1"`,
		"support_critical_regions_only": `"1"`, "support_interface_not_for_body": `"1"`,
		"support_object_first_layer_gap": `"0.2"`, "support_interface_loop_pattern": `"0"`,
		"support_bottom_interface_spacing": `"0.25"`,
		"brim_type":                        `"outer_only"`, "brim_width": `"3"`, "brim_object_gap": `"0.1"`,
	} {
		settings[key] = json.RawMessage(value)
	}
	source := &SliceExpectation{EmbeddedSettings: true, Settings: settings}
	var config strings.Builder
	config.WriteString("; CONFIG_BLOCK_START\n")
	for key, value := range settings {
		config.WriteString("; " + key + " = " + string(value) + "\n")
	}
	config.WriteString("; CONFIG_BLOCK_END\n")
	for _, tc := range []struct {
		name, gcode, result, state string
		failure, unknown           bool
	}{
		{"verified", config.String(), `"3.0"`, "verified", false, false},
		{"G-code mismatch", strings.Replace(config.String(), "; raft_layers = \"3\"", "; raft_layers = 2", 1), `"3"`, "mismatch", true, false},
		{"result mismatch", config.String(), `"2"`, "mismatch", true, false},
		{"missing parameter", strings.Replace(config.String(), "; raft_layers = \"3\"\n", "", 1), `"3"`, "result_only", false, true},
		{"missing block", "G1 X10\n", `"3"`, "result_only", false, true},
		{"truncated block", strings.Replace(config.String(), "; CONFIG_BLOCK_END", "", 1), `"3"`, "result_only", false, true},
		{"missing result setting", config.String(), "", "gcode_only", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := map[string]json.RawMessage{}
			for key, value := range settings {
				result[key] = value
			}
			if tc.result == "" {
				delete(result, "raft_layers")
			} else {
				result["raft_layers"] = json.RawMessage(tc.result)
			}
			out := SliceValidation{ExpectedSliced: []int{1}, Evidence: map[string]string{}, Parameters: CompareSliceParameters(settings, result)}
			compareGCodeConfig(source, map[int][]byte{1: []byte(tc.gcode)}, &out)
			if check := out.GCodeConfig[1]["raft_layers"]; check.State != tc.state ||
				(len(out.Failures) != 0) != tc.failure || (len(out.Unknown) != 0) != tc.unknown {
				t.Fatalf("check=%+v failures=%v unknown=%v", check, out.Failures, out.Unknown)
			}

			if tc.state == "verified" {
				for key := range settings {
					if out.GCodeConfig[1][key].State != "verified" {
						t.Errorf("%s: %+v", key, out.GCodeConfig[1][key])
					}
				}
			}
		})
	}
	for _, pair := range [][2]string{{`[3]`, `"3.0"`}, {`[false]`, `"0"`}, {`true`, `["1"]`}, {`["-1"]`, `-1.0`}} {
		if !SameConfigValue(pair[0], pair[1]) {
			t.Errorf("not normalized: %v", pair)
		}
		if !SameProcessConfigValue("raft_first_layer_density", `[90]`, `"90%"`) || SameProcessConfigValue("raft_layers", `3`, `"3%"`) {
			t.Fatal("percentage normalization ignored setting units")
		}
	}
	if SameConfigValue(`[3,4]`, `3`) || SameConfigValue(`false`, `1`) {
		t.Fatal("different values matched")
	}
}

func TestRaftCompletedSliceAndReportEvidence(t *testing.T) {
	members := testfixtures.SlicedProject()
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal([]byte(members[ProjectSettingsMember]), &cfg); err != nil {
		t.Fatal(err)
	}
	cfg["raft_layers"] = json.RawMessage(`"3"`)
	cfg["raft_first_layer_density"] = json.RawMessage(`"90%"`)
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	members[ProjectSettingsMember] = string(raw)
	block := "; CONFIG_BLOCK_START\n; raft_layers = 3\n; raft_first_layer_density = 90%\n; CONFIG_BLOCK_END\n"
	paths := "G90\nM83\nG1 X0 Y0 Z0.2\n; CHANGE_LAYER\n; FEATURE: Support\nG1 X10 E1\n; CHANGE_LAYER\nG1 Z1.06\n; FEATURE: Outer wall\nG1 Y10 E1\n"
	for _, plate := range []string{"Metadata/plate_1.gcode", "Metadata/plate_2.gcode"} {
		members[plate] = block + paths
	}
	data := testfixtures.Zip(members)
	source, err := SnapshotSlice(data, 0)
	if err != nil {
		t.Fatal(err)
	}
	source.EmbeddedSettings = true
	source.Settings = map[string]json.RawMessage{"raft_layers": cfg["raft_layers"], "raft_first_layer_density": cfg["raft_first_layer_density"]}
	report, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	out := ValidateSlice(source, data, report)
	if out.State != "validated" || out.GCodeConfig[1]["raft_layers"].State != "verified" || out.GCodeConfig[2]["raft_layers"].State != "verified" {
		t.Fatalf("completed slice: %+v", out)
	}
	report.AddLayerEvidence(context.Background(), data)
	for _, plate := range []string{"1", "2"} {
		evidence := report.PathEvidence[plate]
		if evidence.State != "available" || evidence.Summary.FirstModelZ == nil || *evidence.Summary.FirstModelZ != 1.06 ||
			evidence.Summary.RaftPresent != nil || evidence.Summary.RaftState != "not_distinguishable_from_support" {
			t.Fatalf("plate %s: %+v", plate, evidence)
		}
	}
	members["Metadata/plate_2.gcode"] = strings.Replace(block, "raft_layers = 3", "raft_layers = 2", 1) + paths
	out = ValidateSlice(source, testfixtures.Zip(members), report)
	if out.State != "failed" || out.GCodeConfig[2]["raft_layers"].State != "mismatch" || !out.GCodeConfig[1]["raft_layers"].Matches {
		t.Fatalf("%+v", out)
	}
	members["Metadata/plate_2.gcode"] = "G1 X0 Y0\n"
	report.AddLayerEvidence(context.Background(), testfixtures.Zip(members))
	if report.PathEvidence["2"].State != "unavailable" || report.PathEvidence["2"].Error == "" {
		t.Fatal("missing markers silently accepted")
	}
}

func TestExtrusionHeightsRequireKnownZOrigin(t *testing.T) {
	for _, tc := range []struct {
		name, setup string
		known       bool
		z           float64
	}{
		{"unknown relative origin", "G91\nG1 Z0.2\n", false, 0},
		{"absolute then relative", "G90\nG1 Z0.2\nG91\nG1 Z0.1\n", true, 0.3},
		{"G92 then relative", "G91\nG1 Z5\nG92 Z0.2\nG1 Z0.1\n", true, 0.3},
		{"absolute replaces unknown origin", "G91\nG1 Z5\nG90\nG1 Z0.2\n", true, 0.2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gcode := "G90\nM83\nG1 X0 Y0\n" + tc.setup +
				"; CHANGE_LAYER\n; Z_HEIGHT: 99\n; FEATURE: Raft base\nG1 X10 E1\n; FEATURE: Outer wall\nG1 X20 E1\n"
			report, _, err := ParseLayers(context.Background(), []byte(gcode), 0)
			if err != nil {
				t.Fatal(err)
			}
			if (report.FirstModelZ != nil) != tc.known || (len(report.RaftZ) > 0) != tc.known {
				t.Fatalf("origin knowledge: %+v", report)
			}
			if tc.known && (math.Abs(*report.FirstModelZ-tc.z) > 1e-9 || math.Abs(report.RaftZ[0]-tc.z) > 1e-9) {
				t.Fatalf("commanded heights: %+v", report)
			}
		})
	}
}

func TestFirstModelExtrusionWithUnknownXYStaysUnavailable(t *testing.T) {
	for _, initial := range []string{"", "G1 X0\n", "G1 Y0\n"} {
		gcode := "G90\nM83\n" + initial +
			"; CHANGE_LAYER\n; FEATURE: Outer wall\nG1 X10 Y0 Z0.2 E1\nG1 X20 Z0.4 E1\n"
		report, _, err := ParseLayers(context.Background(), []byte(gcode), 0)
		if err != nil {
			t.Fatal(err)
		}
		if report.FirstModelZ != nil || report.ModelTotalMM != 10 || !strings.Contains(strings.Join(report.Notes, " "), "unresolved XY") {
			t.Fatalf("initial %q: %+v", initial, report)
		}
	}
}

func TestRaftPathsUseOnlyFeatureEvidence(t *testing.T) {
	// The reference heights are a synthetic reproduction, not a live readback.
	gcode := "G90\nM83\nG1 X0 Y0 Z0.2\n"
	for _, layer := range []struct{ z, feature string }{
		{"0.2", "Support"}, {"0.5", "Support"}, {"0.7", "Support interface"},
		{"0.8", "Support interface"}, {"0.9", "Support interface"}, {"1.06", "Outer wall"},
	} {
		gcode += "; CHANGE_LAYER\n; Z_HEIGHT: " + layer.z + "\nG1 Z" + layer.z + "\n; FEATURE: " + layer.feature + "\nG1 X10 E1\nG1 X0\n"
	}
	report, _, err := ParseLayers(context.Background(), []byte(gcode), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Layers) != 6 || report.ModelLayers != 1 || report.SupportLayers != 5 ||
		report.FirstModelZ == nil || *report.FirstModelZ != 1.06 || report.SupportTotalMM != 50 || report.ModelTotalMM != 10 ||
		report.RaftPresent != nil || report.RaftState != "not_distinguishable_from_support" || report.RaftLayers != 0 {
		t.Fatalf("%+v", report)
	}
	explicit := strings.Replace(gcode, "; FEATURE: Support\n", "; FEATURE: Raft base\n", 1)
	explicit = strings.Replace(explicit, "; FEATURE: Support interface\n", "; FEATURE: Raft interface\n", 1)
	report, segments, err := ParseLayers(context.Background(), []byte(explicit), 1)
	if err != nil || report.RaftPresent == nil || !*report.RaftPresent || report.RaftLayers != 2 ||
		report.RaftTotalMM != 20 || len(report.RaftZ) != 2 || report.RaftZ[0] != 0.2 || report.RaftZ[1] != 0.7 {
		t.Fatalf("%+v %v", report, err)
	}
	if _, err := RenderLayer(segments, false); err != nil {
		t.Fatal(err)
	}
	unknown := []byte("M83\nG1 X0 Y0 Z0.2\n; LAYER_CHANGE\n; TYPE: Future feature\nG1 X10 E1\n; TYPE: Brim\nG1 Y10 E1\n")
	report, _, err = ParseLayers(context.Background(), unknown, 0)
	if err != nil || report.FirstModelZ != nil || report.ModelTotalMM != 0 || report.Layers[0].UnknownMM != 10 || report.BrimTotalMM != 10 {
		t.Fatalf("%+v %v", report, err)
	}
}
