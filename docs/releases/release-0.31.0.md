# 0.31.0 - Headless geometry core and mesh inspection

## Changes

`internal/geometry` adds finite/index validation, mesh topology and
mesh-derived bounds, surface area, guarded closed volume and centroid
measurements. It also provides box, cylinder, cone, UV-sphere and simple
polygon-extrusion constructors, plus affine transformation with reflection
winding correction.

The existing read-only `inspect_geometry` tool now includes exact build
instance identity and topology/mass-property evidence in global model
millimetres. Existing dimensions and section/bore-candidate results are
retained. Topology and volume are not reported as established when their
preconditions are not met. A configurable face limit leaves the previous
measurements available while explicitly skipping the additional topology work.

No dependency, Docker-image, CI, API-key, migration or tool-catalog changes
are required. The Docker image remains a headless CGO-disabled Go binary.
There is no geometry write/apply path, 3MF export for constructed meshes,
Boolean backend, rendering or persistent geometry job yet.

## Acceptance

- Completed: `gofmt` on changed Go files; targeted
  `go test ./internal/geometry ./internal/analysis ./cmd/server`;
  `go test -race ./...`; `go vet ./...`; `go mod tidy -diff`; and
  `git diff --check`.
- Still required: live BamBuddy/Bambu Studio compatibility and slicing checks.
- Synthetic tests cover primitive measures/topology, concave extrusion,
  invalid/self-intersecting geometry, open and disconnected meshes, reflection,
  translation stability, cancellation, exact build-instance identity and
  explicit face-limit behavior.
- No production 3MF files are added to the repository. No production Library
  write or slicing test is performed.

## Migration and known limitations

`inspect_geometry` adds fields and warnings without removing its prior fields.
The new `MCP_GEOMETRY_MAX_FACES` defaults to 300,000 and has a hard maximum of
2,000,000. Existing configurations need no change. Above the configured limit,
dimensions and section sampling remain available; the new topology report is
explicitly marked as skipped.

The topology pass does not weld coincident vertices, prove vertex
manifoldness, or detect self-intersections. Mesh volume is withheld when
closure, edge manifoldness, face winding, degenerate faces or disconnected
shell signs are ambiguous. Primitive constructors are internal only; Boolean
operations, repair, simplification, offset, fillet, chamfer, 3MF writing and
rendering are unsupported in this release.
