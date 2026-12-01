---
title: Filament profile management
description: BamBuddy API requirements, guarded MCP behavior, and acceptance steps for filament profile management
---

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
