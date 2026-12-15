# BamBuddy MCP 0.18.0

## Changes

- **`preview_instance_duplication` / `patch_instance_duplication`** add copies
  of one exact instance to an unsliced project.
  - Copies are new build items that reference the existing object resource.
    Meshes, paint, parts, modifiers, filament assignments, support and
    object settings are shared and stay unchanged.
  - Each copy gets the next zero-based instance ID, a `model_instance` with
    a unique `identify_id`, an `assemble_item` when the template has one, and
    a deterministic unique UUID.
  - Positions are explicit (plate-local origin and Z rotation) or proposed
    lowest-then-leftmost by contour.
- **`preview_auto_arrange` / `patch_auto_arrange`** support three modes:
  `arrange_existing`, `maximize_copies` and `fixed_count`.
  - The geometry is the exact XY projection of every transformed mesh
    triangle, merged per 0.25 mm band. Spacing and allowances use
    conservative Euclidean offsets, so concave shapes can nest. Bounding
    boxes are only a pre-filter.
  - Strategies are grid with contour pitch, staggered rows, alternating
    180° pairs ranked by chain density (interlocking C/U chains) and
    bottom-left nesting. Allowed rotations are configurable, for example in
    15° steps.
  - Each search has a time limit and context cancellation. Searches are
    deterministic when they complete.
- The usable area comes from the embedded printer settings. It accounts for
  the edge margin, bed exclusion and wrapping areas, brim, support and raft
  allowances, and a prime-tower reserve. Sequential printing and a
  `printer_profile` that differs from the embedded `printer_settings_id`
  are refused.
- Previews return the plan and `plan_sha256`, counts, minimum spacing
  (lower bound), footprint and bounding-box utilization, alternatives,
  timing and abort reason, and an explicit optimality status. Results are
  heuristic unless the requested count is reached. Previews can also
  return a linear filament estimate from a single-copy reference slice and
  a scale PNG top view, which is not a sliced preview.
- Patches recompute the plan and require identical source and plan hashes.
  `patch_auto_arrange` alternatively accepts the exact plan. Patches refuse
  stale, modified or inconsistent plans, unsatisfied counts, collisions,
  spacing and area violations. They save a distinct file through the
  existing verified upload. They re-read the stored instances, transforms
  and plates and confirm that the source SHA-256 is unchanged. Writes are
  never retried automatically.
- Documentation: [Instance duplication and plate arrangement](../plate-arrangement.md).

Four tools were added. The server registers 126 tools (previously 122).

## Migration and configuration

- No configuration change, new dependency or new container is required.
  The geometry is implemented in Go with the standard library only.
- Refresh the client tool catalog after deployment.
- BamBuddy's `/slicer/preset-values` resolves only process presets, as
  verified against upstream `backend/app/api/routes/slicer_presets.py`.
  Printer bed geometry is therefore taken from the printer settings
  embedded in the project.

## Acceptance

Run in development (macOS, Go 1.27.4 with module language 1.25, synthetic
3MF fixtures, mock BamBuddy):

1. `go mod tidy` leaves `go.mod`/`go.sum` unchanged. `go vet ./...` and
   `go build ./...` succeed. All new and changed Go files are
   gofmt-clean. Files that were already unformatted on `main` are unchanged.
2. `go test ./...` and `go test -race -count=1 ./...` pass.
3. `docker build` of the image succeeds.
4. The production allowlist test lists 126 tools, and `get_server_info`
   reports the same count.
5. Unit and integration tests cover:
   - Duplication of one instance, of a second instance, and onto another
     plate.
   - Shared meshes and paint, unique `identify_id`s and UUIDs, assemble
     entries, and object filament assignment.
   - `PrepareSlice` acceptance of the result.
   - Rectangles: a 5 × 7 grid. Discs: 25 on a grid and at least 28
     staggered.
   - A concave C with an overlapping bounding box but a clear contour, and
     a real collision.
   - Spacing shortfall, area and edge-margin violations, exclusion areas,
     a 180 mm bed, brim and prime-tower reserves, and 15° rotations.
   - Retained same-model instances counted in totals, the 512-placement
     limit, `inner_only` brim reserves, allowance-aware validation
     pre-filtering, and results kept when the deadline expires.
   - Prime-tower reserves bounded and clipped to the bed (an oversized
     `prime_tower_width` is refused before rasterizing), and the patch
     `instance_count` read back as the stored plate total.
   - `arrange_existing` with three objects, an unsatisfiable fixed count,
     an oversized model, and sequential printing.
   - A printer profile mismatch, sliced and truncated sources, and invalid
     options.
   - Determinism, time limit and cancellation.
   - Stale source and plan hashes, tampered and inconsistent plans, a
     widened area and a colliding plan.
   - A denied upload, a byte-readback mismatch and a source that changes
     after the write.
6. On a synthetic open C with a side tab (65.5 × 70.9 mm) on a 256 mm bed
   with 3 mm spacing and a 5 mm margin, a plain grid placed 9. The
   contour-pitched grid placed 12 and the alternating chain 13, which
   passed independent validation. These are heuristic results on synthetic
   geometry.

Required in production (not run here):

1. Deploy the image and confirm with `get_server_info` that the version is
   0.18.0 and 126 tools are registered. Refresh the ChatGPT connector.
2. Create an editable copy of the A1 reference slice or use the compatible
   unsliced original in a dedicated test version folder. Follow the workflow in
   [Instance duplication and plate arrangement](../plate-arrangement.md#workflow-maximum-plate-occupancy).
   Run preview, patch, validation, `slice_model`, `get_slice_status` and
   `get_slice_report`.
3. Confirm the slice report has no objects outside the plate and check the
   support, brim and prime-tower evidence. Compare the actual seconds and
   grams per piece with the single print (980 s, 4.15 g).
4. Uploads and slicing require separate approval. No print is started.
