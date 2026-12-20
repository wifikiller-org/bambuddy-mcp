package geometry

import (
	"context"
	"math"
	"testing"
)

func TestPrimitiveMeshesAreClosedAndHaveExpectedMeasures(t *testing.T) {
	tests := []struct {
		name              string
		mesh              Mesh
		wantVolume        float64
		relativeTolerance float64
	}{
		{
			name:       "box",
			mesh:       mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 2, Y: 3, Z: 4}, Vec3{}) }),
			wantVolume: 24,
		},
		{
			name:       "cylinder",
			mesh:       mustMesh(t, func() (Mesh, error) { return Cylinder(2, 5, 64, Vec3{}) }),
			wantVolume: 64 * 2 * math.Sin(2*math.Pi/64) * 5,
		},
		{
			name:       "cone",
			mesh:       mustMesh(t, func() (Mesh, error) { return Cone(2, 5, 64, Vec3{}) }),
			wantVolume: (64 * 2 * math.Sin(2*math.Pi/64) * 5) / 3,
		},
		{
			name:       "cone with zero bottom radius",
			mesh:       mustMesh(t, func() (Mesh, error) { return ConeFrustum(0, 2, 5, 64, Vec3{}) }),
			wantVolume: (64 * 2 * math.Sin(2*math.Pi/64) * 5) / 3,
		},
		{
			name:       "frustum with apex",
			mesh:       mustMesh(t, func() (Mesh, error) { return ConeFrustum(2, 0, 5, 64, Vec3{}) }),
			wantVolume: (64 * 2 * math.Sin(2*math.Pi/64) * 5) / 3,
		},
		{
			name:       "wedge",
			mesh:       mustMesh(t, func() (Mesh, error) { return Wedge(Vec3{X: 2, Y: 3, Z: 4}, Vec3{}) }),
			wantVolume: 12,
		},
		{
			name:              "sphere",
			mesh:              mustMesh(t, func() (Mesh, error) { return Sphere(2, 64, 32, Vec3{}) }),
			wantVolume:        4 * math.Pi * math.Pow(2, 3) / 3,
			relativeTolerance: 0.01,
		},
		{
			name: "concave polygon extrusion",
			mesh: mustMesh(t, func() (Mesh, error) {
				return ExtrudePolygon([]Vec2{{0, 0}, {4, 0}, {4, 1}, {1, 1}, {1, 4}, {0, 4}}, 2, Vec3{})
			}),
			wantVolume: 14,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			inspection, err := Inspect(context.Background(), test.mesh)
			if err != nil {
				t.Fatal(err)
			}
			if !inspection.Closed || !inspection.EdgeManifold || !inspection.ConsistentlyOriented ||
				inspection.BoundaryEdgeCount != 0 || inspection.NonManifoldEdgeCount != 0 {
				t.Fatalf("primitive is not a closed oriented manifold mesh: %+v", inspection)
			}
			if inspection.EulerCharacteristic != 2 {
				t.Fatalf("Euler characteristic = %d, want 2", inspection.EulerCharacteristic)
			}
			tolerance := test.relativeTolerance
			if tolerance == 0 {
				tolerance = 0.002
			}
			if inspection.VolumeMM3 == nil || math.Abs(*inspection.VolumeMM3-test.wantVolume) > math.Max(1e-9, test.wantVolume*tolerance) {
				if inspection.VolumeMM3 == nil {
					t.Fatalf("volume is unavailable (%s), want %.9g", inspection.VolumeStatus, test.wantVolume)
				}
				t.Fatalf("volume = %.9g, want %.9g", *inspection.VolumeMM3, test.wantVolume)
			}
			if test.name == "box" && (inspection.CentroidMM == nil ||
				math.Abs(inspection.CentroidMM.X-1) > 1e-12 ||
				math.Abs(inspection.CentroidMM.Y-1.5) > 1e-12 ||
				math.Abs(inspection.CentroidMM.Z-2) > 1e-12) {
				t.Fatalf("box centroid is incorrect: %+v", inspection.CentroidMM)
			}
		})
	}
}

func TestOnSegmentRequiresCollinearity(t *testing.T) {
	a, b := Vec2{X: 0, Y: 0}, Vec2{X: 10, Y: 10}
	if onSegment(a, b, Vec2{X: 1, Y: 2}) {
		t.Fatal("point inside the segment bounds but off its line was accepted")
	}
	if !onSegment(a, b, Vec2{X: 5, Y: 5}) {
		t.Fatal("collinear point on the segment was rejected")
	}
}

func TestPrimitiveConstructorsRejectInvalidDimensionsAndContours(t *testing.T) {
	tests := []struct {
		name string
		make func() (Mesh, error)
	}{
		{name: "negative box dimension", make: func() (Mesh, error) { return Box(Vec3{X: -1, Y: 1, Z: 1}, Vec3{}) }},
		{name: "non-finite cylinder radius", make: func() (Mesh, error) { return Cylinder(math.NaN(), 1, 16, Vec3{}) }},
		{name: "negative cone height", make: func() (Mesh, error) { return Cone(1, -1, 16, Vec3{}) }},
		{name: "under-tessellated sphere", make: func() (Mesh, error) { return Sphere(1, 2, 2, Vec3{}) }},
		{name: "zero wedge width", make: func() (Mesh, error) { return Wedge(Vec3{Y: 1, Z: 1}, Vec3{}) }},
		{name: "degenerate extrusion", make: func() (Mesh, error) {
			return ExtrudePolygon([]Vec2{{0, 0}, {1, 0}, {1, 1}}, 0, Vec3{})
		}},
		{name: "outside extrusion hole", make: func() (Mesh, error) {
			return ExtrudePolygonWithHoles(
				[]Vec2{{0, 0}, {4, 0}, {4, 4}, {0, 4}},
				[][]Vec2{{{5, 5}, {6, 5}, {6, 6}, {5, 6}}},
				1,
				Vec3{},
			)
		}},
		{name: "excessive extrusion holes", make: func() (Mesh, error) {
			holes := make([][]Vec2, MaxPolygonHoles+1)
			for i := range holes {
				x := float64(i * 2)
				holes[i] = []Vec2{{x, 0}, {x + 1, 0}, {x, 1}}
			}
			return ExtrudePolygonWithHoles([]Vec2{{0, 0}, {4, 0}, {4, 4}, {0, 4}}, holes, 1, Vec3{})
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := test.make(); err == nil {
				t.Fatal("invalid primitive parameters were accepted")
			}
		})
	}
}

func TestInspectReportsOpenAndDisconnectedMeshes(t *testing.T) {
	open := Mesh{
		Vertices: []Vec3{{}, {X: 1}, {Y: 1}},
		Faces:    []Face{{0, 1, 2}},
	}
	inspection, err := Inspect(context.Background(), open)
	if err != nil {
		t.Fatal(err)
	}
	if inspection.Closed || inspection.BoundaryEdgeCount != 3 || inspection.VolumeMM3 != nil ||
		inspection.VolumeStatus != "unknown_open_mesh" || inspection.CentroidMethod != "triangle_surface_area_weighted" {
		t.Fatalf("unexpected open mesh report: %+v", inspection)
	}
	if inspection.CentroidMM == nil || math.Abs(inspection.CentroidMM.X-1.0/3) > 1e-12 ||
		math.Abs(inspection.CentroidMM.Y-1.0/3) > 1e-12 {
		t.Fatalf("open-mesh surface centroid is incorrect: %+v", inspection.CentroidMM)
	}

	first := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 1, Y: 1, Z: 1}, Vec3{}) })
	second := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 1, Y: 1, Z: 1}, Vec3{X: 3}) })
	offset := uint32(len(first.Vertices))
	first.Vertices = append(first.Vertices, second.Vertices...)
	for _, face := range second.Faces {
		first.Faces = append(first.Faces, Face{face[0] + offset, face[1] + offset, face[2] + offset})
	}
	inspection, err = Inspect(context.Background(), first)
	if err != nil {
		t.Fatal(err)
	}
	if inspection.SurfaceComponents != 2 || inspection.VolumeMM3 == nil || math.Abs(*inspection.VolumeMM3-2) > 1e-12 {
		t.Fatalf("unexpected disconnected mesh report: %+v", inspection)
	}
	if inspection.EulerCharacteristic != 4 || inspection.CentroidMM == nil || math.Abs(inspection.CentroidMM.X-2) > 1e-12 {
		t.Fatalf("unexpected disconnected mesh topology or centroid: %+v", inspection)
	}
}

func TestInspectDistantDisconnectedShellsUsesLocalReferences(t *testing.T) {
	first := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 2, Y: 3, Z: 4}, Vec3{}) })
	second := mustMesh(t, func() (Mesh, error) {
		return Box(Vec3{X: 2, Y: 3, Z: 4}, Vec3{X: 1e9, Y: 1e9, Z: 1e9})
	})
	offset := uint32(len(first.Vertices))
	first.Vertices = append(first.Vertices, second.Vertices...)
	for _, face := range second.Faces {
		first.Faces = append(first.Faces, Face{face[0] + offset, face[1] + offset, face[2] + offset})
	}
	inspection, err := Inspect(context.Background(), first)
	if err != nil {
		t.Fatal(err)
	}
	if inspection.SurfaceComponents != 2 || inspection.VolumeMM3 == nil ||
		math.Abs(*inspection.VolumeMM3-48) > 1e-9 ||
		inspection.SignedVolumeMM3 <= 0 {
		t.Fatalf("distant disconnected shells produced incorrect mass properties: %+v", inspection)
	}
}

func TestInspectWithholdsVolumeForMixedShellOrientation(t *testing.T) {
	mesh := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 2, Y: 2, Z: 2}, Vec3{}) })
	reversed := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 1, Y: 1, Z: 1}, Vec3{X: 4}) })
	offset := uint32(len(mesh.Vertices))
	mesh.Vertices = append(mesh.Vertices, reversed.Vertices...)
	for _, face := range reversed.Faces {
		mesh.Faces = append(mesh.Faces, Face{face[0] + offset, face[2] + offset, face[1] + offset})
	}
	inspection, err := Inspect(context.Background(), mesh)
	if err != nil {
		t.Fatal(err)
	}
	if !inspection.Closed || !inspection.EdgeManifold || !inspection.ConsistentlyOriented ||
		inspection.VolumeMM3 != nil || inspection.VolumeStatus != "unknown_mixed_component_orientation" {
		t.Fatalf("mixed shell signs were not withheld: %+v", inspection)
	}
}

func TestCavityCrossings(t *testing.T) {
	box := mustMesh(t, func() (Mesh, error) { return Box(Vec3{10, 10, 10}, Vec3{}) })
	for _, origin := range []Vec3{{4, 4, 4.00054}, {4, 4, 4}} {
		cavity := mustMesh(t, func() (Mesh, error) { return Box(Vec3{1, 1, 1}, origin) })
		report, err := inspect(context.Background(), withCavity(box, cavity), true)
		if err != nil || report.VolumeMM3 == nil || math.Abs(*report.VolumeMM3-999) > 1e-9 {
			t.Fatalf("cavity at %v: %+v, %v", origin, report, err)
		}
	}
	// Four triangles share the exit vertex on the +X face.
	box.Vertices = append(box.Vertices, Vec3{10, 5, 5})
	box.Faces = append(box.Faces[:6:6], box.Faces[8:]...)
	box.Faces = append(box.Faces, Face{1, 2, 8}, Face{2, 6, 8}, Face{6, 5, 8}, Face{5, 1, 8})
	index, err := buildShellIndex(context.Background(), box.Vertices, box.Faces)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []float64{-1, 4} {
		inside, err := index.contains(context.Background(), box.Vertices, Vec3{x, 5, 5})
		if err != nil || inside != (x == 4) {
			t.Fatalf("x=%g: inside=%v, err=%v", x, inside, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := index.contains(ctx, box.Vertices, Vec3{4, 5, 5}); err != context.Canceled {
		t.Fatalf("canceled containment: %v", err)
	}
}

func TestCavityOrientationFollowsImmediateParent(t *testing.T) {
	ctx := context.Background()
	cube := func(size float64) Mesh {
		d := (10 - size) / 2
		return mustMesh(t, func() (Mesh, error) {
			return Box(Vec3{size, size, size}, Vec3{d, d, d})
		})
	}
	invalid := withCavity(withCavity(cube(10), cube(4)), cube(2))
	report, err := inspect(ctx, invalid, true)
	if err != nil || report.VolumeMM3 != nil || report.VolumeStatus != "unknown_mixed_component_orientation" {
		t.Fatalf("nested inward shells: %+v, %v", report, err)
	}
	if _, err := validateBooleanInput(ctx, invalid); err == nil {
		t.Fatal("accepted nested inward shells as Boolean input")
	}

	island := withCavity(cube(10), withCavity(cube(4), cube(2)))
	report, err = inspect(ctx, island, true)
	if err != nil || report.VolumeMM3 == nil || math.Abs(*report.VolumeMM3-944) > 1e-9 {
		t.Fatalf("solid island inside cavity: %+v, %v", report, err)
	}
}

func TestBooleanValidationChecksSameWoundNestedShells(t *testing.T) {
	outer := mustMesh(t, func() (Mesh, error) {
		return Box(Vec3{10, 10, 10}, Vec3{})
	})
	inner := mustMesh(t, func() (Mesh, error) {
		return Box(Vec3{2, 2, 2}, Vec3{4, 4, 4})
	})
	mesh := appendShell(outer, inner, false)

	report, err := Inspect(context.Background(), mesh)
	if err != nil || report.VolumeMM3 == nil || math.Abs(*report.VolumeMM3-1008) > 1e-9 {
		t.Fatalf("ordinary inspection semantics changed: %+v, %v", report, err)
	}
	report, err = inspect(context.Background(), mesh, true)
	if err != nil || report.VolumeMM3 != nil || report.VolumeStatus != "unknown_mixed_component_orientation" {
		t.Fatalf("Boolean-mode validation accepted nested same-wound shells: %+v, %v", report, err)
	}
	if _, err := validateBooleanInput(context.Background(), mesh); err == nil {
		t.Fatal("Boolean input validation accepted nested same-wound shells")
	}
}

func TestInspectLargeCavity(t *testing.T) {
	outer := mustMesh(t, func() (Mesh, error) { return Sphere(10, 250, 101, Vec3{}) })
	inner := mustMesh(t, func() (Mesh, error) { return Sphere(5, 250, 101, Vec3{}) })
	report, err := inspect(context.Background(), withCavity(outer, inner), true)
	want := 4 * math.Pi * (1000 - 125) / 3
	if err != nil || report.VolumeMM3 == nil || math.Abs(*report.VolumeMM3-want) > 0.001*want {
		t.Fatalf("100,000-face cavity: %+v, %v", report, err)
	}
}

func withCavity(mesh, reversed Mesh) Mesh {
	return appendShell(mesh, reversed, true)
}

func appendShell(mesh, shell Mesh, reverse bool) Mesh {
	offset := uint32(len(mesh.Vertices))
	mesh.Vertices = append(mesh.Vertices, shell.Vertices...)
	for _, face := range shell.Faces {
		if reverse {
			face[1], face[2] = face[2], face[1]
		}
		mesh.Faces = append(mesh.Faces, Face{face[0] + offset, face[1] + offset, face[2] + offset})
	}
	return mesh
}

func TestHashSeparatesVertexAndFaceSections(t *testing.T) {
	pair := func(a, b uint32) float64 {
		return math.Float64frombits(uint64(a) | uint64(b)<<32)
	}
	vertices := []Vec3{{X: -4}, {X: -3}, {X: -2, Y: 1}, {X: -1, Z: 1}}
	oneFace := Mesh{
		Vertices: append(append([]Vec3(nil), vertices...), Vec3{X: pair(0, 1), Y: pair(2, 0), Z: pair(2, 3)}),
		Faces:    []Face{{1, 2, 3}},
	}
	threeFaces := Mesh{
		Vertices: vertices,
		Faces:    []Face{{0, 1, 2}, {0, 2, 3}, {1, 2, 3}},
	}
	for _, mesh := range []Mesh{oneFace, threeFaces} {
		if err := mesh.Validate(); err != nil {
			t.Fatalf("collision fixture is invalid: %v", err)
		}
	}
	first, err := Hash(oneFace)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Hash(threeFaces)
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("meshes with different geometry streams have the same hash")
	}
}

func TestInspectAllowMixedRejectsDisjointShellEvenWhenEnabled(t *testing.T) {
	mesh := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 2, Y: 2, Z: 2}, Vec3{}) })
	reversed := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 1, Y: 1, Z: 1}, Vec3{X: 4}) })
	inspection, err := inspect(context.Background(), withCavity(mesh, reversed), true)
	if err != nil {
		t.Fatal(err)
	}
	if inspection.VolumeMM3 != nil || inspection.VolumeStatus != "unknown_mixed_component_orientation" {
		t.Fatalf("disjoint reversed shell was accepted: %+v", inspection)
	}
}

func TestInspectAllowMixedRejectsDisjointCubeInsideLPrismBounds(t *testing.T) {
	outer := mustMesh(t, func() (Mesh, error) {
		return ExtrudePolygon(
			[]Vec2{{0, 0}, {4, 0}, {4, 1}, {1, 1}, {1, 4}, {0, 4}},
			4,
			Vec3{},
		)
	})
	reversed := mustMesh(t, func() (Mesh, error) {
		return Box(Vec3{X: 1, Y: 1, Z: 1}, Vec3{X: 2, Y: 2, Z: 1})
	})
	for i := range reversed.Faces {
		reversed.Faces[i][1], reversed.Faces[i][2] = reversed.Faces[i][2], reversed.Faces[i][1]
	}
	offset := uint32(len(outer.Vertices))
	outer.Vertices = append(outer.Vertices, reversed.Vertices...)
	for _, face := range reversed.Faces {
		outer.Faces = append(outer.Faces, Face{face[0] + offset, face[1] + offset, face[2] + offset})
	}
	inspection, err := inspect(context.Background(), outer, true)
	if err != nil {
		t.Fatal(err)
	}
	if inspection.VolumeMM3 != nil || inspection.VolumeStatus != "unknown_mixed_component_orientation" {
		t.Fatalf("disjoint reversed shell inside L-prism bounds was accepted: %+v", inspection)
	}
}

func TestTransformReflectionPreservesOutwardWinding(t *testing.T) {
	mesh := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 2, Y: 3, Z: 4}, Vec3{}) })
	reflected, err := Transform(mesh, [12]float64{-1, 0, 0, 0, 1, 0, 0, 0, 1, 10, 0, 0})
	if err != nil {
		t.Fatal(err)
	}
	inspection, err := Inspect(context.Background(), reflected)
	if err != nil {
		t.Fatal(err)
	}
	if inspection.VolumeMM3 == nil || *inspection.VolumeMM3 != 24 || inspection.Bounds.Min.X != 8 || inspection.Bounds.Max.X != 10 {
		t.Fatalf("reflection was not handled correctly: %+v", inspection)
	}
	translated, err := Transform(mesh, [12]float64{1, 0, 0, 0, 1, 0, 0, 0, 1, 1e9, -1e9, 1e9})
	if err != nil {
		t.Fatal(err)
	}
	inspection, err = Inspect(context.Background(), translated)
	if err != nil {
		t.Fatal(err)
	}
	if inspection.VolumeMM3 == nil || math.Abs(*inspection.VolumeMM3-24) > 1e-8 ||
		math.Abs(inspection.CentroidMM.X-(1e9+1)) > 1e-6 {
		t.Fatalf("translation affected mass properties: %+v", inspection)
	}
}

func TestPolygonExtrusionRejectsSelfIntersection(t *testing.T) {
	_, err := ExtrudePolygon([]Vec2{{0, 0}, {2, 2}, {0, 2}, {2, 0}}, 1, Vec3{})
	if err == nil {
		t.Fatal("self-intersecting polygon was accepted")
	}
}

func TestPolygonExtrusionAtLargeTranslation(t *testing.T) {
	mesh, err := ExtrudePolygon([]Vec2{
		{X: 1e9, Y: 1e9},
		{X: 1e9 + 2, Y: 1e9},
		{X: 1e9 + 2, Y: 1e9 + 2},
		{X: 1e9, Y: 1e9 + 2},
	}, 2, Vec3{})
	if err != nil {
		t.Fatalf("translated 2x2 polygon was rejected: %v", err)
	}
	inspection, err := Inspect(context.Background(), mesh)
	if err != nil {
		t.Fatal(err)
	}
	if inspection.VolumeMM3 == nil || math.Abs(*inspection.VolumeMM3-8) > 1e-9 {
		t.Fatalf("translated polygon extrusion volume = %+v, want 8", inspection.VolumeMM3)
	}
}

func TestInspectReportsNonManifoldEdgesAndInvalidMesh(t *testing.T) {
	mesh := Mesh{
		Vertices: []Vec3{{}, {X: 1}, {Y: 1}, {Z: 1}, {X: 1, Z: 1}},
		Faces:    []Face{{0, 1, 2}, {1, 0, 3}, {0, 1, 4}},
	}
	inspection, err := Inspect(context.Background(), mesh)
	if err != nil {
		t.Fatal(err)
	}
	if inspection.EdgeManifold || inspection.NonManifoldEdgeCount != 1 || inspection.Closed {
		t.Fatalf("non-manifold edge was not reported: %+v", inspection)
	}
	mesh.Faces[0][2] = 100
	if _, err := Inspect(context.Background(), mesh); err == nil {
		t.Fatal("out-of-range face index was accepted")
	}
}

func TestInspectHonorsCancellation(t *testing.T) {
	mesh := mustMesh(t, func() (Mesh, error) { return Box(Vec3{X: 1, Y: 1, Z: 1}, Vec3{}) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Inspect(ctx, mesh); err == nil {
		t.Fatal("cancelled geometry inspection succeeded")
	}
}

func mustMesh(t *testing.T, construct func() (Mesh, error)) Mesh {
	t.Helper()
	mesh, err := construct()
	if err != nil {
		t.Fatal(err)
	}
	return mesh
}
