package main

import (
	"encoding/json"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
)

func TestModelPatchTargetsAndCorruption(t *testing.T) {
	data := projectFixture(t, map[string]string{analysis.ModelSettingsMember: `<config>
 <object id="1"><metadata key="wall_loops" value="2"/><part id="2" subtype="normal_part"><metadata key="matrix" value="unchanged"/></part></object>
 <plate><metadata key="plater_id" value="1"/><metadata key="bed_type" value="Cool Plate"/></plate>
 <plate><metadata key="plater_id" value="2"/><metadata key="bed_type" value="Cool Plate"/></plate>
 </config>`})
	for _, in := range []ModelPatch{
		{Target: analysis.ModelTarget{ObjectID: "1"}, Key: "wall_loops", Remove: true},
		{Target: analysis.ModelTarget{ObjectID: "1", PartID: "2"}, Key: "wall_loops", Value: json.RawMessage("4")},
		{Target: analysis.ModelTarget{PlateID: "2"}, Key: "bed_type", Value: json.RawMessage(`"Textured PEI Plate"`)},
	} {
		plan, edited, err := prepareModelPatch(data, in)
		if err != nil || len(edited) == 0 {
			t.Fatalf("%v %v", plan, err)
		}
	}
	for _, in := range []ModelPatch{
		{Target: analysis.ModelTarget{ObjectID: "2"}, Key: "wall_loops", Remove: true},
		{Target: analysis.ModelTarget{ObjectID: "1", PartID: "2"}, Key: "matrix", Remove: true},
		{Target: analysis.ModelTarget{PlateID: "2"}, Key: "wall_loops", Value: json.RawMessage("4")},
	} {
		if _, _, err := prepareModelPatch(data, in); err == nil {
			t.Fatalf("accepted %+v", in)
		}
	}
}

func TestModelPatchSerializedScopes(t *testing.T) {
	data := projectFixture(t, map[string]string{
		analysis.ProjectSettingsMember: `{"curr_bed_type":"Cool Plate"}`,
		analysis.ModelSettingsMember:   `<config><object id="1"><part id="2" subtype="modifier_part"><metadata key="wall_loops" value="2"/></part><part id="3" subtype="normal_part"/></object><plate><metadata key="plater_id" value="1"/></plate></config>`,
	})
	part := ModelPatch{Target: analysis.ModelTarget{ObjectID: "1", PartID: "3"}, Key: "wall_loops", Value: 4}
	if _, _, err := prepareModelPatch(data, part); err == nil {
		t.Fatal("synthetic closing token accepted")
	}
	part.Target.PartID = "2"
	if _, _, err := prepareModelPatch(data, part); err != nil {
		t.Fatal(err)
	}
	part.Remove, part.Value = true, nil
	if _, _, err := prepareModelPatch(data, part); err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"Smooth PEI Plate", "High Temp Plate"} {
		plan, _, err := prepareModelPatch(data, ModelPatch{Target: analysis.ModelTarget{PlateID: "1"}, Key: "bed_type", Value: label})
		if err != nil || *plan["new_override"].(*string) != "High Temp Plate" || string(plan["global_value"].(json.RawMessage)) != `"Cool Plate"` {
			t.Fatalf("%v %v", plan, err)
		}
	}
}

func TestModelPatchRejectsAmbiguousPlateIdentity(t *testing.T) {
	data := projectFixture(t, map[string]string{analysis.ModelSettingsMember: `<config><object id="1"/><plate><metadata key="plater_id" value="1"/><metadata key="plater_id" value="2"/></plate></config>`})
	in := ModelPatch{Target: analysis.ModelTarget{PlateID: "1"}, Key: "bed_type", Value: "Cool Plate"}
	if _, _, err := prepareModelPatch(data, in); err == nil {
		t.Fatal("ambiguous plate identity accepted")
	}
}

func TestModelPatchPreservesUnknownAttributesAndRequiresObjectScopeForSinglePart(t *testing.T) {
	data := projectFixture(t, map[string]string{
		analysis.ProjectSettingsMember: `{"filament_settings_id":["PETG"]}`,
		analysis.ModelSettingsMember:   `<config><object id="1"><metadata key="wall_loops" vendor="keep"/><part id="2" subtype="normal_part"><metadata value="1" key="extruder"/></part></object></config>`,
	})
	for _, in := range []ModelPatch{
		{Target: analysis.ModelTarget{ObjectID: "1"}, Key: "wall_loops", Value: 3},
		{Target: analysis.ModelTarget{ObjectID: "1"}, Key: "wall_loops", Remove: true},
		{Target: analysis.ModelTarget{ObjectID: "1", PartID: "2"}, Key: "extruder", Value: 1},
	} {
		if _, _, err := prepareModelPatch(data, in); err == nil {
			t.Fatalf("unexpected edit: %+v", in)
		}
	}
	if _, _, err := prepareModelPatch(data, ModelPatch{Target: analysis.ModelTarget{ObjectID: "1"}, Key: "extruder", Value: 1}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := prepareModelPatch(data, ModelPatch{Target: analysis.ModelTarget{ObjectID: "1", PartID: "2"}, Key: "extruder", Remove: true}); err != nil {
		t.Fatal(err)
	}
}
