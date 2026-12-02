# MCP 0.10.1 slicing and transfer acceptance

Spool-aware slicing forwards the project's global plate type to BamBuddy.
Export/reimport can check the original byte count and SHA-256 before upload.

Job 3 for library file 35 returned HTTP 400 with “Filaments are not
compatible with the plate type.” The spool-aware request omitted `bed_type`.
In BamBuddy 1.3.2 the selected presets drive the profile-mode call and its
process JSON receives the project's plate type only if the client sends an
explicit override. For the reference Bambu Studio profiles, the selected A1
process and its base provide no `curr_bed_type`, Bambu Studio defaults to
Cool Plate, and SUNLU PETG's inherited Cool Plate temperature is zero. Its
Textured PEI temperature is positive. The project's five 70 °C values are
embedded settings. They do not establish the temperatures in profile mode.
The deployed sidecar's effective config for job 3 was unavailable. A
controlled test using local Bambu Studio 02.09.02.62 reproduced the same
rejection with five exact SUNLU presets and a synthetic 3MF that embedded
Textured PEI. Omitting the plate in the selected process produced exit 195
and “Cool Plate does not support filament 1.” Setting just the process
plate to Textured PEI produced exit 0 and a local slice result. Production
3MF export and placement remain separate acceptance checks.

To repeat the CLI regression, set `BAMBU_STUDIO_CLI` to the executable and
`BAMBU_STUDIO_BBL_PROFILES` to its bundled BBL profiles directory. Run
`go test ./cmd/server -run '^TestBambuStudioPlateCompatibility$' -v`.
The test creates every input and output in a temporary directory.

Sources for the request contract and plate default include the
[BamBuddy 1.3.2 library route](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/library.py),
[BamBuddy preset resolver](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/services/preset_resolver.py),
and [Bambu Studio PrintConfig](https://github.com/bambulab/BambuStudio/blob/v02.08.02.61/src/libslic3r/PrintConfig.cpp).

1. After merge, wait for the main workflow to publish the GHCR commit tag.
   Deploy that exact tag in the existing Portainer stack. Keep the current
   BamBuddy API key and MCP bearer credentials. Configure the [persistent
   slice journal](../deployment.md#persistent-slice-journal). Refresh client tools and
   check that `get_server_info` reports 0.10.1 and 53 tools.
2. Under test project folder 5 export file 7, compare its 21,252 bytes and
   SHA-256 `96c56f777894442ca076c5926ad52060325eaa6edab91d009033b3a1e95dbaa0`,
   then reimport it under a distinct name into version folder 6. Pass the
   exported size and SHA-256 to `import_3mf`. Repeat with an authorized
   attachment from each client origin. Confirm result identity and bytes by export.
3. Slice file 35 using the A1 0.4 printer, 0.16 High Quality process and all
   five spool-7 entries. Use plate 0 and folder 20. Record the returned job
   ID and the five profile references. Poll that job until it reports a
   distinct result ID with verified placement. Verify the source is still
   in its original folder and that folder 20 contains one result of this job.
4. Use `validate_slice_filament_profiles` on the result ID and compare the
   actual PETG profile names, nozzle and embedded plate temperatures.
   Compare object overrides with `compare_model_settings` and verify object 2
   still has `wall_loops=4`. Check `get_slice_report`,
   `compare_job_report`, `get_plate_preview`, `get_layer_preview` and
   `get_layer_statistics`. Preserve the job, source and result IDs.
5. To exercise restart recovery, capture the job ID and requested folder
   before restarting MCP. Poll the same BamBuddy job after restart and require verified
   placement from the persisted intent. For an ambiguous move that remains
   unresolved, verify job, source, exact result identity and filename in
   BamBuddy before any further write.
6. For the earlier filament ZIP discrepancy, compare the original archive's
   bytes and digest with the evidence returned by the read-only attachment
   preview. Follow the [ZIP diagnosis](../filament-zip-transport.md) for a mismatch.

The workflow uses test folders and slicing only.
