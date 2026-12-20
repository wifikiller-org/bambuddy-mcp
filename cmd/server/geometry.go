package main

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
	"github.com/wifikiller-org/bambuddy-mcp/internal/geometry"
	"github.com/wifikiller-org/bambuddy-mcp/internal/limits"
)

var geometryInspectionSlot = make(chan struct{}, 1)
var geometryEditSlots = make(chan struct{}, int(limits.GeometryParallelism.Value()))

func registerGeometry(s *mcp.Server, c *bambuddy.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "inspect_geometry", Description: "Read global millimetre bounds, candidate vertical circular bores and triangulated-mesh topology/mass properties for exact object and zero-based instance references. Closed-volume results require edge closure, edge manifoldness and consistent winding; resource-limit skips and unsupported proofs are explicit. Measurements are mesh-derived, not analytic CAD."}, func(ctx context.Context, _ *mcp.CallToolRequest, in ID) (*mcp.CallToolResult, Output, error) {
		b, e := c.Download(ctx, in.ID)
		if e != nil {
			return nil, Output{}, e
		}
		select {
		case geometryInspectionSlot <- struct{}{}:
			defer func() { <-geometryInspectionSlot }()
		case <-ctx.Done():
			return nil, Output{}, ctx.Err()
		}
		v, e := analysis.GeometryContext(ctx, b)
		return nil, Output{v}, e
	})
	mcp.AddTool(s, &mcp.Tool{
		Name:        "get_geometry_capabilities",
		Description: "Read the implemented, headless Geometry Engine operations, dependency/backend versions, validation coverage and enforced resource limits. Geometry edits are preview-only and are never persisted.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(context.Context, *mcp.CallToolRequest, Empty) (*mcp.CallToolResult, Output, error) {
		return nil, Output{geometryCapabilities()}, nil
	})
	mcp.AddTool(s, &mcp.Tool{
		Name:        "preview_geometry_edit",
		Description: "Compute a declarative, multi-source 3MF mesh-edit plan in an isolated worker process. Supports exact body imports, bounded primitives, affine transforms and mesh Booleans. Read-only: never creates, updates or deletes BamBuddy Library files.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in geometry.EditPlan) (*mcp.CallToolResult, Output, error) {
		previewCtx, cancelPreview := context.WithTimeout(ctx, time.Duration(limits.GeometryRuntimeSeconds.Value())*time.Second)
		defer cancelPreview()
		select {
		case geometryEditSlots <- struct{}{}:
			defer func() { <-geometryEditSlots }()
		case <-previewCtx.Done():
			return nil, Output{}, previewCtx.Err()
		}
		started := time.Now()
		result, err := previewGeometryEdit(previewCtx, c, in)
		if err != nil {
			return nil, Output{}, err
		}
		if result.ElapsedMS == 0 {
			result.ElapsedMS = time.Since(started).Milliseconds()
		}
		return nil, Output{result}, nil
	})
}

func geometryCapabilities() map[string]any {
	return map[string]any{
		"engine": map[string]any{
			"name":            "bambuddy-mcp geometry",
			"version":         geometry.EngineVersion,
			"implementation":  "Go",
			"headless":        true,
			"isolated_worker": true,
		},
		"operations": []string{
			"import_body", "create_box", "create_cylinder", "create_cone", "create_sphere",
			"create_wedge", "create_extrusion", "translate", "rotate", "scale", "mirror",
			"transform", "boolean_union", "boolean_difference", "boolean_intersection",
		},
		"primitive_support": []string{
			"box", "cylinder", "cone", "conical_frustum", "uv_sphere", "wedge",
			"simple_polygon_extrusion", "polygon_extrusion_with_holes",
		},
		"primitive_limits": map[string]any{
			"cylinder_cone_segments":         map[string]int{"minimum": 3, "maximum": geometry.MaxPrimitiveSegments},
			"sphere_slices":                  map[string]int{"minimum": 3, "maximum": geometry.MaxSphereSlices},
			"sphere_stacks":                  map[string]int{"minimum": 2, "maximum": geometry.MaxSphereStacks},
			"extrusion_total_contour_points": geometry.MaxPolygonVertices,
			"extrusion_inner_contours":       geometry.MaxPolygonHoles,
			"circular_surface_error":         "inscribed polygon radial deviation r*(1-cos(pi/segments))",
		},
		"transformations": map[string]any{
			"types":                         []string{"translation", "axis_angle_rotation", "uniform_and_axis_scale", "reflection", "affine_matrix"},
			"coordinate_spaces":             []string{"local", "global"},
			"matrix_layout":                 "3MF-compatible 12-value affine layout",
			"rotation_pivot":                true,
			"reflection_winding_correction": true,
		},
		"boolean_backend": map[string]any{
			"name":                     "github.com/unixpickle/meshbool",
			"version":                  "v0.1.14",
			"manifold3d":               "not used; CGO-free Go backend selected to preserve current static Docker build",
			"max_input_bodies":         geometry.MaxBooleanInputBodies,
			"max_input_faces":          geometry.MaxBooleanInputFaces,
			"max_total_input_faces":    geometry.MaxBooleanTotalInputFaces,
			"max_total_input_vertices": geometry.MaxBooleanTotalInputVertices,
			"max_output_faces":         geometry.MaxBooleanOutputFaces,
			"coplanar_handling":        "backend corefinement and planar processing; failures return structured blockers",
			"disconnected_results":     "solid components use positive-volume shells; topology separately reports edge-connected surface components",
		},
		"libraries": map[string]string{
			"go":       "1.27.5",
			"meshbool": "v0.1.14",
			"model3d":  "v0.4.20",
			"numpy":    "not used; Go implementation",
			"trimesh":  "not used; 3MF extraction reuses internal/analysis",
			"shapely":  "not used; polygon validation and triangulation are implemented in Go",
		},
		"validation": map[string]any{
			"supported": []string{
				"finite_coordinates", "valid_face_indices", "degenerate_faces", "closed_mesh",
				"edge_manifoldness", "consistent_face_orientation", "positive_volume",
				"edge_connected_components", "bounds", "surface_area", "volume", "centroid",
				"self_intersection_check_for_boolean_inputs", "backend_boolean_output_topology",
			},
			"not_supported": []string{
				"complete_vertex_manifold_proof", "mechanical_strength", "fit_or_clearance",
				"printability", "FEM", "automatic_mesh_repair",
			},
			"unknown": []string{
				"self_intersections_for_non_boolean_meshes", "material_behavior", "load_capacity",
			},
			"tolerances": map[string]any{
				"degenerate_triangle_area_mm2": 1e-12,
				"zero_volume_mm3":              1e-12,
				"polygon_area":                 1e-12,
				"boolean_backend":              "backend-relative tolerances; version-pinned implementation",
			},
		},
		"resource_limits": map[string]any{
			"max_source_files":              limitValue(limits.GeometrySources),
			"max_operations_per_plan":       limitValue(limits.GeometryOperations),
			"max_simultaneous_bodies":       limitValue(limits.GeometryBodies),
			"max_vertices_per_body":         limitValue(limits.GeometryVertices),
			"max_faces_per_body":            limitValue(limits.GeometryFaces),
			"max_cumulative_geometry_bytes": limitValue(limits.GeometryBytes),
			"max_temp_file_bytes":           limitValue(limits.GeometryTempBytes),
			"max_runtime_seconds":           limitValue(limits.GeometryRuntimeSeconds),
			"max_parallelism":               limitValue(limits.GeometryParallelism),
			"worker_memory_mb":              limitValue(limits.GeometryWorkerMemoryMB),
			"max_source_archive_bytes":      limitValue(limits.Archive),
			"max_zip_entry_bytes":           limitValue(limits.Entry),
			"max_zip_expanded_bytes":        limitValue(limits.Expanded),
			"max_model_xml_bytes":           limitValue(limits.Model),
			"max_model_xml_total_bytes":     limitValue(limits.ModelTotal),
			"max_import_vertices":           limitValue(limits.Vertices),
			"max_import_triangles":          limitValue(limits.Triangles),
			"max_zip_members":               4096,
			"memory_enforcement":            "Go runtime soft heap target plus explicit mesh and backend complexity bounds; not a hard operating-system RSS limit",
			"worker_process":                "terminated on timeout or request cancellation",
		},
		"import_sources": []string{"BamBuddy Library 3MF by exact library_id, object_id and zero-based instance_id"},
		"coordinate_systems": []string{
			"global_model_mm for imported 3MF geometry",
			"local and global operation spaces; imported body's initial local frame equals its normalized mesh frame",
		},
		"preview_supported":     true,
		"persistence_supported": false,
		"library_mutations":     false,
		"plan_hash":             "SHA-256 of canonical JSON for the typed plan; source file SHA-256 values are reported separately",
		"geometry_hash":         "SHA-256 of canonical triangulated coordinates and oriented faces; scoped to the pinned engine version and runtime",
		"process_duration":      "worker geometry execution time; source download/staging is excluded",
		"resource_config_hash":  "SHA-256 includes effective geometry and source-archive limits plus Boolean backend configuration",
	}
}

func limitValue(limit limits.Limit) int64 { return limit.Value() }
