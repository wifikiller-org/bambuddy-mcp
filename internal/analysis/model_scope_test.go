package analysis

import (
	"strings"
	"testing"
)

func TestPartOccurrencesReadableButWriteMustBeUnique(t *testing.T) {
	const input = `<config><object id="13"><part id="9"><metadata key="extruder" value="1"/></part><part id="9"><metadata key="extruder" value="2"/></part><part><metadata key="name" value="unnumbered"/></part></object><object id="10"><part id="9"/></object></config>`
	doc := modelFixture(t, input)
	if len(doc.Objects[0].Parts) != 3 || doc.Objects[0].Parts[2].Settings["name"] != "unnumbered" {
		t.Fatalf("part occurrences were lost: %+v", doc)
	}
	other := modelFixture(t, strings.Replace(input, `value="1"`, `value="3"`, 1))
	diff := CompareModels(doc, other)
	if len(diff.Differences) != 1 || !strings.Contains(diff.Differences[0].Path, "/occurrence/1/") {
		t.Fatalf("part comparison dropped duplicate ID: %+v", diff)
	}
	_, err := locateModelNode([]byte(input), ModelTarget{ObjectID: "13", PartID: "9"})
	if err == nil || !strings.Contains(err.Error(), "resolves to 2 nodes") {
		t.Fatalf("expected ambiguity with match count, got %v", err)
	}
}

func TestModelXMLLimitsIdentifyMemberAndSetting(t *testing.T) {
	data := rawZip(t, map[string]string{"3D/large.model": "<model>" + strings.Repeat(" ", 1024) + "</model>"}, nil)
	t.Setenv("MCP_3MF_MODEL_BYTES", "1024")
	for _, read := range []func() error{
		func() error { _, err := Paint(data); return err },
		func() error { _, err := Geometry(data); return err },
	} {
		err := read()
		if err == nil || !strings.Contains(err.Error(), "MCP_3MF_MODEL_BYTES") || !strings.Contains(err.Error(), "3D/large.model") {
			t.Fatalf("expected member and option, got %v", err)
		}
	}
}
