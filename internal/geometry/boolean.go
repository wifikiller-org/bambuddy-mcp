package geometry

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/unixpickle/meshbool"
	model3d "github.com/unixpickle/model3d/model3d"
)

const (
	// MaxBooleanInputFaces bounds conversion work for a single Boolean input.
	MaxBooleanInputFaces = 100_000
	// MaxBooleanTotalInputFaces bounds conversion work across all Boolean inputs.
	MaxBooleanTotalInputFaces = 100_000
	// MaxBooleanTotalInputVertices bounds vertex conversion work across all inputs.
	MaxBooleanTotalInputVertices = 1_000_000
	// MaxBooleanInputBodies bounds allocations and bookkeeping for Boolean inputs.
	MaxBooleanInputBodies = 128
	// MaxBooleanOutputFaces bounds the resulting Boolean mesh.
	MaxBooleanOutputFaces = 200_000
)

type BooleanOperation string

const (
	BooleanUnion        BooleanOperation = "boolean_union"
	BooleanDifference   BooleanOperation = "boolean_difference"
	BooleanIntersection BooleanOperation = "boolean_intersection"
)

type BooleanRequirements struct {
	RequireSingleComponent bool     `json:"require_single_component,omitempty" jsonschema:"Require exactly one positive-volume solid component; cavity surface shells do not count as separate solids"`
	RequireClosedMesh      bool     `json:"require_closed_mesh,omitempty" jsonschema:"Require the result to be a closed mesh"`
	RequirePositiveVolume  bool     `json:"require_positive_volume,omitempty" jsonschema:"Require a known positive result volume"`
	MinimumVolumeMM3       *float64 `json:"minimum_volume_mm3,omitempty" jsonschema:"Require result volume at least this finite non-negative value in cubic millimetres"`
	MaximumVolumeMM3       *float64 `json:"maximum_volume_mm3,omitempty" jsonschema:"Require result volume at most this finite non-negative value in cubic millimetres"`
}

type BooleanReport struct {
	Operation   BooleanOperation `json:"operation"`
	FaceCount   int              `json:"face_count"`
	Components  int              `json:"components"`
	Closed      bool             `json:"closed"`
	VolumeMM3   *float64         `json:"volume_mm3"`
	GeometrySHA string           `json:"geometry_sha256"`
}

type OperationError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *OperationError) Error() string { return e.Code + ": " + e.Message }

func Boolean(ctx context.Context, operation BooleanOperation, inputs []Mesh, requirements BooleanRequirements) (Mesh, BooleanReport, error) {
	if err := ctx.Err(); err != nil {
		return Mesh{}, BooleanReport{}, err
	}
	minimumInputs := 2
	if operation == BooleanDifference {
		minimumInputs = 2
	}
	if len(inputs) < minimumInputs {
		return Mesh{}, BooleanReport{}, &OperationError{Code: "invalid_input_count", Message: "Boolean operation requires at least two input bodies"}
	}
	if len(inputs) > MaxBooleanInputBodies {
		return Mesh{}, BooleanReport{}, &OperationError{Code: "boolean_input_count_limit", Message: fmt.Sprintf("Boolean operation has %d input bodies; limit is %d", len(inputs), MaxBooleanInputBodies)}
	}
	var totalInputFaces, totalInputVertices int64
	for i, input := range inputs {
		faces, vertices := int64(len(input.Faces)), int64(len(input.Vertices))
		if faces > MaxBooleanInputFaces {
			return Mesh{}, BooleanReport{}, &OperationError{Code: "input_face_limit", Message: fmt.Sprintf("input %d has %d faces; per-input limit is %d", i, faces, MaxBooleanInputFaces)}
		}
		if totalInputFaces > MaxBooleanTotalInputFaces-faces ||
			totalInputVertices > MaxBooleanTotalInputVertices-vertices {
			return Mesh{}, BooleanReport{}, &OperationError{Code: "boolean_input_budget_exceeded", Message: "Boolean inputs exceed the cumulative face or vertex conversion budget"}
		}
		totalInputFaces += faces
		totalInputVertices += vertices
	}
	options := meshbool.DefaultOptions3D()
	options.MaxInputTriangles = MaxBooleanInputFaces
	options.MaxOutputTriangles = MaxBooleanOutputFaces
	options.MaxTotalFragments = MaxBooleanOutputFaces

	converted := make([]*model3d.Mesh, len(inputs))
	for i, input := range inputs {
		if err := ctx.Err(); err != nil {
			return Mesh{}, BooleanReport{}, err
		}
		backendMesh, err := validateBooleanInput(ctx, input)
		if err != nil {
			return Mesh{}, BooleanReport{}, &OperationError{Code: "invalid_input_mesh", Message: fmt.Sprintf("input %d: %v", i, err)}
		}
		converted[i] = backendMesh
	}

	var result *model3d.Mesh
	var err error
	switch operation {
	case BooleanUnion:
		result, err = meshbool.Union3D(options, converted...)
	case BooleanDifference:
		result, err = meshbool.Difference3D(options, converted[0], converted[1:]...)
	case BooleanIntersection:
		result, err = meshbool.Intersection3D(options, converted...)
	default:
		return Mesh{}, BooleanReport{}, &OperationError{Code: "unsupported_operation", Message: string(operation)}
	}
	if err != nil {
		var complexity *meshbool.ComplexityError
		var topology *meshbool.TopologyError
		switch {
		case errors.As(err, &complexity):
			return Mesh{}, BooleanReport{}, &OperationError{Code: "boolean_complexity_limit", Message: err.Error()}
		case errors.As(err, &topology):
			return Mesh{}, BooleanReport{}, &OperationError{Code: "boolean_topology_failure", Message: err.Error()}
		default:
			return Mesh{}, BooleanReport{}, &OperationError{Code: "boolean_backend_failure", Message: err.Error()}
		}
	}
	if result == nil || result.NumTriangles() == 0 {
		return Mesh{}, BooleanReport{}, &OperationError{Code: "empty_result", Message: "Boolean operation produced no triangles"}
	}
	mesh := fromModel3D(result)
	backendMesh := toModel3D(mesh)
	if backendMesh.NeedsRepair() || backendMesh.SelfIntersections() != 0 {
		return Mesh{}, BooleanReport{}, &OperationError{Code: "result_self_intersection_or_topology", Message: "Boolean backend output failed an independent topology or self-intersection check"}
	}
	inspection, err := inspect(ctx, mesh, true)
	if err != nil {
		return Mesh{}, BooleanReport{}, &OperationError{Code: "result_validation_failed", Message: err.Error()}
	}
	if len(mesh.Faces) > MaxBooleanOutputFaces {
		return Mesh{}, BooleanReport{}, &OperationError{Code: "output_face_limit", Message: "Boolean result exceeds the output face limit"}
	}
	if inspection.DegenerateFaceCount != 0 || !inspection.EdgeManifold || !inspection.ConsistentlyOriented {
		return Mesh{}, BooleanReport{}, &OperationError{Code: "result_topology_invalid", Message: "Boolean result contains degenerate faces or invalid edge topology"}
	}
	if err := checkRequirements(inspection, requirements); err != nil {
		return Mesh{}, BooleanReport{}, err
	}
	hash, err := Hash(mesh)
	if err != nil {
		return Mesh{}, BooleanReport{}, err
	}
	return mesh, BooleanReport{
		Operation:   operation,
		FaceCount:   len(mesh.Faces),
		Components:  inspection.PositiveVolumeShellCount,
		Closed:      inspection.Closed,
		VolumeMM3:   inspection.VolumeMM3,
		GeometrySHA: hash,
	}, nil
}

func validateBooleanInput(ctx context.Context, mesh Mesh) (*model3d.Mesh, error) {
	if err := mesh.Validate(); err != nil {
		return nil, err
	}
	inspection, err := inspect(ctx, mesh, true)
	if err != nil {
		return nil, err
	}
	if !inspection.Closed || !inspection.EdgeManifold || !inspection.ConsistentlyOriented ||
		inspection.DegenerateFaceCount != 0 || inspection.VolumeMM3 == nil ||
		*inspection.VolumeMM3 <= zeroVolumeMM3 || inspection.SignedVolumeMM3 <= zeroVolumeMM3 {
		return nil, errors.New("input must be closed, edge-manifold, consistently oriented, non-degenerate and have positive volume")
	}
	backendMesh := toModel3D(mesh)
	if backendMesh.NeedsRepair() || backendMesh.SelfIntersections() != 0 {
		return nil, errors.New("input requires repair or contains self-intersections")
	}
	return backendMesh, nil
}

func checkRequirements(inspection Inspection, requirements BooleanRequirements) error {
	if requirements.RequireSingleComponent && inspection.PositiveVolumeShellCount != 1 {
		return &OperationError{Code: "component_requirement_failed", Message: fmt.Sprintf("expected one solid component, found %d", inspection.PositiveVolumeShellCount)}
	}
	if requirements.RequireClosedMesh && !inspection.Closed {
		return &OperationError{Code: "closed_mesh_requirement_failed", Message: "result is not closed"}
	}
	if requirements.RequirePositiveVolume && (inspection.VolumeMM3 == nil || *inspection.VolumeMM3 <= zeroVolumeMM3) {
		return &OperationError{Code: "positive_volume_requirement_failed", Message: "result does not have a known positive volume"}
	}
	if requirements.MinimumVolumeMM3 != nil {
		if !finite(*requirements.MinimumVolumeMM3) || *requirements.MinimumVolumeMM3 < 0 {
			return &OperationError{Code: "invalid_volume_requirement", Message: "minimum volume must be finite and non-negative"}
		}
		if inspection.VolumeMM3 == nil || *inspection.VolumeMM3 < *requirements.MinimumVolumeMM3 {
			return &OperationError{Code: "minimum_volume_requirement_failed", Message: "result volume is unknown or below the requested minimum"}
		}
	}
	if requirements.MaximumVolumeMM3 != nil {
		if !finite(*requirements.MaximumVolumeMM3) || *requirements.MaximumVolumeMM3 < 0 {
			return &OperationError{Code: "invalid_volume_requirement", Message: "maximum volume must be finite and non-negative"}
		}
		if inspection.VolumeMM3 == nil || *inspection.VolumeMM3 > *requirements.MaximumVolumeMM3 {
			return &OperationError{Code: "maximum_volume_requirement_failed", Message: "result volume is unknown or above the requested maximum"}
		}
	}
	if requirements.MinimumVolumeMM3 != nil && requirements.MaximumVolumeMM3 != nil &&
		*requirements.MinimumVolumeMM3 > *requirements.MaximumVolumeMM3 {
		return &OperationError{Code: "invalid_volume_requirement", Message: "minimum volume exceeds maximum volume"}
	}
	return nil
}

func toModel3D(mesh Mesh) *model3d.Mesh {
	out := model3d.NewMesh()
	for _, face := range mesh.Faces {
		a, b, c := mesh.Vertices[face[0]], mesh.Vertices[face[1]], mesh.Vertices[face[2]]
		out.Add(&model3d.Triangle{
			{X: a.X, Y: a.Y, Z: a.Z},
			{X: b.X, Y: b.Y, Z: b.Z},
			{X: c.X, Y: c.Y, Z: c.Z},
		})
	}
	return out
}

func fromModel3D(mesh *model3d.Mesh) Mesh {
	out := Mesh{Vertices: make([]Vec3, 0, mesh.NumTriangles()), Faces: make([]Face, 0, mesh.NumTriangles())}
	indices := make(map[[3]uint64]uint32, mesh.NumTriangles()*2)
	pointIndex := func(point model3d.Coord3D) uint32 {
		key := [3]uint64{math.Float64bits(point.X), math.Float64bits(point.Y), math.Float64bits(point.Z)}
		for i := range key {
			if key[i] == 1<<63 {
				key[i] = 0
			}
		}
		if index, ok := indices[key]; ok {
			return index
		}
		index := uint32(len(out.Vertices))
		indices[key] = index
		out.Vertices = append(out.Vertices, Vec3{X: point.X, Y: point.Y, Z: point.Z})
		return index
	}
	mesh.Iterate(func(triangle *model3d.Triangle) {
		out.Faces = append(out.Faces, Face{
			pointIndex(triangle[0]),
			pointIndex(triangle[1]),
			pointIndex(triangle[2]),
		})
	})
	return out
}
