# Large 3MF projects

The MCP process reads these environment variables at startup. Invalid values stop startup. Restart the MCP process to apply a configuration change.

| Variable | Default | Maximum |
|---|---:|---:|
| MCP_3MF_ARCHIVE_BYTES | 64 MiB | 256 MiB |
| MCP_3MF_ENTRY_BYTES | 128 MiB | 512 MiB |
| MCP_3MF_EXPANDED_BYTES | 256 MiB | 1 GiB |
| MCP_3MF_MODEL_BYTES | 96 MiB | 256 MiB |
| MCP_3MF_MODELS_TOTAL_BYTES | 256 MiB | 768 MiB |
| MCP_3MF_EXPANDED_VERTICES | 4,000,000 | 12,000,000 |
| MCP_3MF_EXPANDED_TRIANGLES | 8,000,000 | 24,000,000 |

Use decimal byte values in the environment. The ZIP entry-count ceiling is 4,096. Metadata replacement remains limited to 8 MiB. Separate binary upload/download routes retain their own transport limits. BamBuddy JSON responses use a separate 4 MiB limit. The preview response contains only the settings deltas, source identity and warnings. Full inspector output remains available through the existing tools.

Model XML is decoded directly from bounded ZIP streams. The current Archive APIs retain compressed input bytes and materialized meshes in memory, and edits may retain both input and output archives. The upload sends multipart header, archive and trailer from separate readers, avoiding a second archive-sized multipart buffer. There is no temporary archive file to clean up. Set MCP_MAX_CONCURRENT_REQUESTS according to the host memory budget. HTTP requests honour context cancellation, while cancellation is not yet propagated through every CPU-only mesh operation.

In 3MF resource XML, a resource ID is scoped to the model member. Component edges are occurrences that may share a resource and differ in transform or UUID. In Bambu model settings, a part may omit its ID or repeat a resource ID. Comparisons retain these occurrences in document order. Writes selected by object and part ID require exactly one node and report the matched count on failure. No IDs are reassigned.

## Slice precedence

Use spool resolution for a cross-printer slice. This submits the explicit machine, process and ordered filament presets with use_embedded_settings=false. The same-model embedded mode follows the project's preset data and does not apply the requested preset triplet. A known mismatch between the embedded and requested standard machine preset is rejected.

BamBuddy applies selected machine settings and the process/filament presets in preset mode. Its source support carry-over and selected design overrides can contribute project values. Explicit process_overrides are applied last at the global process level through the upstream SliceRequest. Object and part settings remain scoped to those entities. The API does not expose an equally scoped per-slot filament-temperature override for this mode. Verify the selected filament preset's temperatures before submitting a slice with an exact temperature requirement. Spool colors are sent in the same order as the resolved filament references. Inspect the output for preserved slot positions and painting.

## Magic GiftBox regression

The download of Library 112 was 53,813,998 compressed bytes, 238,525,378 declared expanded ZIP bytes and 221,889,000 model XML bytes across multiple members. Object 13 has several occurrences of part ID 9 and the root model reuses the same model member and resource with different transformations. The expand operation traverses 2,794,296 vertices.

The settings preview previously stopped at its 32 MiB download ceiling. The geometry path failed at the 128 MiB cumulative model XML and 2,000,000 expanded vertex ceilings. The source also contains slice artifacts, so writes require reconstruction. The source SHA-256 was 01aee65504831ebcca82839d229ddbcb479db1e0cc631480451040313f87c518. The read-only local test uses the real production download and checks settings inspection, dry-run, reconstruction, preflight and source hash.

In the installed sidecar, SUNLU PETG @BBL A1 inherits 60 °C initial and regular from SUNLU PETG @base; Generic PETG @BBL A1 specifies 80 °C for both. The installed BamBuddy preset-values API only serves the process slot and SliceRequest has no per-slot filament-temperature override for explicit-preset slicing. Neither existing preset satisfies the 70 °C acceptance condition. No Library file or slice was created. Align compatible profiles before using the write and slice steps below.

After the updated MCP server is available, use these requests in sequence. Do not retry an uncertain write. Resolve the names and verify conditions before moving to the next step.

1. Call get_server_info, inspect_3mf with {"id":112}, inspect_model_settings with {"id":112}, inspect_project_instances with {"id":112}, and validate_project_geometry with {"id":112}. Use inspect_archive_3mf with {"source_type":"library","source_id":112} for the archive analysis.
2. Call resolve_spool_filament_profile with printer {"source":"standard","id":"Bambu Lab A1 0.4 nozzle"} and resolution {"printer_model":"A1","nozzle_diameter":"0.4","spools":[{"spool_id":8},{"spool_id":3}]}. Verify names, colors and compatible 0.4 mm profiles. The inventory assigns spool 8 to SUNLU and spool 3 to Generic PETG. The queried local and standard slicer catalog contained no Elegoo-named profile. Verify 70 °C both initially and regularly for Textured PEI on both resolved profiles before slicing.
3. Call preview_3mf_changes with {"id":112,"changes":{"layer_height":0.16,"enable_support":true,"support_type":"normal(auto)","brim_type":"outer_only","brim_width":5,"sparse_infill_pattern":"gyroid","enable_prime_tower":true}}. Call preview_editable_project with {"source_type":"library","source_id":112,"folder_id":38,"filename":"Magic_GiftBox_A1_016_PETG.3mf","changes":{"layer_height":0.16,"enable_support":true,"support_type":"normal(auto)","brim_type":"outer_only","brim_width":5,"sparse_infill_pattern":"gyroid","enable_prime_tower":true}}. Check successful preflight, unchanged object placements and free filename. In case of conflict choose a distinct name and preview it.
4. Call create_editable_project with the exact editable preview arguments plus expected_source_sha256 and expected_result_sha256 from the preview. Require the original unchanged confirmation and verify the new ID and hash with inspect_archive_3mf.
5. Call slice_model with {"id":NEW_ID,"plate":0,"folder_id":38,"printer":{"source":"standard","id":"Bambu Lab A1 0.4 nozzle"},"process":{"source":"standard","id":"0.16mm High Quality @BBL A1"},"resolution":{"printer_model":"A1","nozzle_diameter":"0.4","spools":[{"spool_id":8},{"spool_id":3}]},"bed_type":"Textured PEI Plate","process_overrides":{"layer_height":0.16,"enable_support":true,"support_type":"normal(auto)","brim_type":"outer_only","brim_width":5,"sparse_infill_pattern":"gyroid","enable_prime_tower":true}}.
6. Call get_slice_status with {"id":JOB_ID} until terminal. Call get_slice_report with {"id":RESULT_ID} and validate_slice_filament_profiles with {"id":RESULT_ID,"expected_names":["SUNLU PETG @BBL A1","Generic PETG @BBL A1"],"nozzle_diameter":"0.4"}. Verify the G-code setting evidence, nozzle, bed type, temperatures, colors, placements, plate reports and warnings. Repeat the source hash readback for Library 112.
