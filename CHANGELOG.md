# Changelog

## Unreleased

## 0.32.0

[Geometry preview core and acceptance](docs/releases/release-0.32.0.md).

- Add a pinned, pure-Go mesh Boolean backend and parametrically generated
  box, cylinder, cone/frustum, sphere, wedge and polygon extrusion bodies.
- Add exact multi-source Library 3MF body import, local/global affine
  transformations and computed union/difference/intersection operations.
- Add read-only `get_geometry_capabilities` and isolated-worker
  `preview_geometry_edit`; report source, plan, engine configuration and
  geometry hashes, topology, measurements and structured blockers.
- Add configurable geometry worker, body, operation, source, temporary-file,
  runtime and mesh limits. No Library mutation, model persistence, printer
  action or existing tool removal.

## 0.31.0

[Geometry engine roadmap and acceptance](docs/releases/release-0.31.0.md).

- Add a headless Go mesh core for topology, mesh-derived measurements, basic
  primitives, simple polygon extrusion and reflection-safe affine transforms.
- Extend `inspect_geometry` with exact object/instance identity, topology and
  guarded volume/centroid evidence while retaining its previous output.
- Add `MCP_GEOMETRY_MAX_FACES` to bound topology workspace. No new tools,
  external dependencies, 3MF write path or printer operations.

## 0.30.0

[Release notes and acceptance](docs/releases/release-0.30.0.md).

- Make `validate_sequential_print` independently validate sliced results;
  `source_id` is optional and result-only calls remain read-only.
- Continue usable result checks for sliced, corrupted or missing sources,
  report granular validation states, and keep collision clearance unknown
  unless independently established.
- Discover MCP recovery backups and manual `slice-jobs.json.bak-YYYYMMDD-HHMMSS`
  backups with regular-file, size, JSON, SHA-256 and timestamp checks.

## 0.29.0

[Release notes and acceptance](docs/releases/release-0.29.0.md).

- Add read-only `validate_sequential_print` to compare requested, project,
  plate, G-code and object-marker ordering evidence. Explicit slicer collision
  warnings are surfaced; absent warnings and successful slicing remain
  `unknown` for collision safety. Sequential arrange/write guards are unchanged.
- Add `recover_slice_journal` with a hash-bound preview, exact job/source/result
  checks, identity protection for reused job IDs, verified backups, atomic
  readback and explicit confirmation. Blocked slice errors now include
  structured recovery guidance.
- No automatic recovery, printer actions, production journal changes or
  configuration migration.

## 0.28.0

[Release notes and acceptance](docs/releases/release-0.28.0.md).

- Add typed process overrides for print sequence, timelapse, wall generation,
  compensation and fuzzy skin. Completed slice readback reports recorded
  slicer warnings and does not claim sequential collision safety.
- Allow non-writable XY-only previews for sequential projects and report
  per-plate G-code object marker ordering when identities are unambiguous.
  Independent toolhead/gantry clearance validation remains unsupported;
  sequential layout writes remain blocked.
- Reject known sequential/smooth-timelapse conflicts in the selected process
  preset even without overrides; missing G-code sequence evidence stays unknown.
- Report conflicting plate/G-code sequences without suppressing sequential
  safety evidence, and scope slice warnings to selected plates.

## 0.27.3

[Release notes and deployment](docs/releases/release-0.27.3.md).

- Historical reconstruction preserves intentionally submerged geometry and
  distinguishes printable parts from support blockers and other modifiers
  during the lower-Z check. Other geometry and write guards are unchanged.
- Reconstruction can use a unanimous historical G-code
  `independent_support_layer_height` value when it differs from the stored
  setting. It makes no other G-code-derived changes.

## 0.27.2

[Release notes and acceptance](docs/releases/release-0.27.2.md).

- Historical reconstruction now classifies object and part entries as
  metadata, geometry, filament assignments or print overrides, so names and
  provenance no longer masquerade as slicer conflicts. Build-less SD G-code
  3MFs are read-only audited through plate metadata, slice reports, plate JSON
  and G-code `OBJECT_ID` markers. Corroborated identities can map uniquely to
  geometry, while unavailable historical overrides stay explicit blockers.
- Settings/G-code evidence records conservative list and G-code-template
  serialization normalization; real boolean and process deviations remain
  manual-change candidates, and literal backslashes are not confused with
  newlines. Remapped support-filament overrides are checked even when
  historical object records are missing. The MCP catalog remains at 144 tools.

## 0.27.1

- When all `MCP_MAX_CONCURRENT_REQUESTS` slots are busy, a request now waits
  up to 15 s for a free slot instead of failing at once. The waiting queue
  holds at most the same number of requests as the execution limit; a full
  queue or expired wait returns `429 busy` with `Retry-After: 1`.
  Waiting POST bodies are size-limited and spooled to temporary disk within
  that deadline, enabling HTTP/1.1 disconnect detection without buffering
  uploads in RAM. Temporary files are removed on admission or rejection.
  Still 144 tools; no configuration changes.

## 0.27.0

[Release notes and acceptance](docs/releases/release-0.27.0.md).

- Add `preview_reconstruct_3mf_project` and `reconstruct_3mf_project` to
  combine editable geometry with the verbatim stored settings of a historical
  G-code 3MF, with source and result hash preconditions and readback.
- Add `compare_sliced_gcode` for a semantic historical-versus-re-slice
  comparison (byte identical, semantically equivalent, deviating, not fully
  verifiable).
- Merge and reconstruction now fail instead of silently falling back to
  filament 1 when a used filament has no mapping. The catalog has 144 tools.

## 0.26.0

[Release notes and acceptance](docs/releases/release-0.26.0.md).

- Preview and save deterministic, editable 3MF merges from Library files,
  print archives and attached archive sources. Select exact plates, objects
  or instances; keep plates separate by default. Reject unresolved settings
  conflicts and unsupported metadata rather than guessing.
- Reindex supported positional layer, range, brim and cut metadata when
  retaining selected objects. Verify saved bytes, name and folder before
  optionally associating a result and successful archives with a project.
- Upgrade the MCP Go SDK to 1.9.1, preserving structured inventory and storage
  error details and JSON text fallbacks. Update integration checks for exact
  JSON number decoding; no configuration changes are required.
- Prepare public distribution with an MIT license, invitation-only code
  contribution policy, public issue forms and private security-reporting guidance.
- Replace private deployment observations with reserved documentation examples.
- Require patched Go 1.27.5 in development, CI and container builds; check
  reachable vulnerabilities and source formatting in CI, with weekly dependency
  updates. Runtime tool behavior and the print-control boundary are unchanged.

## 0.25.0

[Release notes and support acceptance](docs/releases/release-0.25.0.md).

- Extend the shared typed process registry with verified Bambu Studio
  02.09.01.70 tree parameters, support line width/base pattern and explicit
  base/interface filament positions, including automatic wall count -1 and
  filament 0. Reject nonexistent/obsolete tree-brim and brim-material keys.
- Add explicit `model_changes` to global and reconstruction preview/write
  pairs. Edit or remove exact object overrides in the same new copy as process
  and filament changes; never remove existing overrides implicitly.
- Report recorded project/object/part provenance, global shadowing, missing
  profile/effective evidence and prime-tower support-gap rounding warnings.
  Keep support parameters object-only, derived from the typed registry.
- Extend slice comparisons to every allowlisted process key, preserve recorded
  requests/source/result values, and report feature-specific Support, Interface,
  Brim and explicit Support brim paths/tools. Validate fixed uniform support
  positions only with corroborated single-nozzle A1 tool mapping.
- Preserve existing legacy tool inputs and tool count (138), copy/hash/readback
  guards, geometry/painting/layout and filament-sequence bytes. Expose existing
  sequence JSON read-only; no invented `brim_filament` or sequence-edit tool.
- Add fixture/mock acceptance for the 0.2-mm A1 mixed-material case. Effective
  per-object post-normalization values and mechanical stability are not proven;
  track the read-only API dependency in
  [maziggy/bambuddy#3952](https://github.com/maziggy/bambuddy/issues/3952).
  No migration, printer actions, production writes or deployment.

## 0.24.0

[Release notes and Base64 compatibility acceptance](docs/releases/release-0.24.0.md).

- Add optional `include_base64` (boolean, default false) to
  `get_camera_snapshot` and `analyze_camera_image`. When true, `base64`
  contains standard Base64 of the identical full image in structured and text
  metadata, following `get_archive_image`. Otherwise the field is omitted.
- Preserve native MCP JPEG/PNG Image Content, one-frame capture, all metadata,
  size/quality options and same-delivered-image ROI/histogram metrics.
- Bound the complete camera JSON-RPC response to 12 MiB, counting the native
  image, text, structured metadata and actual request ID. Oversized responses
  return an actionable tool error without recapture or automatic image changes;
  existing 4 MiB capture/encoded-image limits remain.
- Reject JSON-RPC batches containing camera image calls before dispatch,
  including legacy protocol batches, to preserve complete response accounting.
- Match the SDK's exact-case envelope keys and numeric request-ID normalization
  when budgeting camera responses; mixed-case shadow fields and scientific
  notation cannot undercount the returned ID or hide camera batch calls.
- Match SDK duplicate-key/null tool-name decoding and reject malformed legacy
  batches, including trailing JSON, before dispatch to retain the response ceiling.
- Document native clients such as Copilot versus opt-in Base64 compatibility
  for clients such as ChatGPT. The cause of inaccessible native images along
  the OpenAI tunnel/integration path remains unproven; production acceptance
  is separate. No migration, new tools, deployment or device-setting changes.

## 0.23.0

[Release notes and camera acceptance](docs/releases/release-0.23.0.md).

- Add read-only `list_cameras`, `get_camera_status`, `get_camera_snapshot`
  and `analyze_camera_image`, native MCP JPEG/PNG Image Content and exact
  same-delivered-frame ROI/histogram/quality metrics. The catalog contains
  138 tools, including previously unreleased storage inspection.
- Prefer native BamBuddy snapshots with shared API-key view authorization
  and a fail-closed chamber-light guard. Optional `MCP_CAMERAS_FILE` registers
  private-LAN RTSP fallbacks; bounded FFmpeg capture rejects redirects and
  foreign control origins. The non-root runtime image now includes FFmpeg.
- Document configured versus measured evidence, receipt versus sensor
  timestamps, color/range interpretation and metric formulas. Actual
  ChatGPT-tunnel rendering and station/hardware acceptance remain open.
- Enforce the capture ceiling during subprocess stdout copying; guard active
  viewers with explicit shared-endpoint evidence; retain standalone cameras
  during native outages; separate settings and camera denials; measure status
  without delivery encoding; accept equivalent RTSP default ports.
- Skip stale fallback associations without hiding other cameras, exclude
  overlapping unshared-source captures, leave failed frame receipt times null,
  and compare equivalent IPv6 relay origins by parsed IP address.
- Add `get_printer_storage`, `list_printer_files`, `analyze_printer_storage`
  and `cleanup_printer_storage` (blocked dry-run only), using BamBuddy's existing
  printer file/storage GET routes.
- Separate upstream listed-file byte sums from actual filesystem allocation.
  Total/used capacity, utilization and verified SD availability stay null;
  free bytes are reported only when BamBuddy returns its parsed AVBL value.
- Bound scans, validate paths and retention inputs, protect every file, and
  provide printer-bound, expiring, single-attempt cleanup plan IDs.
  Execution always returns an explicit error: upstream cannot prove file
  provenance, reliable retention times, fresh state and atomic job exclusion.
- Storage inspection adds no credentials, direct FTPS client, printer actions,
  storage writes or mandatory migration. No deployment was performed. See [limitations and acceptance
  checks](docs/printer-storage.md). Issue #51 remains open.

## 0.22.0

[Release notes and operator acceptance](docs/releases/release-0.22.0.md).

- Rename managed files and folders by exact ID, with expected names, dry-run
  conflict checks and fresh readback. `move_file` optionally updates the name
  and destination in one native metadata request.
- Preview visible empty-folder candidates. `delete_folder` does not invoke
  BamBuddy's recursive deletion and reports safe deletion as unsupported.
- Opt in to an explicit `.gcode.3mf` filename or a plate-based filename.
  The persistent slice journal ties the request to the exact result file and
  prevents reissuing an uncertain placement write.
- The catalog contains 130 tools. No breaking input changes or mandatory
  migration; named slice results require a persistent journal.

## 0.21.0

[Release notes and operator acceptance](docs/releases/release-0.21.0.md).

- Preserve the exact linear matrix of a translated 3MF instance, including
  mirrored and non-singular sheared transforms. Verify translated bounds, the
  stored copy and the unchanged source.
- For `arrange_existing`, try a conservative translation-only layout before
  contour nesting. Keep an already clear layout when possible and report when
  mirrored or sheared instances are restricted to translation.
- Report search phase durations and controlled internal-budget outcomes.
  Incomplete or geometrically invalid plans remain non-writable.
- No new tools, migration or configuration. The catalog remains at 126 tools.

## 0.20.0

[Release notes and acceptance](docs/releases/release-0.20.0.md).

- Add five raft and six extended support settings to the shared typed
  process editor, reconstruction and slicing allowlist, using reviewed
  Bambu Studio bounds and serialization.
- Record explicit process overrides even for unchanged requested values.
  Preserve other override groups and verify new project ZIP/CRC before upload.
- Compare source, result and G-code for raft, extended support and brim;
  expose verified, mismatch, result-only and unavailable evidence.
- Report first confirmed model extrusion Z, support/interface, brim and
  explicit raft path evidence in existing analysis tools. Bambu's shared
  support labels cannot prove a raft; unknown features no longer count as model.
- No new tools, migration or configuration. Still 126 tools; no print control.

## 0.19.0

[Release notes and acceptance](docs/releases/release-0.19.0.md).

- Add opt-in HTTPS BamBuddy user authentication for local process and filament
  preset writes. Reads, readback and unrelated tools keep using the same API key.
- Report read capability and configured write mode in `get_server_info` without
  attempting a login or write; untested write permissions remain unverified.
- Verify stored process settings separately from effective Slicer values, add
  a dry-run to full-JSON filament saves, and reject local filament rename
  collisions.
- Explain project-vs-preset precedence in spool-based slice results. Explicit
  `process_overrides` still take priority and are checked against G-code.
- Still 126 tools. No configuration changes are needed unless opting in.

## 0.18.1

- Preserve repeated and optional part IDs during inspection. ID-based edits still require one matching XML node.
- Separate compressed archive, expanded ZIP and model XML limits, and stream model XML from ZIP entries. Settings previews avoid rebuilding the archive.
- In spool-based slicing, forward ordered spool colors and explicit process overrides, and compare overrides with G-code readback.

## 0.18.0

[Release notes and acceptance](docs/releases/release-0.18.0.md).

- Add `preview_instance_duplication` and `patch_instance_duplication`:
  verified copies of one exact instance. Copies share the mesh resources,
  paint, parts, modifiers and object settings, and get new Bambu instance
  IDs, `identify_id` values, UUIDs and assemble entries.
- Add `preview_auto_arrange` and `patch_auto_arrange` with the modes
  `arrange_existing`, `maximize_copies` and `fixed_count`. Collisions are
  tested on the XY contours of the transformed meshes, so concave shapes
  can nest. Strategies are grid, staggered, alternating (interlocking 180°
  pairs) and bottom-left nesting, with optional 15° rotation steps.
- Account for edge margin, bed exclusion areas, brim/support/raft allowances
  and a prime-tower reserve. Refuse sequential printing and printer profile
  mismatches.
- Previews return a plan hash, utilization figures, alternatives, timing, an
  explicit heuristic/optimality status, an optional linear filament estimate
  and a scale PNG top view. Patches refuse stale or modified plans,
  collisions and area violations, and verify the stored file and the
  unchanged source by readback.
- The server registers 126 tools.

## 0.17.0

[Release notes and acceptance](docs/releases/release-0.17.0.md).

- Add `MCP_MAX_CONCURRENT_REQUESTS` (default 2, 1–16) for sharing the single
  instance between the ChatGPT tunnel and local LAN clients.
- Validate the `POST /files` name, folder, optional `expected_sha256` and 3MF
  model before writing; return `413` for oversized uploads.
- Stop at startup when the slice journal directory is not writable; the image
  provides `/state` owned by the runtime user.
- Document direct LAN and local HTTPS access, Codex, VS Code and Claude Code
  configuration, and local 3MF transfer.
- The server registers 122 tools.

## 0.16.0

[Release notes and acceptance](docs/releases/release-0.16.0.md).

- Add native BamBuddy supplier lookup by ID, listing, creation, updates and
  reference-guarded deletion with dry-run.
- Add verified spool supplier assignment, edits and removal, plus a dry-run
  batch that validates every entry before writing and reports partial results.
- Accept confirmed gross EUR purchase prices and calculate the spool's
  `cost_per_kg` from nominal fill weight using integer cents.
- The server registers 122 tools.

## 0.15.0

[Release notes and acceptance](docs/releases/release-0.15.0.md).

- Allow repeat manual inventory weighing on locked spools. Use BamBuddy's
  native weight PATCH without unlocking, resetting the usage baseline or
  changing scale metadata. Verify weight, tare, lock and spool metadata by
  independent readback.
- Add accessory deduction, dry-run and an expected remaining-weight check to
  `update_spool_weight`. Add `update_spool_weights_batch` with whole-batch
  preflight, per-spool readback and stop-on-error reporting.
- The server registers 112 tools.

## 0.14.1

[Release notes and acceptance](docs/releases/release-0.14.1.md).

- Fix local filament patching on BamBuddy 1.3.2 by reading the stored
  `/local-presets/{id}` JSON directly. The process-only `preset-values`
  endpoint is no longer called for local filament patches.
- Accept typed filament values and Bambu string-array encodings, retain all
  unchanged settings and profile identity fields, provide a no-write dry run,
  and verify the exact stored preset with an independent readback. Reject
  inherited stored snapshots that BamBuddy 1.3.2 would materialize during PUT.
- Read local process profiles from `/local-presets/` as well as the unified
  Slicer catalog, preserving numeric local IDs while standard profiles retain
  their exact-name IDs.
- Add explicit optional slice bed-type intent, warn on differences from
  embedded historical settings, and verify selected profile bed temperatures
  against the G-code configuration and bed-temperature commands.
- Normalize semicolon-separated quoted filament profile names from G-code
  against JSON arrays without losing filament position order.

## 0.14.0

[Release notes and acceptance](docs/releases/release-0.14.0.md).

- Add read-only archive tools: `list_archives`, `get_archive`, `get_archive_print_runs`, `get_archive_image` and `inspect_archive_3mf`. Separate planned slicer values from recorded run values, mark missing data as unavailable and link library files only by identical SHA-256.
- Add `preview_editable_project` and `create_editable_project`: rebuild a re-sliceable 3MF from a sliced library file, a G-code 3MF, a print archive or an editable project on the server. Only G-code, its checksums, the slice report and their references are removed; everything else is copied byte for byte and verified.
- Select exact objects/instances or plates for a reprint, optionally on one plate or centred, keeping parts, modifiers, overrides and painting.
- Add project-specific `filament_changes` per filament position and extend process and object/part allowlists (infill patterns, wall overlap, support base spacing, bridge and overhang speeds).
- Validate slice results against recorded object labels and, in embedded-settings mode, against the G-code configuration block.
- Add process profile listing, reading, comparison, compatibility checks and guarded local profile writes.

## 0.13.0

[Release notes and acceptance](docs/releases/release-0.13.0.md).

- Add exact standard filament lookup, cloning, targeted patching, deletion with an inventory reference scan, and bulk spool assignment with per-write verification.
- Resolve effective material settings through the running Slicer when BamBuddy exposes filament preset values. Report unsupported and unresolved profiles before sending a dependent write.
- Preserve existing target K assignments when saving product filament defaults. Skip copying K assignments from the source spool.

## 0.12.1

[Release notes and acceptance](docs/releases/release-0.12.1.md).

- Preserve the native default of one required BOM unit when the import omits the quantity. Explicit zero remains valid.
- Require explicit parent mapping for linked-folder imports, validate ZIP manifest files before writing, and report created file and folder IDs if import readback fails.
- Reject case-insensitive folder collisions and require managed writable parents for child folders.

## 0.12.0

[Release notes and acceptance](docs/releases/release-0.12.0.md).

- Added 35 native BamBuddy project tools for metadata, covers, library files and folders, existing print history, progress, BOM, templates, timeline, import and export.
- Added project API read probes to `get_server_info` and retained the dynamically enumerated tool inventory.
- Added typed partial updates, independent mutation readback, guarded attachment transfer and authenticated binary exports using the existing credentials.
- Added the [API coverage matrix](docs/native-project-api.md) and [release acceptance procedure](docs/releases/release-0.12.0.md).

Previous changes and acceptance procedures are recorded in the
[release notes](docs/releases/README.md).
