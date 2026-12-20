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
| MCP_GEOMETRY_MAX_FACES | 300,000 | 2,000,000 |
| MCP_GEOMETRY_MAX_SOURCES | 4 | 8 |
| MCP_GEOMETRY_MAX_OPERATIONS | 32 | 64 |
| MCP_GEOMETRY_MAX_BODIES | 32 | 128 |
| MCP_GEOMETRY_MAX_VERTICES | 200,000 | 1,000,000 |
| MCP_GEOMETRY_MAX_BYTES | 64 MiB | 512 MiB |
| MCP_GEOMETRY_MAX_TEMP_BYTES | 128 MiB | 512 MiB |
| MCP_GEOMETRY_MAX_RUNTIME_SECONDS | 60 | 100 |
| MCP_GEOMETRY_MAX_PARALLELISM | 1 | 4 |
| MCP_GEOMETRY_WORKER_MEMORY_MB | 512 MiB | 2,048 MiB |

Use decimal byte values in the environment. The ZIP entry-count ceiling is 4,096. Metadata replacement remains limited to 8 MiB. Other transport-specific limits apply as described below. BamBuddy JSON responses use a separate 4 MiB limit. The preview response contains only the settings deltas, source identity and warnings. Full inspector output remains available through the existing tools.

`MCP_GEOMETRY_MAX_FACES` bounds the additional edge/topology workspace used by
`inspect_geometry`. When an expanded instance is above this limit, the
established dimensions and section sampling remain available while topology
and mass properties are explicitly skipped for that instance. Raising the
limit increases transient memory use; it does not raise the independent
expanded vertex/triangle or archive limits.

The other `MCP_GEOMETRY_*` limits apply to `preview_geometry_edit`; see the
[geometry engine reference](geometry-engine.md#geometry-preview-limits) for
semantics, backend face caps and the soft worker heap target. Worker runtime
does not include source download/staging. Geometry preview is read-only and
does not create Library files.

Compose/Portainer stack variables are not automatically container environment
variables. Add `MCP_3MF_ENTRY_BYTES: ${MCP_3MF_ENTRY_BYTES:-134217728}` under
the MCP service's `environment`, set the stack variable to `268435456` for a
256 MiB entry ceiling, and redeploy the updated stack. Verify the effective
value with `docker exec bambuddy-mcp printenv MCP_3MF_ENTRY_BYTES`.
The production stack is maintained separately; updating this documentation
does not update that stack.

An entry of 195084215 bytes fits the configured entry ceiling and the default
256 MiB total expansion ceiling, provided all other entries also fit in the
total. If it is model XML, processing it additionally requires raising
`MCP_3MF_MODEL_BYTES` above its default 96 MiB; the default aggregate model
limit is 256 MiB. Pass any additional changed variables explicitly through
Compose as well. The compressed archive and `GET /files/{id}` download
default to 64 MiB and are governed by `MCP_3MF_ARCHIVE_BYTES`. `POST /files`
and ChatGPT attachment imports independently retain a 64 MiB limit. Individual
operations may impose smaller member limits, including 8 MiB for project
metadata and 96 or 128 MiB for G-code depending on the operation. Entry count,
path, duplicate-name, member type, integrity and geometry checks remain in
force. Increase only the limits needed and account for memory consumption.

Model XML is decoded directly from bounded ZIP streams. The current Archive APIs retain compressed input bytes and materialized meshes in memory, and edits may retain both input and output archives. The upload sends multipart header, archive and trailer from separate readers, avoiding a second archive-sized multipart buffer. There is no temporary archive file to clean up. Set MCP_MAX_CONCURRENT_REQUESTS according to the host memory budget. HTTP requests honour context cancellation, while cancellation is not yet propagated through every CPU-only mesh operation.

In 3MF resource XML, a resource ID is scoped to the model member. Component edges are occurrences that may share a resource and differ in transform or UUID. In Bambu model settings, a part may omit its ID or repeat a resource ID. Comparisons retain these occurrences in document order. Writes selected by object and part ID require exactly one node and report the matched count on failure. No IDs are reassigned.

## Slice precedence

Use spool resolution for a cross-printer slice. This submits the explicit machine, process and ordered filament presets with use_embedded_settings=false. The same-model embedded mode follows the project's preset data and does not apply the requested preset triplet. A known mismatch between the embedded and requested standard machine preset is rejected.

BamBuddy applies selected machine settings and the process/filament presets in preset mode. Its source support carry-over and selected design overrides can contribute project values. Explicit process_overrides are applied last at the global process level through the upstream SliceRequest. Object and part settings remain scoped to those entities. The API does not expose an equally scoped per-slot filament-temperature override for this mode. Verify the selected filament preset's temperatures before submitting a slice with an exact temperature requirement. Spool colors are sent in the same order as the resolved filament references. Inspect the output for preserved slot positions and painting.

## Regression: large multi-part project

The original test used a multi-part project with repeated part IDs within
one object. Its root model referenced the same resource in the same model
member with different transforms. These measurements explain why a file
that fits the download limit can still exceed the geometry limits:

| Measurement | Observed | Previous limit exceeded |
| --- | ---: | ---: |
| Compressed download | 53,813,998 bytes | 32 MiB (settings preview) |
| Declared expanded ZIP size | 238,525,378 bytes | — |
| Model XML across all members | 221,889,000 bytes | 128 MiB |
| Expanded vertices | 2,794,296 | 2,000,000 |

The local read-only check covered settings inspection, dry-run,
reconstruction, preflight and source hash verification. The source included
slice artifacts, so it required reconstruction before editing. Neither PETG
profile met the 70 °C Textured PEI target: one specified 60 °C and the other
80 °C for both initial and subsequent layers. **No Library file or slice was
created.** The tested preset-values API served only the process slot, and
`SliceRequest` had no per-slot filament-temperature override in preset mode.

### Reproduce the check with your own files

Use a dedicated test project and [version folder](library-folders.md).
Resolve all IDs in your own installation. Stop on ambiguous results and
never repeat an uncertain write automatically.

1. Check `get_server_info`. Use the exact Library file ID for `inspect_3mf`,
   `inspect_model_settings`, `inspect_project_instances` and
   `validate_project_geometry`. Record the source hash with
   `inspect_archive_3mf` using `source_type: "library"` and that `source_id`.
2. Use `resolve_spool_filament_profile` with the standard `Bambu Lab A1 0.4 nozzle`
   preset and two ordered PETG spool IDs. Verify profile names, colors and
   nozzle compatibility. Before writing or slicing, verify that both profiles
   meet the 70 °C target for initial and subsequent layers.
3. Pass the following `changes` to `preview_3mf_changes` and
   `preview_editable_project`. For the latter, use the Library source, the
   exact version folder ID and a distinct filename. Check preflight and
   unchanged placements. If the name collides, choose another and preview again.

   ```json
   {
     "layer_height": 0.16,
     "enable_support": true,
     "support_type": "normal(auto)",
     "brim_type": "outer_only",
     "brim_width": 5,
     "sparse_infill_pattern": "gyroid",
     "enable_prime_tower": true
   }
   ```

4. For an authorized write, call `create_editable_project` with the exact
   editable preview arguments plus `expected_source_sha256` and
   `expected_result_sha256` from that preview. Confirm the original is
   unchanged. Verify the new file ID, name, folder and hash by readback.
5. For an authorized slice, call `slice_model` with the new file ID,
   `plate: 0`, the same version folder, printer and spool resolution, the
   standard `0.16mm High Quality @BBL A1` process and `Textured PEI Plate`.
   Use the settings above as `process_overrides`.
6. Poll `get_slice_status` with the exact job ID until placement is verified.
   Use the result file ID for `get_slice_report` and
   `validate_slice_filament_profiles` with the two resolved names in order
   and `nozzle_diameter: "0.4"`. Check G-code settings, nozzle, bed type,
   temperatures, colors, placements, plate reports and warnings. Recheck
   the original file's hash.
