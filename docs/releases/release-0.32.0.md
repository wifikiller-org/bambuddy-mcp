# 0.32.0 - Read-only geometry preview core

## Summary

This release adds an actual, headless mesh-editing engine to the existing Go
geometry analysis. It computes parametrically created and imported mesh bodies,
affine transformations and Boolean union/difference/intersection in a
declarative preview. It does not create, update or delete Library files.

## Architecture

- The Boolean backend is pure-Go `github.com/unixpickle/meshbool v0.1.14`,
  using `github.com/unixpickle/model3d v0.4.20` for mesh topology and
  self-intersection checks. This was selected over Manifold3D to keep the
  production build headless and `CGO_ENABLED=0`; this changes Go module
  dependencies but not the Docker base image or native build requirements.
- 3MF source import reuses the bounded project parser and its nested model
  expansion, unit normalization, instance transformations and reflection-winding
  handling. Imports identify the exact Library ID, object ID and zero-based
  instance ID; full triangulated geometry is used.
- Preview geometry runs in a private child process with a timeout and
  cancellation kill path. Source files are hash-checked and temporary files
  are removed after the request. `GOMEMLIMIT` is a soft Go heap target, not a
  hard OS memory/RSS limit.
- The tool catalog adds `get_geometry_capabilities` and
  `preview_geometry_edit`. Both are read-only; there is deliberately no
  persistence/apply stub or Library mutation.

## Supported operations

`create_box`, `create_cylinder`, `create_cone` (including frustums),
`create_sphere`, `create_wedge`, `create_extrusion` with optional holes,
`import_body`, `translate`, `rotate`, `scale`, `mirror`, `transform`,
`boolean_union`, `boolean_difference` and `boolean_intersection`.

The preview reports per-operation validation, source SHA-256 values, canonical
plan and engine-configuration hashes, result geometry hash, bounds, dimensions,
vertex/face counts, mesh area and volume, centroid, surface topology,
component counts, warnings and structured blockers. The plan/result hashes are
not claimed as cross-version or cross-platform identities. Curved primitives
are tessellated approximations; Boolean success is not a mechanical, fit,
printability or strength proof.

## Limits and operations

Defaults include four source files, 32 operations and bodies, 200,000 vertices
and 300,000 faces per body, 64 MiB cumulative geometry, 128 MiB temporary
source files, 60 seconds of worker execution, one concurrent geometry worker
and a 512 MiB soft heap target. Hard configurable caps are
documented in [geometry engine limits](../geometry-engine.md#geometry-preview-limits).
The Boolean backend independently limits each input to 100,000 faces and
output to 200,000 faces/fragments. Existing ZIP, XML, archive and expanded
geometry guards remain active.

## Migration

No configuration migration is required. Existing `inspect_geometry` output is
retained and the tool catalog gains two entries (expected total: 148). New
`MCP_GEOMETRY_*` settings are optional; leave defaults for the initial rollout
and evaluate actual NAS memory/latency before increasing limits. Rebuild and
redeploy the server to expose the new tools. Read
`get_geometry_capabilities` after deployment to confirm runtime versions and
effective limits.

## Acceptance and checks

- Completed: `gofmt` on changed Go files; `go mod tidy -diff`;
  `go test ./internal/geometry ./internal/analysis ./cmd/server`;
  `go test -race ./...`; `go vet ./...`; and
  `CGO_ENABLED=0 go build -mod=readonly -trimpath -o /tmp/bambuddy-mcp-0.32.0 ./cmd/server`.
- Still required: Docker image build with an available container daemon. The
  local Docker-compatible command could not connect to its Podman socket.
- Not performed: live BamBuddy Library integration or Bambu Studio slicing.
  Tests use synthetic 3MF fixtures and mock HTTP only; no production 3MF files
  are stored in the repository and no Library mutation or print action occurs.

## MCP examples

Capabilities request:

```json
{}
```

Synthetic read-only preview: the overlapping 10 mm cubes have an analytically
expected union volume of 1,500 mm³.

```json
{
  "sources": [],
  "operations": [
    {"op":"create_box","output":"a","size_mm":{"x":10,"y":10,"z":10},"center_mm":{"x":0,"y":0,"z":0}},
    {"op":"create_box","output":"b","size_mm":{"x":10,"y":10,"z":10},"center_mm":{"x":5,"y":0,"z":0}},
    {"op":"boolean_union","output":"joined","inputs":["a","b"],"requirements":{"require_single_component":true,"require_closed_mesh":true,"require_positive_volume":true}}
  ],
  "result":"joined"
}
```

To preview an actual import, first resolve the Library ID and object/instance
IDs from the user's current installation; never reuse IDs from release notes
or hard-code them. Example shape:

```json
{
  "sources":[{"ref":"part","library_id":123}],
  "operations":[{"op":"import_body","source":"part","object_id":2,"instance_id":0,"output":"original"}],
  "result":"original"
}
```

## Known limitations and follow-up recommendations

- Boolean stability is bounded by the pinned mesh backend and configured face
  limits; coplanar or unsupported topology failures are returned as blockers.
- Full vertex-manifold proof and self-intersection detection for non-Boolean
  meshes remain unsupported. No repair is implicit.
- Mesh output is not serialized to 3MF; model metadata migration, collision-safe
  persistence, independent Library readback, rendering, fit/clearance checks,
  fillets/chamfers, FEM and strength certification remain out of scope.
- For a future persistence PR, bind an explicit export preview to source and
  result hashes, preserve all non-geometry package members, use a distinct
  destination in the managed project/version folder layout, verify the stored
  bytes and new Library ID by independent readback, and stop on ambiguous
  evidence. Add slicer/readback checks without introducing any print-control
  operations.
- The Sunlu S2 Wallholder dimensions, load and printer-envelope numbers are
  later design goals only. Resolve actual mounting geometry and validate
  construction choices separately; this engine does not infer a fit or load
  capacity.
