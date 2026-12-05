---
title: Filament profile management
description: BamBuddy API requirements, guarded MCP behavior, and acceptance steps for filament profile management
---

## Profile and default workflow

Reuse the existing API key with inventory and local preset access, plus printer
read access. Reads and inventory writes need no new credential. For local
preset JSON writes on 1.3.2, see [optional preset write authentication](deployment.md#optional-local-preset-write-authentication). Use `list_printers`,
`get_local_filament_profile`, `save_local_filament_profile`,
`list_spool_filament_presets`, `set_spool_filament_preset`,
`list_printer_k_profiles`, `list_spool_k_profiles`, `assign_spool_k_profile`,
`list_profile_defaults` and `save_spool_as_profile_default`.

The full-JSON save accepts a complete setting object and name; updates require
an explicit local ID. Use `dry_run:true` to check the name and target without
signing in or writing. Use the actual inventory-compatible filament identifier,
not an assumed local database ID. Verify nozzle compatibility before assigning.
K selection uses an exact existing printer profile name and extruder; it does
not trigger printer calibration.

Default copying trims brand, material, subtype and color before checking scope,
and matches product keys case-insensitively, as BamBuddy does. It is
color-specific unless `all_colors` is explicitly requested, including when
the source color is whitespace-only. Replacing a default requires
`replace=true`; defaults do not apply retroactively.

Writes read back saved data. Failed local-preset or default writes report an
uncertain outcome; failed readbacks report a sent write with verification
failure. Read current presets or defaults before retrying either failure.
Read-modify-write protects other entries within one MCP instance; concurrent
UI edits or other instances can still race. Slicing requires explicit preset
references. AMS configuration and actual print-time K selection are separate
from stored associations. Print-control actions remain excluded.

## Original filament preset exports

See [ZIP attachment diagnosis](filament-zip-transport.md) for read-only size and
checksum comparisons.

- `validate_filament_profile_import` checks original base64 `.json` or `.zip`
  exports (maximum 512 KiB) and existing local preset names. Filament type may
  be explicit or identified by `filament_settings_id` or a `filament/` ZIP
  directory; conflicting evidence is rejected. ZIP `bundle_structure.json`
  metadata is not treated as a preset and still undergoes archive safety
  and size checks.
- `verify_filament_profile_import` takes the numeric local preset ID and
  original export as `archive`. It compares all original parameters by name,
  preserving JSON number precision while ignoring equivalent decimal and
  exponent spellings, and lists added fields separately.
- `preview_filament_profile_attachment` accepts an authorized ChatGPT file
  when the connector supplies file parameters. It reports declared compatible
  printers, parent candidates and existing name conflicts. After signed-in UI
  import, supply `verify_local_preset_id` and the same attachment for readback.
  Existing base64 tools remain available.

Direct ZIP and multipart file import are not exposed by MCP. BamBuddy 1.3.2
exposes JSON create/update and multipart import, but its API-key gate excludes
the required `settings:update` permission. Use the signed-in Profiles page for
manual import, then verify readback. The importer can resolve inheritance:
check changed and added fields before associating a spool or setting defaults.
When enabled, the optional MCP user login handles JSON writes only; it does
not change the import or effective-resolution limitations.

Direct import with one key requires a narrowly scoped upstream local-preset
permission, atomic create-if-absent per name, and raw original-setting readback
independent of inheritance. See the [upstream requirements](upstream-api.md).

## Spool-aware slicing

- `resolve_spool_filament_profile` previews Slicer references for 1–32 ordered
  positions using a printer Slicer reference, BamBuddy model and nozzle
  diameter. For each spool it checks explicit selection, nozzle override,
  whole-model override, general association, product default, then opt-in
  Generic. Product defaults prefer exact-nozzle overrides over whole-model
  overrides. Blank overrides fail rather than falling back. Ambiguous,
  incompatible and incomplete selections stop resolution.
- `slice_model` accepts the same `resolution` object alongside `printer` and
  `process`. Use either `resolution` or legacy `filaments`. In spool mode,
  the selected presets are the base; BamBuddy carries some source support
  settings. Explicit allowlisted `process_overrides` apply last and are
  checked against the G-code config. Other embedded process values are not
  guaranteed to carry over. Output includes the ordered plan and a precedence
  warning alongside the job ID.
- `validate_slice_filament_profiles` reads the resulting library 3MF and
  compares embedded names and nozzle data with the plan. It reports available
  embedded material, temperature, flow, cooling, retraction and static pressure
  advance. Use `inspect_model_settings` for recorded object/part overrides.
  Exact inheritance provenance, effective values beyond file evidence and
  printer K calibration remain unverified.

Keep Slicer references (`{source, id}`), numeric local preset IDs and stored
BamBuddy spool filament references distinct. Catalog entries require scoped
compatibility metadata or a matching model-and-nozzle suffix. Use BamBuddy's
model code `X1C` for X1 Carbon; printer preset names may use `X1 Carbon`, while
spool overrides and filament suffixes retain `X1C`.

## AMS, AMS Lite and external holders

`list_ams_slots` joins live status and inventory by printer, unit and tray IDs.
External holders use unit 255 and the BamBuddy inventory tray index. An
assignment can exist while associated hardware is absent or offline.

`validate_ams_mapping` takes a completed sliced library file, a spool resolution
input and one exact AMS address per filament position. Positions may share an
address only for the same spool. It requires sliced-plate metadata and nonempty
G-code for those plates in the same 3MF. For a connected single-nozzle printer,
it compares exact embedded Slicer names separately from tray material, color
and device labels, which may omit a bundled `@BBL` suffix.

Stored K, printer table evidence and slot status are distinct. BamBuddy can
fill status K from that table, so even matching status K leaves `checks_match`
false when a stored K assignment needs verification. The operator confirms
physical loading and identity.

Use `preview_ams_assignment` with exact `printer_id`, `slot`, `spool_id` and
`operation` (`assign` or `unassign`) to inspect inventory and telemetry
conflicts. An optional single-spool Slicer plan is checked against the printer.
The tool reads only and reports reasons such as stale telemetry, busy/unknown
printer state or conflicting assignments.

Direct slot configuration requires BamBuddy's Control Printer scope. Inventory
assignment writes also publish configuration automatically (including deferred
configuration on insertion) and replace the target association without a
conditional update. Both remain manual with the existing key. A narrower
upstream conditional assignment endpoint without automatic device effects
would be needed for explicit MCP assignment.

## BamBuddy 1.3.2 API behavior

The installed BamBuddy release was confirmed as 1.3.2 through
`get_server_info`. The table is based on the versioned FastAPI route
definitions and authorization code.

| BamBuddy API | Behavior |
| --- | --- |
| `GET /api/v1/slicer/presets` | Lists known profiles for the active Slicer. Catalog visibility depends on the selected Slicer, cloud access and stock deduplication. |
| `GET /api/v1/slicer/preset-values` | Supports `slot=process`. Rejects `slot=filament` with HTTP 400. |
| `GET /api/v1/local-presets/` and `GET /api/v1/local-presets/{id}` | Read access uses `settings:read`. |
| `POST /api/v1/local-presets/`, `PUT /api/v1/local-presets/{id}`, `DELETE /api/v1/local-presets/{id}`, and `POST /api/v1/local-presets/import` | Require `settings:update` with authentication enabled. A signed-in user can supply a bearer token with the required permission. BamBuddy denies that permission to API keys, including keys owned by admins. |
| `PUT /api/v1/inventory/spools/{id}/filament-presets` and `PUT /api/v1/inventory/profile-defaults` | Use inventory update permission and replace collections. The product default request includes both preset and calibration associations. |

Sources: [local preset routes](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/local_presets.py),
[unified Slicer routes](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/slicer_presets.py),
[API-key authorization](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/core/auth.py),
[inventory routes](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/inventory.py).

The HTTP 403 occurs before the create handler inspects the profile or its
inheritance. The router's import endpoint has the same permission gate.
At review time, 1.3.2 was the latest published release and upstream main
retained both limitations. The NAS OpenAPI document was not available via
the MCP tools. The versioned route declarations provide the API evidence.

## Proposed upstream changes

- Add an explicit opt-in API-key capability limited to filament mutations on
  local presets. Keep general settings administration restricted. Check the
  requested kind on creation and the stored kind on update or delete. For
  import, enforce the type for every incoming entry before committing any
  changes. Cover read-only, scoped, unscoped, revoked and unrelated keys, as
  well as existing signed-in-user behavior.
- Extend the authenticated preset-value endpoint to accept `slot=filament`
  and resolve through the same active sidecar and preset reference used for
  slicing. Preserve the existing process contract. Use distinct unresolved
  reasons for missing parents, cycles and unsupported sidecars. Return
  `resolved` and a flattened `values` object. When available, include
  `explicit`, the ordered `inheritance` chain, per-key `origins`, and the
  preset `version`. MCP exposes provenance only when the resolver supplies it.
- Add a server-side reference check to deletion in the same transaction as
  the mutation, and an atomic merge or conditional write for spool and product
  associations. MCP serializes its own handlers, takes fresh snapshots and
  verifies readback. External clients can still write between a read and a
  write. References outside inventory and product defaults are outside the
  current delete scan.

The MCP client keeps using the existing BamBuddy API key. Effective profile
tools are tested using a simulated upstream contract. Their behavior against a
supporting BamBuddy release and the actual sidecar still needs verification.

## MCP behavior

Clone selects an exact ID and snapshots Slicer-effective values. Omit
compatibility inputs to retain the source's compatibility, or pass an exact
`compatible_printer` and optionally confirm its `nozzle_diameter`.

`patch_local_filament_profile` deliberately does not call
`/slicer/preset-values`: BamBuddy 1.3.2 accepts only `slot=process` there.
It reads the complete stored `setting` from `/local-presets/{id}` and changes
only requested supported keys. Scalar typed values are encoded into the
stored Bambu representation; a multi-entry Bambu array must be supplied in
full. Unknown keys, values and ambiguous multi-entry edits fail before a
write. Dry run reads but does not write. A real patch keeps the numeric ID,
name, identity fields, all unchanged settings and external spool
associations. It sends one PUT and then performs an independent stored
readback. It never retries an uncertain write.

Stored presets with a non-empty `inherits` value are rejected before dry run
or write: BamBuddy 1.3.2 resolves the parent during PUT and would persist a
materialized snapshot beyond the parameters shown by the patch preview.
Such presets require an upstream exact-replacement endpoint; no write is
sent by MCP.

Stored local settings and Slicer-resolved settings are separate evidence.
The patch result identifies `stored_local_preset` as its source. Clone still
requires upstream filament resolution and depends on a future
`slot=filament` capability. The older full-JSON save remains available with
stored-settings readback.

For a new product default, MCP sends an empty calibration list. When
replacing a matching default it carries forward that default's existing
calibration and any nozzle rows the spool does not supply. `all_colors`
requires a brand, material and product subtype. Calibration assignments are
managed separately from product filament defaults.

The batch assignment tool preflights every spool and returns planned
before/after rows. It applies one spool at a time and returns the verified
subset and stopping spool if a write or verification fails. It verifies
the stored assignment and exact Slicer reference. For temperature evidence
in the actual slice output, inspect the exported 3MF and G-code.

## Productive acceptance

1. Deploy a BamBuddy release with both upstream capabilities and a compatible
   sidecar. Verify them using the existing key. Deploy MCP 0.13.0 and compare
   the 99 registered tools with the live connector catalog.
2. Fetch the exact source profiles and confirm their compatibility,
   inheritance and effective values. Preview all desired clones and confirm
   the effective diff contains only the requested keys. For textured PEI,
   pass `{"textured_plate_temp_initial_layer":["75"],"textured_plate_temp":["70"]}`.
3. Create and verify each clone in order. Compare all effective material
   settings against its exact source, including temperatures for other
   plates. Stop at the first unclear write or mismatch and inspect readback
   before another mutation.
4. Refresh current inventory. Preview the batch for each product and nozzle,
   apply the verified local ID, and re-resolve each stored association.
   Compare existing K associations and save defaults for exact products
   only. Evaluate specialty materials and existing calibrated profiles
   separately.
5. For an optional slice, use a distinct test project and inspect the
   exported 3MF and plate G-code. Verify the selected preset and initial and
   subsequent bed temperatures from the artifact before recording acceptance.
