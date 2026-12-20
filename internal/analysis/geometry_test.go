package analysis

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/geometry"
	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

func TestCircleFit(t *testing.T) {
	p := []point2{}
	for i := 0; i < 64; i++ {
		a := float64(i) * 2 * math.Pi / 64
		p = append(p, point2{3 + 10*math.Cos(a), 7 + 10*math.Sin(a)})
	}
	b, ok := circle(p, 2)
	if !ok || math.Abs(b.Diameter-20) > 0.001 || math.Abs(b.X-3) > 0.001 {
		t.Fatalf("bad fit: %+v", b)
	}
}

func TestGeometryTransform(t *testing.T) {
	m, err := transform("2 0 0 0 3 0 0 0 4 5 6 7")
	if err != nil {
		t.Fatal(err)
	}
	if v := m.apply(vertex{1, 2, 3}); v != (vertex{7, 12, 19}) {
		t.Fatalf("bad transform: %+v", v)
	}
}

func TestGeometryReportsExactBuildInstanceAndMeshTopology(t *testing.T) {
	result, err := GeometryContext(context.Background(), testfixtures.Zip(testfixtures.Unsliced()))
	if err != nil {
		t.Fatal(err)
	}
	report := result.(map[string]any)
	objects := report["objects"].([]any)
	if len(objects) != 4 {
		t.Fatalf("got %d build instances, want 4", len(objects))
	}
	var matched int
	for _, raw := range objects {
		object := raw.(map[string]any)
		if object["object_id"] != 4 {
			continue
		}
		matched++
		if _, ok := object["instance_id"].(int); !ok {
			t.Fatalf("instance ID is not an integer: %#v", object["instance_id"])
		}
		mesh := object["mesh_inspection"].(map[string]any)
		if mesh["status"] != "computed" {
			t.Fatalf("mesh inspection was not computed: %#v", mesh)
		}
	}
	if matched != 2 || objects[0].(map[string]any)["instance_id"] != 0 {
		t.Fatalf("repeated object instances were not identified: %#v", objects)
	}
}

func TestExtractGeometryInstancesPreservesExactIdentityWithinLimits(t *testing.T) {
	data := testfixtures.Zip(testfixtures.Unsliced())
	instances, err := ExtractGeometryInstances(context.Background(), data)
	if err != nil {
		t.Fatal(err)
	}
	if len(instances) != 4 {
		t.Fatalf("got %d extracted instances, want 4", len(instances))
	}
	var objectFourInstances int
	for _, instance := range instances {
		if instance.CoordinateSystem != "global_model_mm" ||
			len(instance.Mesh.Vertices) == 0 || len(instance.Mesh.Faces) == 0 {
			t.Fatalf("unexpected extracted mesh identity or geometry: %+v", instance)
		}
		if instance.ObjectID == 4 {
			objectFourInstances++
		}
	}
	if objectFourInstances != 2 {
		t.Fatalf("object 4 has %d instances, want 2", objectFourInstances)
	}
	if _, err := ExtractGeometryInstancesWithLimits(context.Background(), data, 2, 1000, 1000); err == nil {
		t.Fatal("body limit was not enforced")
	}
	if _, err := ExtractGeometryInstancesWithLimits(context.Background(), data, 10, 1, 1000); err == nil {
		t.Fatal("vertex limit was not enforced")
	}
	if _, err := ExtractGeometryInstancesWithResourceLimits(context.Background(), data, 10, 1000, 1000, 1); err == nil {
		t.Fatal("cumulative geometry-byte limit was not enforced")
	}
}

func TestGeometryReportsTopologyLimitWithoutDroppingExistingMeasurements(t *testing.T) {
	t.Setenv("MCP_GEOMETRY_MAX_FACES", "1")
	result, err := GeometryContext(context.Background(), testfixtures.Zip(testfixtures.Unsliced()))
	if err != nil {
		t.Fatal(err)
	}
	objects := result.(map[string]any)["objects"].([]any)
	object := objects[0].(map[string]any)
	if object["dimensions_mm"] == nil || object["sections"] == nil {
		t.Fatalf("existing measurements were dropped: %#v", object)
	}
	mesh := object["mesh_inspection"].(map[string]any)
	if mesh["status"] != "not_computed_resource_limit" {
		t.Fatalf("unexpected topology limit result: %#v", mesh)
	}
}

func TestGeometryCorrectsReflectedInstanceFaceWinding(t *testing.T) {
	members := testfixtures.Unsliced()
	members["3D/3dmodel.model"] = strings.Replace(
		members["3D/3dmodel.model"],
		`transform="0 1 0 -1 0 0 0 0 1 150 100 0"`,
		`transform="-1 0 0 0 1 0 0 0 1 150 100 0"`,
		1,
	)
	result, err := GeometryContext(context.Background(), testfixtures.Zip(members))
	if err != nil {
		t.Fatal(err)
	}
	objects := result.(map[string]any)["objects"].([]any)
	for _, raw := range objects {
		object := raw.(map[string]any)
		if object["object_id"] != 4 || object["instance_id"] != 0 {
			continue
		}
		mesh := object["mesh_inspection"].(map[string]any)
		metrics := mesh["metrics"].(geometry.Inspection)
		if mesh["status"] != "computed" || metrics.VolumeStatus != "computed_from_closed_oriented_mesh" ||
			metrics.VolumeMM3 == nil || metrics.SignedVolumeMM3 <= 0 {
			t.Fatalf("reflected instance winding was not corrected: %#v", mesh)
		}
		return
	}
	t.Fatal("reflected object instance was not found")
}
