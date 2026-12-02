# BamBuddy upstream API changes

## Native suppliers and purchase cost (BamBuddy 1.3.2)

| Route | Native behavior and MCP use |
|---|---|
| `GET /api/v1/inventory/suppliers` | Master list with reference counts spanning both inventories, without an archive filter. No separate master detail GET; MCP matches an exact ID in this list. |
| `POST /api/v1/inventory/suppliers` | Create master. Native case-normalized name uniqueness also protects against concurrent duplicates. |
| `PATCH /api/v1/inventory/suppliers/{supplier_id}` | Update explicitly supplied master fields. |
| `DELETE /api/v1/inventory/suppliers/{supplier_id}` | Upstream checks references; MCP sends DELETE only when list readback shows zero references, including archived spools. |
| `GET /api/v1/inventory/spools/{spool_id}` | Read nested `suppliers` and protected spool fields. No separate supplier-link GET. |
| `PUT /api/v1/inventory/spools/{spool_id}/suppliers` | Replaces the entire link set and may regenerate link IDs. MCP rechecks the previous set and verifies all retained fields by supplier ID. |
| `PATCH /api/v1/inventory/spools/{spool_id}` | Update only `cost_per_kg`; never send weight or note fields. |
| `GET /api/v1/inventory/spools/{spool_id}/filament-presets` | Independently verify stored per-printer overrides remain unchanged. |

Reads require Read Status and writes require Manage Inventory on the same
key. See the FastAPI [route declarations](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/inventory.py#L837),
[supplier OpenAPI models](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/schemas/supplier.py),
and [spool OpenAPI models](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/schemas/spool.py#L181).
`quoted_price_per_kg` is independent of `cost_per_kg`, the spool's cost
basis. These writes do not edit usage events or their recorded costs.
BamBuddy groups usage by the current purchase-source link, so changing a
source can change which supplier historical events are grouped under.

## Manual native-inventory weighing (BamBuddy 1.3.2)

| Route | Permission and use |
|---|---|
| `GET /api/v1/inventory/spools/{id}` | Inventory read; exact ID, archive state, label, tare, weight, lock, baseline and spool metadata including stored K associations. |
| `GET /api/v1/inventory/spools/{id}/filament-presets` | Inventory read; independent per-printer filament overrides, checked before and after the write. |
| `PATCH /api/v1/inventory/spools/{id}` | Manage Inventory; native manual edit with `weight_used` and optional `core_weight`. |

The [inventory route](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/inventory.py#L1740)
and [OpenAPI request/response models](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/schemas/spool.py#L181)
define the contract. The PATCH does not reject a previously locked spool;
providing `weight_used` sets `weight_locked` to `true` in the same update.
The lock protects manual values from automatic AMS weight synchronization.
`weight_used` is nominal fill minus remaining; the UI floors historic
remaining values at zero. Legacy negative `weight_used` values can be read
and corrected, but are never sent in a new measurement. The manual
correction can change the displayed
consumed amount (`weight_used - weight_used_baseline`, floored at zero),
but does not reset `weight_used_baseline` or write per-print usage events.

The separate [SpoolBuddy scale route](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/spoolbuddy.py#L1219)
records gross `last_scale_weight` and its `last_weighed_at` timestamp. It
uses the saved tare, clamps calculated weights and can target Spoolman
instead of the native spool with the same ID. It is not used for manual
MCP inventory corrections; any prior scale metadata is preserved.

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
