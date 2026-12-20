# Geometry engine

## Repository inventory

The server is Go-only (`go 1.27.5`), with no geometry dependency. The
production Docker build compiles a static binary with `CGO_ENABLED=0`; runtime
is a non-root Debian image with FFmpeg for the separate camera feature.

Existing capabilities that the engine builds on:

- `internal/analysis/geometry.go` streams bounded 3MF model XML, expands nested
  components and build items, applies 3MF affine transforms and model units,
  checks resource IDs and triangle indices, and currently estimates bounds and
  vertical circular-hole candidates.
- `internal/analysis/project_edit.go` and `merge_package.go` validate ZIP
  member paths, sizes, duplicate names, relationships and package structure.
  Existing 3MF editors copy untouched ZIP members and reject signed or sliced
  inputs where their preservation guarantees do not apply.
- Instance transform, duplication, merge and model-setting writes already
  have preview/apply flows, exact object/instance references, source SHA-256
  checks, destination collision checks, explicit version folders and
  independent BamBuddy readback. `library_write.go` serializes writes because
  the upstream Library API has no conditional create.
- Native project APIs and managed Library folders are separate. Existing
  workflows validate project/folder associations and preserve each project's
  managed version-folder layout.
- Archive, ZIP-entry, expanded-byte, model-XML, vertex and triangle limits are
  configurable. HTTP requests have bounded transfer sizes, a bounded global
  concurrency gate and 120-second HTTP timeouts. Slice jobs alone have
  optional persistent state; geometry currently has no durable job manager or
  isolated worker process. Mesh topology inspection is serialized to one
  in-process slot.

The current native BamBuddy tool catalog includes geometry inspection,
instance inspection, bounding-box/plate validation, 3MF import/export,
instance transforms, merges and editable-project reconstruction. These are
useful readback and package-integration capabilities, but do not expose a
general mesh kernel, parametric primitive construction or mesh Boolean API.
This server should continue to own the geometry operations it adds; native
tools remain useful for upstream Library/project operations it does not
implement.

## Dependency assessment

| Library | Fit | Decision |
| --- | --- | --- |
| [NumPy](https://numpy.org/doc/stable/) | Python numerical arrays; not a direct dependency for this Go server. | Do not add. |
| [Trimesh](https://trimesh.org/) | Python triangle-mesh analysis/import; its minimal install requires NumPy and optional features add dependencies. | Useful reference, but not a direct Go dependency. |
| [Manifold3D](https://github.com/elalish/manifold) | Strong candidate for robust mesh Booleans; its project offers C++, Python, JS/WASM and Rust ecosystem bindings. | Preferred Boolean backend to evaluate after a pinned, reproducible Linux build and worker boundary are proven. Current CGO-disabled Alpine build makes a native binding a deployment change, not a lightweight module import. |
| [Shapely](https://shapely.readthedocs.io/en/stable/) | GEOS-backed 2D computational geometry, useful for planar profiles/sections, not a 3D mesh Boolean kernel. | Defer until a concrete planar operation needs it. |
| [SciPy](https://docs.scipy.org/doc/scipy/) | Python scientific algorithms; unnecessary for the current deterministic triangle metrics. | Do not add now. |
| [CadQuery / OpenCASCADE](https://cadquery.readthedocs.io/en/latest/) | Parametric boundary-representation CAD and export; native kernel and packaging increase image/build complexity. | Future option for true CAD fillets, chamfers and analytic surfaces, not required for mesh-core work. |
| [PyVista / VTK](https://docs.pyvista.org/) | Python visualization/mesh-analysis layer over VTK. | Defer until rendering is implemented and its image/runtime cost is measured. |

No Python, CGO, CAD kernel or visualization runtime is added in this increment.
The existing headless Go image remains unchanged.

## Implemented increment

`internal/geometry` is a dependency-free mesh core:

- Validated finite vertices and indexed triangular faces.
- Bounds, triangle surface area, signed tetrahedral volume and centroid.
- Boundary/non-manifold edge counts, edge-winding consistency, Euler
  characteristic and edge-connected surface component counts.
- Closed-mesh volume is reported only when closure, edge-manifoldness,
  consistent winding, non-degenerate triangles and consistent disconnected
  component signs support it. Otherwise `volume_mm3` is `null` and
  `volume_status` identifies why it is unknown.
- Box, cylinder, cone, UV-sphere and simple polygon extrusion constructors.
  Polygon extrusion supports simple concave profiles without holes; it rejects
  self-intersections and failed triangulations.
- 3MF-style affine transforms, including reflection. Reflection reverses face
  winding to preserve outward orientation.
- Context cancellation while traversing faces.
- One in-process topology-inspection slot bounds concurrent edge-workspace
  allocations independently of the configurable HTTP request concurrency.

The existing `inspect_geometry` MCP tool now reports per-build-instance
measurements, with `object_id`, zero-based per-object `instance_id`,
`build_index` and `coordinate_system: "global_model_mm"`. Previous dimensions
and section/bore-candidate output are retained.

`MCP_GEOMETRY_MAX_FACES` defaults to 300,000 and is capped at 2,000,000.
When an expanded instance exceeds it, the tool retains the pre-existing
dimensions and section results and returns
`mesh_inspection.status: "not_computed_resource_limit"` rather than attempting
an unbounded topology allocation.

## Measurement limits and unsupported operations

All reported values are derived from triangulated meshes, not analytic CAD
surfaces. The JSON reports area tolerance `1e-12 mm²` and volume tolerance
`1e-12 mm³`. The topology pass uses existing shared vertex indices; it does not
weld coincident vertices. `edge_manifold` is not a proof of vertex
manifoldness, and self-intersection is not checked. Surface components are
connected through shared edges. A mixed signed orientation across disconnected
shells makes the total solid volume unknown; cavity-shell nesting is not
inferred. Local-coordinate measurements, planar-surface classification,
sections in arbitrary planes, symmetry, wall thickness and mechanical
strength are not yet implemented.

The primitive constructors are engine APIs only: this increment does not
export newly constructed meshes to 3MF. Mesh Booleans, mesh repair,
simplification, offsets, fillets and chamfers are unsupported. No approximate
substitute is silently used. There is no render output, transaction preview,
apply operation, durable geometry job or worker isolation yet. Existing
settings/layout edits are not a substitute for topology-changing geometry
edits.

## Implementation plan

1. **Phase 1 — geometry core:** expand the current mesh core with import
   identity, topology, measurements, primitive coverage, validation, and
   synthetic tests. This PR implements the bounded core/inspection increment
   above. Next: broader primitive families, manifold backend qualification,
   geometry-edit operations and explicit validation of Boolean output.
2. **Phase 2 — transactional 3MF integration:** add a typed, bounded operation
   plan; deterministic preview artifact/hash; source and engine-configuration
   preconditions; collision-safe destination; unsliced 3MF export; metadata
   invalidation; byte/readback verification; then add one public apply route.
   Reuse existing `ProjectArchive`, folder, upload and readback helpers rather
   than duplicating them.
3. **Phase 3 — rendering:** headless views and sections generated from actual
   mesh data, with image-size/resource limits and clear result provenance.
4. **Phase 4 — mechanical interfaces:** extract and preserve original mating
   geometry, calculate clearance/interference and assembly paths, then build
   bridges/ribs from exact references.
5. **Phase 5 — analytical estimates:** explicitly assumed load/moment and
   section calculations. FEM, material strength claims and unsupported
   operating conditions remain out of scope unless independently implemented
   and validated.

For every phase, first use synthetic, license-safe fixtures. The Sunlu
Wallholder acceptance scenario remains a later integration test: resolve live
file/folder IDs at test time, keep originals unchanged, and do not write to the
Library until a hash-bound preview and destination checks exist.
