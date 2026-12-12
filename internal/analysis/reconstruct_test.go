package analysis

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

func reconstructFixture(t *testing.T) (*Reconstruction, []byte) {
	t.Helper()
	result, edited, err := ReconstructProject(testfixtures.Zip(testfixtures.SlicedProject()))
	if err != nil {
		t.Fatal(err)
	}
	return result, edited
}

func TestReconstructRemovesOnlySliceArtifacts(t *testing.T) {
	source := testfixtures.Zip(testfixtures.SlicedProject())
	before := append([]byte(nil), source...)
	result, edited := reconstructFixture(t)
	if !bytes.Equal(before, source) || !result.SourceSliced || result.AlreadyEditable {
		t.Fatalf("source changed or wrong state: %+v", result)
	}
	var removed []string
	for _, m := range result.Removed {
		removed = append(removed, m.Name)
	}
	if !reflect.DeepEqual(removed, []string{"Metadata/plate_1.gcode", "Metadata/plate_1.gcode.md5", "Metadata/plate_2.gcode", "Metadata/plate_2.gcode.md5", "Metadata/slice_info.config"}) {
		t.Fatalf("removed %v", removed)
	}
	kinds := map[string]int{}
	for _, ref := range result.RemovedReferences {
		kinds[ref.Kind+"/"+ref.Key]++
	}
	if kinds["plate_metadata/gcode_file"] != 2 || kinds["relationship/http://schemas.bambulab.com/package/2021/gcode"] != 2 || kinds["content_type_override/text/x.gcode"] != 1 || len(result.RemovedReferences) != 5 {
		t.Fatalf("references %+v", result.RemovedReferences)
	}
	p, err := OpenProjectArchive(edited)
	if err != nil || p.Sliced {
		t.Fatalf("result sliced=%v err=%v", p != nil && p.Sliced, err)
	}
	for _, name := range []string{"3D/Objects/object_2.model", ProjectSettingsMember, "Metadata/vendor_extension.bin", "Metadata/plate_1.png", "Metadata/plate_1.json", "3D/3dmodel.model"} {
		a, _ := Member(source, name, 1<<20)
		b, err := Member(edited, name, 1<<20)
		if err != nil || !bytes.Equal(a, b) {
			t.Fatalf("%s not preserved: %v", name, err)
		}
	}
	settings, _ := Member(edited, ModelSettingsMember, 1<<20)
	if bytes.Contains(settings, []byte("gcode_file")) || !bytes.Contains(settings, []byte(`key="thumbnail_file"`)) || !bytes.Contains(settings, []byte(`key="pattern_bbox_file"`)) ||
		!bytes.Contains(settings, []byte(`subtype="modifier_part"`)) {
		t.Fatalf("model settings %s", settings)
	}
	mesh, _ := Member(edited, "3D/Objects/object_2.model", 1<<20)
	if !bytes.Contains(mesh, []byte(`paint_supports="4" paint_seam="8"`)) {
		t.Fatal("paint data lost")
	}
	if _, again, err := ReconstructProject(source); err != nil || !bytes.Equal(again, edited) {
		t.Fatalf("reconstruction is not deterministic: %v", err)
	}
	if result.Checks["mesh_and_model_members"] != "byte_identical" || result.Instances != 4 || result.Plates != 2 || result.Objects != 3 {
		t.Fatalf("checks %+v", result)
	}
}

func TestReconstructAlreadyEditableKeepsBytes(t *testing.T) {
	source := testfixtures.Zip(testfixtures.Unsliced())
	result, edited, err := ReconstructProject(source)
	if err != nil || !result.AlreadyEditable || !bytes.Equal(source, edited) || len(result.Removed) != 0 {
		t.Fatalf("%+v %v", result, err)
	}
}

func TestReconstructRejectsMissingGeometry(t *testing.T) {
	members := testfixtures.SlicedProject()
	members["3D/3dmodel.model"] = `<model unit="millimeter" xmlns="http://schemas.microsoft.com/3dmanufacturing/core/2015/02"><resources/><build/></model>`
	if _, _, err := ReconstructProject(testfixtures.Zip(members)); !errors.Is(err, ErrNoModelGeometry) {
		t.Fatalf("got %v", err)
	}
	delete(members, ModelSettingsMember)
	if _, _, err := ReconstructProject(testfixtures.Zip(members)); err == nil {
		t.Fatal("accepted project without model settings")
	}
}

func rawZip(t *testing.T, members map[string]string, declared map[string]uint64) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, data := range members {
		size, lie := declared[name]
		if !lie {
			f, err := w.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			f.Write([]byte(data))
			continue
		}
		f, err := w.CreateRaw(&zip.FileHeader{Name: name, Method: zip.Store, UncompressedSize64: size, CompressedSize64: uint64(len(data))})
		if err != nil {
			t.Fatal(err)
		}
		f.Write([]byte(data))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestReconstructRejectsUnsafePackages(t *testing.T) {
	for name, data := range map[string][]byte{
		"path traversal":   rawZip(t, map[string]string{"[Content_Types].xml": "x", "3D/3dmodel.model": "x", ProjectSettingsMember: "{}", "../evil": "x"}, nil),
		"absolute path":    rawZip(t, map[string]string{"[Content_Types].xml": "x", "3D/3dmodel.model": "x", ProjectSettingsMember: "{}", "/etc/passwd": "x"}, nil),
		"case duplicate":   rawZip(t, map[string]string{"[Content_Types].xml": "x", "3D/3dmodel.model": "x", ProjectSettingsMember: "{}", "a.txt": "x", "A.txt": "y"}, nil),
		"declared bomb":    rawZip(t, map[string]string{"[Content_Types].xml": "x", "3D/3dmodel.model": "x", ProjectSettingsMember: "{}", "Metadata/plate_1.gcode": "tiny"}, map[string]uint64{"Metadata/plate_1.gcode": 200 << 20}),
		"size mismatch":    rawZip(t, map[string]string{"[Content_Types].xml": "x", "3D/3dmodel.model": "x", ProjectSettingsMember: "{}", "Metadata/a.bin": "longer than declared"}, map[string]uint64{"Metadata/a.bin": 2}),
		"not a zip":        []byte("plain text"),
		"oversized source": make([]byte, MaxSource3MF+1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := ReconstructProject(data); err == nil {
				t.Fatal("accepted unsafe package")
			}
		})
	}
}

func selectFixture(t *testing.T, sel ProjectSelection) (*SelectionResult, []byte, []byte) {
	t.Helper()
	source := testfixtures.Zip(testfixtures.Unsliced())
	p, err := OpenProjectArchive(source)
	if err != nil {
		t.Fatal(err)
	}
	result, edited, err := SelectProjectInstances(source, p, sel)
	if err != nil {
		t.Fatal(err)
	}
	return result, edited, source
}

func resultLayout(t *testing.T, data []byte) InstanceLayout {
	t.Helper()
	p, err := OpenProjectArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	layout, err := InspectProjectInstances(data, p)
	if err != nil {
		t.Fatal(err)
	}
	return layout
}

func TestSelectSingleInstanceKeepsIdentityGeometryAndPlate(t *testing.T) {
	result, edited, source := selectFixture(t, ProjectSelection{Instances: []InstanceIdentity{{ObjectID: 4, InstanceID: 1}}})
	layout := resultLayout(t, edited)
	if len(layout.Instances) != 1 || len(layout.Plates) != 2 {
		t.Fatalf("layout %+v", layout)
	}
	got := layout.Instances[0]
	if got.InstanceIdentity != (InstanceIdentity{4, 0}) || *got.PlateID != 2 || got.Transform != (matrix{1, 0, 0, 0, 1, 0, 0, 0, 1, 357.2, 60, 0}) {
		t.Fatalf("instance %+v", got)
	}
	if !reflect.DeepEqual(result.RemovedObjects, []int{2, 6}) || !reflect.DeepEqual(result.RemovedMembers, []string{"3D/Objects/object_1.model", "3D/Objects/object_3.model"}) {
		t.Fatalf("removed %+v %+v", result.RemovedObjects, result.RemovedMembers)
	}
	if len(result.Kept) != 1 || result.Kept[0].Source != (InstanceIdentity{4, 1}) || result.Kept[0].Result != (InstanceIdentity{4, 0}) {
		t.Fatalf("kept %+v", result.Kept)
	}
	for _, name := range []string{"3D/Objects/object_2.model", ProjectSettingsMember, "Metadata/vendor_extension.bin"} {
		a, _ := Member(source, name, 1<<20)
		b, err := Member(edited, name, 1<<20)
		if err != nil || !bytes.Equal(a, b) {
			t.Fatalf("%s changed", name)
		}
	}
	for _, name := range []string{"3D/Objects/object_1.model", "Metadata/plate_1.png", "Metadata/plate_1.json"} {
		if _, err := Member(edited, name, 1<<20); err == nil {
			t.Fatalf("%s kept", name)
		}
	}
	rels, _ := Member(edited, "3D/_rels/3dmodel.model.rels", 1<<20)
	root, _ := Member(edited, "3D/3dmodel.model", 1<<20)
	settings, _ := Member(edited, ModelSettingsMember, 1<<20)
	if bytes.Contains(rels, []byte("object_1.model")) || !bytes.Contains(rels, []byte("object_2.model")) ||
		bytes.Contains(root, []byte(`<object id="2"`)) || !bytes.Contains(root, []byte(`p:UUID="00000005-b1ec`)) ||
		bytes.Count(root, []byte("<item ")) != 1 || bytes.Contains(settings, []byte(`<object id="6"`)) ||
		!bytes.Contains(settings, []byte(`<assemble_item object_id="4" instance_id="0" transform="1 0 0 0 1 0 0 0 1 357.2 60 0"`)) ||
		!bytes.Contains(settings, []byte(`<metadata key="sparse_infill_density" value="40%"/>`)) || bytes.Contains(settings, []byte(`value="102"`)) {
		t.Fatalf("package rewrite:\n%s\n%s\n%s", rels, root, settings)
	}
}

func TestSelectSinglePlatePreservesPlateLocalPositionAndPerPlateArrays(t *testing.T) {
	result, edited, _ := selectFixture(t, ProjectSelection{Instances: []InstanceIdentity{{ObjectID: 4, InstanceID: 1}}, Layout: "single_plate"})
	layout := resultLayout(t, edited)
	if len(layout.Plates) != 1 || layout.Plates[0].Name != "Spare" || len(layout.Instances) != 1 {
		t.Fatalf("layout %+v", layout)
	}
	got := layout.Instances[0]
	if *got.PlateID != 1 || math.Abs(got.Transform[9]-50) > 1e-9 || got.Transform[10] != 60 || got.PlatePosition.X != 50 {
		t.Fatalf("instance %+v", got)
	}
	if result.Kept[0].Translation.X != -307.2 || result.ResultPlates != 1 || result.Layout != "single_plate" {
		t.Fatalf("result %+v", result)
	}
	cfg, _ := Member(edited, ProjectSettingsMember, 1<<20)
	if !bytes.Contains(cfg, []byte(`"wipe_tower_x": ["20"]`)) || !bytes.Contains(cfg, []byte(`"wipe_tower_y": ["210"]`)) ||
		len(cfg) != len(testfixtures.ProjectSettings)-len(`"15", `)-len(`"220", `) {
		t.Fatalf("settings %s", cfg)
	}
}

func TestSelectMultipleObjectsAndCentering(t *testing.T) {
	_, edited, _ := selectFixture(t, ProjectSelection{Instances: []InstanceIdentity{{ObjectID: 2, InstanceID: 0}, {ObjectID: 4, InstanceID: 0}}})
	if layout := resultLayout(t, edited); len(layout.Instances) != 2 || len(layout.Plates) != 2 {
		t.Fatalf("layout %+v", layout)
	}
	result, edited, _ := selectFixture(t, ProjectSelection{Instances: []InstanceIdentity{{ObjectID: 4, InstanceID: 0}}, Center: true})
	got := resultLayout(t, edited).Instances[0]
	cx, cy := (got.PlateBounds.Min.X+got.PlateBounds.Max.X)/2, (got.PlateBounds.Min.Y+got.PlateBounds.Max.Y)/2
	if math.Abs(cx-128) > 1e-9 || math.Abs(cy-128) > 1e-9 || got.Rotation == nil || got.Rotation.Z != 90 || got.Dimensions != (XYZ{140, 80, 40}) {
		t.Fatalf("centred %+v", got)
	}
	if result.Checks["plate_positions"] != "translated_as_reported" {
		t.Fatalf("checks %+v", result.Checks)
	}
	_, edited, _ = selectFixture(t, ProjectSelection{Plates: []int{2}})
	if layout := resultLayout(t, edited); len(layout.Instances) != 2 || *layout.Instances[0].PlateID != 2 {
		t.Fatalf("plate selection %+v", layout)
	}
}

func TestSelectRejectsInvalidSelections(t *testing.T) {
	source := testfixtures.Zip(testfixtures.Unsliced())
	sliced := testfixtures.Zip(testfixtures.SlicedProject())
	lockedMembers := testfixtures.Unsliced()
	lockedMembers[ModelSettingsMember] = strings.Replace(lockedMembers[ModelSettingsMember],
		`<metadata key="plater_name" value="Spare"/>
    <metadata key="locked" value="false"/>`, `<metadata key="plater_name" value="Spare"/>
    <metadata key="locked" value="true"/>`, 1)
	locked := testfixtures.Zip(lockedMembers)
	for name, tc := range map[string]struct {
		data []byte
		sel  ProjectSelection
		want string
	}{
		"unknown instance":   {source, ProjectSelection{Instances: []InstanceIdentity{{6, 1}}}, "does not exist in this source file"},
		"duplicate":          {source, ProjectSelection{Instances: []InstanceIdentity{{6, 0}, {6, 0}}}, "selected twice"},
		"unknown plate":      {source, ProjectSelection{Plates: []int{3}}, "plate 3 does not exist"},
		"empty":              {source, ProjectSelection{}, "select at least one"},
		"whole project":      {source, ProjectSelection{Plates: []int{1, 2}}, "whole project"},
		"overlap":            {source, ProjectSelection{Instances: []InstanceIdentity{{4, 0}, {4, 1}}, Layout: "single_plate"}, "would overlap"},
		"bad layout":         {source, ProjectSelection{Plates: []int{1}, Layout: "grid"}, "layout must be"},
		"sliced source":      {sliced, ProjectSelection{Plates: []int{1}}, "unsliced"},
		"locked when moving": {locked, ProjectSelection{Instances: []InstanceIdentity{{6, 0}}, Layout: "single_plate"}, "locked"},
	} {
		t.Run(name, func(t *testing.T) {
			p, err := OpenProjectArchive(tc.data)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := SelectProjectInstances(tc.data, p, tc.sel); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestSelectAfterReconstructionOfSlicedProject(t *testing.T) {
	_, clean := reconstructFixture(t)
	p, err := OpenProjectArchive(clean)
	if err != nil {
		t.Fatal(err)
	}
	result, edited, err := SelectProjectInstances(clean, p, ProjectSelection{Instances: []InstanceIdentity{{4, 0}}, Layout: "single_plate"})
	if err != nil {
		t.Fatal(err)
	}
	if result.SourcePlates != 2 || result.ResultPlates != 1 || len(result.Removed) != 3 {
		t.Fatalf("%+v", result)
	}
	if _, err := PrepareSlice(edited, 1); err != nil {
		t.Fatalf("slice preflight: %v", err)
	}
}

func TestSelectRemapsPositionalObjectData(t *testing.T) {
	for name, tc := range map[string]struct {
		member, data string
		keep         InstanceIdentity
		want, output string
	}{
		"later layer heights":  {"Metadata/layer_heights_profile.txt", "object_id=3|0;0.2;40;0.1\n", InstanceIdentity{4, 0}, "", ""},
		"first removed":        {"Metadata/layer_heights_profile.txt", "object_id=2|0;0.2;40;0.1\n", InstanceIdentity{4, 0}, "", "object_id=1|0;0.2;40;0.1"},
		"before first removal": {"Metadata/layer_heights_profile.txt", "object_id=1|0;0.2;40;0.1\n", InstanceIdentity{2, 0}, "", "object_id=1|0;0.2;40;0.1"},
		"untouched ranges":     {"Metadata/layer_config_ranges.xml", `<objects><object id="1"><range min_z="0" max_z="5"/></object></objects>`, InstanceIdentity{2, 0}, "", `<object id="1"><range`},
		"height ranges":        {"Metadata/layer_config_ranges.xml", `<objects><object id="3"><range min_z="0" max_z="5"/></object></objects>`, InstanceIdentity{6, 0}, "", `<object id="1"><range`},
		"single quotes":        {"Metadata/layer_config_ranges.xml", `<objects><object id='3'><range min_z="0" max_z="5"/></object></objects>`, InstanceIdentity{6, 0}, "", `<object id='1'><range`},
		"attribute order":      {"Metadata/cut_information.xml", `<objects><object vendor="x" id="3"><cut_id id="7" check_sum="55" connectors_cnt="0"/></object></objects>`, InstanceIdentity{6, 0}, "", `<object vendor="x" id="1"><cut_id id="7"`},
		"unreadable xml":       {"Metadata/cut_information.xml", `<objects><object id="1">`, InstanceIdentity{2, 0}, "unreadable", ""},
		"invalid id":           {"Metadata/cut_information.xml", `<objects><object id="01"/></objects>`, InstanceIdentity{2, 0}, "invalid ID", ""},
		"unknown text line":    {"Metadata/brim_ear_points.txt", "object_id=1|1 2 3 4\nsomething else\n", InstanceIdentity{2, 0}, "unrecognised", ""},
	} {
		t.Run(name, func(t *testing.T) {
			members := testfixtures.Unsliced()
			members[tc.member] = tc.data
			data := testfixtures.Zip(members)
			p, _ := OpenProjectArchive(data)
			result, edited, err := SelectProjectInstances(data, p, ProjectSelection{Instances: []InstanceIdentity{tc.keep}})
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
			if tc.want == "" {
				if tc.output == "" {
					if len(result.RemovedPositions[tc.member]) != 1 {
						t.Fatalf("missing excluded positions: %+v", result)
					}
				} else if got, err := Member(edited, tc.member, 1<<20); err != nil || !bytes.Contains(got, []byte(tc.output)) {
					t.Fatalf("want retained %q, got %q: %v", tc.output, got, err)
				}
			}
		})
	}
}

func TestSelectRemapsPositionsWhenAllObjectsRemain(t *testing.T) {
	members := testfixtures.Unsliced()
	items := strings.Split(testfixtures.RootModel, "\n")
	for i, line := range items {
		if strings.Contains(line, `<item objectid="2"`) {
			items[i], items[i+1] = items[i+1], items[i]
			break
		}
	}
	members[mergeRoot] = strings.Join(items, "\n")
	for name, sidecar := range map[string][2]string{
		"Metadata/layer_heights_profile.txt": {"object_id=1|0;0.2;40;0.1\nobject_id=2|0;0.1;20;0.2\n", "object_id=2|0;0.2;40;0.1"},
		"Metadata/layer_config_ranges.xml":   {`<objects><object id="1"><range min_z="0" max_z="5"/></object></objects>`, `<object id="2"><range`},
		brimMember:                           {"brim_points_format_version=1\nobject_id=1|1 2 3 4 0\n", "object_id=2|1 2 3 4 0"},
		cutMember:                            {`<objects><object id="1"><cut_id id="7" check_sum="55" connectors_cnt="0"/></object></objects>`, `<object id="2"><cut_id id="7"`},
	} {
		t.Run(name, func(t *testing.T) {
			members[name] = sidecar[0]
			defer delete(members, name)
			data := testfixtures.Zip(members)
			p, err := OpenProjectArchive(data)
			if err != nil {
				t.Fatal(err)
			}
			result, edited, err := SelectProjectInstances(data, p, ProjectSelection{Instances: []InstanceIdentity{{2, 0}, {4, 1}, {6, 0}}})
			if err != nil || len(result.RemovedObjects) != 0 || len(result.RemovedPositions) != 0 {
				t.Fatalf("only one instance should be removed: %+v, %v", result, err)
			}
			got, err := Member(edited, name, 1<<20)
			if err != nil || !bytes.Contains(got, []byte(sidecar[1])) {
				t.Fatalf("want %q, got %q: %v", sidecar[1], got, err)
			}
		})
	}
}

func TestSelectKeepsTransitiveResourcesAndVolumeAssembleItems(t *testing.T) {
	members := testfixtures.Unsliced()
	// Kept object 4 reaches object_3.model through root-local object 8, which
	// removed object 6 also references.
	members["3D/3dmodel.model"] = strings.NewReplacer(
		`<component p:path="/3D/Objects/object_2.model" objectid="2" p:UUID="00020001-b206-40ff-9872-83e8017abed1" transform="1 0 0 0 1 0 0 0 1 0 0 0"/></components></object>`,
		`<component p:path="/3D/Objects/object_2.model" objectid="2" p:UUID="00020001-b206-40ff-9872-83e8017abed1" transform="1 0 0 0 1 0 0 0 1 0 0 0"/><component objectid="8" transform="1 0 0 0 1 0 0 0 1 0 0 0"/></components></object>
  <object id="8" type="model"><components><component p:path="/3D/Objects/object_3.model" objectid="1" transform="1 0 0 0 1 0 0 0 1 0 0 0"/></components></object>`,
	).Replace(testfixtures.RootModel)
	members[ModelSettingsMember] = strings.Replace(members[ModelSettingsMember], `</assemble>`,
		`<assemble_item object_id="4" volume_id="1" transform="1 0 0 0 1 0 0 0 1 0 0 0"/><assemble_item object_id="6" volume_id="0" transform="1 0 0 0 1 0 0 0 1 0 0 0"/></assemble>`, 1)
	data := testfixtures.Zip(members)
	p, err := OpenProjectArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	result, edited, err := SelectProjectInstances(data, p, ProjectSelection{Instances: []InstanceIdentity{{4, 1}}})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(result.RemovedObjects) != "[2 6]" || fmt.Sprint(result.RemovedMembers) != "[3D/Objects/object_1.model]" {
		t.Fatalf("removed %v %v", result.RemovedObjects, result.RemovedMembers)
	}
	settings, _ := Member(edited, ModelSettingsMember, 1<<20)
	if !bytes.Contains(settings, []byte(`<assemble_item object_id="4" volume_id="1"`)) || bytes.Contains(settings, []byte(`object_id="6" volume_id`)) {
		t.Fatalf("assemble items %s", settings)
	}
	if _, err := Member(edited, "3D/Objects/object_3.model", 1<<20); err != nil {
		t.Fatal("dependency of a kept object was removed")
	}
	members[ModelSettingsMember] = strings.Replace(members[ModelSettingsMember], `volume_id="1"`, `volume_id="1" instance_id="0"`, 1)
	data = testfixtures.Zip(members)
	p, _ = OpenProjectArchive(data)
	if _, _, err := SelectProjectInstances(data, p, ProjectSelection{Instances: []InstanceIdentity{{4, 1}}}); err == nil {
		t.Fatal("accepted ambiguous assemble item")
	}
}

func TestSinglePlateRemapsFilamentSequence(t *testing.T) {
	members := testfixtures.Unsliced()
	members["Metadata/filament_sequence.json"] = `{"plate_1":{"sequence":[1],"nozzle_sequence":[0]},"plate_2":{"sequence":[2,1],"nozzle_sequence":[0,0]}}`
	data := testfixtures.Zip(members)
	p, _ := OpenProjectArchive(data)
	_, edited, err := SelectProjectInstances(data, p, ProjectSelection{Instances: []InstanceIdentity{{4, 1}}, Layout: "single_plate"})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := Member(edited, "Metadata/filament_sequence.json", 1<<20)
	if string(got) != `{"plate_1":{"sequence":[2,1],"nozzle_sequence":[0,0]}}` {
		t.Fatalf("sequence %s", got)
	}
	_, _, err = SelectProjectInstances(data, p, ProjectSelection{Instances: []InstanceIdentity{{4, 0}, {6, 0}}, Layout: "single_plate"})
	if err == nil || !strings.Contains(err.Error(), "different filament or nozzle sequences") {
		t.Fatalf("got %v", err)
	}
	if _, kept, err := SelectProjectInstances(data, p, ProjectSelection{Instances: []InstanceIdentity{{4, 1}}}); err != nil {
		t.Fatal(err)
	} else if got, _ := Member(kept, "Metadata/filament_sequence.json", 1<<20); string(got) != members["Metadata/filament_sequence.json"] {
		t.Fatal("keep_plates changed the filament sequence")
	}
}

func TestMovedSelectionRequiresCompleteOverlapCoverage(t *testing.T) {
	members := testfixtures.Unsliced()
	var items, instances strings.Builder
	for i := range 257 {
		fmt.Fprintf(&items, `<item objectid="6" transform="1 0 0 0 1 0 0 0 1 %d %d 0"/>`, 10+(i%10)*24, 10+(i/10)*9)
		fmt.Fprintf(&instances, `<model_instance><metadata key="object_id" value="6"/><metadata key="instance_id" value="%d"/></model_instance>`, i)
	}
	start, end := strings.Index(testfixtures.RootModel, "<build"), strings.Index(testfixtures.RootModel, "</build>")
	members["3D/3dmodel.model"] = testfixtures.RootModel[:start] + "<build>" + items.String() + testfixtures.RootModel[end:]
	settings := members[ModelSettingsMember]
	settings = settings[:strings.Index(settings, "<plate>")] + `<plate><metadata key="plater_id" value="1"/><metadata key="plater_name" value="Main"/>` + instances.String() + `</plate></config>`
	members[ModelSettingsMember] = settings
	data := testfixtures.Zip(members)
	p, err := OpenProjectArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = SelectProjectInstances(data, p, ProjectSelection{Plates: []int{1}, Center: true})
	if err == nil || !strings.Contains(err.Error(), "cannot be checked for overlaps") {
		t.Fatalf("got %v", err)
	}
}
