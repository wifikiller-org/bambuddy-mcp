package geometry

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
)

func TestExecutePlanComputesAndHashesMultiStepUnion(t *testing.T) {
	firstCenter := Vec3{}
	secondCenter := Vec3{X: 5}
	size := Vec3{X: 10, Y: 10, Z: 10}
	plan := EditPlan{
		Operations: []EditOperation{
			{Op: "create_box", Output: "left", SizeMM: &size, CenterMM: &firstCenter},
			{Op: "create_box", Output: "right", SizeMM: &size, CenterMM: &secondCenter},
			{Op: "boolean_union", Output: "joined", Inputs: []string{"left", "right"}, Requirements: BooleanRequirements{
				RequireSingleComponent: true, RequireClosedMesh: true, RequirePositiveVolume: true,
			}},
		},
		Result: "joined",
	}
	first, err := ExecutePlan(context.Background(), plan, nil, 32, 200_000, 300_000, 64<<20, 4, 32, 128<<20, 60, 1)
	if err != nil {
		t.Fatal(err)
	}
	second, err := ExecutePlan(context.Background(), plan, nil, 32, 200_000, 300_000, 64<<20, 4, 32, 128<<20, 60, 1)
	if err != nil {
		t.Fatal(err)
	}
	if first.Status != "completed" || first.VolumeMM3 == nil || math.Abs(*first.VolumeMM3-1500) > 1e-8 ||
		first.ResultGeometrySHA256 == "" || first.PlanSHA256 != second.PlanSHA256 ||
		first.ResultGeometrySHA256 != second.ResultGeometrySHA256 ||
		first.EngineConfigSHA256 != second.EngineConfigSHA256 {
		t.Fatalf("unexpected preview results: first=%+v second=%+v", first, second)
	}
	if first.FaceCount == 0 || first.Components != 1 || len(first.Operations) != 3 {
		t.Fatalf("incomplete preview output: %+v", first)
	}
}

func TestExecutePlanReportsVolumeForBooleanCavity(t *testing.T) {
	outerSize, outerCenter := Vec3{X: 10, Y: 10, Z: 10}, Vec3{X: 5, Y: 5, Z: 5}
	innerSize := Vec3{X: 2, Y: 2, Z: 2}
	plan := EditPlan{
		Operations: []EditOperation{
			{Op: "create_box", Output: "outer", SizeMM: &outerSize, CenterMM: &outerCenter},
			{Op: "create_box", Output: "cutter", SizeMM: &innerSize, CenterMM: &outerCenter},
			{Op: "boolean_difference", Output: "hollow", Inputs: []string{"outer", "cutter"}, Requirements: BooleanRequirements{
				RequireClosedMesh: true, RequirePositiveVolume: true,
			}},
		},
		Result: "hollow",
	}
	result, err := ExecutePlan(context.Background(), plan, nil, 32, 200_000, 300_000, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "completed" || result.VolumeMM3 == nil || math.Abs(*result.VolumeMM3-992) > 1e-8 ||
		result.Topology == nil || result.Topology.VolumeStatus != "computed_from_boolean_backend_oriented_shells" {
		t.Fatalf("Boolean cavity volume was not preserved: %+v", result)
	}
}

func TestExecutePlanReturnsStructuredReferenceAndLimitBlockers(t *testing.T) {
	size, center := Vec3{X: 1, Y: 1, Z: 1}, Vec3{}
	for _, test := range []struct {
		name        string
		plan        EditPlan
		maxGeometry int
		code        string
	}{
		{
			name:        "missing reference",
			plan:        EditPlan{Operations: []EditOperation{{Op: "translate", Output: "moved", Input: "missing"}}, Result: "moved"},
			maxGeometry: 1 << 20,
			code:        "missing_body_reference",
		},
		{
			name:        "cumulative geometry",
			plan:        EditPlan{Operations: []EditOperation{{Op: "create_box", Output: "box", SizeMM: &size, CenterMM: &center}}, Result: "box"},
			maxGeometry: 1,
			code:        "cumulative_geometry_limit",
		},
		{
			name: "duplicate output",
			plan: EditPlan{Operations: []EditOperation{
				{Op: "create_box", Output: "box", SizeMM: &size, CenterMM: &center},
				{Op: "create_box", Output: "box", SizeMM: &size, CenterMM: &center},
			}, Result: "box"},
			maxGeometry: 1 << 20,
			code:        "duplicate_or_invalid_output",
		},
		{
			name: "duplicate Boolean input",
			plan: EditPlan{Operations: []EditOperation{
				{Op: "create_box", Output: "box", SizeMM: &size, CenterMM: &center},
				{Op: "boolean_union", Output: "joined", Inputs: []string{"box", "box"}},
			}, Result: "joined"},
			maxGeometry: 1 << 20,
			code:        "duplicate_boolean_input",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := ExecutePlan(context.Background(), test.plan, nil, 32, 200_000, 300_000, test.maxGeometry)
			if err != nil {
				t.Fatal(err)
			}
			if result.Status != "blocked" || len(result.Blockers) != 1 || result.Blockers[0].Code != test.code {
				t.Fatalf("unexpected blocked preview: %+v", result)
			}
		})
	}
}

func TestExecutePlanImportsExactInstanceAndComponent(t *testing.T) {
	first := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 1, Y: 1, Z: 1}, Vec3{}) })
	second := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 1, Y: 1, Z: 1}, Vec3{X: 3}) })
	offset := uint32(len(first.Vertices))
	first.Vertices = append(first.Vertices, second.Vertices...)
	for _, face := range second.Faces {
		first.Faces = append(first.Faces, Face{face[0] + offset, face[1] + offset, face[2] + offset})
	}
	objectID, instanceID, componentIndex := 4, 0, 1
	plan := EditPlan{
		Sources: []PlanSource{{Ref: "library_source", LibraryID: 337}},
		Operations: []EditOperation{{
			Op: "import_body", Source: "library_source", ObjectID: &objectID,
			InstanceID: &instanceID, ComponentIndex: &componentIndex, Output: "component",
		}},
		Result: "component",
	}
	sources := map[string]SourceBody{"library_source": {
		LibraryID: 337, SHA256: strings.Repeat("a", 64),
		Instances: []ImportedBody{{ObjectID: 4, InstanceID: 0, Mesh: first}},
	}}
	result, err := ExecutePlan(context.Background(), plan, sources, 32, 200_000, 300_000, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "completed" || result.VertexCount != 8 || result.FaceCount != 12 ||
		result.Bounds == nil || result.Bounds.Min.X != 3 || result.SourceSHA256["library_source"] != strings.Repeat("a", 64) {
		t.Fatalf("exact object/instance/component import failed: %+v", result)
	}
}

func TestExecutePlanCombinesBodiesFromMultiple3MFSources(t *testing.T) {
	first := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 1, Y: 1, Z: 1}, Vec3{}) })
	second := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 1, Y: 1, Z: 1}, Vec3{X: 0.5}) })
	firstObjectID, secondObjectID, instanceID := 2, 4, 0
	plan := EditPlan{
		Sources: []PlanSource{
			{Ref: "source_a", LibraryID: 337},
			{Ref: "source_b", LibraryID: 338},
		},
		Operations: []EditOperation{
			{Op: "import_body", Source: "source_a", ObjectID: &firstObjectID, InstanceID: &instanceID, Output: "first"},
			{Op: "import_body", Source: "source_b", ObjectID: &secondObjectID, InstanceID: &instanceID, Output: "second"},
			{Op: "boolean_union", Inputs: []string{"first", "second"}, Output: "combined"},
		},
		Result: "combined",
	}
	sources := map[string]SourceBody{
		"source_a": {LibraryID: 337, SHA256: strings.Repeat("a", 64), Instances: []ImportedBody{{ObjectID: 2, InstanceID: 0, Mesh: first}}},
		"source_b": {LibraryID: 338, SHA256: strings.Repeat("b", 64), Instances: []ImportedBody{{ObjectID: 4, InstanceID: 0, Mesh: second}}},
	}
	result, err := ExecutePlan(context.Background(), plan, sources, 32, 200_000, 300_000, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "completed" || result.VolumeMM3 == nil || math.Abs(*result.VolumeMM3-1.5) > 1e-9 ||
		result.SourceSHA256["source_a"] != strings.Repeat("a", 64) ||
		result.SourceSHA256["source_b"] != strings.Repeat("b", 64) {
		t.Fatalf("multi-source geometry was not combined and hashed: %+v", result)
	}
}

func TestLocalRotationAndGlobalTranslationComposeDeterministically(t *testing.T) {
	size, center := Vec3{X: 2, Y: 1, Z: 1}, Vec3{}
	axis, pivot := Vec3{Z: 1}, Vec3{}
	angle := 90.0
	translation := Vec3{X: 10}
	plan := EditPlan{
		Operations: []EditOperation{
			{Op: "create_box", Output: "box", SizeMM: &size, CenterMM: &center},
			{Op: "rotate", Input: "box", Output: "rotated", Axis: &axis, AngleDegrees: &angle, PivotMM: &pivot, CoordinateSpace: "global"},
			{Op: "translate", Input: "rotated", Output: "moved", TranslationMM: &translation, CoordinateSpace: "local"},
		},
		Result: "moved",
	}
	result, err := ExecutePlan(context.Background(), plan, nil, 32, 200_000, 300_000, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "completed" || result.Bounds == nil ||
		math.Abs(result.Bounds.Min.X+0.5) > 1e-9 || math.Abs(result.Bounds.Max.X-0.5) > 1e-9 ||
		math.Abs(result.Bounds.Min.Y-9) > 1e-9 || math.Abs(result.Bounds.Max.Y-11) > 1e-9 {
		t.Fatalf("local/global transformations were not composed: %+v", result)
	}
}

func TestRotationNormalizesVeryLargeFiniteAxis(t *testing.T) {
	size, center := Vec3{X: 1, Y: 1, Z: 1}, Vec3{}
	axis, pivot := Vec3{X: 1e200, Y: 2e200, Z: 3e200}, Vec3{}
	angle := 37.0
	plan := EditPlan{
		Operations: []EditOperation{
			{Op: "create_box", Output: "box", SizeMM: &size, CenterMM: &center},
			{Op: "rotate", Input: "box", Output: "rotated", Axis: &axis, AngleDegrees: &angle, PivotMM: &pivot},
		},
		Result: "rotated",
	}
	result, err := ExecutePlan(context.Background(), plan, nil, 32, 200_000, 300_000, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "completed" || result.VolumeMM3 == nil || math.Abs(*result.VolumeMM3-1) > 1e-9 {
		t.Fatalf("large finite rotation axis was not normalized correctly: %+v", result)
	}
}

func TestExecutePlanAllowsConfiguredMaximumOperationCount(t *testing.T) {
	size := Vec3{X: 1, Y: 1, Z: 1}
	operations := make([]EditOperation, MaxPlanOperations)
	for i := range operations {
		center := Vec3{X: float64(i * 2)}
		operations[i] = EditOperation{Op: "create_box", Output: fmt.Sprintf("box-%d", i), SizeMM: &size, CenterMM: &center}
	}
	plan := EditPlan{Operations: operations, Result: operations[len(operations)-1].Output}
	result, err := ExecutePlan(context.Background(), plan, nil, len(operations), 200_000, 300_000, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "completed" || len(result.Operations) != len(operations) {
		t.Fatalf("plan with %d operations was not accepted: %+v", len(operations), result)
	}
}
