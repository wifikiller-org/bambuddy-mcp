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
