package analysis

import (
	"archive/zip"
	"bytes"
	"testing"
)

func modelFixture(t *testing.T, s string) ModelSettings {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, e := z.Create("Metadata/model_settings.config")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = w.Write([]byte(s)); e != nil {
		t.Fatal(e)
	}
	if e = z.Close(); e != nil {
		t.Fatal(e)
	}
	v, e := ReadModelSettings(b.Bytes())
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestCompareModels(t *testing.T) {
	a := modelFixture(t, `<config><object id="2"><metadata key="name" value="Head"/><metadata key="enable_support" value="1"/><part id="1" subtype="normal_part"><metadata key="extruder" value="3"/></part></object><plate><metadata key="plater_id" value="1"/><model_instance><metadata key="object_id" value="2"/><metadata key="instance_id" value="0"/></model_instance></plate></config>`)
	b := modelFixture(t, `<config><object id="2"><metadata key="name" value="Head"/><metadata key="enable_support" value="0"/><part id="1" subtype="normal_part"><metadata key="extruder" value="3"/></part></object><plate><metadata key="plater_id" value="1"/><model_instance><metadata key="object_id" value="2"/><metadata key="instance_id" value="0"/></model_instance></plate></config>`)
	if len(a.Plates) != 1 || a.Objects[0].Parts[0].Settings["extruder"] != "3" {
		t.Fatal("metadata missing")
	}
	d := CompareModels(a, b)
	if len(d.Differences) != 1 || d.Differences[0].Path != "object/2/settings/enable_support" {
		t.Fatalf("unexpected diff: %+v", d)
	}
	if len(CompareModels(a, a).Differences) != 0 {
		t.Fatal("identical models differ")
	}
}
