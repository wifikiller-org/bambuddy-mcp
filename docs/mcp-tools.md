# MCP tools

The 0.10.1 server registers 53 tools. `get_server_info` reports the exact runtime list.

- `assign_spool_k_profile`
- `compare_job_report`
- `compare_model_settings`
- `compare_settings`
- `create_folder`
- `create_spool`
- `delete_file`
- `export_3mf`
- `get_layer_preview`
- `get_layer_statistics`
- `get_local_filament_profile`
- `get_plate_preview`
- `get_printer_configuration`
- `get_printer_status`
- `get_server_info`
- `get_slice_report`
- `get_slice_status`
- `get_spool`
- `import_3mf`
- `inspect_3mf`
- `inspect_geometry`
- `inspect_model_settings`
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
- `preview_3mf_changes`
- `preview_ams_assignment`
- `preview_filament_profile_attachment`
- `preview_model_settings_changes`
- `resolve_spool_filament_profile`
- `save_local_filament_profile`
- `save_spool_as_profile_default`
- `search_spools`
- `set_spool_filament_preset`
- `slice_model`
- `update_spool`
- `update_spool_weight`
- `validate_3mf`
- `validate_ams_mapping`
- `validate_filament_profile_import`
- `validate_slice_filament_profiles`
- `verify_filament_profile_import`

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

## Expanded process settings (0.11 feature branch)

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
