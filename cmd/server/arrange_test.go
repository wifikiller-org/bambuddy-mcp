package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

type arrangeMock struct {
	source                     []byte
	posts, sourceReads         atomic.Int32
	stored, name               atomic.Value
	deny, changeSource, damage bool
}

func (m *arrangeMock) serve(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/library/files/73":
			fmt.Fprint(w, `{"id":73,"filename":"porta tag NEUTRO.3mf","folder_id":29}`)
		case "GET /api/v1/library/files/73/download":
			m.sourceReads.Add(1)
			if m.changeSource && m.posts.Load() > 0 {
				w.Write(append([]byte(nil), m.source[:len(m.source)-1]...))
				return
			}
			w.Write(m.source)
		case "GET /api/v1/library/folders/30":
			fmt.Fprint(w, `{"id":30,"name":"V2_MaxCopies","parent_id":29,"is_external":false}`)
		case "GET /api/v1/library/files":
			fmt.Fprint(w, `[]`)
		case "POST /api/v1/library/files":
			m.posts.Add(1)
			if m.deny {
				http.Error(w, "denied", http.StatusForbidden)
				return
			}
			file, header, err := r.FormFile("file")
			if err != nil {
				http.Error(w, "bad upload", http.StatusBadRequest)
				return
			}
			data, _ := io.ReadAll(file)
			file.Close()
			m.stored.Store(data)
			m.name.Store(header.Filename)
			fmt.Fprint(w, `{"id":120}`)
		case "GET /api/v1/library/files/120":
			name, _ := json.Marshal(m.name.Load())
			fmt.Fprintf(w, `{"id":120,"filename":%s,"folder_id":30}`, name)
		case "GET /api/v1/library/files/120/download":
			data := m.stored.Load().([]byte)
			if m.damage {
				data = m.source
			}
			w.Write(data)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
}

func arrangeSource() []byte {
	return arrangeSourceWith([]testfixtures.ArrangeInstance{{X: 128, Y: 128, Plate: 1}})
}

func TestSequentialPreviewCannotBeWritten(t *testing.T) {
	members := testfixtures.ArrangeProject(
		[]testfixtures.ArrangeObject{{Name: "part", Parts: []testfixtures.Prism{testfixtures.Box(-5, -5, 5, 5, 10)}}},
		[]testfixtures.ArrangeInstance{{X: 40, Y: 40, Plate: 1}, {X: 60, Y: 40, Plate: 1}}, 1,
		map[string]string{"print_sequence": `"by layer"`})
	members["Metadata/model_settings.config"] = strings.Replace(members["Metadata/model_settings.config"],
		`<metadata key="plater_id" value="1"/>`, `<metadata key="plater_id" value="1"/><metadata key="print_sequence" value="by object"/>`, 1)
	mock := &arrangeMock{source: testfixtures.Zip(members)}
	server := mock.serve(t)
	defer server.Close()
	client := reviewMCPSession(t, newMCPServer(bambuddy.New(server.URL, "test")))
	args := map[string]any{"id": 73, "plate_id": 1, "mode": "arrange_existing", "include_top_view": false, "resolution_mm": 1}
	preview, failed := callData(t, client, "preview_auto_arrange", args)
	if preview == nil || preview["writable"] != false || !strings.Contains(fmt.Sprint(preview["sequential_collision_safety"]), "unknown") {
		t.Fatalf("preview %v: %s", preview, errorText(failed))
	}
	patchArgs := map[string]any{"id": 73, "plan_json": preview["plan_json"], "expected_source_sha256": preview["source_sha256"],
		"expected_plan_sha256": preview["plan_sha256"], "filename": "new.3mf", "folder_id": 30}
	result, failed := callData(t, client, "patch_auto_arrange", patchArgs)
	if result != nil || !strings.Contains(errorText(failed), "collision safety is unverified") || mock.posts.Load() != 0 {
		t.Fatalf("unexpected patch %v: %s; posts %d", result, errorText(failed), mock.posts.Load())
	}
	var forged analysis.ArrangePlan
	if err := json.Unmarshal([]byte(preview["plan_json"].(string)), &forged); err != nil {
		t.Fatal(err)
	}
	forged.Area.Sequential = false
	hash, err := analysis.PlanHash(forged)
	if err != nil {
		t.Fatal(err)
	}
	patchArgs["plan_json"], patchArgs["expected_plan_sha256"] = mustMarshalPlan(t, forged), hash
	result, failed = callData(t, client, "patch_auto_arrange", patchArgs)
	if result != nil || !strings.Contains(errorText(failed), "differ from the current source settings") || mock.posts.Load() != 0 {
		t.Fatalf("forged plan accepted: %v: %s; posts %d", result, errorText(failed), mock.posts.Load())
	}
}

func mustMarshalPlan(t *testing.T, plan analysis.ArrangePlan) string {
	t.Helper()
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func arrangeSourceWith(instances []testfixtures.ArrangeInstance) []byte {
	tag := []testfixtures.Prism{testfixtures.Box(-27.5, -35.45, -18.5, 35.45, 8), testfixtures.Box(-18.5, -35.45, 27.5, -26.45, 8),
		testfixtures.Box(-18.5, 26.45, 27.5, 35.45, 8), testfixtures.Box(-38, -8, -27.5, 8, 3)}
	return testfixtures.Zip(testfixtures.ArrangeProject([]testfixtures.ArrangeObject{{Name: "porta tag", Parts: tag, Paint: true}},
		instances, 1, nil))
}

func callData(t *testing.T, client *mcp.ClientSession, name string, args map[string]any) (map[string]any, *mcp.CallToolResult) {
	t.Helper()
	result, err := client.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		return nil, result
	}
	return result.StructuredContent.(map[string]any)["data"].(map[string]any), result
}

func errorText(r *mcp.CallToolResult) string {
	if r == nil || len(r.Content) == 0 {
		return ""
	}
	if text, ok := r.Content[0].(*mcp.TextContent); ok {
		return text.Text
	}
	return ""
}

func TestMCPInstanceDuplication(t *testing.T) {
	base := map[string]any{"id": 73, "object_id": 2, "instance_id": 0, "copies": 3, "resolution_mm": 0.5}
	for _, tc := range []struct {
		name                       string
		edit                       func(args map[string]any)
		preview                    map[string]any
		deny, changeSource, damage bool
		posts                      int32
		want                       string
	}{
		{name: "verified", posts: 1},
		{name: "stale source", edit: func(a map[string]any) { a["expected_source_sha256"] = strings.Repeat("0", 64) }, want: "source hash differs"},
		{name: "stale plan", edit: func(a map[string]any) { a["expected_plan_sha256"] = strings.Repeat("0", 64) }, want: "plan differs"},
		{name: "changed copies", edit: func(a map[string]any) { a["copies"] = 2 }, want: "plan differs"},
		{name: "collision", preview: map[string]any{"copies": 1, "positions": []any{map[string]any{"x_mm": 140, "y_mm": 128}}}, want: "not writable"},
		{name: "upload denied", deny: true, posts: 1, want: "upload outcome unconfirmed"},
		{name: "readback differs", damage: true, posts: 1, want: "byte readback unconfirmed"},
		{name: "source changed", changeSource: true, posts: 1, want: "source file 73 readback"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := &arrangeMock{source: arrangeSource(), deny: tc.deny, changeSource: tc.changeSource, damage: tc.damage}
			server := mock.serve(t)
			defer server.Close()
			client := reviewMCPSession(t, newMCPServer(bambuddy.New(server.URL, "test")))
			args := maps.Clone(base)
			maps.Copy(args, tc.preview)
			preview, failed := callData(t, client, "preview_instance_duplication", args)
			if preview == nil {
				t.Fatalf("preview: %s", errorText(failed))
			}
			dup := preview["duplication"].(map[string]any)
			if tc.name == "collision" {
				if preview["writable"] != false || len(preview["collisions"].([]any)) == 0 {
					t.Fatalf("collision preview: %v", preview["collisions"])
				}
			} else if preview["writable"] != true || dup["new_instances"] != json.Number("3") || dup["total_instances"] != json.Number("4") || dup["existing_instances"] != json.Number("1") {
				t.Fatalf("preview: %v %v %v", preview["writable"], dup, preview["geometry_validation"])
			}
			args["expected_source_sha256"], args["expected_plan_sha256"] = preview["source_sha256"], preview["plan_sha256"]
			args["filename"], args["folder_id"] = "porta tag NEUTRO_4x.3mf", 30
			if tc.edit != nil {
				tc.edit(args)
			}
			result, failed := callData(t, client, "patch_instance_duplication", args)
			if mock.posts.Load() != tc.posts {
				t.Fatalf("posts=%d want %d", mock.posts.Load(), tc.posts)
			}
			if tc.want != "" {
				if result != nil || !strings.Contains(errorText(failed), tc.want) {
					t.Fatalf("want error %q, got %v %s", tc.want, result, errorText(failed))
				}
				return
			}
			if result == nil {
				t.Fatalf("patch: %s", errorText(failed))
			}
			readback := result["readback"].(map[string]any)
			if readback["source_sha256_unchanged"] != true || readback["planned_instances_verified"] != json.Number("3") || readback["instances"] != json.Number("4") {
				t.Fatalf("readback %v", readback)
			}
			stored := mock.stored.Load().([]byte)
			p, err := analysis.OpenProjectArchive(stored)
			if err != nil {
				t.Fatal(err)
			}
			layout, err := analysis.InspectProjectInstances(stored, p)
			if err != nil || len(layout.Instances) != 4 || layout.Instances[3].InstanceIdentity != (analysis.InstanceIdentity{ObjectID: 2, InstanceID: 3}) {
				t.Fatalf("stored layout %+v %v", layout.Instances, err)
			}
			if digest(mock.source) != preview["source_sha256"] {
				t.Fatal("source changed")
			}
		})
	}
}

func TestMCPGroupDuplicationReadbackAndStaleHashes(t *testing.T) {
	objects := []testfixtures.ArrangeObject{
		{Name: "mirrored", Paint: true, Parts: []testfixtures.Prism{testfixtures.Box(-8, -8, 8, 8, 10)}},
		{Name: "other", Extruder: 2, Parts: []testfixtures.Prism{testfixtures.Box(-8, -8, 8, 8, 10)}},
	}
	source := testfixtures.Zip(testfixtures.ArrangeProject(objects, []testfixtures.ArrangeInstance{
		{Object: 0, X: 60, Y: 60, Plate: 1, MirrorY: true}, {Object: 1, X: 85, Y: 60, Plate: 1},
	}, 1, nil))
	mock := &arrangeMock{source: source}
	server := mock.serve(t)
	defer server.Close()
	client := reviewMCPSession(t, newMCPServer(bambuddy.New(server.URL, "test")))
	args := map[string]any{
		"id": 73, "object_id": 2, "instance_id": 0, "copies": 3,
		"group": []any{map[string]any{"object_id": 4, "instance_id": 0}},
		"group_positions": []any{
			map[string]any{"x_mm": 75, "y_mm": 88}, map[string]any{"x_mm": 156, "y_mm": 88},
			map[string]any{"x_mm": 75, "y_mm": 168}, map[string]any{"x_mm": 156, "y_mm": 168},
		},
		"edge_margin_mm": 20, "min_spacing_mm": 3, "resolution_mm": 0.5,
	}
	preview, failed := callData(t, client, "preview_instance_duplication", args)
	if preview == nil || preview["writable"] != true {
		t.Fatalf("group preview: %v %s", preview, errorText(failed))
	}
	args["expected_source_sha256"], args["expected_plan_sha256"] = preview["source_sha256"], preview["plan_sha256"]
	args["filename"], args["folder_id"] = "group.3mf", 30
	for _, field := range []string{"expected_source_sha256", "expected_plan_sha256"} {
		bad := maps.Clone(args)
		bad[field] = strings.Repeat("0", 64)
		result, failed := callData(t, client, "patch_instance_duplication", bad)
		if result != nil || !strings.Contains(errorText(failed), "hash") && !strings.Contains(errorText(failed), "plan differs") || mock.posts.Load() != 0 {
			t.Fatalf("stale %s accepted: %v %s", field, result, errorText(failed))
		}
	}
	result, failed := callData(t, client, "patch_instance_duplication", args)
	if result == nil || mock.posts.Load() != 1 {
		t.Fatalf("group patch: %v %s", result, errorText(failed))
	}
	readback := result["readback"].(map[string]any)
	if readback["source_sha256_unchanged"] != true || readback["planned_instances_verified"] != json.Number("8") || readback["instances"] != json.Number("8") {
		t.Fatalf("group readback: %v", readback)
	}
	stored := mock.stored.Load().([]byte)
	p, err := analysis.OpenProjectArchive(stored)
	if err != nil {
		t.Fatal(err)
	}
	layout, err := analysis.InspectProjectInstances(stored, p)
	if err != nil || len(layout.Instances) != 8 {
		t.Fatalf("stored group: %+v %v", layout, err)
	}
	for _, in := range layout.Instances {
		_, mirrored, shear, err := in.LinearProperties()
		if err != nil || shear || mirrored != (in.ObjectID == 2) || in.PlateID == nil || *in.PlateID != 1 {
			t.Fatalf("stored group instance: %+v %v", in, err)
		}
	}
}

func TestMCPAutoArrange(t *testing.T) {
	mock := &arrangeMock{source: arrangeSource()}
	server := mock.serve(t)
	defer server.Close()
	client := reviewMCPSession(t, newMCPServer(bambuddy.New(server.URL, "test")))
	args := map[string]any{"id": 73, "plate_id": 1, "mode": "maximize_copies", "object_id": 2, "instance_id": 0, "resolution_mm": 0.5,
		"printer_profile": "Bambu Lab A1 0.4 nozzle", "max_duration_seconds": 30}
	preview, failed := callData(t, client, "preview_auto_arrange", args)
	if preview == nil {
		t.Fatalf("preview: %s", errorText(failed))
	}
	var image bool
	for _, c := range failed.Content {
		if img, ok := c.(*mcp.ImageContent); ok && img.MIMEType == "image/png" && len(img.Data) > 100 {
			image = true
		}
	}
	count := preview["instance_count"].(json.Number)
	n, err := count.Int64()
	if err != nil {
		t.Fatal(err)
	}
	if !image || preview["writable"] != true || n < 12 || preview["additional_copies"] != json.Number(strconv.FormatInt(n-1, 10)) || preview["optimality"] != "heuristic" ||
		preview["abort_reason"] != "completed" || preview["printer_profile"] != "Bambu Lab A1 0.4 nozzle" {
		t.Fatalf("preview: image=%v %v", image, preview)
	}
	write := maps.Clone(args)
	write["expected_source_sha256"], write["expected_plan_sha256"] = preview["source_sha256"], preview["plan_sha256"]
	write["filename"], write["folder_id"] = "porta tag NEUTRO_MaxCopies.3mf", 30

	tampered := map[string]any{}
	raw, _ := json.Marshal(preview["plan"])
	json.Unmarshal(raw, &tampered)
	placement := tampered["placements"].([]any)[1].(map[string]any)
	placement["plate_position_mm"].(map[string]any)["x"] = placement["plate_position_mm"].(map[string]any)["x"].(float64) + 1
	for name, edit := range map[string]func(map[string]any){
		"tampered plan": func(a map[string]any) {
			for _, k := range []string{"mode", "object_id", "instance_id", "printer_profile", "resolution_mm", "max_duration_seconds"} {
				delete(a, k)
			}
			a["plan"] = tampered
		},
		"plan and arguments": func(a map[string]any) { a["plan"] = preview["plan"] },
		"other rotations":    func(a map[string]any) { a["rotations_degrees"] = []any{0} },
	} {
		a := maps.Clone(write)
		edit(a)
		if result, failed := callData(t, client, "patch_auto_arrange", a); result != nil || mock.posts.Load() != 0 {
			t.Fatalf("%s accepted: %s", name, errorText(failed))
		}
	}
	result, failed := callData(t, client, "patch_auto_arrange", write)
	if result == nil {
		t.Fatalf("patch: %s", errorText(failed))
	}
	if result["instance_count"] != count || result["readback"].(map[string]any)["planned_instances_verified"] != count || mock.posts.Load() != 1 {
		t.Fatalf("patch: %v", result)
	}
	// The exact plan path stores the same bytes into a separately named file.
	exact := map[string]any{"id": 73, "plan": preview["plan"], "expected_source_sha256": preview["source_sha256"],
		"expected_plan_sha256": preview["plan_sha256"], "filename": "porta tag NEUTRO_MaxCopies_b.3mf", "folder_id": 30}
	first := mock.stored.Load().([]byte)
	if result, failed := callData(t, client, "patch_auto_arrange", exact); result == nil || digest(mock.stored.Load().([]byte)) != digest(first) {
		t.Fatalf("exact plan: %s", errorText(failed))
	}
}

func TestMCPAutoArrangeLosslessPlanPreservesSignedZero(t *testing.T) {
	const linear = `1 0 -0 0 -1 0 0 0 1`
	members := testfixtures.ArrangeProject([]testfixtures.ArrangeObject{{Name: "box", Parts: []testfixtures.Prism{testfixtures.Box(-10, -10, 10, 10, 10)}}},
		[]testfixtures.ArrangeInstance{{X: 80, Y: 80, Plate: 1}}, 1, nil)
	members["3D/3dmodel.model"] = strings.Replace(members["3D/3dmodel.model"], `transform="1 0 0 -0 1 0 0 0 1 80 80 0"`,
		`transform="`+linear+` 80 80 0"`, 1)
	mock := &arrangeMock{source: testfixtures.Zip(members)}
	server := mock.serve(t)
	defer server.Close()
	client := reviewMCPSession(t, newMCPServer(bambuddy.New(server.URL, "test")))
	preview, failed := callData(t, client, "preview_auto_arrange", map[string]any{"id": 73, "plate_id": 1,
		"mode": "arrange_existing", "rotations_degrees": []int{0}, "include_top_view": false})
	if preview == nil || preview["writable"] != true {
		t.Fatalf("preview: %v, %s", preview, errorText(failed))
	}
	raw := preview["plan_json"].(string)
	if !strings.Contains(raw, `[1,0,-0,0,-1,0,0,0,1,`) {
		t.Fatalf("negative zero missing in plan_json: %s", raw)
	}
	tampered := strings.Replace(raw, `[1,0,-0,`, `[1,0,0,`, 1)
	write := map[string]any{"id": 73, "plan_json": tampered, "expected_source_sha256": preview["source_sha256"],
		"expected_plan_sha256": preview["plan_sha256"], "filename": "mirror-centred.3mf", "folder_id": 30}
	if result, _ := callData(t, client, "patch_auto_arrange", write); result != nil || mock.posts.Load() != 0 {
		t.Fatal("accepted a plan with the signed zero lost")
	}
	write["plan_json"] = raw
	if result, failed := callData(t, client, "patch_auto_arrange", write); result == nil || mock.posts.Load() != 1 {
		t.Fatalf("lossless plan rejected: %s", errorText(failed))
	}
	root, err := analysis.Member(mock.stored.Load().([]byte), "3D/3dmodel.model", 1<<20)
	if err != nil || !strings.Contains(string(root), `transform="`+linear+` 128 128 0"`) {
		t.Fatalf("stored transform: %s, %v", root, err)
	}
}

func TestMCPAutoArrangeReportsPlateTotal(t *testing.T) {
	mock := &arrangeMock{source: arrangeSourceWith([]testfixtures.ArrangeInstance{{X: 60, Y: 60, Plate: 1}, {X: 190, Y: 190, Plate: 1}})}
	server := mock.serve(t)
	defer server.Close()
	client := reviewMCPSession(t, newMCPServer(bambuddy.New(server.URL, "test")))
	args := map[string]any{"id": 73, "plate_id": 1, "mode": "fixed_count", "object_id": 2, "instance_id": 0, "count": 3, "resolution_mm": 0.5, "include_top_view": false}
	preview, failed := callData(t, client, "preview_auto_arrange", args)
	if preview == nil || preview["instance_count"] != json.Number("3") || preview["writable"] != true {
		t.Fatalf("preview: %v %s", preview, errorText(failed))
	}
	args["expected_source_sha256"], args["expected_plan_sha256"] = preview["source_sha256"], preview["plan_sha256"]
	args["filename"], args["folder_id"] = "porta tag NEUTRO_3x.3mf", 30
	result, failed := callData(t, client, "patch_auto_arrange", args)
	if result == nil {
		t.Fatalf("patch: %s", errorText(failed))
	}
	readback := result["readback"].(map[string]any)
	if result["instance_count"] != json.Number("3") || readback["instance_count_on_plate"] != json.Number("3") || readback["planned_instances_verified"] != json.Number("2") {
		t.Fatalf("patch counts: %v", result)
	}
}
