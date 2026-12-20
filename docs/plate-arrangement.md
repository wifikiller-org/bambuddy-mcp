# Instance duplication and plate arrangement

[Back to the project](../README.md) · [Tool reference](mcp-tools.md) · [3MF workflows](3mf-workflows.md)

The IDs and filenames below are examples. Resolve the exact files, folders,
objects and instances in your own project before using any request.

Four tools, added in 0.18.0, duplicate model instances and arrange them on a
plate using their real XY contours:

| Tool | Kind | Purpose |
| --- | --- | --- |
| `preview_instance_duplication` | read-only | Plan additional copies of one instance or an explicitly positioned group |
| `patch_instance_duplication` | write | Save a previewed duplication as a new unsliced 3MF |
| `preview_auto_arrange` | read-only | Arrange existing instances, maximize copies or place a fixed count |
| `patch_auto_arrange` | write | Save a previewed arrangement as a new unsliced 3MF |

All four work on **unsliced** library 3MF projects. For a sliced source, first
create an editable copy with `preview_editable_project` /
`create_editable_project`. The tools never start, stop, pause, resume, cancel
or queue prints, never load filament and never calibrate.

## Geometry model

1. Every build item is expanded with its nested component transforms and
   unit conversion (the same 3MF reader as `inspect_project_instances`).
2. Every transformed triangle is projected onto XY. The projection is
   intersected with horizontal bands of height `resolution_mm` (default
   0.25 mm). Within each band the exact projected x-ranges of all triangles
   are united. This is the polygon union of the projected geometry,
   discretised only in Y. Concave notches, openings and through-holes stay
   free.
3. Brim, support and raft allowances are added by a conservative Euclidean
   offset of the footprint. `min_spacing_mm` is applied by a second offset.
   The offset widens each band by `sqrt(d² − g²)`, where `g` is the
   smallest vertical gap between bands, so it never under-estimates the
   distance.
4. Contour strategies test collisions and spacing between projected
   contours, with bounding boxes as a pre-filter. The automatic
   `arrange_existing` fast path can instead use conservative band envelopes
   of transformed bounding boxes without projecting triangles.
5. The usable area is the embedded printable area minus the edge margin.
   Bed exclusion areas, extended by the edge margin, and a prime-tower
   reserve, extended by the spacing, are obstacles.

All tests are conservative. A reported contact always means the band model
touches. The model never misses a real contact, up to float tolerances below
0.1 µm. The cost is up to one band height of over-estimation in Y.

The search places the instance origin (the 3MF build-transform translation)
at continuous X positions and at Y positions on the band grid. For each band
offset, it computes the exact free X intervals ("no-fit" intervals) for that
offset.

### Strategies

| Strategy | What it tries |
| --- | --- |
| `grid` | Regular rows and columns per rotation. The pitch comes from the contour, so a tab can nest into the next row's opening. |
| `staggered` | Rows offset by about half a pitch, which gives hexagonal packing for round parts. |
| `alternating` | Pairs of a rotation and its 180° counterpart. Pairs are ranked by the density of the row chain they form, which finds interlocking ("zipper") chains of C and U shapes. |
| `greedy_nesting` | Lowest-then-leftmost placement over all allowed rotations. It nests along existing contours and fixed instances. |
| `auto` (default) | All of the above, then the three best lattices are topped up with `greedy_nesting`. |

Lattice candidates try 8 × 8 origin phases. Each placed instance is checked
against the occupancy built so far, so lattice errors cannot produce
collisions. The selected layout is centred in the usable area when the
centred position still clears every fixed obstacle. Placements are then
ordered by row and X. The slicer still decides the actual travel order.

**Optimality.** Results are heuristic. `optimality` is `heuristic` unless one
of these applies:

- The requested `count` or `max_count` was reached (`requested_count_reached`).
- The 512-placement plan limit was reached without `max_count`
  (`placement_limit_reached`); more copies may fit.
- `arrange_existing` placed everything (`all_instances_placed`).
`area_bound_estimate` divides the usable area by the band footprint area.
It is an orientation figure, not a proven upper bound. No result is claimed
to be a proven global optimum.

**Determinism.** Identical inputs give identical plans and identical
`plan_sha256` when the search completes (`abort_reason: completed`). If the
time limit is hit (`abort_reason: time_limit`), the best plan found so far
is returned. This includes lattice phases that completed before the
deadline. It may differ between runs. Patch it with the exact `plan`
object.

## Common parameters

| Parameter | Unit | Default | Meaning |
| --- | --- | --- | --- |
| `id` | — | required | Unsliced library 3MF file ID |
| `printer_profile` | — | embedded | Exact printer preset name. It must equal the project's `printer_settings_id`, for example `Bambu Lab A1 0.4 nozzle`. A mismatch is refused. |
| `min_spacing_mm` | mm | 3 | Minimum XY gap between neighbouring footprints, after allowances. Range 0–50. |
| `edge_margin_mm` | mm | 5 | Free distance to the printable-area edge and around bed exclusion areas. Range 0–50. |
| `brim` | — | `auto` | `auto` uses project and per-object `brim_type`, `brim_width` and `brim_object_gap`. `no_brim` reserves nothing. `inner_only` reserves the full width plus gap, because it fills holes where other parts could nest. `auto_brim` reserves the full width. Other values are `none` and `explicit`. |
| `brim_mm` | mm | — | Brim allowance with `brim: explicit`, 0–30 |
| `support` | — | `auto` | `auto` reserves 2 mm when supports are enabled (project or object) plus `raft_expansion` (default 1.5 mm) when `raft_layers` > 0. Other values are `none` and `explicit`. |
| `support_margin_mm` | mm | — | Support/raft allowance with `support: explicit`, 0–30 |
| `prime_tower` | — | `auto` | `auto` reserves the tower when `enable_prime_tower` is not disabled and the project defines more than one filament. Other values are `reserve` and `ignore`. The reserve is placed at `wipe_tower_x/y` of the plate, with size `prime_tower_width` × depth plus `prime_tower_brim_width`, clipped to the printable area. Widths above 300 mm, brims above 50 mm and positions beyond ±10,000 mm are refused. |
| `prime_tower_depth_mm` | mm | `prime_tower_width` | Estimated tower depth (Y), 1–300 |
| `resolution_mm` | mm | 0.25 | Contour band height, 0.1–2. Smaller values are more precise and slower. |

The bed is the embedded `printable_area`, which must be rectangular. The
usable area is never taken as the nominal bed. For a Bambu Lab A1, the
nominal 256 × 256 mm bed becomes 246 × 246 mm with the default 5 mm margin,
before exclusions, tower and allowances. BamBuddy's
`/slicer/preset-values` endpoint only resolves process presets, so printer
geometry comes from the printer settings embedded in the project. These are
also the settings that embedded-settings slicing uses.

## Sequential printing and auto-arrange

For sequential ("by object") printing, `preview_auto_arrange` returns only an
XY candidate with `writable: false`; it does not calculate sequential clearance
or determine object order. Toolhead, rod, gantry, support and toolpath collisions
remain unknown. `patch_auto_arrange` and instance duplication refuse sequential
plans. Plate-level print sequence overrides take precedence.

`validate_sequential_print` is a read-only audit of an exact sliced result,
with an optional source comparison. It reports requested, embedded,
per-plate override, G-code and `OBJECT_ID` marker evidence separately,
along with recorded slicer warnings. A sliced or damaged source does not
prevent independent result checks. An explicit collision warning is reported
as `collision_detected`;
otherwise native collision and geometric clearance remain `unknown` for
by-object printing. Successful slicing or no warning is never clearance
evidence. The validator does not change the arrangement write guard.

## `preview_instance_duplication`

| Parameter | Meaning |
| --- | --- |
| `object_id`, `instance_id` | Exact template instance (`inspect_project_instances`) |
| `copies` | Additional copies, 1–200 |
| `plate_id` | Destination plate; defaults to the template's plate |
| `positions` | Optional list, one entry per copy: `{x_mm, y_mm, rotation_z_degrees}`. Coordinates are the plate-local position of the copy's origin; rotation is counter-clockwise relative to the template, ±360°. |
| `group` | Additional `{object_id, instance_id}` members; each must be unique, printable and on the anchor's plate. |
| `group_positions` | For a group, required instead of `positions`: exactly `copies + 1` anchor positions, the first for the original group and the rest for new sets. Each rotation applies to the whole group about the anchor. |

Without `positions`, copies keep the template rotation. They take the
lowest-then-leftmost contour-free positions on the destination plate. Every
printable instance already on that plate, including the template, is a
fixed obstacle. This proposal is deterministic and not time-limited.

For group duplication, positions are explicit: select centered coordinates
using the inspected geometry and preview's bounding-box and collision checks.
Members keep their relative offsets, Z positions, handedness and settings.
Mirrored nonsingular, unsheared transforms are supported for duplication and
Z rotation; sheared or singular templates are refused. The preview validates
all members, their allowances and other plate objects, not just the anchor.
The group counts in `duplication` describe selected members, not every
instance of each object. At most 512 placements are supported per plan.

The result reports `source_sha256` and `plan_sha256`, the full `plan`, and
`duplication.existing_instances`, `new_instances`, `total_instances`,
`unplaced_copies` and `proposed_instance_ids`. It also returns the
transforms and plate-local positions in `placements`, and bounds and
footprint areas in `instances`. Further fields are `collisions`,
`print_area_violations`, `min_spacing_lower_bound_mm`,
`geometry_validation`, the existing bounding-box `bounding_box_check`,
`warnings` and `writable`.
The validation's absolute `rotation_z_degrees` is null when the transform
has no unambiguous Euler rotation, including mirrored instances; the plan
still reports each applied `rotation_z_delta_degrees` and full transform.

```json
{"id": 140, "object_id": 2, "instance_id": 0, "copies": 3}
```

```json
{"id": 140, "object_id": 2, "instance_id": 0, "copies": 2,
 "positions": [{"x_mm": 60, "y_mm": 190, "rotation_z_degrees": 180},
               {"x_mm": 190, "y_mm": 190}],
 "min_spacing_mm": 4}
```

For example, if the second part is 25 mm to the right of the anchor and
both are 16 mm square, four centered sets on a 256 mm bed can be previewed
with:

```json
{"id": 140, "object_id": 2, "instance_id": 0, "copies": 3,
 "group": [{"object_id": 4, "instance_id": 0}],
 "group_positions": [{"x_mm": 75, "y_mm": 88}, {"x_mm": 156, "y_mm": 88},
                     {"x_mm": 75, "y_mm": 168}, {"x_mm": 156, "y_mm": 168}],
 "edge_margin_mm": 20, "min_spacing_mm": 3}
```

Coordinates must be chosen for the actual model; this example does not
establish that another model fits.

## `patch_instance_duplication`

Pass the same arguments as the preview, plus `expected_source_sha256`,
`expected_plan_sha256`, a distinct unsliced `filename` and the destination
version `folder_id`. The server performs these steps:

1. It downloads the source and checks its SHA-256.
2. It recomputes the deterministic plan and refuses a different
   `plan_sha256`, for example when copies or positions changed.
3. It refuses unplaced copies, collisions, spacing and area violations.
4. It writes the copies:
   - Each copy is a new `<build><item>` that references the existing object
     resource. Meshes, paint, parts, modifiers, filament assignments,
     support and object settings are shared rather than duplicated.
   - It adds a `model_instance` with the next zero-based `instance_id` and
     a unique `identify_id`, plus an `assemble_item` when the template has
     one.
   - Each copy gets a deterministic unique UUID.
   - Cached plate previews and their package references are removed.
5. It stores the copy with the existing verified upload. Collisions are
   checked, an existing file is never overwritten, and bytes are read back.
6. It re-reads instances, transforms and plates from the stored bytes and
   downloads the source again to confirm its SHA-256 is unchanged.

```json
{"id": 140, "object_id": 2, "instance_id": 0, "copies": 3,
 "expected_source_sha256": "<source_sha256>", "expected_plan_sha256": "<plan_sha256>",
 "filename": "ExampleTag_4x.3mf", "folder_id": 141}
```

## `preview_auto_arrange`

| Parameter | Meaning |
| --- | --- |
| `plate_id` | Exact plate to arrange |
| `mode` | `arrange_existing`, `maximize_copies` or `fixed_count` |
| `object_id`, `instance_id` | Template for `maximize_copies` and `fixed_count`; omit for `arrange_existing` |
| `count` | `fixed_count`: total printable instances of the model on the plate, including the template and any retained instances, 1–500 |
| `max_count` | `maximize_copies`: optional cap for the same total, 1–500. Without it, a plan stops at 512 placements. |
| `rotations_degrees` | Allowed Z rotations relative to the current orientation, in [0, 360). Default 0, 90, 180, 270. |
| `rotation_step_degrees` | Instead of the list: every multiple of the step, 5–180, for example 15 |
| `strategy` | `auto` (default), `grid`, `staggered`, `alternating` or `greedy_nesting`. For `arrange_existing`, `auto` with rotation 0 first tries retaining a clear multi-instance layout, then two-dimensional greedy packing of expanded bounding boxes without rotation. If that cannot place everything, it projects the contours. Use `greedy_nesting` to bypass bounding boxes and search the contours directly. |
| `max_duration_seconds` | Internal data preparation and search budget, default 20, range 1–90. Download, ZIP integrity verification, independent final validation and optional PNG rendering run outside this budget but still respect the request context. |
| `reference_sliced_file_id` | Optional sliced 3MF with exactly one instance of the model. Its recorded weight gives a linear filament estimate. |
| `include_top_view` | PNG top view, default true |

In `maximize_copies` and `fixed_count`, the template instance is moved to the
first placement and new copies are added. Every other instance on the plate
stays fixed. Other printable instances of the same object that stay fixed are
counted as `retained_instances` and included in `count`, `max_count` and
`instance_count`. A total that does not exceed them is refused. In
`arrange_existing`, every printable instance on the plate is planned; some
may be left in place. Non-printable instances stay fixed. Mirrored instances
support Z rotations; sheared instances are listed in
`search.translation_only_instances` and require 0 among the allowed rotations.

The result reports:

- `plan_sha256`, `plan`, `plan_json`, `source_sha256`, `printer_profile`, `area_source`,
  `printable_area_mm`, `plate_dimensions_mm`, `usable_area_mm` and
  `usable_area_mm2`.
- `instance_count`, `additional_copies` and `placements` (position, rotation
  and transform of each instance).
- `min_spacing_lower_bound_mm`, `area_utilization_percent` (footprint area
  divided by usable area) and `bounding_box_utilization_percent`.
- `collisions` and `print_area_violations`.
- `strategy`, `alternatives`, `computation_ms`, `abort_reason`,
  `optimality` and `optimality_note`, plus `search` with all search details.
- `status`, `total_duration_ms`, `search.phase_ms`, `warnings`,
  `filament_estimate` and `writable`. `complete_with_fallback` identifies a
  complete conservative bounding-box result; `geometry_validation` marks
  whether the evidence is bounding-box only. In that case the reported
  footprint area is an upper bound and the PNG shows box envelopes.

When the internal budget expires, the server reports `abort_reason:
time_limit`. A candidate already found is validated independently before it
can become writable; a partial placement is never writable. Without a
candidate, the response is `time_budget_exceeded` with no plan/hash. A
completed search without a candidate returns `no_feasible_layout`; it is
not a proof no layout exists. A cancelled external request is an error,
not a successful preview. Download and ZIP errors report their stage.
The BamBuddy HTTP client has a 90 s timeout and the MCP HTTP server a 120 s
write timeout; clients and reverse proxies can end an exchange earlier.
`max_duration_seconds` cannot extend any of those deadlines. Phase timings
do not include delivery to the client.

The PNG is a scale drawing of the plate. It shows footprints in colour,
brim/support allowances light, fixed instances grey, exclusion areas red and
the tower reserve orange. It is a geometric footprint, not a sliced layer
preview.

```json
{"id": 140, "plate_id": 1, "mode": "maximize_copies", "object_id": 2, "instance_id": 0,
 "printer_profile": "Bambu Lab A1 0.4 nozzle", "max_duration_seconds": 30,
 "reference_sliced_file_id": 102}
```

```json
{"id": 140, "plate_id": 1, "mode": "fixed_count", "object_id": 2, "instance_id": 0,
 "count": 12, "rotation_step_degrees": 15, "min_spacing_mm": 4}
```

```json
{"id": 140, "plate_id": 1, "mode": "arrange_existing", "brim": "explicit", "brim_mm": 3}
```

## `patch_auto_arrange`

There are two equivalent ways to call it:

- Pass the **same arguments as the preview**, plus `expected_source_sha256`,
  `expected_plan_sha256`, `filename` and `folder_id`. The server recomputes
  the plan and requires the identical hash, so it never silently writes a
  different arrangement. A time-limited preview may not reproduce; use the
  exact plan instead.
- Pass the **exact `plan_json` string** from the preview (with `id`, the two
  hashes, `filename` and `folder_id`, and no `mode`). Copy the string as-is:
  decoding and re-encoding its contents can lose a signed zero in a 3MF
  matrix. Alternatively, pass `plan` if your client preserves numeric
  values including signed zero. Do not pass both. The server recomputes the plan
  hash and the plate area from the current source. It checks identities,
  positions, rotations and transforms for consistency and rejects any
  modification.

Either way, the server refuses unsatisfied counts, collisions, spacing and
area violations, then writes the required copies and positions. The response
`instance_count` is read back from the stored file. It is the plate total of
the template's object, including retained instances, or every printable
plate instance for `arrange_existing`. It saves to
the version folder and verifies the stored instances, transforms and plates
and the unchanged source SHA-256 by readback. It never retries a write
automatically.

```json
{"id": 140, "plate_id": 1, "mode": "maximize_copies", "object_id": 2, "instance_id": 0,
 "printer_profile": "Bambu Lab A1 0.4 nozzle", "max_duration_seconds": 30,
 "expected_source_sha256": "<source_sha256>", "expected_plan_sha256": "<plan_sha256>",
 "filename": "ExampleTag_MaxCopies.3mf", "folder_id": 141}
```

## Workflow: maximum plate occupancy

Use an editable tag model and its matching single-part A1 slice as a
baseline. In this example the slice report gives 980 s and 4.15 g.
Use the values from your own report for comparison.

1. **Folders.** Use `list_folders` to find the project folder. Create or
   reuse the version subfolder `V2_MaxCopies` under it with `create_folder`
   (reuse an exact-name match; stop on ambiguity). Keep experiments in a
   separate test folder tree.
2. **Editable source.** To keep the A1 settings of the reference slice, run
   `preview_editable_project` / `create_editable_project` on it. Save
   `ExampleTag_A1.3mf` into the version folder. Alternatively, use the
   unsliced original if its embedded settings already target the A1.
3. **Inspect.** Run `inspect_project_instances` and `validate_project_geometry`
   on the editable file. Note `object_id` 2, `instance_id` 0 and plate 1.
4. **Preview.** Run `preview_auto_arrange` with `mode: maximize_copies`,
   `printer_profile: "Bambu Lab A1 0.4 nozzle"` and
   `reference_sliced_file_id` set to the baseline slice's Library ID.
   Review `instance_count`, `writable`,
   `warnings`, `alternatives` and the PNG. If needed, try
   `rotation_step_degrees: 15`, `fixed_count` with 12, 15 or 16, or a
   different spacing. Counts are geometric results, not guarantees.
5. **Write.** Run `patch_auto_arrange` with the preview hashes, filename
   `ExampleTag_MaxCopies.3mf` and the version folder ID. Record the
   new file ID.
6. **Validate.** Run `validate_3mf`, `inspect_project_instances` (count,
   positions, rotations, plate 1) and `validate_project_geometry` on the new
   file.
7. **Slice.** Run `slice_model` in embedded-settings mode. Use the A1 printer
   and process references from `list_profiles` and the same filament
   references, with no resolution and `plate: 1`. Set `folder_id` to the
   version folder. Do not change printer, filament or process parameters
   without asking.
8. **Poll** `get_slice_status` with the exact job ID until placement in the
   version folder is verified.
9. **Validate the result.** Use `validate_slice_filament_profiles` and
   `get_slice_report` on the sliced file. Check warnings, support and
   `outside` evidence, the prime tower and objects outside the plate.
10. **Compare.** Read the actual `total_seconds` and grams from the report.
    Seconds per piece is the plate seconds divided by `instance_count`;
    compare it with the single print (980 s, 4.15 g). Only the slice report
    gives print time. A multiplied single-print time is not a result.

Expected layout:

```
ExampleTag/
    V1/
        ExampleTag.3mf
        ExampleTag.gcode.3mf
    V2_MaxCopies/
        ExampleTag_MaxCopies.3mf
        ExampleTag_MaxCopies.gcode.3mf
```

On synthetic geometry approximating this tag (an open C of 65.5 × 70.9 mm
with a side tab), the defaults give these results: a plain grid places 9, a
contour-pitched grid 12, and the interlocking alternating chain 13. These
figures are heuristic test results on a synthetic model. They are not
predictions for the production mesh.

## Limitations

- Supports, brims (especially `auto_brim`), rafts and the prime-tower size
  are reserved as estimates. Only slicing establishes them. Every result
  requires slicing and slice-report validation.
- Rotations are about Z only. Mirrored or sheared instances can be moved
  without rotating in `arrange_existing`; they are not copy templates.
- This tool arranges one plate at a time. It does not create another plate
  or automatically split an overfull plate.
- Only rectangular printable areas and rectangular exclusion areas are
  supported. Printer geometry comes from the embedded project settings.
- The expanded 3MF limits of the existing reader apply, including 2,000,000
  expanded vertices per project.
- Results are heuristic. A time-limited search may return a different
  layout on another run; its exact plan can still be written.
