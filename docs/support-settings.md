# Support settings, scopes and slice evidence

## Verified configuration contract

The reference library slice reports **Bambu Studio 02.09.01.70**. Definitions
were checked against that exact upstream tag, not OrcaSlicer:
[PrintConfig.cpp](https://github.com/bambulab/BambuStudio/blob/v02.09.01.70/src/libslic3r/PrintConfig.cpp#L6250-L6729)
defines keys/types/defaults, and
[PrintObjectConfig](https://github.com/bambulab/BambuStudio/blob/v02.09.01.70/src/libslic3r/PrintConfig.hpp#L1039-L1131)
defines object scope.
[PrintObject::object_config_from_model_object](https://github.com/bambulab/BambuStudio/blob/v02.09.01.70/src/libslic3r/PrintObject.cpp#L3627-L3638)
copies defaults, then applies normalized object configuration. Region/part
inheritance is separate in `region_config_from_model_volume`: parent, object,
volume, material and layer-range settings may contribute. Support settings
in this release belong to the object config, **not parts or plates**.
The MCP does not claim complete resolution of material/layer-range settings.

The running sidecar build is not established by the current BamBuddy 1.3.2
read probes. A source/export version is evidence about that file, not proof
of the next slicer's executable version. Other versions need separate acceptance.
The read-only API dependency is tracked in
[maziggy/bambuddy#3952](https://github.com/maziggy/bambuddy/issues/3952).

All process changes pass through the same typed registry. Global editing,
local process copies, reconstruction and preset-mode slice overrides share
it; scope checks and slice comparison keys derive from it.
`get_process_profile.parameter_definitions` exposes types, units, bounds,
enums, automatic sentinels and allowed scopes. Profile read/compare tools
continue returning all resolved values, not just editable fields.

| Key | JSON input / MCP accepted bounds |
| --- | --- |
| `tree_support_branch_diameter` | Number 1-10 mm |
| `tree_support_wall_count` | Integer -1 through 2; **-1 automatic**, 0 infill-only where possible |
| `tree_support_branch_angle` | Number 0-60 degrees |
| `tree_support_branch_diameter_angle` | Number 0-15 degrees |
| `tree_support_branch_distance` | Number 1-10 mm |
| `tree_support_tip_diameter` | Number 0.1-10 mm; slicer may clamp to line width/branch diameter |
| `enable_support`, `support_critical_regions_only`, `support_on_build_plate_only`, `support_remove_small_overhang` | Boolean |
| `support_type` | `normal(auto)`, `normal(manual)`, `tree(auto)`, `tree(manual)` |
| `support_style` | `default`, `grid`, `snug`, `tree_slim`, `tree_strong`, `tree_hybrid`, `tree_organic` |
| `support_threshold_angle` | Integer 1-90 degrees |
| `support_top_z_distance`, `support_bottom_z_distance` | Number 0-2 mm, including 0 for contact |
| `support_object_xy_distance`, `support_object_first_layer_gap` | Number 0-10 mm |
| `support_line_width` | Number 0-10 mm; 0 delegates width selection to the slicer |
| `support_speed`, `support_interface_speed` | Number 1-500 mm/s |
| `support_base_pattern` | `default`, `rectilinear`, `rectilinear-grid`, `honeycomb`, `lightning`, `hollow` |
| `support_base_pattern_spacing`, `support_interface_spacing`, `support_bottom_interface_spacing` | Number 0-10 mm |
| `support_interface_top_layers` | Integer 0-20 |
| `support_interface_bottom_layers` | Integer -1 through 20; -1 means same as top |
| `support_filament`, `support_interface_filament` | Nonnegative integer; **0 automatic/current**, otherwise one-based project filament position |

Existing conservative MCP bounds for gaps, interface counts, spacing and
speeds remain; they are not assertions about every value accepted by the
slicer. Numbers must be finite JSON numbers, not strings; switches must be
JSON booleans. Stored Bambu strings (`"1"`/`"0"` for booleans) and existing
single-entry speed vectors are preserved. No generic arbitrary-key escape
hatch, coercion of `"auto"` or silent clamping is provided.

`tree_support_auto_brim` is not defined in the checked Bambu version.
`tree_support_brim_width` is explicitly in its obsolete/ignored-key list.
Both are rejected. There is no verified `brim_filament` key.
Existing `raft_first_layer_expansion` (-1 automatic) affects support/raft
first-layer expansion, not an independently proven support-brim width.
`support_object_first_layer_gap` is **first-layer XY separation**, not a Z gap.

## Explicit object changes and removal

Use the existing model preview/patch pair for one exact override, or optional
`model_changes` on both global preview/patch and editable reconstruction tools.
The latter applies process, per-position filament and explicit model edits
to **one new copy**. All entries must validate before any upload.
The settings-only preview validates the source and computes the proposed
settings without rebuilding the ZIP; the write checks the final archive size.
Unmentioned object/part/plate metadata and all other archive members remain
unchanged. No override is automatically removed.

```json
{
  "id": 219,
  "changes": {
    "tree_support_branch_diameter": 3,
    "tree_support_wall_count": 2,
    "support_critical_regions_only": false,
    "support_top_z_distance": 0.1,
    "support_bottom_z_distance": 0.1
  },
  "model_changes": [
    {"target":{"object_id":"2"},"key":"tree_support_branch_diameter","value":3},
    {"target":{"object_id":"2"},"key":"tree_support_wall_count","value":2},
    {"target":{"object_id":"2"},"key":"support_critical_regions_only","value":false},
    {"target":{"object_id":"2"},"key":"support_top_z_distance","value":0.1},
    {"target":{"object_id":"2"},"key":"support_bottom_z_distance","value":0.1}
  ],
  "filament_changes": [
    {"position":4,"key":"nozzle_temperature_initial_layer","value":220},
    {"position":4,"key":"nozzle_temperature","value":210},
    {"position":4,"key":"fan_max_speed","value":100},
    {"position":4,"key":"overhang_fan_speed","value":100}
  ]
}
```

This is a **preview example**, not authorization to modify those IDs. Read the
current exact file/object identities and ordered filament list first; IDs in
one file cannot be reused blindly in another. If an override should instead
inherit, replace its entry with e.g.
`{"target":{"object_id":"2"},"key":"support_top_z_distance","remove":true}`.
Send the same edits and preview source hash, a distinct filename and the exact
managed version-folder ID to the write tool. Never overwrite the source or
retry an uncertain upload. Stored bytes/name/folder are independently read
back using the existing verified-upload path. Previewing a sliced source with
model edits requires `preview_editable_project` first.

`setting_provenance` reports recorded layers, source, resolved configuration,
shadowing and unsupported explicit part scopes. Part rows are emitted only
for explicit part settings; otherwise the parent object row supplies recorded
inheritance. Standard/process profile
layers remain unavailable when only flattened project settings exist; no
profile origin is inferred from equality or a profile name. The separately
resolved process profile is labeled accordingly. A global preview warns if
an object/part shadows the request. The persisted slice journal retains
source settings and explicit preset-mode requests; it does not invent the
pre-patch values of a file edited outside that job. Keep the edit preview for
the original values before creating the copy.

Prime towers disable independent support layer height in the reviewed slicer.
Z gaps are compared with the object's explicit layer height or, if absent,
the project layer height. Non-multiples such as 0.25 mm at 0.10 mm layers
produce a rounding warning, not a claimed effective gap.

## Filament positions and path evidence

Positive support assignments must name an existing nonempty project position;
an unused but defined position is valid, including repeated profile names.
Preset slicing also checks the selected filament-vector bounds after applying
the precedence for each global support assignment: explicit `process_overrides`,
then the source value if the source enables support, then the selected process
profile. Explicit object assignments are checked independently. Invalid
positions are rejected instead of relying on the slicer's fallback to 1.
These are not spool IDs, Slicer preset IDs, or AMS slot indices. Automatic 0
does not promise PLA, PETG, the object's main material or the first slot.
Material compatibility/adhesion and which physical spool was loaded remain
unverified. Shared filament/process profiles are never changed by project edits.

`get_slice_status` separates:

- `parameters`: source and result embedded values, override-group membership
  and requested values when recorded for this job.
- `source_object_overrides`, `result_object_overrides`,
  `result_setting_provenance`: recorded scoped settings and conflicts.
- `gcode_config`: complete CONFIG_BLOCK evidence, **global**, not effective
  per-object support dimensions or post-normalization settings.
- `path_evidence` / `support_path_validation`: positively extruding labeled
  Support, Support interface, Brim and explicitly labeled Support brim paths,
  lengths and raw zero-based G-code T indices. `-1` means unknown/unselected.

`get_slice_report` and `inspect_archive_3mf` expose the same path evidence.
Project-position mapping is supplied only for a single-nozzle A1 with matching
G-code printer identity, complete ordered filament-name vector and matching
canonical one-based `filament_self_index` vector. Otherwise
tool/project/AMS mapping stays unknown. Uniform, positive support assignments
can be compared with observed tools; different object assignments cannot be
attributed without object-labeled paths. Automatic assignments are reported
without inventing a fixed target. Conditional firmware execution is not simulated.

Support/raft paths can share labels, and support brims may be emitted as
Support. Missing dedicated labels never prove absence. Unsupported arcs,
missing blocks/feature markers and unknown tools remain explicit evidence
gaps. Synthetic Support brim/raft tests do not claim those exact labels are
emitted by this Bambu version. Configuration, path length and tool use
**never prove mechanical stability**, cooling effectiveness or physical
material compatibility.

`Metadata/filament_sequence.json` is exposed read-only when present. Its
original bytes survive reconstruction without selection and settings-only
edits; first-layer order editing is not exposed. No direct brim-material
assignment is fabricated. See the upstream dependency for a versioned
sequence/mapping contract and the release acceptance checklist.
