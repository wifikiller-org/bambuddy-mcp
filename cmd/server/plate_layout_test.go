package main

import (
	"bytes"
	"encoding/xml"
	"io"
	"math"
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
)

func TestPlateChangesRebaseTheGridAndPreserveInstanceMetadata(t *testing.T) {
	withFour := strings.Replace(modelLayoutSettings, "</config>", `<plate><metadata key="plater_id" value="3"/></plate>
<plate><metadata key="plater_id" value="4"/></plate></config>`, 1)
	withFour = strings.Replace(withFour, `<metadata key="plater_id" value="4"/>`, `<metadata key="plater_id" value="4"/><metadata key="untouched" value="custom"/>`, 1)
	original := layoutFixture(t, map[string]string{analysis.ModelSettingsMember: withFour})
	p, err := analysis.OpenProjectArchive(original)
	if err != nil {
		t.Fatal(err)
	}
	plan, edited, err := preparePlateChange(original, p, analysis.PlateChange{Operation: "add", Name: "Fifth & new", Target: &analysis.InstanceIdentity{ObjectID: 2, InstanceID: 0}})
	if err != nil {
		t.Fatal(err)
	}
	after := plan["after"].(analysis.InstanceLayout)
	if len(after.Plates) != 5 || after.Plates[4].Name != "Fifth & new" || *after.Instances[0].PlateID != 5 ||
		math.Abs(after.Instances[0].Position.X-322.2) > 1e-6 || math.Abs(after.Instances[0].Position.Y-(-287.2)) > 1e-6 {
		t.Fatalf("unexpected layout %+v", after)
	}
	raw, err := analysis.Member(edited, analysis.ModelSettingsMember, 8<<20)
	if err != nil || !strings.Contains(string(raw), `key="identify_id" value="150"`) || !strings.Contains(string(raw), `key="untouched" value="custom"`) {
		t.Fatalf("plate metadata %s, %v", raw, err)
	}
	p, err = analysis.OpenProjectArchive(edited)
	if err != nil {
		t.Fatal(err)
	}
	plan, _, err = preparePlateChange(edited, p, analysis.PlateChange{Operation: "rename", PlateID: 5, Name: "Renamed"})
	if err != nil || plan["after"].(analysis.InstanceLayout).Plates[4].Name != "Renamed" {
		t.Fatalf("rename %v %v", plan, err)
	}
	plan, _, err = preparePlateChange(edited, p, analysis.PlateChange{Operation: "move_instance", PlateID: 2, Target: &analysis.InstanceIdentity{ObjectID: 2, InstanceID: 0}})
	if err != nil {
		t.Fatal(err)
	}
	moved := plan["after"].(analysis.InstanceLayout).Instances[0]
	if *moved.PlateID != 2 || math.Abs(moved.PlatePosition.X-15) > 1e-6 || math.Abs(moved.PlatePosition.Y-20) > 1e-6 {
		t.Fatalf("moved instance %+v", moved)
	}
}

func TestAddingPlateRebasesUnmovedInstancesWhenColumnCountChanges(t *testing.T) {
	plates := strings.Replace(modelLayoutSettings, "</config>", `<plate><metadata key="plater_id" value="3"/><model_instance><metadata key="object_id" value="2"/><metadata key="instance_id" value="2"/></model_instance></plate>
<plate><metadata key="plater_id" value="4"/></plate></config>`, 1)
	model := strings.Replace(rootLayoutModel, "</build>", `<item objectid="2" transform="1 0 0 0 1 0 0 0 1 15 -287.2 1"/></build>`, 1)
	original := layoutFixture(t, map[string]string{"3D/3dmodel.model": model, analysis.ModelSettingsMember: plates})
	p, err := analysis.OpenProjectArchive(original)
	if err != nil {
		t.Fatal(err)
	}
	plan, _, err := preparePlateChange(original, p, analysis.PlateChange{Operation: "add", Name: "Empty"})
	if err != nil {
		t.Fatal(err)
	}
	after := plan["after"].(analysis.InstanceLayout).Instances[2]
	if *after.PlateID != 3 || math.Abs(after.PlatePosition.X-15) > 1e-6 || math.Abs(after.PlatePosition.Y-20) > 1e-6 ||
		math.Abs(after.Position.X-629.4) > 1e-6 || math.Abs(after.Position.Y-20) > 1e-6 {
		t.Fatalf("unmoved instance did not rebase: %+v", after)
	}
}

func TestLayoutValidationUsesEvidenceForEachCondition(t *testing.T) {
	assignment := `<model_instance><metadata key="object_id" value="2"/><metadata key="instance_id" value="1"/></model_instance>`
	model := strings.ReplaceAll(rootLayoutModel, "320 20 1", "18 22 4")
	metadata := strings.Replace(modelLayoutSettings, assignment, "", 1)
	metadata = strings.Replace(metadata, "</plate>", assignment+"</plate>", 1)
	original := layoutFixture(t, map[string]string{
		"3D/3dmodel.model": model, analysis.ModelSettingsMember: metadata,
		analysis.ProjectSettingsMember: `{"printable_area":["0x0","25x0","25x50","0x50"],"printable_height":"3","bed_exclude_area":["17x17","22x17","22x22","17x22"]}`,
		"Metadata/plate_1.gcode":       "fixture",
		"Metadata/plate_1.json":        `{"bbox_objects":[{"id":1000,"name":"wipe_tower","bbox":[16,19,24,25]}]}`,
	})
	p, err := analysis.OpenProjectArchive(original)
	if err != nil {
		t.Fatal(err)
	}
	layout, err := analysis.InspectProjectInstances(original, p)
	if err != nil {
		t.Fatal(err)
	}
	report, err := analysis.ValidateProjectLayout(layout, p, 0.5)
	if err != nil {
		t.Fatal(err)
	}
	if report.Collision != "unknown" || len(report.Nearby) != 1 || report.Nearby[0].Overlap3D ||
		report.Checks[0].Exclusions != "possible_conflict" || report.Checks[0].PrimeTower != "possible_conflict_with_recorded_first_layer_bbox" ||
		report.Checks[1].PlateXY != "outside" || report.Checks[1].BuildZ != "outside" {
		t.Fatalf("unexpected validation %+v", report)
	}
	if _, _, err := preparePlateChange(original, p, analysis.PlateChange{Operation: "add", Name: "No"}); err == nil {
		t.Fatal("accepted a sliced project edit")
	}
}

func TestMCPProjectPlateWrite(t *testing.T) {
	testMCPLayoutWrite(t, "preview_project_plate_change", "patch_project_plate", map[string]any{
		"id": 1, "change": analysis.PlateChange{Operation: "add", Name: "Third"},
	})
}

func TestPlateMovePreservesInstanceNamespaces(t *testing.T) {
	settings := strings.Replace(modelLayoutSettings, "<config>", `<config xmlns:y="urn:root">`, 1)
	settings = strings.Replace(settings, "<plate>", `<plate xmlns:x="urn:source">`, 1)
	settings = strings.Replace(settings, "<model_instance>", `<model_instance><x:metadata key="object_id" value="999"/><y:custom/>`, 1)
	settings = strings.Replace(settings, "<plate>", `<plate xmlns:x="urn:destination" xmlns:y="urn:shadow">`, 1)
	original := layoutFixture(t, map[string]string{analysis.ModelSettingsMember: settings})
	p, err := analysis.OpenProjectArchive(original)
	if err != nil {
		t.Fatal(err)
	}
	target := &analysis.InstanceIdentity{ObjectID: 2, InstanceID: 0}
	for _, change := range []analysis.PlateChange{
		{Operation: "move_instance", PlateID: 2, Target: target},
		{Operation: "add", Name: "Third", Target: target},
	} {
		t.Run(change.Operation, func(t *testing.T) {
			_, edited, err := preparePlateChange(original, p, change)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := analysis.Member(edited, analysis.ModelSettingsMember, 8<<20)
			if err != nil {
				t.Fatal(err)
			}
			d := xml.NewDecoder(bytes.NewReader(raw))
			found := map[xml.Name]int{}
			for {
				tok, err := d.Token()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if elem, ok := tok.(xml.StartElement); ok {
					found[elem.Name]++
				}
			}
			if found[xml.Name{Space: "urn:source", Local: "metadata"}] != 1 ||
				found[xml.Name{Space: "urn:root", Local: "custom"}] != 1 {
				t.Fatalf("moved extensions lost their namespace: %s", raw)
			}
		})
	}
}
