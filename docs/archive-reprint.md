# Archive access, project reconstruction and reprint workflow (0.14.0)

## BamBuddy API used

All routes are read-only except the existing verified library upload. Sources:
[archive routes](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/archives.py),
[archive schema](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/schemas/archive.py),
[print log schema](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/schemas/print_log.py),
[library routes](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/library.py),
[Slicer preset routes](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/slicer_presets.py) and
[local preset routes](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/local_presets.py).

| MCP tool | BamBuddy route | Permission (API key acts as its owner) | Notes |
| --- | --- | --- | --- |
| `list_archives` | GET `/archives/` (`printer_id`, `project_id`, `date_from`, `date_to`, `limit`, `offset`), GET `/archives/search` (`q`, `printer_id`, `project_id`, `status`, `limit`, `offset`) | `archives:read_own`/`read_all`, printer scope | Upstream orders the list newest first and search by relevance. Status (list only), material and sorting apply to the returned page. |
| `get_archive` | GET `/archives/{id}`, `/archives/{id}/plates`, `/archives/{id}/filament-requirements`, `/library/folders/by-archive/{id}`, `/library/files…`, `/library/files/{id}` | Archive and library read | Rejects a merged alias. Library links are exact SHA-256 matches. |
| `get_archive_print_runs` | GET `/archives/{id}/runs` | Archive read | Newest first. |
| `get_archive_image` | GET `/archives/{id}/thumbnail`, `/plate-thumbnail/{n}`, `/photos/{file}` | Archive read (header API key) | Photos must be listed on the archive. |
| `inspect_archive_3mf`, editable project tools | GET `/archives/{id}/download`, `/archives/{id}/source`, `/library/files/{id}/download` | Archive or library read | The archive download must match `content_hash`. |
| `create_editable_project` | POST `/library/files?folder_id=` plus readback | Library upload | Existing verified upload path. |
| Process profile tools | GET `/slicer/presets`, `/slicer/preset-values?slot=process`, `/local-presets/{id}`; POST/PUT/DELETE `/local-presets/` | Library upload (values); `settings:update` (writes) | API keys cannot hold `settings:update` in 1.3.2. |

From 0.14.1, listing also reads `/local-presets/` summaries to keep numeric
local process IDs available if the unified catalog omits or lags them.

ID namespaces are never mixed: `archive_id` is a print archive, `library`
`source_id` is a library file, `slice_model` returns a slice job ID, and
`object_id`/`instance_id` are only valid for the exact file (and SHA-256) they
were read from. The tools take an explicit `source_type` (`library`, `archive`
or `archive_source`).

### Data BamBuddy does not provide

- Measured nozzle and bed temperatures and manual changes during a print.
  `get_archive` marks them unavailable. G-code setpoints (`M104/M109/M140/M190`)
  remain planned values.
- Consistent run scopes on the archive record. `get_archive` groups
  `recorded_print_values` into `latest_run` (status, times, verdict),
  `first_run` (energy) and `all_runs_aggregate` (`total_*` values).
- A numeric rating. `user_verdict` (good/reject) and `is_favorite` are reported.
- A direct archive-to-library link. `get_archive` reads library files that are
  linked by folder, project or base filename and compares their stored SHA-256
  with the archive `content_hash`. Only identical bytes count as a match.

## Reconstructing an editable project

`preview_editable_project` and `create_editable_project` accept a sliced
library 3MF, a 3MF with embedded G-code, a print archive or an already
editable library 3MF.

Removed, as written by Bambu Studio 02.08.02.61 only for valid slice results
([bbs_3mf.cpp](https://github.com/bambulab/BambuStudio/blob/v02.08.02.61/src/libslic3r/Format/bbs_3mf.cpp)):

| Member or reference | Reason |
| --- | --- |
| `Metadata/plate_N.gcode`, `.gcode.gz` | Toolpath of the previous slice |
| `Metadata/plate_N.gcode.md5` | Checksum of the removed G-code |
| `Metadata/slice_info.config` | Slice report: estimates, filament use, warnings, object labels |
| `gcode_file` plate metadata in `model_settings.config` | Refers to the removed G-code |
| Relationships (for example `Metadata/_rels/model_settings.config.rels`) and content-type overrides that target a removed member | Dangling package references |

Everything else is copied byte for byte: meshes and sub-models (including
`paint_supports`, `paint_seam`, `paint_color`), the build with object IDs,
UUIDs and transforms, `model_settings.config` objects, parts, modifiers,
support blockers/enforcers, plate membership and assemble data,
`project_settings.config` (printer, process and filament profiles and all
embedded values), plate previews, custom G-code per layer and unknown vendor
members. The preview lists every removed member and reference, every
rewritten member and every byte-identical member.

Verification before any write: package safety (no path traversal, case
duplicates, encryption, unsupported compression; 128 MiB per member,
256 MiB expanded, 4096 members, 64 MiB input; CRC check of every member),
no remaining slicing artifact, identical instance layout, identical model
settings, identical mesh and settings members, and the MCP slice preflight
(plate assignments, coordinates, Bambu project marker). A source whose build
cannot be expanded into meshes stops with `source contains no reconstructable
model geometry`. A renamed `.gcode.3mf` is never accepted as a result.
`create_editable_project` reports an error, including the new file ID, if
the source cannot be re-read or has changed after the upload; do not repeat
the upload in that case.

## Selecting objects for a reprint

The optional `selection` keeps exact instances (`object_id`, zero-based
`instance_id` from `inspect_archive_3mf` of the same source) and/or whole
plates:

- `layout: keep_plates` (default) keeps each instance on its plate at its
  position. Empty plates remain.
- `layout: single_plate` keeps one plate (the lowest selected plate's name
  and settings) and moves the selection onto it with unchanged plate-local
  position and orientation. Per-plate prime tower positions and the
  `filament_sequence.json` entry keep that plate's values; selected plates
  with different filament or nozzle sequences cannot be combined. Per-layer custom G-code on any plate other than plate 1
  stops the edit; use `keep_plates` in that case.
- `center_on_plate: true` translates the selection on each resulting plate
  so its XY bounding box is centred. Z and rotation are unchanged.

When combining `selection` with `model_changes`, use source plate IDs. A
single retained source plate maps to result plate `1` under `single_plate`;
the preview's setting delta uses that result ID. Plate-scoped edits are
rejected for discarded plates or when multiple source plates are merged.

Removed instances disappear from the build, plate and assemble metadata.
Root objects no longer reachable from a kept build item, following nested
components across model files, are removed together with their settings,
volume assemble records and sub-model files; kept objects retain all parts, modifiers,
overrides and painting. Remaining instance ordinals of an object are
renumbered from 0 in build order; the preview maps each source identity to
its result identity. Stale plate previews are removed. Overlaps created by
consolidation or centering are rejected, and so is a move whose bounding-box
pair check is incomplete (more than 256 instances). Bambu stores variable layer heights, height-range
modifiers, brim ears and cut data by object position; a selection that would
shift the position of such an entry is refused rather than reassigning it.

After slicing, `get_slice_status` compares the object labels recorded in the
slice report with the printable project instances of each sliced plate and
fails on any additional or missing object. Instances with `printable="0"`
are not expected in the toolpath, as in Bambu Studio's slice report.

## Process, object and filament parameters

`changes` accepts typed global process keys; object and part overrides use
`patch_model_settings` in the scopes of Bambu Studio's
[GUI_Factories.cpp](https://github.com/bambulab/BambuStudio/blob/v02.08.02.61/src/slic3r/GUI/GUI_Factories.cpp).
New in 0.14.0: all 22 `sparse_infill_pattern` values,
`internal_solid_infill_pattern`, `infill_wall_overlap`,
`support_base_pattern_spacing`, `bridge_speed` and the five
`overhang_*_speed` values.

`filament_changes` addresses filament-scoped keys per one-based filament
position: `nozzle_temperature`, `nozzle_temperature_initial_layer`,
`{cool,eng,hot,textured,supertack}_plate_temp[_initial_layer]`,
`filament_max_volumetric_speed`, `filament_flow_ratio`, `fan_min_speed`,
`fan_max_speed`, `overhang_fan_speed`, `overhang_fan_threshold`,
`enable_overhang_bridge_fan`, `close_fan_the_first_x_layers`,
`full_fan_speed_layer`, `slow_down_for_layer_cooling`,
`slow_down_layer_time` and `slow_down_min_speed`. Ranges follow
[PrintConfig.cpp](https://github.com/bambulab/BambuStudio/blob/v02.08.02.61/src/libslic3r/PrintConfig.cpp).
Variant keys (temperatures, flow, volumetric speed, minimum speed) are
addressed through `filament_self_index`; ambiguous array layouts are
rejected. Filament keys sent as process or object settings, and process
keys sent as filament changes, are rejected with the correct scope.

Filament changes live in the project only: the value at that position and
the matching `different_settings_to_system` group change, as Bambu Studio
records a project-modified preset. Filament profiles, spool assignments and
other projects are not touched, and no local profile is needed. Slice with
embedded settings (`slice_model` with explicit `filaments` and no
`resolution`). In that mode `get_slice_status` compares the project values
with the G-code `CONFIG_BLOCK` of every sliced plate (`gcode_config` is keyed
by plate) and fails if the slicer used different values on any plate. A plate
bed type set in the project overrides the global `curr_bed_type` for that
plate. A plate without a `CONFIG_BLOCK`, or an embedded value missing from
it, leaves the result unverified (`unknown`). Profile names are compared for
information only.
In spool-resolution mode selected presets are the base and the embedded
comparison is informational. Supply any required global process values via
`process_overrides`; they apply last and are checked against G-code.

## Process profiles

`list_process_profiles`, `get_process_profile` and `compare_process_profiles`
read the Slicer catalog and resolved process values. Bambu process profiles
have no material field; material matching uses the profile name, and the
compatibility check reports printer list, nozzle/layer-height and material
naming separately. `save_local_process_profile` previews or creates a uniquely
named local profile from an existing one, or updates a local one, and verifies
stored JSON separately from the requested Slicer-resolved values.
`delete_local_process_profile` accepts only local process
presets. BamBuddy 1.3.2 rejects these writes for API keys with HTTP 403
(`settings:update`). Enable the [optional restricted user login](deployment.md#optional-local-preset-write-authentication)
or use the signed-in BamBuddy UI. Select the result by exact local ID in
`slice_model`. Standard and cloud profiles are never written. BamBuddy has no
complete process-preset reference listing; check external pipelines and saved
jobs before deletion, even if a dry run can identify the preset.
