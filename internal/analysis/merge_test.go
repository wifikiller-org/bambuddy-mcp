package analysis

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

func mergeFixture(sliced bool) map[string]string {
	out := testfixtures.Unsliced()
	if sliced {
		out = testfixtures.SlicedProject()
	}
	delete(out, "Metadata/vendor_extension.bin")
	testfixtures.UseUniqueMeshIDs(out)
	return out
}

func requireMerged(t *testing.T, in []MergeInput, assignments []MergePlateAssignment, resolutions []MergeSettingResolution) (*MergePlan, []byte) {
	t.Helper()
	plan, result, err := BuildMergedProject(in, assignments, resolutions)
	if err != nil || result == nil {
		t.Fatalf("merge did not produce a result: %+v, %v", plan, err)
	}
	return plan, result
}

func TestMergeMultiPlateSelectionAndDeterminism(t *testing.T) {
	a, b := mergeFixture(true), mergeFixture(false)
	b[mergeRoot] = strings.Replace(b[mergeRoot], `1 0 0 0 1 0 0 0 1 507.2 200 0`, `-1 0 0 0 1 0 0 0 1 507.2 200 0`, 1)
	b[ModelSettingsMember] = strings.Replace(b[ModelSettingsMember], `subtype="modifier_part"`, `subtype="support_blocker"`, 1)
	b[ModelSettingsMember] = strings.Replace(b[ModelSettingsMember], `1 0 0 0 1 0 0 0 1 507.2 200 0`, `-1 0 0 0 1 0 0 0 1 507.2 200 0`, 1)
	b["3D/Objects/object_2.model"] = strings.Replace(b["3D/Objects/object_2.model"], `paint_supports="4" paint_seam="8"`, `paint_supports="4" paint_seam="8" paint_fuzzy_skin="4" paint_color="4"`, 1)
	b["Metadata/layer_heights_profile.txt"] = "object_id=1|0;0.2;2;0.1\nobject_id=2|0;0.1;2;0.2\n"
	b[brimMember] = "brim_points_format_version=1\nobject_id=2|1 2 3 4 0\n"
	b["Metadata/layer_config_ranges.xml"] = `<objects><object id="2"><range min_z="0" max_z="5"><option opt_key="wall_loops">3</option></range></object></objects>`
	b[cutMember] = `<objects><object id="2"><cut_id id="7" check_sum="55" connectors_cnt="1"/><connectors><connector volume_id="1" type="1" radius="3" height="2" r_tolerance="0.2" h_tolerance="0.1"/></connectors></object><object id="3"><cut_id id="7" check_sum="55" connectors_cnt="1"/></object></objects>`
	a[cutMember] = `<objects><object id="1"><cut_id id="7" check_sum="33" connectors_cnt="0"/></object></objects>`
	input := []MergeInput{{Data: testfixtures.Zip(a)}, {Data: testfixtures.Zip(b), Selection: MergeSelection{Plates: []int{2}, Objects: []int{4}}}}
	originals := [][]byte{bytes.Clone(input[0].Data), bytes.Clone(input[1].Data)}
	name := `Mirrored & "named"`
	plates := []MergePlateAssignment{{2, 2, 4, &name}}
	plan, out := requireMerged(t, input, plates, nil)
	if len(plan.Plates) != 4 || plan.Plates[3].Name != name || len(plan.Sources[0].Instances) != 4 || len(plan.Sources[1].Instances) != 3 {
		t.Fatalf("unexpected plate/instance plan: %+v", plan)
	}
	if plan.Sources[1].ExcludedPositions["Metadata/layer_heights_profile.txt"][0] != 1 {
		t.Fatalf("missing exclusion evidence: %+v", plan.Sources[1])
	}
	seen := map[int]bool{}
	for _, source := range plan.Sources {
		for _, r := range source.Resources {
			if seen[r.ResultID] {
				t.Fatalf("resource collision: %+v", r)
			}
			seen[r.ResultID] = true
		}
	}
	for member, want := range map[string][]string{
		cutMember:                            {`<object id="4"><cut_id id="2" check_sum="55"`, `<object id="5"><cut_id id="2"`, `volume_id="1"`},
		brimMember:                           {"brim_points_format_version=1\nobject_id=4|1 2 3 4 0"},
		"Metadata/layer_heights_profile.txt": {"object_id=4|0;0.1;2;0.2"},
		"Metadata/layer_config_ranges.xml":   {`<object id="4"><range`, `opt_key="wall_loops">3`},
		"3D/Objects/source_2/object_2.model": {`paint_supports="4" paint_seam="8" paint_fuzzy_skin="4" paint_color="4"`},
		ModelSettingsMember:                  {`subtype="modifier_part"`, `subtype="support_blocker"`, `key="sparse_infill_density" value="40%"`},
	} {
		got, err := Member(out, member, 1<<20)
		for _, text := range want {
			if err != nil || !bytes.Contains(got, []byte(text)) {
				t.Errorf("%s missing %s: %v (%s)", member, text, err, got)
			}
		}
	}
	p, err := OpenProjectArchive(out)
	if err != nil || p.Sliced || p.members["Metadata/plate_1.png"] != nil || p.members["Metadata/plate_1.gcode"] != nil {
		t.Fatalf("output must be editable with no stale preview: %v", err)
	}
	layout, err := InspectProjectInstances(out, p)
	if err != nil {
		t.Fatal(err)
	}
	last := layout.Instances[len(layout.Instances)-1]
	_, mirrored, _, err := last.LinearProperties()
	if err != nil || !mirrored || last.PlatePosition == nil || last.PlatePosition.X != 200 || last.PlatePosition.Y != 200 {
		t.Fatalf("mirrored layout changed: %+v, %v", last, err)
	}
	_, again := requireMerged(t, input, plates, nil)
	if !bytes.Equal(out, again) || !bytes.Equal(input[0].Data, originals[0]) || !bytes.Equal(input[1].Data, originals[1]) {
		t.Fatal("non-deterministic output or mutated source")
	}
}

func mergeTestSettings(t *testing.T, m map[string]string, values map[string]any) {
	t.Helper()
	cfg, err := readJSONObject([]byte(m[ProjectSettingsMember]))
	if err != nil {
		t.Fatal(err)
	}
	for k, value := range values {
		cfg[k], err = json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	m[ProjectSettingsMember] = string(b)
}

func twoFilamentFixture(t *testing.T, reversed bool) map[string]string {
	t.Helper()
	m := mergeFixture(false)
	cfg, err := readJSONObject([]byte(m[ProjectSettingsMember]))
	if err != nil {
		t.Fatal(err)
	}
	changed := map[string]any{"filament_self_index": []string{"1", "2"}}
	for k := range cfg {
		if !mergeFilamentColumn(k) {
			continue
		}
		v, ok := stringArray(cfg, k)
		if !ok || len(v) != 1 {
			t.Fatalf("wrong fixture column %s", k)
		}
		w := v[0]
		switch k {
		case "filament_settings_id":
			w = "Other PETG @BBL A1"
		case "nozzle_temperature":
			w = "247"
		}
		if reversed {
			v = []string{w, v[0]}
		} else {
			v = []string{v[0], w}
		}
		changed[k] = v
	}
	mergeTestSettings(t, m, changed)
	return m
}

func TestMergeFilamentPermutationPreservesPaintingAndSequences(t *testing.T) {
	a, b := twoFilamentFixture(t, false), twoFilamentFixture(t, true)
	b["3D/Objects/object_2.model"] = strings.Replace(b["3D/Objects/object_2.model"], `paint_supports="4" paint_seam="8"`, `paint_supports="4" paint_seam="8" paint_color="481"`, 1)
	b[filamentSequenceMember] = `{"plate_1":{"sequence":[1,2],"nozzle_sequence":[0,0]},"plate_2":{"sequence":[2,1],"nozzle_sequence":[0,0]}}`
	b[ModelSettingsMember] = strings.Replace(b[ModelSettingsMember], `<metadata key="locked" value="false"/>`, `<metadata key="locked" value="false"/><metadata key="first_layer_print_sequence" value="1 2"/><metadata key="other_layers_print_sequence" value="2 100 1 2"/><metadata key="other_layers_print_sequence_nums" value="1"/>`, 1)
	plan, out := requireMerged(t, []MergeInput{{Data: testfixtures.Zip(a)}, {Data: testfixtures.Zip(b)}}, nil, nil)
	if got := plan.Sources[1].Filaments; len(got) != 2 || got[0] != 2 || got[1] != 1 {
		t.Fatalf("filament mapping %v", got)
	}
	for member, want := range map[string]string{
		"3D/Objects/source_2/object_2.model": `paint_supports="4" paint_seam="8" paint_color="841"`,
		filamentSequenceMember:               `"plate_3":{"nozzle_sequence":[0,0],"sequence":[2,1]}`,
		ModelSettingsMember:                  `key="other_layers_print_sequence" value="2 100 2 1"`,
	} {
		got, err := Member(out, member, 1<<20)
		if err != nil || !bytes.Contains(got, []byte(want)) {
			t.Errorf("%s: missing %q in %s (%v)", member, want, got, err)
		}
	}
}

func TestMergeGlobalSupportFilamentsFollowProfilePermutation(t *testing.T) {
	for _, key := range []string{"support_filament", "support_interface_filament", "wall_filament", "sparse_infill_filament", "solid_infill_filament"} {
		t.Run(key, func(t *testing.T) {
			a, b := twoFilamentFixture(t, false), twoFilamentFixture(t, true)
			mergeTestSettings(t, a, map[string]any{key: "1"})
			mergeTestSettings(t, b, map[string]any{key: "1"})
			inputs := []MergeInput{{Data: testfixtures.Zip(a)}, {Data: testfixtures.Zip(b)}}
			plan, result, err := BuildMergedProject(inputs, nil, nil)
			if err != nil || result != nil || len(plan.Conflicts) != 1 || plan.Conflicts[0].Key != key {
				t.Fatalf("same position refers to different materials: %+v, %v", plan, err)
			}

			mergeTestSettings(t, b, map[string]any{key: 2})
			inputs[1].Data = testfixtures.Zip(b)
			_, output := requireMerged(t, inputs, nil, nil)
			settings, err := Member(output, ProjectSettingsMember, 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := readJSONObject(settings)
			if err != nil || string(cfg[key]) != `"1"` {
				t.Fatalf("result changed the baseline reference: %s, %v", cfg[key], err)
			}
			mergeTestSettings(t, a, map[string]any{key: "0"})
			mergeTestSettings(t, b, map[string]any{key: "0"})
			requireMerged(t, []MergeInput{{Data: testfixtures.Zip(a)}, {Data: testfixtures.Zip(b)}}, nil, nil)
		})
	}
}

func TestMergeSetsImplicitFilamentInsideSelfClosingObject(t *testing.T) {
	a, b := twoFilamentFixture(t, false), twoFilamentFixture(t, true)
	settings := b[ModelSettingsMember]
	start := strings.Index(settings, `<object id="2">`)
	end := start + strings.Index(settings[start:], `</object>`) + len(`</object>`)
	b[ModelSettingsMember] = settings[:start] + `<object id="2"/>` + settings[end:]
	plan, output := requireMerged(t, []MergeInput{{Data: testfixtures.Zip(a)}, {Data: testfixtures.Zip(b)}}, nil, nil)
	raw, err := Member(output, ModelSettingsMember, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(`<object id="%d"><metadata key="extruder" value="2"/></object>`, plan.Sources[1].Instances[0].Result.ObjectID)
	if !bytes.Contains(raw, []byte(want)) {
		t.Fatalf("missing remapped filament inside object: %s", want)
	}
}

func TestMergeNamespacesNativePartUUIDs(t *testing.T) {
	m := mergeFixture(false)
	const uuid = "5097c336-92d1-4a84-953f-ce01dc6fe517"
	m[ModelSettingsMember] = strings.Replace(m[ModelSettingsMember], `<part id="11"`, `<part uuid="`+uuid+`" id="11"`, 1)
	data := testfixtures.Zip(m)
	_, output := requireMerged(t, []MergeInput{{Data: data}, {Data: data}}, nil, nil)
	raw, err := Member(output, ModelSettingsMember, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := mergeXML(raw, 3, nil)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, object := range doc.children {
		for _, part := range object.children {
			if id := part.attr("uuid"); part.Name.Local == "part" && id != "" {
				ids = append(ids, id)
			}
		}
	}
	if len(ids) != 2 || ids[0] == ids[1] || ids[0] == uuid || ids[1] == uuid {
		t.Fatalf("expected two distinct remapped part UUIDs, got %v", ids)
	}
}

func TestMergeRejectsUnsupportedOrIncompatibleSources(t *testing.T) {
	cases := []struct {
		name, key string
		edit      func(map[string]string)
	}{
		{"native mesh collision", "ambiguous native mesh ID", func(m map[string]string) {
			member := "3D/Objects/object_3.model"
			m[member] = strings.Replace(m[member], `<object id="31"`, `<object id="11"`, 1)
			m[mergeRoot] = strings.Replace(m[mergeRoot], `p:path="/`+member+`" objectid="31"`, `p:path="/`+member+`" objectid="11"`, 1)
		}},
		{"explicit mesh alias", "mesh_shared", func(m map[string]string) {
			m[ModelSettingsMember] = strings.Replace(m[ModelSettingsMember], `<part id="11" subtype="normal_part">`, `<part id="11" subtype="normal_part"><metadata key="mesh_shared" value="21"/>`, 1)
		}},
		{"nozzle", "nozzle_diameter", func(m map[string]string) { mergeTestSettings(t, m, map[string]any{"nozzle_diameter": []string{"0.2"}}) }},
		{"process", "wall_loops", func(m map[string]string) { mergeTestSettings(t, m, map[string]any{"wall_loops": "2"}) }},
		{"same color different profile", "filament_profiles", func(m map[string]string) {
			mergeTestSettings(t, m, map[string]any{"filament_settings_id": []string{"Other PETG"}})
		}},
		{"unknown metadata", "Metadata/vendor.dat", func(m map[string]string) { m["Metadata/vendor.dat"] = "opaque" }},
		{"bad positional data", "duplicate object position", func(m map[string]string) { m[brimMember] = "object_id=1|1 2 3 4\nobject_id=1|1 2 3 4\n" }},
		{"unknown instance field", "unknown instance metadata", func(m map[string]string) {
			m[ModelSettingsMember] = strings.Replace(m[ModelSettingsMember], "</model_instance>", `<metadata key="vendor_id" value="1"/></model_instance>`, 1)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, b := mergeFixture(false), mergeFixture(false)
			tc.edit(b)
			plan, out, err := BuildMergedProject([]MergeInput{{Data: testfixtures.Zip(a)}, {Data: testfixtures.Zip(b)}}, nil, nil)
			if err != nil || out != nil || plan.Blocker == "" {
				t.Fatalf("expected blocked plan, got %+v, %v", plan, err)
			}
			if !strings.Contains(plan.Blocker, tc.key) {
				for _, conflict := range plan.Conflicts {
					if conflict.Key == tc.key {
						return
					}
				}
				t.Fatalf("blocked without named evidence %s: %+v", tc.key, plan)
			}
		})
	}
}

func TestMergeExplicitProcessAndPlateAssignments(t *testing.T) {
	a, b := mergeFixture(false), mergeFixture(false)
	mergeTestSettings(t, b, map[string]any{"wall_loops": "2"})
	in := []MergeInput{
		{Data: testfixtures.Zip(a), Selection: MergeSelection{Objects: []int{2}}},
		{Data: testfixtures.Zip(b), Selection: MergeSelection{Instances: []InstanceIdentity{{4, 0}}}},
	}
	name := "Explicit"
	targets := []MergePlateAssignment{{1, 1, 1, &name}, {2, 1, 1, &name}}
	p, out := requireMerged(t, in, targets, []MergeSettingResolution{{"wall_loops", 2}})
	if len(p.Resolutions) != 1 || len(p.Plates) != 1 {
		t.Fatalf("missing explicit merge evidence: %+v", p)
	}
	raw, err := Member(out, ProjectSettingsMember, 1<<20)
	if err != nil || !bytes.Contains(raw, []byte(`"wall_loops":"2"`)) {
		t.Fatalf("explicit process choice missing: %s (%v)", raw, err)
	}
}
