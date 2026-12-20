package geometry

import (
	"context"
	"errors"
	"math"
	"testing"
)

func TestBooleanOverlappingBoxesHaveAnalyticVolumes(t *testing.T) {
	first := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 10, Y: 10, Z: 10}, Vec3{}) })
	second := mustMesh(t, func() (Mesh, error) {
		return Box(Vec3{X: 10, Y: 10, Z: 10}, Vec3{X: 5})
	})
	for _, test := range []struct {
		name string
		op   BooleanOperation
		want float64
	}{
		{name: "union", op: BooleanUnion, want: 1500},
		{name: "intersection", op: BooleanIntersection, want: 500},
		{name: "difference", op: BooleanDifference, want: 500},
	} {
		t.Run(test.name, func(t *testing.T) {
			inputs := []Mesh{first, second}
			if test.op == BooleanDifference {
				inputs = []Mesh{first, second}
			}
			result, report, err := Boolean(context.Background(), test.op, inputs, BooleanRequirements{
				RequireClosedMesh:     true,
				RequirePositiveVolume: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			inspection, err := Inspect(context.Background(), result)
			if err != nil {
				t.Fatal(err)
			}
			if inspection.VolumeMM3 == nil || math.Abs(*inspection.VolumeMM3-test.want) > 1e-8 {
				t.Fatalf("volume = %v, want %g", inspection.VolumeMM3, test.want)
			}
			if report.FaceCount != len(result.Faces) || report.GeometrySHA == "" || !report.Closed {
				t.Fatalf("incomplete Boolean report: %+v", report)
			}
		})
	}
}

func TestBooleanUnionKeepsDisjointComponents(t *testing.T) {
	first := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 2, Y: 2, Z: 2}, Vec3{}) })
	second := mustMesh(t, func() (Mesh, error) {
		return Box(Vec3{X: 2, Y: 2, Z: 2}, Vec3{X: 4})
	})
	_, report, err := Boolean(context.Background(), BooleanUnion, []Mesh{first, second}, BooleanRequirements{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Components != 2 || report.VolumeMM3 == nil || math.Abs(*report.VolumeMM3-16) > 1e-9 {
		t.Fatalf("disconnected union report = %+v", report)
	}
	if _, _, err := Boolean(context.Background(), BooleanUnion, []Mesh{first, second}, BooleanRequirements{RequireSingleComponent: true}); err == nil {
		t.Fatal("single-component requirement accepted a disconnected union")
	}
	if _, _, err := Boolean(context.Background(), BooleanIntersection, []Mesh{first, second}, BooleanRequirements{}); err == nil {
		t.Fatal("empty intersection was not reported")
	}
}

func TestBooleanIdenticalAndContainedBodies(t *testing.T) {
	outer := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 10, Y: 10, Z: 10}, Vec3{}) })
	identical := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 10, Y: 10, Z: 10}, Vec3{}) })
	for _, operation := range []BooleanOperation{BooleanUnion, BooleanIntersection} {
		result, _, err := Boolean(context.Background(), operation, []Mesh{outer, identical}, BooleanRequirements{RequireSingleComponent: true})
		if err != nil {
			t.Fatalf("%s of identical bodies: %v", operation, err)
		}
		report, err := Inspect(context.Background(), result)
		if err != nil || report.VolumeMM3 == nil || math.Abs(*report.VolumeMM3-1000) > 1e-8 {
			t.Fatalf("%s of identical bodies produced volume %v (err %v)", operation, report.VolumeMM3, err)
		}
	}
	if _, _, err := Boolean(context.Background(), BooleanDifference, []Mesh{outer, identical}, BooleanRequirements{}); err == nil {
		t.Fatal("difference of identical bodies did not report an empty result")
	}

	inner := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 2, Y: 2, Z: 2}, Vec3{X: 4, Y: 4, Z: 4}) })
	intersection, _, err := Boolean(context.Background(), BooleanIntersection, []Mesh{outer, inner}, BooleanRequirements{})
	if err != nil {
		t.Fatal(err)
	}
	_, differenceReport, err := Boolean(context.Background(), BooleanDifference, []Mesh{outer, inner}, BooleanRequirements{})
	if err != nil {
		t.Fatal(err)
	}
	intersectionInfo, err := Inspect(context.Background(), intersection)
	if err != nil || intersectionInfo.VolumeMM3 == nil || math.Abs(*intersectionInfo.VolumeMM3-8) > 1e-8 {
		t.Fatalf("contained intersection volume = %v (err %v), want 8", intersectionInfo.VolumeMM3, err)
	}
	if differenceReport.VolumeMM3 == nil || math.Abs(*differenceReport.VolumeMM3-992) > 1e-8 {
		t.Fatalf("contained difference volume = %v, want 992", differenceReport.VolumeMM3)
	}
}

func TestBooleanFaceTouchingBodiesRemainDisconnected(t *testing.T) {
	first := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 2, Y: 2, Z: 2}, Vec3{}) })
	touching := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 2, Y: 2, Z: 2}, Vec3{X: 2}) })
	_, report, err := Boolean(context.Background(), BooleanUnion, []Mesh{first, touching}, BooleanRequirements{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Components != 1 || report.VolumeMM3 == nil || math.Abs(*report.VolumeMM3-16) > 1e-8 {
		t.Fatalf("face-touching union produced unexpected topology: %+v", report)
	}
	if _, _, err := Boolean(context.Background(), BooleanIntersection, []Mesh{first, touching}, BooleanRequirements{}); err == nil {
		t.Fatal("face-touching intersection should have no solid volume")
	}
}

func TestBooleanRejectsOpenMesh(t *testing.T) {
	open := Mesh{Vertices: []Vec3{{}, {X: 1}, {Y: 1}}, Faces: []Face{{0, 1, 2}}}
	solid := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 1, Y: 1, Z: 1}, Vec3{}) })
	_, _, err := Boolean(context.Background(), BooleanUnion, []Mesh{open, solid}, BooleanRequirements{})
	if err == nil {
		t.Fatal("open input mesh was accepted")
	}
}

func TestBooleanPreflightsInputCountAndCumulativeFaceBudget(t *testing.T) {
	if _, _, err := Boolean(
		context.Background(),
		BooleanUnion,
		make([]Mesh, MaxBooleanInputBodies+1),
		BooleanRequirements{},
	); err == nil {
		t.Fatal("Boolean input-count limit was not enforced before mesh validation")
	}

	faces := make([]Face, MaxBooleanTotalInputFaces/2+1)
	inputs := []Mesh{
		{Faces: faces},
		{Faces: faces},
	}
	_, _, err := Boolean(context.Background(), BooleanUnion, inputs, BooleanRequirements{})
	var operationError *OperationError
	if !errors.As(err, &operationError) || operationError.Code != "boolean_input_budget_exceeded" {
		t.Fatalf("cumulative face budget error = %v, want boolean_input_budget_exceeded", err)
	}
}

func TestExtrusionWithHoleHasExpectedVolume(t *testing.T) {
	mesh, err := ExtrudePolygonWithHoles(
		[]Vec2{{0, 0}, {10, 0}, {10, 10}, {0, 10}},
		[][]Vec2{{{3, 3}, {3, 7}, {7, 7}, {7, 3}}},
		2,
		Vec3{},
	)
	if err != nil {
		t.Fatal(err)
	}
	inspection, err := Inspect(context.Background(), mesh)
	if err != nil {
		t.Fatal(err)
	}
	if inspection.VolumeMM3 == nil || math.Abs(*inspection.VolumeMM3-168) > 1e-8 ||
		!inspection.Closed || !inspection.EdgeManifold || inspection.SurfaceComponents != 1 {
		t.Fatalf("unexpected extrusion-with-hole result: %+v", inspection)
	}
}

func TestExtrusionWithSquareHoleInsideDiamond(t *testing.T) {
	mesh, err := ExtrudePolygonWithHoles(
		[]Vec2{{X: -10}, {Y: -10}, {X: 10}, {Y: 10}},
		[][]Vec2{{{X: -1, Y: -1}, {X: 1, Y: -1}, {X: 1, Y: 1}, {X: -1, Y: 1}}},
		1,
		Vec3{},
	)
	if err != nil {
		t.Fatal(err)
	}
	inspection, err := Inspect(context.Background(), mesh)
	if err != nil {
		t.Fatal(err)
	}
	if inspection.VolumeMM3 == nil || math.Abs(*inspection.VolumeMM3-196) > 1e-8 {
		t.Fatalf("diamond extrusion with square hole volume = %v, want 196", inspection.VolumeMM3)
	}
}

func TestHashIgnoresVertexAndFaceStorageOrder(t *testing.T) {
	first := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 2, Y: 3, Z: 4}, Vec3{}) })
	second := Mesh{Vertices: make([]Vec3, len(first.Vertices)), Faces: make([]Face, len(first.Faces))}
	for i := range first.Vertices {
		second.Vertices[len(second.Vertices)-1-i] = first.Vertices[i]
	}
	for i, face := range first.Faces {
		second.Faces[len(second.Faces)-1-i] = Face{
			uint32(len(first.Vertices) - 1 - int(face[0])),
			uint32(len(first.Vertices) - 1 - int(face[1])),
			uint32(len(first.Vertices) - 1 - int(face[2])),
		}
	}
	a, err := Hash(first)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Hash(second)
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Fatalf("canonical hashes differ: %s != %s", a, b)
	}
}

func TestTransformMatrixRejectsSingularAndNonFinite(t *testing.T) {
	mesh := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 1, Y: 1, Z: 1}, Vec3{}) })
	for _, matrix := range [][12]float64{
		{0, 0, 0, 0, 0, 0, 0, 0, 0},
		{math.NaN(), 0, 0, 0, 1, 0, 0, 0, 1},
	} {
		if _, err := Transform(mesh, matrix); err == nil {
			t.Fatalf("invalid transform was accepted: %v", matrix)
		}
	}
}

func TestComponentExtractionRetainsSeparateBodies(t *testing.T) {
	first := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 1, Y: 1, Z: 1}, Vec3{}) })
	second := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 1, Y: 1, Z: 1}, Vec3{X: 3}) })
	offset := uint32(len(first.Vertices))
	first.Vertices = append(first.Vertices, second.Vertices...)
	for _, face := range second.Faces {
		first.Faces = append(first.Faces, Face{face[0] + offset, face[1] + offset, face[2] + offset})
	}
	components, err := Components(first)
	if err != nil {
		t.Fatal(err)
	}
	if len(components) != 2 || len(components[0].Faces) != 12 || len(components[1].Faces) != 12 {
		t.Fatalf("unexpected component extraction: %d", len(components))
	}
}
