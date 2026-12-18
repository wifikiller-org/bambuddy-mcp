package main

import (
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

func TestEmbeddedPlateSequenceOverridesProject(t *testing.T) {
	members := testfixtures.ArrangeProject(
		[]testfixtures.ArrangeObject{{Name: "part", Parts: []testfixtures.Prism{testfixtures.Box(-5, -5, 5, 5, 10)}}},
		[]testfixtures.ArrangeInstance{{X: 40, Y: 40, Plate: 1}}, 1, nil)
	members[analysis.ProjectSettingsMember] = `{"print_sequence":"by object"}`
	members[analysis.ModelSettingsMember] = strings.Replace(members[analysis.ModelSettingsMember],
		`<metadata key="plater_id" value="1"/>`,
		`<metadata key="plater_id" value="1"/><metadata key="print_sequence" value="by layer"/>`, 1)
	source, err := analysis.SnapshotSlice(testfixtures.Zip(members), 1)
	if err != nil {
		t.Fatal(err)
	}
	source.EmbeddedSettings = true
	members["Metadata/slice_info.config"] = `<config><plate><metadata key="index" value="1"/><metadata key="prediction" value="30"/><metadata key="weight" value="1"/><object identify_id="101" name="part"/></plate></config>`
	for _, sequence := range []string{"by layer", "by object"} {
		members["Metadata/plate_1.gcode"] = "; CONFIG_BLOCK_START\n; print_sequence = " + sequence + "\n; CONFIG_BLOCK_END\n"
		data := testfixtures.Zip(members)
		report, err := analysis.Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		out := analysis.ValidateSlice(source, data, report)
		check := out.GCodeConfig[1]["print_sequence"]
		if check.Embedded != "by layer" || check.ResultMatches != nil || check.Matches != (sequence == "by layer") ||
			(out.State == "failed") != (sequence == "by object") {
			t.Fatalf("incorrect embedded sequence comparison for %s: %+v", sequence, out)
		}
	}
}

func TestConflictingPlateAndGCodeSequence(t *testing.T) {
	for _, tc := range []struct {
		name, gcodeSequence, plateSequence string
		wantOrder                          bool
	}{
		{"gcode sequential", "by object", "by layer", true},
		{"plate sequential", "by layer", "by object", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			members := testfixtures.ArrangeProject(
				[]testfixtures.ArrangeObject{{Name: "part", Parts: []testfixtures.Prism{testfixtures.Box(-5, -5, 5, 5, 10)}}},
				[]testfixtures.ArrangeInstance{{X: 40, Y: 40, Plate: 1}}, 1, nil)
			source, err := analysis.SnapshotSlice(testfixtures.Zip(members), 1)
			if err != nil {
				t.Fatal(err)
			}
			members[analysis.ModelSettingsMember] = strings.Replace(members[analysis.ModelSettingsMember],
				`<metadata key="plater_id" value="1"/>`,
				`<metadata key="plater_id" value="1"/><metadata key="print_sequence" value="`+tc.plateSequence+`"/>`, 1)
			members["Metadata/slice_info.config"] = `<config><plate><metadata key="index" value="1"/><metadata key="prediction" value="30"/><metadata key="weight" value="1"/><object identify_id="101" name="part"/></plate></config>`
			members["Metadata/plate_1.gcode"] = "; CONFIG_BLOCK_START\n; print_sequence = " + tc.gcodeSequence + "\n; CONFIG_BLOCK_END\n; OBJECT_ID: 101\n"
			data := testfixtures.Zip(members)
			report, err := analysis.Parse(data)
			if err != nil {
				t.Fatal(err)
			}
			out := analysis.ValidateSlice(source, data, report)
			if out.State != "unknown" || !strings.Contains(strings.Join(out.Unknown, "\n"), "conflicts with result plate metadata") ||
				!strings.Contains(out.Evidence["plate_1_sequential_collision_safety"], "unknown") {
				t.Fatalf("conflicting sequence accepted: %+v", out)
			}
			if _, present := out.ObjectOrder[1]; present != tc.wantOrder {
				t.Fatalf("unexpected object order: %+v", out.ObjectOrder)
			}
		})
	}
}

func TestSlicePlateOverrideWarningsAreScoped(t *testing.T) {
	members := testfixtures.ArrangeProject(
		[]testfixtures.ArrangeObject{{Name: "part", Parts: []testfixtures.Prism{testfixtures.Box(-5, -5, 5, 5, 10)}}},
		[]testfixtures.ArrangeInstance{{X: 40, Y: 40, Plate: 1}, {X: 40, Y: 40, Plate: 2}}, 2, nil)
	members[analysis.ModelSettingsMember] = strings.Replace(members[analysis.ModelSettingsMember],
		`<metadata key="plater_id" value="2"/>`,
		`<metadata key="plater_id" value="2"/><metadata key="print_sequence" value="by object"/>`, 1)
	model, err := analysis.ReadModelSettings(testfixtures.Zip(members))
	if err != nil {
		t.Fatal(err)
	}
	changes := map[string]string{"print_sequence": "by layer"}
	if warnings := analysis.ModelOverrideWarningsForPlate(model, changes, 1); len(warnings) != 0 {
		t.Fatalf("unselected plate affected warnings: %v", warnings)
	}
	for _, plate := range []int{0, 2} {
		if warnings := analysis.ModelOverrideWarningsForPlate(model, changes, plate); len(warnings) != 1 || !strings.Contains(warnings[0], "plate 2") {
			t.Fatalf("plate %d warnings: %v", plate, warnings)
		}
	}
	if warnings := analysis.ModelOverrideWarnings(model, changes); len(warnings) != 1 {
		t.Fatalf("project-wide warnings changed: %v", warnings)
	}
}
