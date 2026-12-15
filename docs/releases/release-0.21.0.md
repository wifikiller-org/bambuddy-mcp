# 0.21.0 - Affine translations and bounded plate arrangement

## Changes

`preview_instance_transform` and `patch_instance_transform` use the same
archive-editing path. The previous path gated every edit on the Euler-angle
result, which is intentionally unavailable for mirrored or sheared
transforms. A translation now validates the affine transform independently
and adds `delta_mm / unit_scale` to the last three coefficients. The first
nine are preserved bit for bit, including signed zero, and the XML editor
preserves the original tokens for ordinary whitespace-separated attributes.
Nonzero rotation of mirrored or sheared instances is still unsupported.
The edited copy is validated, verified by byte readback and the original
SHA-256 is checked again after writing.

`preview_auto_arrange` now tries conservative bounds before contour search
in the default `arrange_existing` mode when rotation zero is allowed. A
clear existing multi-instance layout can be kept; otherwise the server
tries deterministic packing with allowances, spacing, margins and reserved
areas. A complete bounding-box result skips triangle projection both in
search and in independent final validation. Contour search is retained
for layouts where boxes do not suffice and for explicit `greedy_nesting`.
Mirrored and sheared instances in `arrange_existing` are translation-only.

An internal deadline can end during geometry preparation or projection,
not just during the placement loop. The server distinguishes it from an
external request ending. It validates available candidates before exposing
them as writable and reports `time_budget_exceeded` without a plan if no
candidate is available. Incomplete plans are not writable. See the
[arrangement guide](../plate-arrangement.md#preview_auto_arrange) for phase
timings, request and transport deadlines, strategy and geometry limits.
Footprint dilation checks cancellation during planning and validation.
Pass the preview's `plan_json` string unchanged to write an exact plan
without losing signed zero in JSON clients that normalize numbers.

No configuration changes, migration or catalog changes: **126 tools**.
Automatic multi-plate splitting, batches of arbitrary per-instance
changes and rotations of mirrored instances are not part of this release.
No production deployment or acceptance requests were run.

## Acceptance

Local checks passed on Go 1.25: focused affine/arrangement regressions,
full tests (including the production allowlist), race tests, vet,
dependency lock check and the Linux/amd64 image build. The synthetic fixtures
include the mirrored matrix and representative dimensions and allowances
without copying the production model.

### Before/after benchmark

Apple M4, darwin/arm64, Go 1.27.4, three iterations per case. The fixture
uses four or twelve initially overlapping instances sharing a cylindrical
mesh through a component reference on plate 3. Each run plans and applies
the result to an in-memory archive and independently validates it. The
test excludes HTTP, network, MCP serialization and response delivery.

```
go test ./internal/analysis -run '^$' -bench '^BenchmarkArrangeExisting$' -benchtime=3x -count=1
```

| Instances | Segments | No PNG (ms/op, before / after) | PNG (ms/op, before / after) | No PNG (MB allocated/op, before / after) |
| ---: | ---: | ---: | ---: | ---: |
| 4 | 12 | 7.3 / 2.1 | 15.3 / 12.8 | 4.0 / 1.8 |
| 4 | 2048 | 140.5 / 50.7 | 151.9 / 54.9 | 98.5 / 45.7 |
| 12 | 12 | 80.4 / 6.3 | 96.0 / 19.0 | 7.9 / 3.6 |
| 12 | 2048 | 356.3 / 48.8 | 380.9 / 64.6 | 191.6 / 75.7 |

For twelve complex instances without PNG, planning went from 279.7 to
17.7 ms and validation from 76.6 to 31.1 ms. The old planner expanded
geometry for inspection and again for contours, then projected every
rotation before trying a placement. It handled the search-loop deadline
but could propagate `context deadline exceeded` directly from projection.
Final evaluation applied the edits, expanded the geometry again and
recomputed contours. The bounds fast path avoids the planning and
validation projection passes for layouts it can certify. These figures
are not bounds or evidence of where production requests timed out.

### Pending deployment and operator MCP check

Run the following only with explicit production approval. Do not modify
the original, historical copies, existing slices, shared presets, AMS or
printer state.

1. After PR checks pass and a maintainer merges, deploy the resulting image
   using the [deployment guide](../deployment.md). Keep the existing
   authentication, API key, permissions and slice-state volume. Reconnect
   the MCP client and check `get_server_info`: require 0.21.0 and 126 tools.
2. Resolve the original and the working copy by exact Library ID. Read their
   source hashes, plates and instances. Identify the mirrored instance on
   plate 3 of the working copy by object ID and zero-based instance ID.
   Check its workspace matrix, plate position and bounds. Read the process
   and both filament profiles (white and blue). Confirm the A1 0.4 mm nozzle,
   0.16 mm layer height and Textured PEI settings; use the actual readback,
   not the historical workspace translation.
3. Compute `dx = 72 - current_plate_x` and `dy = 200 - current_plate_y`
   from the working copy. Preview that delta with Z=0 and no rotation. Require a
   negative determinant, bit-identical linear coefficients, unchanged Z
   and dimensions, and bounds shifted by the same XY delta. Check
   destination collisions. Only then patch with that preview's source hash
   and a distinct name in an exact managed version folder. Verify both the
   new ID/name/folder/hash and the unchanged source. Stop on ambiguity;
   never retry an uncertain write automatically.
4. Verify the exact object IDs against the source: four objects on plate 3
   and eight on plate 5. Preview each plate on the current
   verified copy with brim 8.1 mm (8 mm plus 0.1 mm gap), support allowance
   2 mm, min spacing 3 mm, edge margin 5 mm and no prime-tower reserve.
   Try rotation 0 at 2 mm resolution first. Inspect the actual clearances
   and retain orientation when possible. If two plates are insufficient,
   propose a third rather than forcing a placement. Apply only complete
   verified plans, with a fresh preview/hash before each dependent write.
5. Slice each exact new blue plate server-side, with output in the same
   version folder. Use A1 0.4 mm and the verified process/filament
   references. Pass explicit supported `process_overrides` for outer brim,
   width and gap, tree(auto) support and disabled prime tower. Validate the
   resolved Elegoo profile, blue `#0066FF`, flow 0.98, 8 mm³/s maximum
   volumetric speed and M140/M190 at 70 °C. Poll each exact job through
   `get_slice_status` until placement is verified.
6. For both sliced plates, check first-layer brim paths with
   `get_layer_statistics` and `get_layer_preview`. Check actual support
   paths, bed limits, G-code conflicts, omissions and all twelve objects
   across the final blue plates. The 2 mm planning allowance alone does
   not prove tree-support clearance. Report total time and material
   against the reference slice (52,708 s, 201.56 g). Compute absolute and percentage
   differences, and use the verified price per kg to compute cost
   difference; without such a price, report cost as unavailable.
7. Preserve all source files, historical slices and
   intermediate copies. Use a separate test tree for experiments. Do not
   start, stop, pause, resume, cancel or queue any print.
