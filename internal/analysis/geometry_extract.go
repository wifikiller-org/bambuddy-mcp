package analysis

import (
	"context"
	"fmt"

	"github.com/wifikiller-org/bambuddy-mcp/internal/geometry"
	"github.com/wifikiller-org/bambuddy-mcp/internal/limits"
)

type GeometryInstance struct {
	ObjectID         int           `json:"object_id"`
	InstanceID       int           `json:"instance_id"`
	BuildIndex       int           `json:"build_index"`
	CoordinateSystem string        `json:"coordinate_system"`
	Mesh             geometry.Mesh `json:"-"`
}

func ExtractGeometryInstances(ctx context.Context, data []byte) ([]GeometryInstance, error) {
	return ExtractGeometryInstancesWithLimits(ctx, data, limits.GeometryBodies.Value(), limits.GeometryVertices.Value(), limits.GeometryFaces.Value())
}

func ExtractGeometryInstancesWithLimits(ctx context.Context, data []byte, maxBodies int64, maxVertices, maxFaces int64) ([]GeometryInstance, error) {
	return ExtractGeometryInstancesWithResourceLimits(ctx, data, maxBodies, maxVertices, maxFaces, -1)
}

func ExtractGeometryInstancesWithResourceLimits(ctx context.Context, data []byte, maxBodies int64, maxVertices, maxFaces, maxGeometryBytes int64) ([]GeometryInstance, error) {
	if maxBodies < 1 || maxVertices < 1 || maxFaces < 1 {
		return nil, fmt.Errorf("geometry import limits must be positive")
	}
	var out []GeometryInstance
	var geometryBytes int64
	vertexLimit := expandedGeometryLimit(maxVertices, maxBodies, limits.Vertices.Value())
	faceLimit := expandedGeometryLimit(maxFaces, maxBodies, limits.Triangles.Value())
	err := walkGeometryWithLimits(ctx, data, false, vertexLimit, faceLimit, func(instance expandedInstance) error {
		if int64(len(out)) >= maxBodies {
			return fmt.Errorf("geometry body count exceeds configured limit %d", maxBodies)
		}
		if int64(len(instance.vertices)) > maxVertices || int64(len(instance.triangles)) > maxFaces {
			return fmt.Errorf("object %d instance %d exceeds per-body geometry limits", instance.item.ID, instance.ordinal)
		}
		instanceBytes := int64(len(instance.vertices))*24 + int64(len(instance.triangles))*12
		if maxGeometryBytes >= 0 && instanceBytes > maxGeometryBytes-geometryBytes {
			return fmt.Errorf("cumulative geometry bytes exceed configured limit %d", maxGeometryBytes)
		}
		geometryBytes += instanceBytes
		mesh := geometry.Mesh{
			Vertices: make([]geometry.Vec3, len(instance.vertices)),
			Faces:    make([]geometry.Face, len(instance.triangles)),
		}
		for i, point := range instance.vertices {
			mesh.Vertices[i] = geometry.Vec3{X: point.X, Y: point.Y, Z: point.Z}
		}
		for i, face := range instance.triangles {
			mesh.Faces[i] = geometry.Face{uint32(face.A), uint32(face.B), uint32(face.C)}
		}
		if err := mesh.Validate(); err != nil {
			return fmt.Errorf("object %d instance %d: %w", instance.item.ID, instance.ordinal, err)
		}
		out = append(out, GeometryInstance{
			ObjectID:         instance.item.ID,
			InstanceID:       instance.ordinal,
			BuildIndex:       instance.index,
			CoordinateSystem: "global_model_mm",
			Mesh:             mesh,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func expandedGeometryLimit(perBody, bodies, hardLimit int64) int64 {
	if perBody > hardLimit/bodies {
		return hardLimit
	}
	return min(perBody*bodies, hardLimit)
}
