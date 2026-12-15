# 0.19.0 — Local preset write authentication

## Changes

Opt-in BamBuddy user authentication enables guarded local process and
filament JSON changes without expanding API-key scopes. The normal API key
still performs all reads, readbacks, inventory operations and slicing. The
production allowlist is unchanged at **126 tools**. No migration or new
configuration is required unless opting in.

Reviewed backend contracts: stable BamBuddy `1.3.2` and the
`v1.3.3b1-daily.20261205` prerelease both reserve preset mutations for
`settings:update`, which API keys cannot hold. Local preset write
authentication is off by default. Enable it only after configuring a
dedicated account, a mounted password secret and a trusted HTTPS backend
route in the existing Portainer stack. See [deployment](../deployment.md#optional-local-preset-write-authentication).
Successful login alone is not evidence of write permission.

Filament effective-value resolution and standard filament cloning through that
resolver are still unavailable on 1.3.2. Stored local filament reads, full JSON
save, supported patches and guarded deletion do not require that resolver.
Multipart import remains manual; process deletion still cannot discover all
external references. There is no API-level atomic name reservation, so avoid
concurrent profile edits from other clients during the test.

## Acceptance

Local checks: Go formatting and dependency lock verification, vet, full Go
suite, race suite and a Linux/amd64 Docker build. The GitHub PR records the
independent CI checks. Live user writes, backend TLS routing and slicer
behavior still require the operator's production acceptance below.

### Three-plate PETG project: operator check after deployment

Use a test project with three plates and 21 objects or groups. Replace the
example file, folder and spool IDs with verified IDs from your installation.
Run the calls in order, with `LOCAL_ID` replaced by the exact **string**
returned by the saved process reference and `JOB_ID` / `RESULT_ID` replaced
by the exact numeric IDs. Do not proceed on an ambiguous readback or repeat
an uncertain write.

1. `get_server_info` with `{}`: check 0.19.0, 126 tools, backend version,
   local read evidence and `write_authentication.mode: "user_login"`.
   Writes should still show `unverified`. Then call `inspect_archive_3mf` with
   `{"source_type":"library","source_id":1001}` and confirm the expected name
   `Example_A1_016_PETG_AutoBrim_NoTower.3mf`, folder 2001, three plates,
   21 objects/groups and filament positions. Use `list_files` with
   `{"folder_id":2001}` to confirm file ID, exact name and `folder_id` from
   the returned record (the listing can include child folders).
2. `get_process_profile`:
   ```json
   {"source":"standard","id":"0.16mm High Quality @BBL A1","printer":"Bambu Lab A1 0.4 nozzle","nozzle_diameter":"0.4","material":"PETG"}
   ```
3. `save_local_process_profile`:
   ```json
   {"base":{"source":"standard","id":"0.16mm High Quality @BBL A1"},"name":"0.16mm High Quality PETG Example @BBL A1","changes":{"enable_prime_tower":false,"enable_support":true,"brim_type":"auto_brim","sparse_infill_pattern":"gyroid","layer_height":0.16},"compatible_printer":"Bambu Lab A1 0.4 nozzle","dry_run":true}
   ```
   Proceed only on a clean preview with no name collision. Call again with
   identical arguments except `"dry_run":false`, and require both stored and
   effective verification. `get_process_profile`:
   ```json
   {"source":"local","id":"LOCAL_ID","printer":"Bambu Lab A1 0.4 nozzle","nozzle_diameter":"0.4","material":"PETG"}
   ```
4. `resolve_spool_filament_profile`:
   ```json
   {"printer":{"source":"standard","id":"Bambu Lab A1 0.4 nozzle"},"resolution":{"printer_model":"A1","nozzle_diameter":"0.4","spools":[{"spool_id":3001},{"spool_id":3002}]}}
   ```
   Confirm SUNLU PETG White (`#FFFFFF`, position 1, plates 1–2) and Elegoo
   PETG Pro Light Blue (`#0066FF`, position 2, plate 3). If an assigned
   compatible Elegoo preset is unavailable, explicitly approve Generic PETG
   before adding `"allow_generic_fallback":true` to `resolution` on both
   calls. Record the chosen references before slicing.
5. `slice_model` (plate **1 only**, output in the same version folder):
   ```json
   {"id":1001,"plate":1,"folder_id":2001,"printer":{"source":"standard","id":"Bambu Lab A1 0.4 nozzle"},"process":{"source":"local","id":"LOCAL_ID"},"resolution":{"printer_model":"A1","nozzle_diameter":"0.4","spools":[{"spool_id":3001},{"spool_id":3002}]},"process_overrides":{"enable_prime_tower":false,"enable_support":true,"brim_type":"auto_brim","sparse_infill_pattern":"gyroid","layer_height":0.16}}
   ```
   Use the A1 machine preset; do not copy P1S machine G-code or edit
   geometry. Poll `get_slice_status` with `{"id":JOB_ID}` until terminal and
   verify placement and process override evidence. If the job fails, record
   the complete available slicer error and affected objects/toolpaths if
   identified. Do not resubmit or modify the source. Prior jobs alone
   do not establish which settings caused the reported conflict.
6. On success use `get_slice_report` with `{"id":RESULT_ID}` for plate 1
   time and usage and `inspect_archive_3mf` with
   `{"source_type":"library","source_id":RESULT_ID}` for stored settings.
   Call `validate_slice_filament_profiles` with
   `{"id":RESULT_ID,"expected_names":["SUNLU_RESOLVED_NAME","ELEGOO_OR_GENERIC_RESOLVED_NAME"],"nozzle_diameter":"0.4"}`.
   Compare plate 1's verified G-code process settings, target machine and
   actual selected bed-temperature keys against the output. Use
   `export_3mf` with `{"id":RESULT_ID}` for independent inspection of the
   G-code `CONFIG_BLOCK` if needed. The target is 70 °C; do not report it
   as verified for plate 3 or position 2 based only on plate 1. Keep other
   plates unsliced and do not modify shared filament profiles.
