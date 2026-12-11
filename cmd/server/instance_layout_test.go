package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
)

const rootLayoutModel = `<model unit="millimeter" xmlns="http://schemas.microsoft.com/3dmanufacturing/core/2015/02" xmlns:p="http://schemas.microsoft.com/3dmanufacturing/production/2015/06">
  <resources><object id="2"><components><component objectid="1" p:path="/3D/Objects/part.model"/></components></object></resources>
  <build><item objectid="2" transform='1 0 0 0 1 0 0 0 1 15 20 1' p:UUID="preserve"/>
  <item objectid="2" transform="1 0 0 0 1 0 0 0 1 320 20 1"/></build></model>`

const childLayoutModel = `<model unit="centimeter">
  <resources><object id="1"><mesh><vertices><vertex x="0" y="0" z="0"/><vertex x="1" y="0" z="0"/><vertex x="0" y="2" z="0.1"/></vertices>
  <triangles><triangle v1="0" v2="1" v3="2" paint_color="2" paint_supports="1"/></triangles></mesh></object></resources>
</model>`

const modelLayoutSettings = `<config><object id="2"><metadata key="wall_loops" value="4"/></object>
  <plate><metadata key="plater_id" value="1"/><metadata key="plater_name" value="One"/><metadata key="bed_type" value="Textured PEI Plate"/>
  <metadata key="thumbnail_file" value="Metadata/plate_1.png"/><model_instance><metadata key="object_id" value="2"/><metadata key="instance_id" value="0"/><metadata key="identify_id" value="150"/></model_instance></plate>
  <plate><metadata key="plater_id" value="2"/><metadata key="plater_name" value="Two"/><model_instance><metadata key="object_id" value="2"/><metadata key="instance_id" value="1"/></model_instance></plate>
</config>`

func layoutFixture(t *testing.T, overrides map[string]string) []byte {
	t.Helper()
	members := map[string]string{
		"3D/3dmodel.model": rootLayoutModel, "3D/Objects/part.model": childLayoutModel, analysis.ModelSettingsMember: modelLayoutSettings,
		analysis.ProjectSettingsMember: `{"printable_area":["0x0","256x0","256x256","0x256"],"printable_height":"256","filament_colour":["#123456","#654321"]}`,
		"Metadata/plate_1.png":         "stale",
		"_rels/.rels":                  `<Relationships><Relationship Target="/3D/3dmodel.model" Id="model"/><Relationship Target="/Metadata/./plate_1.png" Id="preview"/></Relationships>`,
		"Metadata/unknown.bin":         "original",
	}
	for name, data := range overrides {
		members[name] = data
	}
	return projectFixture(t, members)
}

func TestTransformInstanceUsesPlateCoordinatesAndPreserves3MF(t *testing.T) {
	original := layoutFixture(t, nil)
	hash := digest(original)
	archive, err := analysis.OpenProjectArchive(original)
	if err != nil {
		t.Fatal(err)
	}
	layout, err := analysis.InspectProjectInstances(original, archive)
	if err != nil || len(layout.Instances) != 2 {
		t.Fatalf("layout=%+v err=%v", layout, err)
	}
	instance := layout.Instances[1]
	if instance.PlateID == nil || *instance.PlateID != 2 || instance.PlatePosition == nil || instance.PlatePosition.X < 12.79 || instance.PlatePosition.X > 12.81 ||
		instance.Dimensions != (analysis.XYZ{X: 10, Y: 20, Z: 1}) {
		t.Fatalf("instance=%+v", instance)
	}
	in := TransformInput{ID: 1, Target: analysis.InstanceIdentity{ObjectID: 2, InstanceID: 0}, Motion: analysis.InstanceMotion{
		Translate: &analysis.XYZ{X: 15, Y: 5}, Rotate: &analysis.XYZ{Z: 90},
	}}
	plan, edited, err := prepareInstanceTransform(original, archive, in)
	if err != nil || plan["source_sha256"] != hash || digest(original) != hash {
		t.Fatalf("plan=%+v err=%v", plan, err)
	}
	after := plan["after"].(analysis.ProjectInstance)
	if after.Position != (analysis.XYZ{X: 30, Y: 25, Z: 1}) || after.Rotation == nil || after.Rotation.Z != 90 || after.Dimensions.X != 20 {
		t.Fatalf("after=%+v", after)
	}
	for _, name := range []string{"3D/Objects/part.model", analysis.ProjectSettingsMember, "Metadata/unknown.bin"} {
		before, err := analysis.Member(original, name, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		got, err := analysis.Member(edited, name, 1<<20)
		if err != nil || !bytes.Equal(before, got) {
			t.Fatalf("%s changed, %v", name, err)
		}
	}
	if _, err := analysis.Member(edited, "Metadata/plate_1.png", 1<<20); err == nil {
		t.Fatal("stale preview survived")
	}
	for name, want := range map[string]string{"_rels/.rels": "3D/3dmodel.model", "3D/3dmodel.model": `p:UUID="preserve"`, analysis.ModelSettingsMember: `key="wall_loops" value="4"`} {
		got, err := analysis.Member(edited, name, 1<<20)
		if err != nil || !strings.Contains(string(got), want) || strings.Contains(string(got), "plate_1.png") {
			t.Fatalf("%s: %s %v", name, got, err)
		}
	}
}

func TestTransformRefusesInvalidLayout(t *testing.T) {
	for name, members := range map[string]map[string]string{
		"duplicated assignment": {analysis.ModelSettingsMember: strings.ReplaceAll(modelLayoutSettings, `key="instance_id" value="1"`, `key="instance_id" value="0"`)},
		"unknown instance":      {analysis.ModelSettingsMember: strings.ReplaceAll(modelLayoutSettings, `key="instance_id" value="1"`, `key="instance_id" value="2"`)},
		"invalid transform":     {"3D/3dmodel.model": strings.Replace(rootLayoutModel, "15 20 1", "15 NaN 1", 1)},
		"sliced":                {"Metadata/plate_1.gcode": "uneditable"},
	} {
		t.Run(name, func(t *testing.T) {
			b := layoutFixture(t, members)
			p, err := analysis.OpenProjectArchive(b)
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = prepareInstanceTransform(b, p, TransformInput{ID: 1, Target: analysis.InstanceIdentity{ObjectID: 2, InstanceID: 0}, Motion: analysis.InstanceMotion{Translate: &analysis.XYZ{X: 1}}})
			if err == nil {
				t.Fatal("accepted invalid layout")
			}
		})
	}
}

func TestUnitlessChildDefaultsToMillimetres(t *testing.T) {
	data := layoutFixture(t, map[string]string{
		"3D/3dmodel.model":      strings.Replace(rootLayoutModel, `unit="millimeter"`, `unit="centimeter"`, 1),
		"3D/Objects/part.model": strings.Replace(childLayoutModel, ` unit="centimeter"`, "", 1),
	})
	p, err := analysis.OpenProjectArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	layout, err := analysis.InspectProjectInstances(data, p)
	if err != nil {
		t.Fatal(err)
	}
	if got := layout.Instances[0].Dimensions; got.X != 1 || got.Y != 2 {
		t.Fatalf("child dimensions: %+v", got)
	}
}

func TestMCPInstanceTransformWrite(t *testing.T) {
	testMCPLayoutWrite(t, "preview_instance_transform", "patch_instance_transform", map[string]any{
		"id": 1, "target": analysis.InstanceIdentity{ObjectID: 26},
		"motion": analysis.InstanceMotion{Translate: &analysis.XYZ{X: 72 - 211.076158, Y: 200 - 162.820051}, Rotate: &analysis.XYZ{}},
	})
}

const mirroredLinear = "1 -1.2246468e-16 -0 -1.2246468e-16 -1 0 0 0 1"

func testMCPLayoutWrite(t *testing.T, previewTool, patchTool string, input map[string]any) {
	t.Helper()
	for _, tc := range []struct {
		name                 string
		folder               any
		stale, deny, corrupt bool
		posts, downloads     int32
		originalReadback     string
	}{
		{"verified", 7, false, false, false, 1, 1, ""},
		{"stale", 7, true, false, false, 0, 0, ""},
		{"missing folder", nil, false, false, false, 0, 0, ""},
		{"invalid folder", 0, false, false, false, 0, 0, ""},
		{"upload denied", 7, false, true, false, 1, 0, ""},
		{"mismatched bytes", 7, false, false, true, 1, 1, ""},
		{"original readback failed", 7, false, false, false, 1, 1, "readback failed"},
		{"original readback changed", 7, false, false, false, 1, 1, "hash differs on readback"},
	} {
		if tc.originalReadback != "" && patchTool != "patch_instance_transform" {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			original := layoutFixture(t, nil)
			if previewTool == "preview_instance_transform" {
				original = layoutFixture(t, map[string]string{
					"3D/3dmodel.model": strings.ReplaceAll(strings.Replace(rootLayoutModel, "1 0 0 0 1 0 0 0 1 15 20 1",
						mirroredLinear+" 211.076158 162.820051 5.80011129", 1), `id="2"`, `id="26"`),
					analysis.ModelSettingsMember: strings.ReplaceAll(strings.ReplaceAll(modelLayoutSettings, `id="2"`, `id="26"`), `key="object_id" value="2"`, `key="object_id" value="26"`),
				})
			}
			var posts, downloads atomic.Int32
			var stored atomic.Value
			mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /api/v1/library/files/1":
					fmt.Fprint(w, `{"id":1,"filename":"original.3mf","folder_id":4}`)
				case "GET /api/v1/library/files/1/download":
					if downloads.Load() > 0 {
						switch tc.originalReadback {
						case "readback failed":
							http.Error(w, "unavailable", http.StatusServiceUnavailable)
							return
						case "hash differs on readback":
							w.Write([]byte("changed source"))
							return
						}
					}
					w.Write(original)
				case "GET /api/v1/library/folders/7":
					fmt.Fprint(w, `{"id":7,"name":"Version","parent_id":4,"is_external":false}`)
				case "GET /api/v1/library/files":
					fmt.Fprint(w, `[]`)
				case "POST /api/v1/library/files":
					posts.Add(1)
					if tc.deny {
						http.Error(w, "denied", 403)
						return
					}
					file, _, err := r.FormFile("file")
					if err != nil {
						t.Error(err)
						http.Error(w, "bad upload", 400)
						return
					}
					defer file.Close()
					data, err := io.ReadAll(file)
					if err != nil {
						t.Error(err)
						http.Error(w, "bad upload", 400)
						return
					}
					stored.Store(data)
					fmt.Fprint(w, `{"id":2}`)
				case "GET /api/v1/library/files/2":
					fmt.Fprint(w, `{"id":2,"filename":"copy.3mf","folder_id":7}`)
				case "GET /api/v1/library/files/2/download":
					downloads.Add(1)
					if tc.corrupt {
						w.Write(original)
						return
					}
					w.Write(stored.Load().([]byte))
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer mock.Close()
			client := reviewMCPSession(t, newMCPServer(bambuddy.New(mock.URL, "test")))
			ctx := context.Background()
			args := maps.Clone(input)
			preview, err := client.CallTool(ctx, &mcp.CallToolParams{Name: previewTool, Arguments: args})
			if err != nil || preview.IsError {
				t.Fatalf("preview: %v %v", preview, err)
			}
			plan := preview.StructuredContent.(map[string]any)["data"].(map[string]any)
			args["expected_source_sha256"] = plan["source_sha256"]
			if tc.stale {
				args["expected_source_sha256"] = "stale"
			}
			args["filename"] = "copy.3mf"
			if tc.folder != nil {
				args["folder_id"] = tc.folder
			}
			result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: patchTool, Arguments: args})
			success := tc.name == "verified"
			if err != nil || result.IsError == success {
				t.Fatalf("patch: %v %v", result, err)
			}
			if posts.Load() != tc.posts || downloads.Load() != tc.downloads {
				t.Fatalf("posts=%d downloads=%d", posts.Load(), downloads.Load())
			}
			if tc.originalReadback != "" {
				message := errorText(result)
				if !strings.Contains(message, "library file 2") || !strings.Contains(message, tc.originalReadback) ||
					!strings.Contains(message, "inspect the saved copy before retrying") {
					t.Fatalf("error does not identify the saved copy or recovery step: %s", message)
				}
			}
			if success {
				payload := result.StructuredContent.(map[string]any)["data"].(map[string]any)
				copy := payload["copy"].(map[string]any)
				if copy["verified"] != true || copy["sha256"] != digest(stored.Load().([]byte)) || copy["file_id"] != json.Number("2") || copy["folder_id"] != json.Number("7") {
					t.Fatalf("copy: %v", copy)
				}
				if previewTool == "preview_instance_transform" {
					change := payload["change"].(map[string]any)
					determinant, err := change["determinant"].(json.Number).Float64()
					if err != nil {
						t.Fatal(err)
					}
					if change["mirrored"] != true || change["linear_unchanged"] != true || determinant >= 0 {
						t.Fatalf("change: %v", change)
					}
					raw, err := analysis.Member(stored.Load().([]byte), "3D/3dmodel.model", 1<<20)
					if err != nil || !strings.Contains(string(raw), mirroredLinear+" 72 200 5.80011129") {
						t.Fatalf("stored transform: %s (%v)", raw, err)
					}
				}
			}
		})
	}
}

func TestTransformPreservesExtensionDataAndDropsEncodedPreviewReferences(t *testing.T) {
	model := strings.Replace(rootLayoutModel, `<build><item objectid="2"`, `<build><item xmlns:e="urn:extension" objectid="2" e:objectid="999" e:transform="invalid" e:path="/missing.model"`, 1)
	settings := strings.Replace(modelLayoutSettings, "Metadata/plate_1.png", "Metadata/custom preview.png", 1)
	settings = strings.Replace(settings, `<model_instance>`, `<e:metadata xmlns:e="urn:extension" key="thumbnail_file" value="Metadata/logo.png"/><model_instance>`, 1)
	original := layoutFixture(t, map[string]string{
		"3D/3dmodel.model": model, analysis.ModelSettingsMember: settings,
		"Metadata/custom preview.png": "preview", "Metadata/logo.png": "logo",
		"[Content_Types].xml": `<Types><Override PartName="/Metadata/custom%20preview.png"/><Override PartName="/Metadata/logo.png"/></Types>`,
	})
	p, err := analysis.OpenProjectArchive(original)
	if err != nil {
		t.Fatal(err)
	}
	_, edited, err := prepareInstanceTransform(original, p, TransformInput{Target: analysis.InstanceIdentity{ObjectID: 2}, Motion: analysis.InstanceMotion{Translate: &analysis.XYZ{X: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"3D/3dmodel.model": `e:objectid="999"`, analysis.ModelSettingsMember: `value="Metadata/logo.png"`, "Metadata/logo.png": "logo", "[Content_Types].xml": `PartName="/Metadata/logo.png"`} {
		raw, err := analysis.Member(edited, name, 1<<20)
		if err != nil || !strings.Contains(string(raw), want) || strings.Contains(string(raw), "custom%20preview") {
			t.Fatalf("%s: %s %v", name, raw, err)
		}
	}
	if _, err := analysis.Member(edited, "Metadata/custom preview.png", 1<<20); err == nil {
		t.Fatal("stale preview survived")
	}
}
