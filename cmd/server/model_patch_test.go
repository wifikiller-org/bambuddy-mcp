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
