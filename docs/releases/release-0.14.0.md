# BamBuddy MCP 0.14.0 production acceptance test

## Release summary

Read print archives and their runs, inspect archived 3MFs without a library
file, and rebuild a re-sliceable project from a sliced file or archive on the
server. Optionally select exact objects or plates, move them to one plate or
centre them, and change process or per-position filament values in the same
verified copy. Embedded-settings slicing checks object labels and G-code
configuration. Process profiles can be listed, read, compared and checked for
compatibility. The release registers 111 tools.

See the [archive workflow](../archive-reprint.md) for usage.

## Acceptance procedure

Run after merge, deployment of the main-branch image and a tool refresh in
the ChatGPT connector. No step starts, pauses, stops or queues a print, loads
filament or calibrates. Stop on any failed, ambiguous or unverified result and
never repeat a failed write automatically.

## 1. Deployment

1. `get_server_info` → `mcp_version` `0.14.0`, `tool_count` 111 and the
   tools `list_archives`, `get_archive`, `get_archive_print_runs`,
   `get_archive_image`, `inspect_archive_3mf`, `preview_editable_project`,
   `create_editable_project`, `list_process_profiles`, `get_process_profile`,
   `compare_process_profiles`, `save_local_process_profile`,
   `delete_local_process_profile`. Compare with the connector catalog.

## 2. Archive and source (checks 1–2)

2. `get_archive {"archive_id":14}` → record filename, printer, dates,
   status, durations, filament, `planned_slicer_values` (bed 60 °C),
   `recorded_print_values`, `content_hash_sha256` and
   `library_files.matches`. Expect library file 56 as an exact SHA-256 match.
3. `get_archive_print_runs {"archive_id":14}` → record every run.
4. `list_archives {"query":"Zwift","limit":25}` → archive 14 is listed.
5. `inspect_archive_3mf {"source_type":"archive","source_id":14}` → record
   `source.sha256`, `settings.profiles` (`Bambu Lab A1 0.4 nozzle`,
   `SUNLU PETG @BBL A1`), layer 0.2, walls 5, infill 20 % grid, nozzle
   250/245 °C, fans 10–30 %, overhang fan 90 %, volumetric speed 9, support
   normal(auto), top Z 0.2, interface 2 layers/0.5 mm/80 mm/s.
   In `instances`, find `Waterbottle Holder Holder V1 v2.stl` on plate 1
   (expected object 4, instance 0, about 140 × 80 × 40 mm). Use the IDs from
   this output, not those of library file 31.
6. Optional: `inspect_archive_3mf {"source_type":"library","source_id":56}`
   → same SHA-256 and instance IDs.

## 3. Version folder

7. `list_folders` → exact ID of the Zwift project folder (3). Then
   `create_folder {"name":"V02_Waterbottle_Holder_PETG_Gyroid","parent_id":3}`
   → record `folder_id` (`verified: true`, `reused` reports reuse).

## 4. Editable project (checks 3–10)

8. `preview_editable_project` with:

   ```json
   {"source_type":"archive","source_id":14,
    "selection":{"instances":[{"object_id":4,"instance_id":0}],"layout":"single_plate"},
    "changes":{"sparse_infill_pattern":"gyroid"},
    "filament_changes":[{"position":1,"key":"overhang_fan_speed","value":60}],
    "filename":"Zwift_Waterbottle_Holder_PETG_Gyroid_V02.3mf","folder_id":<V02>}
   ```

   Check `reconstruction.removed_members` (only G-code, `.md5`,
   `slice_info.config`), `selection.kept_instances` (one entry, source 4/0,
   unchanged dimensions and rotation, zero translation),
   `settings_comparison.changed_keys` (only `sparse_infill_pattern`,
   `overhang_fan_speed`, `different_settings_to_system` and, for a
   multi-plate source, `wipe_tower_x/y`), `slice_preflight.state` `passed`
   and `destination.state` `available`. Use filament position 1 only if
   `settings.profiles.filament_settings_id[0]` is SUNLU PETG; otherwise use
   its actual position.
9. `create_editable_project` with the same arguments plus
   `expected_source_sha256` and `expected_result_sha256` from step 8 →
   `copy.verified`, the new `file_id`, `original.state` `unchanged`.
10. `inspect_archive_3mf {"source_type":"library","source_id":<new file>}`
    → one instance, `contains_slicing_artifacts` false, gyroid, overhang fan
    `["60"]`, all other values from step 5 unchanged, painting preserved.

## 5. Slice (checks 11–14)

11. `list_profiles {"printer":"<A1 printer preset ID>"}` → standard IDs for
    the printer, process and SUNLU PETG filament references (only to satisfy
    the request; the project's embedded values are used).
12. `slice_model {"id":<new file>,"plate":1,"printer":{…},"process":{…},
    "filaments":[{…}],"folder_id":<V02>}` – explicit filaments and no
    `resolution` select embedded settings. This only slices.
13. Poll `get_slice_status {"id":<job>}` until completed. Require
    `result_validation.state` `validated`, `successful` true, the result in
    folder V02, `sliced_objects` with only the holder on plate 1,
    `gcode_config["1"]` entries matching for `sparse_infill_pattern` (gyroid),
    `overhang_fan_speed` (60), `wall_loops`, `sparse_infill_density`, the
    temperatures, fans and volumetric speed, and no failures.
14. The result is named `Zwift_Waterbottle_Holder_PETG_Gyroid_V02.gcode.3mf`
    (BamBuddy uses the source stem plus `.gcode.3mf`). Confirm the name and
    folder with `list_files {"folder_id":<V02>}`.
    `get_slice_report {"id":<result>}` → print time and filament usage.
15. `get_layer_preview` for a few layers → only the holder and its supports.

## 6. Closing checks (check 15)

16. `get_archive {"archive_id":14}` and `inspect_archive_3mf` for archive 14
    and library files 56 and 31 → SHA-256 unchanged.
17. `get_printer_status` → no new job; no queue entry was created.
    Manual temperature changes during the original print are not recorded by
    BamBuddy and must be compared separately.
