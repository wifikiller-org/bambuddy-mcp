# MCP tools

Version 0.32.0 adds two read-only geometry tools without removing existing
tools. `get_server_info` reports
the exact runtime list and count, local-preset read evidence and configured
write mode. It does not log in or attempt writes; write permissions remain
`unverified`.

Both camera image tools accept optional `include_base64` (boolean, default
false). Only true adds `base64` (standard Base64 string, no data-URI prefix)
to structuredContent and text metadata. Native Image Content remains
unchanged. See [camera client examples, evidence and limits](cameras.md#tools-and-frame-evidence).

- `assign_spool_k_profile`
- `compare_job_report`
- `compare_model_settings`
- `compare_settings`
- `create_folder`
- `create_spool`
- `delete_file`
- `delete_folder` (read-only checks; safe delete unsupported)
- `export_3mf`
- `get_layer_preview`
- `get_layer_statistics`
- `get_local_filament_profile`
- `get_plate_preview`
- `get_printer_configuration`
- `get_printer_status`
- `get_printer_storage`
- `list_cameras`
- `get_camera_status`
- `get_camera_snapshot`
- `analyze_camera_image`
- `list_printer_files`
- `analyze_printer_storage`
- `cleanup_printer_storage` (blocked dry-run only; execution unsupported)
- `get_server_info`
- `get_slice_report`
- `get_slice_status`
- `recover_slice_journal`
- `get_spool`
- `import_3mf`
- `inspect_3mf`
- `inspect_geometry`
- `get_geometry_capabilities`
- `preview_geometry_edit`
- `inspect_model_settings`
- `inspect_project_instances`
- `list_ams_slots`
- `list_filament_profiles`
- `list_files`
- `list_folders`
- `list_printer_k_profiles`
- `list_printers`
- `list_profile_defaults`
- `list_profiles`
- `list_spool_filament_presets`
- `list_spool_k_profiles`
- `list_spools`
- `move_file`
- `patch_3mf_settings`
- `patch_model_settings`
- `patch_auto_arrange`
- `patch_instance_duplication`
- `patch_instance_transform`
- `patch_project_plate`
- `preview_3mf_changes`
- `preview_ams_assignment`
- `preview_filament_profile_attachment`
- `preview_model_settings_changes`
- `preview_auto_arrange`
- `preview_empty_folder_cleanup`
- `preview_instance_duplication`
- `preview_instance_transform`
- `preview_project_plate_change`
- `rename_file`
- `rename_folder`
- `resolve_spool_filament_profile`
- `save_local_filament_profile`
- `save_spool_as_profile_default`
- `search_spools`
- `set_spool_filament_preset`
- `slice_model`
- `update_spool`
- `update_spool_weight`
- `update_spool_weights_batch`
- `validate_3mf`
- `validate_ams_mapping`
- `validate_filament_profile_import`
- `validate_slice_filament_profiles`
- `validate_sequential_print`
- `validate_project_geometry`
- `verify_filament_profile_import`

## Geometry inspection

`inspect_geometry` takes an exact library file or job `id` and preserves its
existing dimensions, five XY section samples and vertical circular-bore
candidates. Each returned build instance additionally has:

- `object_id` and zero-based `instance_id` (plus `build_index`) for identifying
  the exact expanded instance.
- `coordinate_system: "global_model_mm"` and transformed bounds.
- `mesh_inspection.status` and, when computed, `metrics` including face/edge
  counts, boundary and non-manifold edges, edge-connected surface components,
  edge winding, Euler characteristic, surface area, volume status and
  centroid method.

Volume is not asserted for open, non-manifold, inconsistently oriented,
degenerate or ambiguous mixed-shell meshes. Topology uses shared vertex
indices; it does not weld coincident vertices or prove vertex manifoldness.
Values are mesh-derived, not analytic CAD results. `MCP_GEOMETRY_MAX_FACES`
defaults to 300,000 (maximum 2,000,000); over-limit instances retain the prior
dimensions/sections and report an explicit topology skip.

Example read-only request:

```json
{"id":123}
```

## Geometry editing preview

`get_geometry_capabilities` describes the implemented engine version,
operations, primitive parameters, transform spaces, pinned library versions,
Boolean backend, validation coverage, limits, hashes and the explicit
`persistence_supported: false` boundary.

`preview_geometry_edit` accepts:

- `sources`: 1–4 exact `{ "ref": "...", "library_id": 123 }` Library files.
- `operations`: 1–32 ordered operations, each with a unique `output` and an
  `op` discriminator. Operations reference only earlier outputs.
- `result`: the output reference whose metrics should be returned.

Imports require exact positive `object_id` and zero-based `instance_id`;
`component_index` optionally selects an edge-connected component of that
instance. Imported geometry is the full triangulated mesh in
`global_model_mm`; nested component transforms and mirrored instances are
expanded by the existing 3MF importer. `create_box` uses `size_mm` and
`center_mm`. `create_cylinder`, `create_cone`, `create_sphere`,
`create_wedge` and `create_extrusion` parameters are documented in the
[geometry engine reference](geometry-engine.md#plan-operations). Every
generated or imported body can be transformed by `translate`, `rotate`,
`scale`, `mirror` or a 12-value 3MF-compatible affine `transform`. Global
transforms are the default; set `coordinate_space: "local"` to compose in the
body's current frame.

`boolean_union`, `boolean_difference` and `boolean_intersection` take at least
two references under `inputs`. They calculate mesh Booleans rather than
concatenating surfaces. Optional `requirements` can require one solid
component, a closed mesh, positive volume, and minimum or maximum volume.
Boolean input/self-intersection checks and backend output topology checks may
reject an operation with structured blockers. Coplanar or otherwise
unsupported cases fail explicitly; no mesh repair or bounding-box fallback is
performed.

Synthetic example: two overlapping 10 mm cubes should produce a 1,500 mm³
union. This example does not call BamBuddy or mutate a Library file:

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

An import example uses runtime IDs resolved from the user's installation; the
values below are placeholders:

```json
{
  "sources":[{"ref":"mount","library_id":123}],
  "operations":[{"op":"import_body","source":"mount","object_id":2,"instance_id":0,"output":"original_body"}],
  "result":"original_body"
}
```

The result includes source SHA-256 values, canonical plan and engine-config
hashes, per-operation statuses/validation, output geometry hash, dimensions,
bounds, vertex/face counts, mesh-derived volume/area/centroid, components,
topology, warnings and blockers. Hash reproducibility is limited to the
documented engine representation; cross-version/platform stability is not
claimed. Curved primitives are tessellated approximations. The geometry
checker does not prove complete vertex-manifoldness, mechanical strength, fit
or printability.

Geometry preview is fully read-only to BamBuddy: it only downloads source
files and stages them in a private temporary directory for an isolated worker.
It never creates, changes or deletes Library files and returns no output mesh
arrays or 3MF. Worker timeout/cancellation kills the child; the configured
memory target is a soft Go heap target, not a hard OS RSS limit. See
[geometry limits and implementation details](geometry-engine.md).

See [managed library operations](library-folders.md#renames-and-cleanup)
for tool arguments, dry-run examples, named output and capability states.

## Printer SD / external storage

See [printer storage](printer-storage.md) for all parameters, output semantics,
the complete review/authorization example and verified upstream dependencies.
All four tools use the existing BamBuddy API key. The first three are read-only.
Cleanup defaults to a read-only, empty, blocked plan; `execute: true` always
returns an MCP error with `data.error.code`, never a successful cleanup.
The server has no printer-file DELETE transport or enabled deletion allowlist.
`get_server_info.printer_storage` reports this limitation without contacting
the printer. No firmware/model is certified for destructive execution.

## Manual spool weighing

`update_spool_weight` requires the exact `id` of an active native BamBuddy
spool and exactly one of `gross_weight` and `remaining_weight`, in grams.
With gross input, remaining filament is gross minus empty-spool weight minus
optional `accessory_weight`. Accessories are not stored. Omit `core_weight`
to reuse the stored tare; pass it in whole grams to correct it explicitly.
Negative values or net values above the spool's nominal fill are errors.

Example (fixture values, no write):

```json
{"id":42,"gross_weight":650.5,"core_weight":190,"accessory_weight":12.5,"expected_remaining_weight":600,"dry_run":true}
```

`expected_remaining_weight` compares against the stored remaining amount
before applying changes (within 0.000001 g). Each write rechecks the spool
after preflight. BamBuddy 1.3.2 has no conditional weight PATCH: a separate
client can still write between the final GET and PATCH. Avoid parallel
inventory edits during weighing.

A successful write reports `status: "verified"` with observed lock and
remaining weight, tare, before/after comparison, and `readback_verified: true`.
A dry-run reports `status: "dry_run"` without claiming a post-write lock
or readback. An error includes a message and `write_attempted`; if a PATCH
was attempted, read current state before retrying, even if the request
failed. The manual PATCH never unlocks a spool, resets the consumption
baseline or submits a SpoolBuddy scale reading.

`update_spool_weights_batch` takes `spools` (1–32 distinct IDs, each with
the measurement fields above) and optional top-level `dry_run`.
It preflights the entire input before writing. Results retain input order:
`verified` (written and read back), `dry_run`, `error` (the stopping entry)
or `not_processed`. A batch is not transactional: verified items are not
rolled back, and a failed item with an attempted write may already have
changed. No write is retried automatically.

## Suppliers and purchase prices

These tools use the existing key with Read Status and Manage Inventory
permissions. They work with native BamBuddy inventory, not Spoolman spool IDs.

| Tool | Inputs and behavior |
|---|---|
| `list_suppliers` | List master records with native `spool_count` (includes archived references and Spoolman references). |
| `get_supplier` | Find one master by exact `id` in the native catalog. |
| `create_supplier` | Required `name`; optional `website`, `customer_number`, `note`. A duplicate name is rejected with the existing ID. |
| `update_supplier` | Exact master `id`, plus only fields to change. An empty string clears an optional field. Existing spool links remain attached. |
| `delete_supplier` | Exact master `id`, optional `dry_run`. Only an unreferenced supplier may be deleted. No links or spools are removed by MCP. |
| `list_spool_suppliers` | Exact spool `id`; returns full native link records, including for archived spools. |
| `assign_spool_supplier` | Exact `spool_id` and `supplier_id`, plus optional link or price data. Adds or updates the link; identical requests do not rewrite it. |
| `update_spool_supplier` | Same input as assign, but the link must already exist. |
| `remove_spool_supplier` | Exact `spool_id` and `supplier_id`. Removes only that link; leaves both master and spool, including the spool's existing cost. |
| `assign_spool_suppliers_batch` | `spools` contains 1–32 assign inputs with distinct spool IDs. Optional top-level `dry_run`. |

Link fields are `supplier_article_number`, `quoted_price_per_kg` (a
comparison quote in EUR/kg, **not** an actual purchase price),
`clear_quoted_price`, and `is_purchase_source`. Only one link can mark a
purchase source. To change it, explicitly demote or remove the old link
first; the tool never implicitly demotes another supplier. An empty
article number clears it. Archived spools cannot be changed.

For the actual cost, set `is_purchase_source: true` on the confirmed
supplier (or reuse the existing purchase source) and send
`gross_purchase_price_eur` as a decimal string, for example `"14.99"`.
Use only a documented per-spool EUR gross amount including charged VAT and
item discounts. Do not send net prices, guess a price, add shipping, or
allocate order discounts without a documented allocation. Omit the field
if unknown; this preserves the existing `cost_per_kg`. No VAT is inferred
or added by the server. A purchase price requires positive nominal fill;
zero nominal fill does not block link-only changes.

The tool divides the amount by original `label_weight` in kg and rounds
half up to two decimals using integer cents: `"14.99"` for 800 g yields
`18.74` EUR/kg. BamBuddy only stores the numeric `cost_per_kg` without a
currency tag; configure the inventory display for EUR. It does not store
the total purchase price, purchase date, invoice number, product link,
supplier email or country. The MCP does not put those in notes.

Batch dry-run shows planned changes without writing. Mutating batches
preflight all entries, recheck each spool before writing and stop at the
first error. Results are ordered: `verified`, `unchanged`, `dry_run`,
`error` or `not_processed`. A link replacement and a cost patch are distinct
writes. If only one succeeds, inspect `verified_steps` and `attempted_step`,
then read current state before retrying. No rollback or automatic retries.
Do not edit the same records concurrently; BamBuddy has no conditional
write for these endpoints. A native link replacement can regenerate link
IDs; identify links by `spool_id` plus `supplier_id`.

## Slicing and file transfer

`slice_model` forwards the source project's global `curr_bed_type` as
`bed_type` when applying spool-selected presets. A missing global value
keeps the selected process preset's default. Unknown names produce an MCP
error before submission. Legacy embedded-settings slicing reads the original
plate settings directly. Resolved filament references remain in slot order,
including repeated references.

For an export/reimport, pass the export's byte count as `expected_size` and
its digest as `expected_sha256` to `import_3mf`. These optional arguments
verify the downloaded payload before upload. The upload verifies the stored
bytes again using BamBuddy readback.

## Expanded process settings

For tree/support keys, automatic values, object scope, explicit batch
`model_changes`, filament positions and evidence limits, see the
[complete support parameter contract](support-settings.md). These additions
use the existing tools, not a separate parameter allowlist.

Raft and extended support fields use the same global editor, reconstruction
and slice-override allowlist, not new tools:

| Parameter | JSON input and slicer bounds |
| --- | --- |
| `raft_layers` | Integer 0-100; 0 disables raft |
| `raft_expansion` | Finite number >= 0 mm |
| `raft_contact_distance` | Finite number >= 0 mm |
| `raft_first_layer_density` | Number 10-100 percentage points; stored as `"90%"` |
| `raft_first_layer_expansion` | Finite number >= -1 mm; -1 means auto |
| `support_expansion` | Any finite number in mm; negative shrinks normal support |
| `support_object_first_layer_gap` | Number 0-10 mm |
| `support_remove_small_overhang` | Boolean |
| `support_critical_regions_only` | Boolean |
| `support_interface_not_for_body` | Boolean |
| `support_interface_loop_pattern` | Boolean |
| `support_bottom_interface_spacing` | Existing number 0-10 mm |

Booleans serialize as `"1"`/`"0"`. Inputs are never clamped or rounded.
No arbitrary upper bounds are added where the slicer defines none.
The density and expansion of the first raft layer also affect the first
support layer. Contact distance can be ignored for soluble interfaces.
Explicit requests record the process override group even when the value
is unchanged; previews mark these as `explicit_override_added`.
Other filament/printer override groups remain unchanged.

`preview_3mf_changes`, `patch_3mf_settings`, `preview_editable_project` and
`create_editable_project` share these rules. `inspect_3mf` reads all embedded
settings; `inspect_archive_3mf` includes them in its support group.
`slice_model` uses embedded settings with explicit filament references and
no resolution; in spool-resolution mode pass `process_overrides` explicitly.
`get_slice_status` compares source, result and each plate's G-code.

The shared process definitions also cover `print_sequence` (`by layer` or
`by object`), `timelapse_type` (`"0"` instant or `"1"` smooth),
`reduce_crossing_wall`, `wall_generator`, `wall_sequence`,
`elefant_foot_compensation`, `xy_contour_compensation`,
`xy_hole_compensation`, `fuzzy_skin`, `fuzzy_skin_point_distance` and
`fuzzy_skin_thickness`. Use `get_process_profile` for exact types, enums and
ranges. The definitions are based on Bambu Studio 02.09.01.70; the deployed
slicer version may be unavailable. Smooth timelapse and by-object sequence
are rejected together. An unspecified inherited setting is not proven safe.
In particular, prime-tower compatibility depends on actual extruders.

Slice readback compares requested overrides with each available G-code
configuration block and reports plate metadata differences and recorded
slicer warnings. If a selected or result sequence is known but its G-code
setting is missing, the sliced sequence remains unknown. Resolved preset
timelapse and sequence are checked together even without explicit overrides.
Conflicting plate and G-code sequences remain unknown, and slice warnings
consider plate metadata only for the selected plate.
For by-object slices, `gcode_object_order` compares per-plate
`OBJECT_ID` marker blocks with result instance and slice-label identities.
Interleaved blocks are reported as a failure; missing or ambiguous evidence is
unknown. Markers do not verify arbitrary custom G-code, extrusion or clearance.
Sequential auto-arrange previews are XY-only and non-writable; no toolhead,
rod or gantry collision-safe layout is automatically approved.

`validate_sequential_print` takes an exact `result_id`, optional `source_id`
and an optional `requested_sequence`. It independently reports result
plates, project/plate overrides, per-plate G-code configuration,
marker-block ordering, object overrides, native collision warnings and
geometric clearance. A sliced or damaged source does not stop result
validation. A specific slicer collision warning is
`collision_detected`; missing native collision evidence and all unperformed
geometric checks remain `unknown`. A `verified` sequence means only that the
requested sequence agrees with available project and G-code evidence; it does
not mean collision-free. See [sequential validation limits](plate-arrangement.md#sequential-printing-and-auto-arrange).

`recover_slice_journal` defaults to a read-only inspection. To mutate the
journal, pass `confirm: true` and the exact `expected_journal_sha256` from the
preview. It refuses uncertain submissions, active or identity-mismatched
jobs, possible result files and started file moves. Corrupt journals can only
be restored from a valid previewed backup using its exact
`restore_backup_sha256`. Details and examples are in
[slice journal recovery](slice-journal-recovery.md).

The earlier raft-specific object allowlist adds `raft_layers`,
`support_remove_small_overhang`, `support_expansion`,
`support_critical_regions_only` and `support_object_first_layer_gap`.
They are object options in the slicer's `PrintObjectConfig`, not part or plate
overrides. The tree and general support fields in the
[support contract](support-settings.md) also have object scope. Other
raft-specific additions remain global in the MCP interface; object-level
raft is not independently proven by a global G-code configuration block.

### Configuration evidence and raft paths

All fields above, plus `brim_type`, `brim_width` and `brim_object_gap`,
are checked when available in a complete G-code `CONFIG_BLOCK`.
`gcode_config` includes `project_embedded`, `result_embedded`, `matches`
(source versus G-code), `result_matches` (source versus result), and `state`:

- `verified`: source, result and G-code agree.
- `mismatch`: available evidence differs.
- `result_only`: result confirms the value but G-code evidence is missing.
- `gcode_only`: G-code agrees but result-setting evidence is unavailable.
- `unavailable`: neither result-setting nor G-code evidence is available.

Missing evidence never counts as G-code verification. In embedded mode
mismatches fail validation and missing required evidence keeps it unknown.
Preset-mode comparisons remain informational; explicit `process_overrides`
are separately enforced against G-code. Numbers, strings, scalar arrays and
booleans normalize semantically. Only known percentage fields equate a
number in percentage points with a percent-suffixed value.

`get_layer_statistics`, `get_layer_preview`, `get_slice_report.path_evidence`
and `inspect_archive_3mf` with `layer_statistics_plate` expose feature paths.
Marker layers include support-only layers; `model_layers` counts layers with
confirmed model extrusion. `first_model_extrusion_z_mm` uses commanded Z,
not the layer-comment height. Unknown features now count as other paths,
not confirmed model paths.

Bambu Studio 02.08.02.61 uses `Support` and `Support interface` for raft too.
`raft_evidence: "not_distinguishable_from_support"` leaves `raft_present`
unknown and does not invent raft heights or raft-only length. Only explicit
`Raft base`/`Raft interface` comments produce positive path evidence, purple
preview paths, `explicit_raft_marker_layers`, `explicit_raft_z_mm` and
`explicit_raft_path_mm`. These explicit-label tests are synthetic, not a claim
that the reviewed Bambu version emits those labels. Unsupported arcs make
lengths and first-extrusion evidence incomplete; see the returned notes.

The global preview and patch tools accept typed support options including
`enable_support`, `support_type`, `support_style`, `support_threshold_angle`,
`support_object_xy_distance`, the top and bottom Z gap, interface layers,
interface spacing and pattern, and `support_on_build_plate_only`. Types are
`normal(auto)`, `normal(manual)`, `tree(auto)` and `tree(manual)`. Styles are
`default`, `grid`, `snug`, `tree_slim`, `tree_strong`, `tree_hybrid` and
`tree_organic`.

Brim fields are `brim_type`, `brim_width`, and `brim_object_gap`. The seam
field is `seam_position`. Speed fields cover first-layer walls and infill,
walls, sparse and solid infill, top surfaces, supports and interfaces.
Acceleration fields cover normal printing, the first layer and outer walls.
Use numbers in mm, mm/s, mm/s², or degrees as applicable, and JSON booleans
for switches. Single-entry Bambu speed or acceleration arrays are preserved.
Multi-entry arrays require an explicit axis model and are currently rejected.

Object overrides follow the Bambu object scope, including supported seam,
brim and support fields. The part scope retains wall and infill settings
and adds supported wall, infill and top-surface speeds. First-layer speeds
and acceleration are global here. The slicer determines effective values.

The allowlists were checked against Bambu Studio 02.08.02.61
[configuration types](https://github.com/bambulab/BambuStudio/blob/v02.08.02.61/src/libslic3r/PrintConfig.cpp),
[3MF JSON encoding](https://github.com/bambulab/BambuStudio/blob/v02.08.02.61/src/libslic3r/Config.cpp),
and [object and part scope](https://github.com/bambulab/BambuStudio/blob/v02.08.02.61/src/slic3r/GUI/GUI_Factories.cpp).

## Project instances

`inspect_project_instances` reports the 3MF build index and transform, Bambu
object/instance IDs, plate membership, position, dimensions and mesh bounds.
Object IDs are the root resource IDs. Instance IDs are zero-based within an
object. Millimetre values include nested component transforms and unit
conversion. Bambu plate-local coordinates require supported plate metadata
and, for multi-plate files, the rectangular embedded build area. Euler angles
describe XYZ rotation for orthogonal, non-mirrored transforms.

Use `preview_instance_transform` with the exact `object_id` and `instance_id`
and a translation in workspace millimetres, a rotation about the instance
origin in workspace axes, or both. Rotation applies X, then Y, then Z.
Omit rotation (or pass three exact zeros) to preserve orientation and all
nine linear coefficients, including reflection, scaling and shear. For
example, translate an existing instance 12 mm in X and -5 mm in Y:

```json
{"id": 140, "target": {"object_id": 26, "instance_id": 0},
 "motion": {"translate_mm": {"x": 12, "y": -5, "z": 0}}}
```

3MF stores three rows of linear coefficients followed by `tx ty tz`; the
reader applies row vectors (`x' = x*m00 + y*m10 + z*m20 + tx`). The delta
is divided by the root unit's millimetre factor and added to `tx ty tz`.
On the same plate, a plate-local delta equals the workspace delta because
the plate origin is fixed. Preview adds `operation`, `determinant`,
`mirrored`, `sheared`, `linear_unchanged` and `orientation_unchanged`; the
`before` and `after` records contain both bounds and positions. Linear
coefficients compare bit for bit, and translated bounds and dimensions
are checked within an absolute `1e-7` mm. Singular, nonfinite and
numerically extreme transforms remain unsupported; nonzero rotation of
mirrored or sheared instances remains unsupported.

`patch_instance_transform` takes the same input, the preview SHA-256, a
distinct filename and the destination version folder ID. It returns the
stored copy identity and the recorded change and checks the original hash
again after the write. If the original readback fails or its hash differs,
the error identifies the verified copy by library ID. Inspect that copy
before retrying; do not automatically upload again. Known cached plate thumbnails
are removed together with their metadata and package references. The
edited project requires a fresh slice. Existing files are preserved.

## Instance duplication and auto-arrange in 0.18.0

`preview_instance_duplication` and `patch_instance_duplication` add copies of
one exact instance to an unsliced project. The copies share the object's
mesh, paint, parts, modifiers and settings, and get new Bambu instance IDs,
`identify_id` values and assemble entries. `preview_auto_arrange` and
`patch_auto_arrange` support three modes: arranging the printable instances
of a plate, maximizing the copies of one model, or placing a fixed count.
They test collisions and spacing on conservative bounding boxes or the XY
contours of the transformed meshes, so concave shapes can nest when the
contour strategy is used. They account for edge margin, exclusion
areas, brim/support allowances and a prime-tower reserve.

Previews are read-only and return a plan hash. Patches require the source
and plan hashes, refuse collisions and area violations, and save a distinct
file in a version folder. They verify the stored instances and the unchanged
source by readback. Parameters, units, defaults, the geometry model,
examples and the full maximum-occupancy workflow are in
[Instance duplication and plate arrangement](plate-arrangement.md).

## Plate layout and geometric validation

`preview_project_plate_change` and `patch_project_plate` support three
operations on an unsliced Bambu project:

- `add` takes a name and can optionally move a specified instance onto the
  new plate.
- `rename` takes the exact plate ID and a new name.
- `move_instance` takes the destination plate ID and the exact object and
  instance IDs. The instance keeps its plate-local position and orientation.

Writes require the preview's source SHA-256, a distinct filename and a version
folder. Adding plates can change the width of Bambu Studio's workspace grid.
The preview exposes the resulting workspace coordinate changes. Geometry
moves require ordered plate identities, a rectangular embedded bed and
unambiguous instance assignments. Known stale plate previews are cleared.

`validate_project_geometry` checks embedded rectangular bed and height
limits, exclusion rectangles and same-plate bounding-box overlap. You can
supply a minimum XY clearance. Wipe-tower checks use a matching recorded
first-layer footprint when available. The result marks unsupported conditions
as unknown and does not infer actual mesh collisions or toolpath clearances.
Pair coverage is reported as unknown above 256 instances.

### Slice result evidence in 0.11.1

- `preview_project_plate_change` accepts `{"change":{"operation":"normalize_bambu_layout"}}`
  with the source `id`. Use the same operation in `patch_project_plate` with
  the previewed SHA-256, exact destination folder and distinct filename.
  The operation adds the CLI layout marker to a validated, unsliced, multi-plate
  Bambu format 1 project with a matching embedded Bambu project version and no
  `Application` entry. It changes the main model metadata only. Existing
  application entries are preserved. Use a native Bambu Studio export for
  unsupported inputs.
- `slice_model` rejects a known multi-plate source without a recognized
  Bambu Studio application marker before POST. It also requires a readable
  layout with verifiable plate assignments and coordinate systems. `plate=0`
  requests all plates.
  An explicit positive plate selects one plate. The server still sends the
  source bed type for spool-aware slicing.
- `get_slice_status` preserves the BamBuddy `status`. A completed job adds
  `technical_status` and `result_validation.state` (`validated`, `failed`,
  or `unknown`). The companion `successful` is true, false, or null. Check
  this state before relying on the result. The object
  records expected and reported plates, failures and unresolved comparisons.
  The validator expects G-code for each selected nonempty plate, keeps empty
  project plates in the layout comparison for slice-all, and accepts project
  geometry for unselected plates in a single-plate export. It compares
  plate-local geometry and linear transforms, and supported explicit
  object/part overrides including extruder assignments. The journal retains
  the latest MCP submission's source expectation and BamBuddy job creation
  time across restarts. Earlier and
  external jobs can report consumption but have unknown structural status.
- `get_slice_status.data.result.filament_used_g` and `filament_used_mm`
  come from the result archive and can be null. The original job values
  appear under `bam_buddy_reported_filament_usage`. The fields
  `filament_usage` and `filament_usage_discrepancies` expose known totals,
  evidence sources, the complete position-grams sum when available, conflicting
  metadata and comparisons. No failed or
  indeterminate archive check causes a new slice or cleanup.
- `get_slice_report.filament_usage` exposes nullable grams and millimeters.
  Grams sum the independent plate weights when present, with a complete set
  of per-position weights as fallback. Millimeters sum the recorded meters
  per position per plate, converted to millimeters without rounding. Duplicate
  position IDs cannot be added twice. Estimates include support, purge and
  tower use to the extent recorded by the slicer. Legacy numeric fields
  remain for clients using the older schema. Use nullable `recorded_grams`,
  `recorded_meters` and `filament_usage` for missing-value detection.
- The parameter comparison reports source and result embedded values and
  source override group indices when the project declares the setting in
  `different_settings_to_system`. Object override maps and explicit
  M104/M109/M140/M190 setpoints are separate evidence. `process_profile`
  reports flattened process values when BamBuddy exposes them.
  `filament_profiles` reports ordered references and available local preset
  values. BamBuddy 1.3.2 does not expose flattened filament values through
  its process-only preset-values endpoint. A recorded value or a G-code
  setpoint does not establish actual temperatures or effective inherited settings.

## Native project tools in 0.12.0

See the [API coverage matrix and examples](native-project-api.md).

- `add_project_bom_item`
- `add_project_file`
- `add_project_folder`
- `add_project_print`
- `create_project`
- `create_project_folder`
- `create_project_from_template`
- `create_project_template`
- `delete_project`
- `delete_project_bom_item`
- `download_project_file`
- `export_project`
- `get_project`
- `get_project_cover`
- `get_project_file`
- `get_project_file_progress`
- `get_project_print_runs`
- `get_project_timeline`
- `import_project`
- `import_project_file`
- `list_project_bom`
- `list_project_files`
- `list_project_folders`
- `list_project_prints`
- `list_project_templates`
- `list_projects`
- `remove_project_cover`
- `remove_project_file`
- `remove_project_folder`
- `remove_project_print`
- `set_project_cover`
- `update_project`
- `update_project_bom_item`
- `update_project_file`
- `upload_project_file`

### Filament profile management in 0.13.0

| Tool | Purpose |
| --- | --- |
| `get_standard_filament_profile` | Read one exact standard ID or name and request authoritative Slicer values. |
| `clone_filament_profile` | Preview or create a local profile from an exact `standard`, `local`, `cloud` or `orca_cloud` ID. |
| `patch_local_filament_profile` | Preview or update supported parameters of one local profile from stored `/local-presets/{id}` settings and verify independent stored readback. |
| `delete_local_filament_profile` | Inspect spool and product references and verify deletion by local ID. |
| `set_spool_filament_presets_batch` | Check an exact printer/nozzle and filament reference against 1–32 spools before applying assignments individually. |

See the [filament API and deployment requirements](filament-management.md).

## Archive and reprint tools in 0.14.0

See [archive access, reconstruction and reprint workflow](archive-reprint.md).

| Tool | Purpose |
| --- | --- |
| `list_archives` | Search and page print archives by text, printer, project, dates, status and material. |
| `get_archive` | All archive metadata, planned vs recorded values, plates, filaments and SHA-256-identical library files. |
| `get_archive_print_runs` | Every recorded run of an archive. |
| `get_print_errors` | Current printer HMS faults and incomplete paginated notification evidence, optionally with exact archive/run context. See [diagnostic limitations](upstream-api.md#print-failure-diagnostics). |
| `get_archive_image` | Archive thumbnail, plate thumbnail or finish photo. |
| `inspect_archive_3mf` | Settings, profiles, objects, parts, modifiers, plates, transforms, painting, slice report and layer summary for `library`, `archive` or `archive_source`. |
| `preview_editable_project` | Read-only rebuild of a re-sliceable project, with optional object/plate selection, centering and settings changes. |
| `preview_merge_3mf_projects` | Read-only merge of 2–8 explicit sources; returns selections, ID and filament mappings, conflicts, bounds, destination checks and deterministic result hash when ready. |
| `preview_reconstruct_3mf_project` | Read-only rebuild of an editable project from a geometry source and a historical G-code 3MF settings source; returns settings evidence, filament and object mappings, blockers, hashes and destination checks. See [reconstruction](3mf-reconstruction.md). |
| `reconstruct_3mf_project` | Save the previewed reconstruction to a new Library file using geometry, settings and result hashes; verify readback and unchanged sources before an optional native project link. |
| `compare_sliced_gcode` | Read-only semantic comparison of two embedded plate G-code files with four documented classifications. |
| `merge_3mf_projects` | Save the previewed merge to a new Library file using ordered source and result hashes. Verify stored bytes, file name and folder before optional native project associations. See [inputs and limits](3mf-merge.md). |
| `create_editable_project` | Hash-checked, collision-checked, verified write of that project to a version folder. |
| `list_process_profiles` | Process profiles filtered by printer, nozzle and material name. |
| `get_process_profile` | Resolved process values and compatibility checks. |
| `compare_process_profiles` | Differences between two resolved process profiles. |
| `save_local_process_profile` | Preview or create/update a local process profile; verify stored settings and requested effective values separately. Uses [optional user authentication](deployment.md#optional-local-preset-write-authentication) when enabled. |
| `delete_local_process_profile` | Preview or delete a local process profile. |

## 0.14.1 slicing profile validation

`list_process_profiles` combines the unified catalog with direct local
`/local-presets/` process summaries, so newly created local IDs remain
addressable. Standard process IDs are exact profile names; for A1 the 0.2 mm
0.12 mm base is `0.12mm Draft @BBL A1 0.2 nozzle`, because no
`0.12mm Fine` A1 0.2 profile exists in the current Bambu catalog.

`slice_model` accepts an optional `bed_type` as the explicitly desired type.
It never infers the physically installed plate. A difference from embedded
project settings is reported as a warning. In embedded historical mode the
original bed type remains authoritative. Slice results validate the G-code
bed type, selected-profile bed temperatures and actual M140/M190 setpoints
where evidence is available. Quoted semicolon-separated filament names from
G-code are compared semantically with the ordered JSON profile array.

Changed: `preview_3mf_changes` and `patch_3mf_settings` accept
`filament_changes` per filament position and make `changes` optional; the
process allowlist adds all Bambu sparse infill patterns,
`internal_solid_infill_pattern`, `infill_wall_overlap`,
`support_base_pattern_spacing`, `bridge_speed` and the overhang speeds,
which object and part overrides also accept in their Bambu scope.
`slice_model` records embedded-settings mode, and `get_slice_status`
adds `sliced_objects`, `gcode_config` (per plate) and `additional_evidence`.

## Unreleased slicing preservation guard

`slice_model`'s `preserve_process_settings: true` requests full process
preservation while changing presets. Without a configured profile bundle it
fails before upstream access. With a bundle it resolves supported standard
machine and filament references, optionally resolves spools, and reads the
source for a **partial**, blocked preflight. It does not produce a complete
configuration diff or submit a slice. Omit `process` for preservation;
supplying it is rejected rather than replacing the original process. Normal
slicing still requires a valid process preset. The blocked result includes the
same JSON evidence in structured output and text content. Omitting the flag retains existing behavior;
preset mode must not be interpreted as full process preservation.
See the [BamBuddy 1.4.0 investigation](upstream-api.md#preserving-process-settings-while-retargeting-bambuddy-140).
