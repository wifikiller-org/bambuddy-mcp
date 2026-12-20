package geometry

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

const (
	EngineVersion = "0.32.0"
	// MaxPlanOperations is the hard ceiling shared by direct plan execution and configured requests.
	MaxPlanOperations = 64
)

type PlanSource struct {
	Ref       string `json:"ref" jsonschema:"Unique plan-local reference used by import_body"`
	LibraryID int    `json:"library_id" jsonschema:"Exact positive BamBuddy Library file ID of a 3MF"`
}

type EditPlan struct {
	Sources    []PlanSource    `json:"sources" jsonschema:"Read-only 3MF sources; each is downloaded by exact Library ID and SHA-256 hashed"`
	Operations []EditOperation `json:"operations" jsonschema:"Ordered operations with unique output references; each op value discriminates the required operation-specific fields"`
	Result     string          `json:"result" jsonschema:"Output reference whose final geometry and validation report are returned"`
}

type EditOperation struct {
	Op              string              `json:"op" jsonschema:"Operation discriminator: import_body, create_box, create_cylinder, create_cone, create_sphere, create_wedge, create_extrusion, translate, rotate, scale, mirror, transform, boolean_union, boolean_difference or boolean_intersection"`
	Output          string              `json:"output" jsonschema:"Unique output reference for this operation"`
	Source          string              `json:"source,omitempty" jsonschema:"Declared source ref for import_body"`
	ObjectID        *int                `json:"object_id,omitempty" jsonschema:"Exact positive 3MF object ID for import_body"`
	InstanceID      *int                `json:"instance_id,omitempty" jsonschema:"Exact zero-based build instance ID for import_body"`
	ComponentIndex  *int                `json:"component_index,omitempty" jsonschema:"Optional zero-based edge-connected component index within the selected instance"`
	Inputs          []string            `json:"inputs,omitempty" jsonschema:"Earlier output references for a Boolean; first reference is the base for boolean_difference"`
	SizeMM          *Vec3               `json:"size_mm,omitempty" jsonschema:"Finite positive dimensions in millimetres for create_box or create_wedge"`
	CenterMM        *Vec3               `json:"center_mm,omitempty" jsonschema:"Center in global model millimetres for create_box or create_sphere"`
	OriginMM        *Vec3               `json:"origin_mm,omitempty" jsonschema:"Finite base/minimum corner in global model millimetres; primitives default to the origin"`
	BaseRadiusMM    *float64            `json:"base_radius_mm,omitempty" jsonschema:"Finite non-negative base radius for create_cone"`
	TopRadiusMM     *float64            `json:"top_radius_mm,omitempty" jsonschema:"Finite non-negative top radius for create_cone; zero creates an apex"`
	RadiusMM        *float64            `json:"radius_mm,omitempty" jsonschema:"Finite positive radius for create_cylinder or create_sphere"`
	HeightMM        *float64            `json:"height_mm,omitempty" jsonschema:"Finite positive height for create_cylinder, create_cone or create_extrusion"`
	Segments        *int                `json:"segments,omitempty" jsonschema:"Circumferential tessellation segments for create_cylinder or create_cone (3 through 2048)"`
	Slices          *int                `json:"slices,omitempty" jsonschema:"Sphere longitude segments (3 through 512)"`
	Stacks          *int                `json:"stacks,omitempty" jsonschema:"Sphere latitude subdivisions (2 through 256)"`
	Outer           []Vec2              `json:"outer,omitempty" jsonschema:"Closed simple 2D outer contour for create_extrusion"`
	Holes           [][]Vec2            `json:"holes,omitempty" jsonschema:"Optional closed, non-touching simple inner contours for create_extrusion (maximum 128 holes and 2048 total contour vertices)"`
	Input           string              `json:"input,omitempty" jsonschema:"Earlier output reference for a transformation"`
	TranslationMM   *Vec3               `json:"translation_mm,omitempty" jsonschema:"Finite translation vector in millimetres for translate"`
	Axis            *Vec3               `json:"axis,omitempty" jsonschema:"Non-zero rotation axis for rotate"`
	AngleDegrees    *float64            `json:"angle_degrees,omitempty" jsonschema:"Finite axis-angle rotation in degrees"`
	Scale           *Vec3               `json:"scale,omitempty" jsonschema:"Finite non-zero per-axis scale factors"`
	MirrorAxis      string              `json:"mirror_axis,omitempty" jsonschema:"Mirror plane normal axis: x, y or z"`
	PivotMM         *Vec3               `json:"pivot_mm,omitempty" jsonschema:"Finite transform pivot in millimetres for rotate, scale or mirror"`
	Matrix          []float64           `json:"matrix,omitempty" jsonschema:"12 finite 3MF-compatible affine values for transform"`
	CoordinateSpace string              `json:"coordinate_space,omitempty" jsonschema:"Transformation frame: global (default) or local"`
	Requirements    BooleanRequirements `json:"requirements,omitempty" jsonschema:"Optional result requirements enforced by Boolean operations"`
}

type SourceBody struct {
	LibraryID int
	SHA256    string
	Instances []ImportedBody
}

type ImportedBody struct {
	ObjectID         int
	InstanceID       int
	BuildIndex       int
	CoordinateSystem string
	Mesh             Mesh
}

type OperationStatus struct {
	Index            int             `json:"index"`
	Op               string          `json:"op"`
	Output           string          `json:"output,omitempty"`
	Status           string          `json:"status"`
	BodyID           string          `json:"body_id,omitempty"`
	SourceRef        string          `json:"source_ref,omitempty"`
	SourceLibraryID  int             `json:"source_library_id,omitempty"`
	SourceSHA256     string          `json:"source_sha256,omitempty"`
	ParentRefs       []string        `json:"parent_refs,omitempty"`
	CoordinateSystem string          `json:"coordinate_system,omitempty"`
	LocalToGlobal    []float64       `json:"local_to_global,omitempty"`
	ResultSHA256     string          `json:"result_geometry_sha256,omitempty"`
	Validation       *Inspection     `json:"validation,omitempty"`
	Warnings         []string        `json:"warnings,omitempty"`
	Blocker          *OperationError `json:"blocker,omitempty"`
	SourceObjectID   *int            `json:"source_object_id,omitempty"`
	SourceInstance   *int            `json:"source_instance_id,omitempty"`
}

type PreviewResult struct {
	Status               string            `json:"status"`
	EngineVersion        string            `json:"engine_version"`
	PlanSHA256           string            `json:"plan_sha256"`
	EngineConfigSHA256   string            `json:"engine_config_sha256"`
	SourceSHA256         map[string]string `json:"source_sha256"`
	Operations           []OperationStatus `json:"operations"`
	ResultBodyID         string            `json:"result_body_id,omitempty"`
	ResultGeometrySHA256 string            `json:"result_geometry_sha256,omitempty"`
	Bounds               *Bounds           `json:"bounds,omitempty"`
	DimensionsMM         *Vec3             `json:"dimensions_mm,omitempty"`
	VertexCount          int               `json:"vertex_count,omitempty"`
	FaceCount            int               `json:"face_count,omitempty"`
	VolumeMM3            *float64          `json:"volume_mm3,omitempty"`
	SurfaceAreaMM2       float64           `json:"surface_area_mm2,omitempty"`
	CentroidMM           *Vec3             `json:"centroid_mm,omitempty"`
	Components           int               `json:"components,omitempty"`
	Topology             *Inspection       `json:"topology,omitempty"`
	Warnings             []string          `json:"warnings,omitempty"`
	Blockers             []OperationError  `json:"blockers,omitempty"`
	ElapsedMS            int64             `json:"elapsed_ms"`
}

func ExecutePlan(ctx context.Context, plan EditPlan, sources map[string]SourceBody, maxBodies, maxVertices, maxFaces, maxGeometryBytes int, additionalConfig ...int) (PreviewResult, error) {
	started := time.Now()
	result := PreviewResult{
		Status:        "blocked",
		EngineVersion: EngineVersion,
		SourceSHA256:  map[string]string{},
		Operations:    make([]OperationStatus, 0, len(plan.Operations)),
	}
	planBytes, err := json.Marshal(plan)
	if err != nil {
		return PreviewResult{}, fmt.Errorf("marshal geometry plan: %w", err)
	}
	result.PlanSHA256 = sha256Hex(planBytes)
	result.EngineConfigSHA256 = EngineConfigHash(maxBodies, maxVertices, maxFaces, maxGeometryBytes, additionalConfig...)
	if len(plan.Sources) > 8 {
		return PreviewResult{}, &OperationError{Code: "source_count_limit", Message: "plan exceeds the eight-source hard limit"}
	}
	if len(plan.Operations) == 0 || len(plan.Operations) > MaxPlanOperations {
		return PreviewResult{}, &OperationError{Code: "operation_count_limit", Message: fmt.Sprintf("plan must contain between one and %d operations", MaxPlanOperations)}
	}
	if maxBodies < 1 || maxVertices < 1 || maxFaces < 1 || maxGeometryBytes < 1 {
		return PreviewResult{}, errors.New("geometry resource limits must be positive")
	}
	sourceRefs := make(map[string]bool, len(plan.Sources))
	for _, source := range plan.Sources {
		if !validReference(source.Ref) || source.LibraryID < 1 || sourceRefs[source.Ref] {
			return PreviewResult{}, &OperationError{Code: "invalid_source", Message: "source references must be unique identifiers with positive library IDs"}
		}
		body, ok := sources[source.Ref]
		if !ok || body.LibraryID != source.LibraryID || len(body.SHA256) != 64 {
			return PreviewResult{}, &OperationError{Code: "source_unavailable", Message: fmt.Sprintf("source %q is missing or does not match the requested Library ID", source.Ref)}
		}
		sourceRefs[source.Ref] = true
		result.SourceSHA256[source.Ref] = body.SHA256
	}

	bodies := make(map[string]Mesh, min(maxBodies, len(plan.Operations)))
	frames := make(map[string][12]float64, min(maxBodies, len(plan.Operations)))
	booleanValidated := make(map[string]bool, min(maxBodies, len(plan.Operations)))
	outputRefs := make(map[string]bool, len(plan.Operations))
	var geometryBytes int
	sourceBodyCount := 0
	for _, source := range sources {
		for _, instance := range source.Instances {
			sourceBodyCount++
			if sourceBodyCount > maxBodies {
				opErr := OperationError{Code: "body_count_limit", Message: "source files contain more bodies than the configured simultaneous-body limit"}
				result.Blockers = append(result.Blockers, opErr)
				result.ElapsedMS = time.Since(started).Milliseconds()
				return result, nil
			}
			if len(instance.Mesh.Vertices) > maxVertices || len(instance.Mesh.Faces) > maxFaces {
				opErr := OperationError{Code: "body_geometry_limit", Message: "source body exceeds the configured per-body vertex or face limit"}
				result.Blockers = append(result.Blockers, opErr)
				result.ElapsedMS = time.Since(started).Milliseconds()
				return result, nil
			}
			geometryBytes += len(instance.Mesh.Vertices)*24 + len(instance.Mesh.Faces)*12
			if geometryBytes > maxGeometryBytes {
				opErr := OperationError{Code: "cumulative_geometry_limit", Message: "source meshes exceed the configured cumulative geometry-size limit"}
				result.Blockers = append(result.Blockers, opErr)
				result.ElapsedMS = time.Since(started).Milliseconds()
				return result, nil
			}
		}
	}
	for index, operation := range plan.Operations {
		if err := ctx.Err(); err != nil {
			return PreviewResult{}, err
		}
		status := OperationStatus{Index: index, Op: operation.Op, Output: operation.Output, Status: "blocked"}
		if !validReference(operation.Output) || outputRefs[operation.Output] {
			opErr := &OperationError{Code: "duplicate_or_invalid_output", Message: "each operation requires a unique output reference"}
			status.Blocker = opErr
			result.Operations = append(result.Operations, status)
			result.Blockers = append(result.Blockers, *opErr)
			result.ElapsedMS = time.Since(started).Milliseconds()
			return result, nil
		}
		if sourceBodyCount+len(bodies) >= maxBodies {
			opErr := &OperationError{Code: "body_count_limit", Message: fmt.Sprintf("plan exceeds the %d-body limit", maxBodies)}
			status.Blocker = opErr
			result.Operations = append(result.Operations, status)
			result.Blockers = append(result.Blockers, *opErr)
			result.ElapsedMS = time.Since(started).Milliseconds()
			return result, nil
		}
		mesh, parentRefs, frame, err := executePlanOperation(ctx, operation, sources, bodies, frames)
		if err != nil {
			opErr := toOperationError(err)
			status.Blocker = opErr
			result.Operations = append(result.Operations, status)
			result.Blockers = append(result.Blockers, *opErr)
			result.ElapsedMS = time.Since(started).Milliseconds()
			return result, nil
		}
		if len(mesh.Vertices) > maxVertices || len(mesh.Faces) > maxFaces {
			opErr := &OperationError{Code: "body_geometry_limit", Message: "operation output exceeds the configured per-body vertex or face limit"}
			status.Blocker = opErr
			result.Operations = append(result.Operations, status)
			result.Blockers = append(result.Blockers, *opErr)
			result.ElapsedMS = time.Since(started).Milliseconds()
			return result, nil
		}
		geometryBytes += len(mesh.Vertices)*24 + len(mesh.Faces)*12
		if geometryBytes > maxGeometryBytes {
			opErr := &OperationError{Code: "cumulative_geometry_limit", Message: "plan exceeds the configured cumulative mesh-size limit"}
			status.Blocker = opErr
			result.Operations = append(result.Operations, status)
			result.Blockers = append(result.Blockers, *opErr)
			result.ElapsedMS = time.Since(started).Milliseconds()
			return result, nil
		}
		hash, err := Hash(mesh)
		if err != nil {
			return PreviewResult{}, err
		}
		booleanValidatedOutput := isBooleanOperation(operation.Op) ||
			(isTransformOperation(operation.Op) && booleanValidated[operation.Input])
		var inspection Inspection
		if booleanValidatedOutput {
			inspection, err = inspect(ctx, mesh, true)
		} else {
			inspection, err = Inspect(ctx, mesh)
		}
		if err != nil {
			return PreviewResult{}, err
		}
		bodies[operation.Output] = mesh
		frames[operation.Output] = frame
		booleanValidated[operation.Output] = booleanValidatedOutput
		outputRefs[operation.Output] = true
		status.Status = "computed"
		status.BodyID = operation.Output
		status.ParentRefs = append([]string(nil), parentRefs...)
		status.CoordinateSystem = "global_model_mm"
		status.LocalToGlobal = append([]float64(nil), frame[:]...)
		status.ResultSHA256 = hash
		status.Validation = &inspection
		status.Warnings = []string{
			"self-intersection checking is only reported for meshes consumed by Boolean operations",
			"edge-manifold topology does not prove vertex-manifoldness or mechanical strength",
		}
		if operation.Op == "import_body" {
			status.SourceRef = operation.Source
			if operation.ObjectID != nil {
				status.SourceObjectID = operation.ObjectID
			}
			if operation.InstanceID != nil {
				status.SourceInstance = operation.InstanceID
			}
			if source, ok := sources[operation.Source]; ok {
				status.SourceLibraryID = source.LibraryID
				status.SourceSHA256 = source.SHA256
			}
		}
		result.Operations = append(result.Operations, status)
	}
	final, ok := bodies[plan.Result]
	if !ok {
		opErr := OperationError{Code: "result_reference_missing", Message: "result must reference an operation output"}
		result.Blockers = append(result.Blockers, opErr)
		result.ElapsedMS = time.Since(started).Milliseconds()
		return result, nil
	}
	var inspection Inspection
	if booleanValidated[plan.Result] {
		inspection, err = inspect(ctx, final, true)
	} else {
		inspection, err = Inspect(ctx, final)
	}
	if err != nil {
		return PreviewResult{}, err
	}
	hash, err := Hash(final)
	if err != nil {
		return PreviewResult{}, err
	}
	result.Status = "completed"
	result.ResultBodyID = plan.Result
	result.ResultGeometrySHA256 = hash
	result.Bounds = &inspection.Bounds
	result.DimensionsMM = &Vec3{
		X: inspection.Bounds.Max.X - inspection.Bounds.Min.X,
		Y: inspection.Bounds.Max.Y - inspection.Bounds.Min.Y,
		Z: inspection.Bounds.Max.Z - inspection.Bounds.Min.Z,
	}
	result.VertexCount = inspection.VertexCount
	result.FaceCount = inspection.FaceCount
	result.VolumeMM3 = inspection.VolumeMM3
	result.SurfaceAreaMM2 = inspection.SurfaceAreaMM2
	result.CentroidMM = inspection.CentroidMM
	result.Components = inspection.SurfaceComponents
	if booleanValidated[plan.Result] {
		result.Components = inspection.PositiveVolumeShellCount
	}
	result.Topology = &inspection
	result.Warnings = []string{
		"Boolean validation does not establish mechanical strength, printability, fit or safety",
		"geometry hashes cover the canonical triangulated coordinates and face winding produced by this engine version; cross-version and cross-platform identity is not guaranteed",
	}
	result.ElapsedMS = time.Since(started).Milliseconds()
	return result, nil
}

func executeOperation(ctx context.Context, operation EditOperation, sources map[string]SourceBody, bodies map[string]Mesh) (Mesh, []string, error) {
	requireOutput := func() error {
		if !validReference(operation.Output) {
			return &OperationError{Code: "invalid_output", Message: "operation requires a valid output reference"}
		}
		return nil
	}
	switch operation.Op {
	case "import_body":
		if err := requireOutput(); err != nil {
			return Mesh{}, nil, err
		}
		source, ok := sources[operation.Source]
		if !ok || operation.ObjectID == nil || operation.InstanceID == nil || *operation.ObjectID < 1 || *operation.InstanceID < 0 {
			return Mesh{}, nil, &OperationError{Code: "invalid_import_reference", Message: "import_body requires a declared source and exact positive object ID and non-negative instance ID"}
		}
		for _, instance := range source.Instances {
			if instance.ObjectID != *operation.ObjectID || instance.InstanceID != *operation.InstanceID {
				continue
			}
			mesh := instance.Mesh
			if operation.ComponentIndex != nil {
				components, err := Components(mesh)
				if err != nil {
					return Mesh{}, nil, err
				}
				if *operation.ComponentIndex < 0 || *operation.ComponentIndex >= len(components) {
					return Mesh{}, nil, &OperationError{Code: "component_not_found", Message: "component_index is outside the edge-connected component range"}
				}
				mesh = components[*operation.ComponentIndex]
			}
			return mesh, nil, nil
		}
		return Mesh{}, nil, &OperationError{Code: "body_not_found", Message: "the requested object and zero-based instance were not found in the source"}
	case "create_box":
		if err := requireOutput(); err != nil {
			return Mesh{}, nil, err
		}
		if operation.SizeMM == nil || operation.CenterMM == nil {
			return Mesh{}, nil, &OperationError{Code: "missing_primitive_parameter", Message: "create_box requires size_mm and center_mm"}
		}
		size, center := *operation.SizeMM, *operation.CenterMM
		origin := Vec3{X: center.X - size.X/2, Y: center.Y - size.Y/2, Z: center.Z - size.Z/2}
		mesh, err := Box(size, origin)
		return mesh, nil, err
	case "create_cylinder":
		if err := requireOutput(); err != nil {
			return Mesh{}, nil, err
		}
		radius := operation.RadiusMM
		if radius == nil {
			radius = operation.BaseRadiusMM
		}
		if radius == nil || operation.HeightMM == nil || operation.Segments == nil {
			return Mesh{}, nil, &OperationError{Code: "missing_primitive_parameter", Message: "create_cylinder requires radius_mm, height_mm and segments"}
		}
		origin, err := primitiveOrigin(operation.OriginMM)
		if err != nil {
			return Mesh{}, nil, err
		}
		mesh, err := ConeFrustum(*radius, *radius, *operation.HeightMM, *operation.Segments, origin)
		return mesh, nil, err
	case "create_cone":
		if err := requireOutput(); err != nil {
			return Mesh{}, nil, err
		}
		if operation.BaseRadiusMM == nil || operation.HeightMM == nil || operation.Segments == nil {
			return Mesh{}, nil, &OperationError{Code: "missing_primitive_parameter", Message: "create_cone requires base_radius_mm, height_mm and segments"}
		}
		topRadius := 0.0
		if operation.TopRadiusMM != nil {
			topRadius = *operation.TopRadiusMM
		}
		origin, err := primitiveOrigin(operation.OriginMM)
		if err != nil {
			return Mesh{}, nil, err
		}
		mesh, err := ConeFrustum(*operation.BaseRadiusMM, topRadius, *operation.HeightMM, *operation.Segments, origin)
		return mesh, nil, err
	case "create_sphere":
		if err := requireOutput(); err != nil {
			return Mesh{}, nil, err
		}
		if operation.RadiusMM == nil || operation.Slices == nil || operation.Stacks == nil || operation.CenterMM == nil {
			return Mesh{}, nil, &OperationError{Code: "missing_primitive_parameter", Message: "create_sphere requires radius_mm, slices, stacks and center_mm"}
		}
		mesh, err := Sphere(*operation.RadiusMM, *operation.Slices, *operation.Stacks, *operation.CenterMM)
		return mesh, nil, err
	case "create_wedge":
		if err := requireOutput(); err != nil {
			return Mesh{}, nil, err
		}
		if operation.SizeMM == nil {
			return Mesh{}, nil, &OperationError{Code: "missing_primitive_parameter", Message: "create_wedge requires size_mm"}
		}
		origin, err := primitiveOrigin(operation.OriginMM)
		if err != nil {
			return Mesh{}, nil, err
		}
		mesh, err := Wedge(*operation.SizeMM, origin)
		return mesh, nil, err
	case "create_extrusion":
		if err := requireOutput(); err != nil {
			return Mesh{}, nil, err
		}
		if operation.HeightMM == nil || operation.Outer == nil {
			return Mesh{}, nil, &OperationError{Code: "missing_primitive_parameter", Message: "create_extrusion requires height_mm and outer"}
		}
		origin, err := primitiveOrigin(operation.OriginMM)
		if err != nil {
			return Mesh{}, nil, err
		}
		mesh, err := ExtrudePolygonWithHoles(operation.Outer, operation.Holes, *operation.HeightMM, origin)
		return mesh, nil, err
	case "translate", "rotate", "scale", "mirror", "transform":
		if err := requireOutput(); err != nil {
			return Mesh{}, nil, err
		}
		source, ok := bodies[operation.Input]
		if !ok {
			return Mesh{}, nil, &OperationError{Code: "missing_body_reference", Message: "transformation input does not reference an earlier operation output"}
		}
		matrix, err := transformMatrix(operation)
		if err != nil {
			return Mesh{}, nil, err
		}
		mesh, err := Transform(source, matrix)
		return mesh, []string{operation.Input}, err
	case "boolean_union", "boolean_difference", "boolean_intersection":
		if err := requireOutput(); err != nil {
			return Mesh{}, nil, err
		}
		if len(operation.Inputs) < 2 {
			return Mesh{}, nil, &OperationError{Code: "invalid_input_count", Message: "Boolean operation requires at least two input references"}
		}
		if len(operation.Inputs) > MaxBooleanInputBodies {
			return Mesh{}, nil, &OperationError{Code: "boolean_input_count_limit", Message: fmt.Sprintf("Boolean operation has %d input references; limit is %d", len(operation.Inputs), MaxBooleanInputBodies)}
		}
		seenInputs := make(map[string]bool, len(operation.Inputs))
		for _, ref := range operation.Inputs {
			if seenInputs[ref] {
				return Mesh{}, nil, &OperationError{Code: "duplicate_boolean_input", Message: fmt.Sprintf("Boolean input reference %q appears more than once", ref)}
			}
			seenInputs[ref] = true
		}
		inputs := make([]Mesh, len(operation.Inputs))
		for i, ref := range operation.Inputs {
			mesh, ok := bodies[ref]
			if !ok {
				return Mesh{}, nil, &OperationError{Code: "missing_body_reference", Message: fmt.Sprintf("Boolean input %q does not reference an earlier operation output", ref)}
			}
			inputs[i] = mesh
		}
		mesh, _, err := Boolean(ctx, BooleanOperation(operation.Op), inputs, operation.Requirements)
		return mesh, append([]string(nil), operation.Inputs...), err
	default:
		return Mesh{}, nil, &OperationError{Code: "unsupported_operation", Message: fmt.Sprintf("operation %q is not supported", operation.Op)}
	}
}

func executePlanOperation(ctx context.Context, operation EditOperation, sources map[string]SourceBody, bodies map[string]Mesh, frames map[string][12]float64) (Mesh, []string, [12]float64, error) {
	frame := identityMatrix()
	if !isTransformOperation(operation.Op) {
		mesh, refs, err := executeOperation(ctx, operation, sources, bodies)
		if isBooleanOperation(operation.Op) && len(operation.Inputs) > 0 {
			frame = frames[operation.Inputs[0]]
		}
		return mesh, refs, frame, err
	}
	source, ok := bodies[operation.Input]
	if !ok {
		return Mesh{}, nil, frame, &OperationError{Code: "missing_body_reference", Message: "transformation input does not reference an earlier operation output"}
	}
	matrix, err := transformMatrix(operation)
	if err != nil {
		return Mesh{}, nil, frame, err
	}
	frame = frames[operation.Input]
	if operation.CoordinateSpace == "local" {
		inverse, err := inverseAffine(frame)
		if err != nil {
			return Mesh{}, nil, frame, err
		}
		localMatrix := matrix
		matrix = multiplyAffine(multiplyAffine(frame, localMatrix), inverse)
		frame = multiplyAffine(frame, localMatrix)
	} else {
		frame = multiplyAffine(matrix, frame)
	}
	mesh, err := Transform(source, matrix)
	if err != nil {
		return Mesh{}, nil, frame, err
	}
	return mesh, []string{operation.Input}, frame, nil
}

func isBooleanOperation(operation string) bool {
	return operation == "boolean_union" || operation == "boolean_difference" || operation == "boolean_intersection"
}

func isTransformOperation(operation string) bool {
	return operation == "translate" || operation == "rotate" || operation == "scale" ||
		operation == "mirror" || operation == "transform"
}

func identityMatrix() [12]float64 {
	return [12]float64{1, 0, 0, 0, 1, 0, 0, 0, 1}
}

func multiplyAffine(a, b [12]float64) [12]float64 {
	var out [12]float64
	for row := range 3 {
		for column := range 3 {
			out[column*3+row] = a[row]*b[column*3] + a[3+row]*b[column*3+1] + a[6+row]*b[column*3+2]
		}
		out[9+row] = a[row]*b[9] + a[3+row]*b[10] + a[6+row]*b[11] + a[9+row]
	}
	return out
}

func inverseAffine(matrix [12]float64) ([12]float64, error) {
	determinant := matrix[0]*(matrix[4]*matrix[8]-matrix[7]*matrix[5]) -
		matrix[3]*(matrix[1]*matrix[8]-matrix[7]*matrix[2]) +
		matrix[6]*(matrix[1]*matrix[5]-matrix[4]*matrix[2])
	if !finite(determinant) || determinant == 0 {
		return [12]float64{}, &OperationError{Code: "invalid_transform", Message: "local coordinate frame is singular"}
	}
	inverseDeterminant := 1 / determinant
	inverse := [12]float64{
		(matrix[4]*matrix[8] - matrix[7]*matrix[5]) * inverseDeterminant,
		(matrix[7]*matrix[2] - matrix[1]*matrix[8]) * inverseDeterminant,
		(matrix[1]*matrix[5] - matrix[4]*matrix[2]) * inverseDeterminant,
		(matrix[6]*matrix[5] - matrix[3]*matrix[8]) * inverseDeterminant,
		(matrix[0]*matrix[8] - matrix[6]*matrix[2]) * inverseDeterminant,
		(matrix[3]*matrix[2] - matrix[0]*matrix[5]) * inverseDeterminant,
		(matrix[3]*matrix[7] - matrix[6]*matrix[4]) * inverseDeterminant,
		(matrix[6]*matrix[1] - matrix[0]*matrix[7]) * inverseDeterminant,
		(matrix[0]*matrix[4] - matrix[3]*matrix[1]) * inverseDeterminant,
		0, 0, 0,
	}
	translation := Vec3{X: matrix[9], Y: matrix[10], Z: matrix[11]}
	inverse[9] = -(translation.X*inverse[0] + translation.Y*inverse[3] + translation.Z*inverse[6])
	inverse[10] = -(translation.X*inverse[1] + translation.Y*inverse[4] + translation.Z*inverse[7])
	inverse[11] = -(translation.X*inverse[2] + translation.Y*inverse[5] + translation.Z*inverse[8])
	return inverse, nil
}

func transformMatrix(operation EditOperation) ([12]float64, error) {
	matrix := [12]float64{1, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0}
	if operation.CoordinateSpace != "" && operation.CoordinateSpace != "global" && operation.CoordinateSpace != "local" {
		return matrix, &OperationError{Code: "invalid_coordinate_space", Message: "coordinate_space must be local or global"}
	}
	switch operation.Op {
	case "translate":
		if operation.TranslationMM == nil || !finiteVec3(*operation.TranslationMM) {
			return matrix, &OperationError{Code: "invalid_transform", Message: "translate requires finite translation_mm"}
		}
		matrix[9], matrix[10], matrix[11] = operation.TranslationMM.X, operation.TranslationMM.Y, operation.TranslationMM.Z
	case "rotate":
		if operation.Axis == nil || operation.AngleDegrees == nil || operation.PivotMM == nil ||
			!finiteVec3(*operation.Axis) || !finiteVec3(*operation.PivotMM) || !finite(*operation.AngleDegrees) {
			return matrix, &OperationError{Code: "invalid_transform", Message: "rotate requires a finite axis, angle_degrees and pivot_mm"}
		}
		axisLength := math.Hypot(math.Hypot(operation.Axis.X, operation.Axis.Y), operation.Axis.Z)
		if !finite(axisLength) || axisLength <= 1e-12 {
			return matrix, &OperationError{Code: "invalid_transform", Message: "rotation axis must have a finite non-zero length"}
		}
		x, y, z := operation.Axis.X/axisLength, operation.Axis.Y/axisLength, operation.Axis.Z/axisLength
		if !finite(x) || !finite(y) || !finite(z) {
			return matrix, &OperationError{Code: "invalid_transform", Message: "rotation axis normalization produced non-finite values"}
		}
		angle := *operation.AngleDegrees * math.Pi / 180
		c, s, t := math.Cos(angle), math.Sin(angle), 1-math.Cos(angle)
		matrix = [12]float64{
			t*x*x + c, t*x*y + s*z, t*x*z - s*y,
			t*x*y - s*z, t*y*y + c, t*y*z + s*x,
			t*x*z + s*y, t*y*z - s*x, t*z*z + c,
			0, 0, 0,
		}
		pivot := *operation.PivotMM
		matrix[9] = pivot.X - (pivot.X*matrix[0] + pivot.Y*matrix[3] + pivot.Z*matrix[6])
		matrix[10] = pivot.Y - (pivot.X*matrix[1] + pivot.Y*matrix[4] + pivot.Z*matrix[7])
		matrix[11] = pivot.Z - (pivot.X*matrix[2] + pivot.Y*matrix[5] + pivot.Z*matrix[8])
	case "scale":
		if operation.Scale == nil || !finiteVec3(*operation.Scale) || operation.PivotMM == nil || !finiteVec3(*operation.PivotMM) {
			return matrix, &OperationError{Code: "invalid_transform", Message: "scale requires finite scale factors and pivot_mm"}
		}
		factors, pivot := *operation.Scale, *operation.PivotMM
		matrix = [12]float64{factors.X, 0, 0, 0, factors.Y, 0, 0, 0, factors.Z, 0, 0, 0}
		matrix[9], matrix[10], matrix[11] = pivot.X*(1-factors.X), pivot.Y*(1-factors.Y), pivot.Z*(1-factors.Z)
	case "mirror":
		if operation.PivotMM == nil || !finiteVec3(*operation.PivotMM) {
			return matrix, &OperationError{Code: "invalid_transform", Message: "mirror requires finite pivot_mm"}
		}
		pivot := *operation.PivotMM
		switch operation.MirrorAxis {
		case "x":
			matrix[0], matrix[9] = -1, 2*pivot.X
		case "y":
			matrix[4], matrix[10] = -1, 2*pivot.Y
		case "z":
			matrix[8], matrix[11] = -1, 2*pivot.Z
		default:
			return matrix, &OperationError{Code: "invalid_transform", Message: "mirror_axis must be x, y or z"}
		}
	case "transform":
		if len(operation.Matrix) != 12 {
			return matrix, &OperationError{Code: "invalid_transform", Message: "transform requires 12 3MF-compatible affine matrix values"}
		}
		copy(matrix[:], operation.Matrix)
	default:
		return matrix, &OperationError{Code: "unsupported_transform", Message: operation.Op}
	}
	return matrix, nil
}

func primitiveOrigin(origin *Vec3) (Vec3, error) {
	if origin == nil {
		return Vec3{}, nil
	}
	if !finiteVec3(*origin) {
		return Vec3{}, &OperationError{Code: "invalid_primitive_position", Message: "origin_mm must be finite"}
	}
	return *origin, nil
}

func finiteVec3(value Vec3) bool { return finite(value.X) && finite(value.Y) && finite(value.Z) }

func validReference(value string) bool {
	if len(value) < 1 || len(value) > 64 {
		return false
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

func toOperationError(err error) *OperationError {
	var operationError *OperationError
	if errors.As(err, &operationError) {
		return operationError
	}
	return &OperationError{Code: "operation_failed", Message: err.Error()}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func EngineConfigHash(maxBodies, maxVertices, maxFaces, maxGeometryBytes int, additional ...int) string {
	values := []int{maxBodies, maxVertices, maxFaces, maxGeometryBytes}
	values = append(values, additional...)
	configuration := make([]string, len(values))
	for i, value := range values {
		configuration[i] = fmt.Sprint(value)
	}
	config := fmt.Sprintf("engine=%s;boolean=meshbool-v0.1.14;limits=%s;boolean_input_bodies=%d;boolean_input_faces=%d;boolean_total_input_faces=%d;boolean_total_input_vertices=%d;boolean_output_faces=%d",
		EngineVersion, strings.Join(configuration, ","), MaxBooleanInputBodies, MaxBooleanInputFaces, MaxBooleanTotalInputFaces, MaxBooleanTotalInputVertices, MaxBooleanOutputFaces)
	return sha256Hex([]byte(config))
}
