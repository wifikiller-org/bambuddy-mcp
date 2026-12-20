# Geometry engine

## Repository inventory

The server is Go-only (`go 1.27.5`); geometry uses pinned pure-Go mesh
dependencies and no native CAD runtime. The production Docker build compiles
a static binary with `CGO_ENABLED=0`; runtime is a non-root Debian image with
FFmpeg for the separate camera feature.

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
  optional persistent state; geometry previews use an ephemeral isolated
  worker and no durable job manager. Mesh topology inspection is serialized
  to one in-process slot.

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
| [Manifold3D](https://github.com/elalish/manifold) | Strong candidate for robust mesh Booleans; its project offers C++, Python, JS/WASM and Rust ecosystem bindings. | Not selected: native packaging conflicts with the existing CGO-disabled static build. |
| [meshbool](https://github.com/unixpickle/meshbool) / [model3d](https://github.com/unixpickle/model3d) | Pure-Go triangle-mesh Boolean backend and topology utilities, pinned in `go.mod`. | Selected at `meshbool v0.1.14` / `model3d v0.4.20` to retain headless, CGO-free Docker deployment. Boolean limits cap each input at 100,000 faces and output at 200,000 faces/fragments. |
| [Shapely](https://shapely.readthedocs.io/en/stable/) | GEOS-backed 2D computational geometry, useful for planar profiles/sections, not a 3D mesh Boolean kernel. | Defer until a concrete planar operation needs it. |
| [SciPy](https://docs.scipy.org/doc/scipy/) | Python scientific algorithms; unnecessary for the current deterministic triangle metrics. | Do not add now. |
| [CadQuery / OpenCASCADE](https://cadquery.readthedocs.io/en/latest/) | Parametric boundary-representation CAD and export; native kernel and packaging increase image/build complexity. | Future option for true CAD fillets, chamfers and analytic surfaces, not required for mesh-core work. |
| [PyVista / VTK](https://docs.pyvista.org/) | Python visualization/mesh-analysis layer over VTK. | Defer until rendering is implemented and its image/runtime cost is measured. |

No NumPy, Trimesh, Shapely, Python, CGO, CAD kernel or visualization runtime
is added. Polygon validation and triangulation are implemented in Go. The
existing headless Docker build remains CGO-disabled; the worker is the same
binary in a private temporary directory.

## Implemented increment

`internal/geometry` is a Go mesh core with pinned Boolean dependencies:

- Validated finite vertices and indexed triangular faces.
- Bounds, triangle surface area, signed tetrahedral volume and centroid.
- Boundary/non-manifold edge counts, edge-winding consistency, Euler
  characteristic and edge-connected surface component counts.
- Closed-mesh volume is reported only when closure, edge-manifoldness,
  consistent winding, non-degenerate triangles and consistent disconnected
  component signs support it. Otherwise `volume_mm3` is `null` and
  `volume_status` identifies why it is unknown.
- Box, cylinder, cone/frustum, UV-sphere, wedge and polygon extrusion
  constructors. Extrusions support simple concave outer profiles and optional
  non-touching inner profiles. Invalid, degenerate, self-intersecting or
  overlapping rings are rejected. Winding is normalized during triangulation.
- 3MF-style affine transforms, including reflection. Reflection reverses face
  winding to preserve outward orientation.
- Boolean union, difference and intersection using `meshbool`; Boolean inputs
  must be closed, edge-manifold, consistently oriented, non-degenerate and
  positive-volume, and are checked for self-intersections using `model3d`.
  Results are independently inspected and rejected for invalid topology,
  empty output or resource-limit violations. No silent repair occurs.
- Exact expanded object/instance extraction from bounded Library 3MF archives,
  reusing nested-component and build-instance transform logic.
- A declarative preview plan with intermediate references, multiple sources,
  local/global affine transformations, source/plan/engine-configuration hashes,
  validation reports and structured blockers.
- An ephemeral child-process worker for mesh work. Parent cancellation and
  timeout terminate the child; source staging is private and temporary. The
  worker uses `GOMEMLIMIT` as a **soft** Go heap target, not a hard RSS cap.
  Backend face caps and configurable mesh/source limits are additional bounds.
- Context cancellation while parsing or traversing faces; native Boolean
  work is bounded externally by terminating the worker process.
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
surfaces. Area and volume zero tolerances are `1e-12 mm²` and `1e-12 mm³`;
polygon area tolerance is `1e-12 mm²`. Circular surfaces are inscribed
polygons: for radius `r` and `n` segments, maximum radial deviation is
`r * (1 - cos(pi/n))`; sphere UV tessellation is controlled by its slices and
stacks and likewise approximates a sphere. These settings are explicit in the
plan. The geometry hash is SHA-256 over the canonical vertex and triangle counts,
sorted canonical vertex coordinates, and oriented, cyclically normalized
triangles. Counts delimit the two sections and prevent ambiguous encodings. It
is stable for equivalent
index/face-order representations under this engine's float representation,
but is not promised across engine versions, platforms, or different
triangulations.

The checker distinguishes **computed** metrics (bounds, area, volume where
supported, centroid, surface components), **checked** predicates (finite
coordinates, face indices, degeneracy, closure, edge-manifoldness and winding;
plus `model3d` self-intersection/topology checks on Boolean inputs/outputs),
**approximated** curved surfaces (tessellated cylinders, cones and spheres),
**unsupported** proofs (complete vertex-manifoldness, self-intersections for
ordinary non-Boolean bodies, fit, printability and mechanical strength), and
**unknown** results (for example volume when shell evidence is ambiguous).
A successful Boolean is not a mechanical, fit or safety certificate.

General inspection withholds volume for open, non-manifold, inconsistently
oriented, degenerate or ambiguously nested shells. Boolean-validated results
may contain oppositely oriented cavity shells; signed shell volumes are
combined, and preview `components` reports positive-volume solid shells while
`topology.surface_components` reports edge-connected surfaces. These counts
are intentionally distinct. Topology uses shared vertex indices; it does not
weld coincident vertices or prove vertex manifoldness.

`preview_geometry_edit` and `get_geometry_capabilities` are read-only. The
preview downloads Library sources with exact IDs, hashes their bytes, runs the
actual mesh plan and returns geometry metrics without creating, changing or
deleting Library files. It does not write an output 3MF. No `apply` tool,
durable geometry job, render output, mesh repair, simplification, offsets,
fillets or chamfers are included.

## Plan operations

The MCP input has `sources`, `operations` and a final `result` reference.
Every operation has an `op` discriminator and a unique `output` reference;
each operation validates its own required fields and rejects unknown
operations or references. Transformations and Booleans refer only to outputs
already computed in the plan.

| `op` | Required fields / behavior |
| --- | --- |
| `import_body` | `source`, exact `object_id`, zero-based `instance_id`; optional edge-connected `component_index`. Imports the complete triangulated instance from a Library 3MF in global model mm. |
| `create_box` | `size_mm`, `center_mm`. |
| `create_cylinder` | `radius_mm`, `height_mm`, `segments` (3–2048); optional `origin_mm`. Axis is +Z. |
| `create_cone` | `base_radius_mm`, `height_mm`, `segments` (3–2048); optional `top_radius_mm` (0 by default), `origin_mm`. Axis is +Z. |
| `create_sphere` | `radius_mm`, `slices` (3–512), `stacks` (2–256), `center_mm`. |
| `create_wedge` | `size_mm`, optional `origin_mm`; sloped surface rises along +X. |
| `create_extrusion` | Closed `outer` contour, up to 128 optional `holes`, 2,048 total contour vertices, `height_mm`, optional `origin_mm`; extrudes along +Z. |
| `translate` | `input`, `translation_mm`. |
| `rotate` | `input`, `axis`, `angle_degrees`, `pivot_mm`. |
| `scale` | `input`, `scale`, `pivot_mm`; non-zero factors only. |
| `mirror` | `input`, `mirror_axis` (`x`, `y`, or `z`), `pivot_mm`; face winding is corrected. |
| `transform` | `input`, 12-value 3MF-compatible affine `matrix`. Singular/non-finite matrices are rejected. |
| `boolean_union` | At least two `inputs`; performs geometric union, not mesh concatenation. |
| `boolean_difference` | First input is the base; remaining inputs are subtractors. |
| `boolean_intersection` | At least two `inputs`. |

Transform operations accept `coordinate_space: "global"` (default) or
`"local"`. Operation order is the list order. Boolean requirements are
available as `requirements`: `require_single_component`,
`require_closed_mesh`, `require_positive_volume`, `minimum_volume_mm3`, and
`maximum_volume_mm3`. Component requirements mean solid components, whereas
the detailed topology report separately retains surface-shell counts.
Unsatisfied requirements return a `blocked` preview with a structured error
code and message.

## Geometry preview limits

The following variables are read at startup; invalid values fail startup.
The cap shown is the maximum configurable value, not necessarily a recommended
NAS setting.

| Variable | Default | Maximum |
| --- | ---: | ---: |
| `MCP_GEOMETRY_MAX_SOURCES` | 4 | 8 |
| `MCP_GEOMETRY_MAX_OPERATIONS` | 32 | 64 |
| `MCP_GEOMETRY_MAX_BODIES` | 32 | 128 |
| `MCP_GEOMETRY_MAX_VERTICES` | 200,000 | 1,000,000 |
| `MCP_GEOMETRY_MAX_FACES` | 300,000 | 2,000,000 |
| `MCP_GEOMETRY_MAX_BYTES` | 64 MiB | 512 MiB |
| `MCP_GEOMETRY_MAX_TEMP_BYTES` | 128 MiB | 512 MiB |
| `MCP_GEOMETRY_MAX_RUNTIME_SECONDS` | 60 | 100 |
| `MCP_GEOMETRY_MAX_PARALLELISM` | 1 | 4 |
| `MCP_GEOMETRY_WORKER_MEMORY_MB` | 512 MiB soft heap target | 2,048 MiB |

The Boolean backend separately limits each input to 100,000 faces and results
to 200,000 faces/fragments. Configured parallelism gates worker processes.
The worker's Go memory target is soft: OS-level RSS is not capped. Source
archives remain subject to existing ZIP, expanded-byte, XML, and transfer
guards. Staged source files are private, hash-verified and removed after the
request. Runtime applies to worker execution; source download/staging time is
not included in reported `elapsed_ms`.

## Future phases

1. **Transactional 3MF integration:** preview-bound 3MF export, safe
   metadata handling, destination collision checks and independent readback.
   This is intentionally not part of this release.
2. **Rendering:** headless views and sections generated from actual meshes.
3. **Mechanical interfaces:** preserve exact mating geometry and implement
   clearance/interference and assembly-path checks.
4. **Analytical estimates:** explicitly assumed load/moment estimates.
   FEM and material-strength claims remain separate work.

Use synthetic fixtures first. The Sunlu Wallholder workflow remains a later
live integration test: resolve IDs from the installation and actual mounting
geometry at test time. Design weight, moment and printer-envelope goals do
not prove strength, fit or printability.
