# BamBuddy upstream API changes

## Conditional AMS inventory assignment

BamBuddy 1.3.2's assignment POST replaces a slot and publishes or defers
configuration. The slot-configuration route requires Control Printer.
The separate safe endpoint would accept printer, unit, tray and spool IDs,
and an expected association ID/revision, or an explicit empty expectation.
It would derive printer scope from the same key, check an inventory-only
permission, and compare and update within the existing per-printer lock and
database transaction. A mismatch returns HTTP 409 with a safe current revision.
An unassignment similarly requires the current association ID. The inventory
operation must suppress MQTT publishes and the deferred replay for that row.
Physical identity and connected, fresh idle state would be checked independently.
If a separate narrow slot-configuration route is added, it should whitelist
only material/color and existing K references, require fresh locked idle state,
reject changes to other slots, and return device acknowledgement and telemetry
evidence independently of any database commit.

References are the [inventory route](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/inventory.py)
and [printer route](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/printers.py).

## Original filament profile import

The 1.3.2 JSON create and multipart import routes require `settings:update`,
which the API-key allowlist excludes. The existing importer can resolve base
settings during upload. A narrow `local_filament_presets:import` API-key grant
should cover only a filament import route, never general settings writes.
A dry run should identify exact names, hashes, target printer constraints
and dependencies. Writing should require an explicit expected absence or
revision for every name and an atomic batch transaction. Return original
and resolved settings separately, with stable IDs and a readback endpoint;
existing profiles should require a separate explicit replacement capability.
The ordinary read scope can verify the original and resolved JSON after commit.
A single-key workflow can then reuse existing verified inventory assignment and
product default tools independently.

References are the [local preset routes](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/local_presets.py)
and [API-key allowlist](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/core/auth.py).

## Local process profile writes

BamBuddy 1.3.2 uses the same `Permission.SETTINGS_UPDATE` dependency for
create, update and delete of all local preset types, including `process`.
`SETTINGS_UPDATE` is deliberately absent from the API-key permission map, and
the key authorization layer returns HTTP 403 even when the key owner is an
administrator. Process reads remain available through `GET /local-presets/`,
`GET /local-presets/{id}` and the unified Slicer catalog.

A narrow upstream fix is required: add an opt-in API-key scope dedicated to
local preset management, migrate and expose that scope, and replace the three
local-preset write gates with a scoped permission check that still accepts
authorized users. Leave the broad administrative `settings:update` routes
unchanged. The scope should be type-aware on creation and on the stored row
for update/delete. Keep import and bulk reclassification outside this grant,
and add tests for unscoped, deactivated, wrong-owner and authorized keys.
