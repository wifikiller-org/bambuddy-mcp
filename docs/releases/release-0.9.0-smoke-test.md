# 0.9.0 post-deployment test

Historical acceptance procedure for MCP 0.9.0.

Use disposable copies and keep printing, queue actions and device writes out
of this test.

1. Verify the deployed GHCR commit SHA and refresh tools in ChatGPT. Call
   `get_server_info` and confirm built version 0.9.0, 51 registered tools, and
   printer/catalog probe evidence. A successful version endpoint alone does
   not establish keyed access.
2. For printer 1 call `get_printer_status` and
   `get_printer_configuration` with the printer connected. Verify nozzle,
   tray and current-job fields when present. Repeat with it offline and
   confirm the live payload is absent while stored configuration remains.
3. Export a small project and a sliced library 3MF with `export_3mf`.
   Download via a resource-capable client or the bearer-authenticated HTTP
   route and compare filename, byte size and SHA-256. Verify that ChatGPT
   itself only receives a native attachment if its transfer support is proven.
4. Call `validate_3mf` and `preview_3mf_changes` on a disposable unsliced
   project. Change `wall_loops` and `sparse_infill_density`. Apply using
   the preview hash and a new filename. Compare settings and geometry;
   the source SHA stays identical. Repeat preview on a sliced file to
   check rejection.
5. Inspect a multi-plate file with `inspect_model_settings`. On a new
   copy, change one supported object override and then a plate's
   `bed_type`. Verify with `compare_model_settings`; unrelated XML,
   assignments and geometry must stay intact. Slice only the edited copy
   and inspect the resulting library 3MF.
6. Preview one exact AMS or external spool assignment with
   `preview_ams_assignment`. Compare against `list_ams_slots`, then
   repeat with a conflicting slot or disconnected printer. Keep any
   real assignment or device configuration in the operator's BamBuddy UI.
7. Supply the original JSON or ZIP attachment to
   `preview_filament_profile_attachment`. Review compatibility fields
   and dependencies, and resolve any name conflicts without overwriting.
   After signed-in UI import, run the same tool with the local preset ID.
   Check all original values and document added fields before an optional
   explicit inventory association using the existing spool tool.
