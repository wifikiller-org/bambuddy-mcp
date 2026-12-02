# Native inventory

Inventory is native BamBuddy, not Spoolman. Reuse the existing
`BAMBUDDY_API_KEY` with Read Status and Manage Inventory permissions.
No second key or container is required. Keep the existing slicing permissions
and `MCP_TOKEN`.

## Find and create spools

Use `list_spools`, `get_spool`, `search_spools`, `create_spool` and
`update_spool` for inventory records, and `list_filament_profiles` for profiles.

For creation, supply the original `label_weight` and `core_weight`, or select
an approximate `tare_reference` (`bambu-petg` 251 g, `sunlu-gen3` 220 g, or
`elegoo-petg-pro` 148 g). Matching brand/material/color blocks creation unless
`allow_duplicate` is explicitly requested for another physical spool. This
is a best-effort check within one MCP process, not a database uniqueness
constraint. After an uncertain POST, read inventory before retrying.
No spool deletion, archive or counter-reset tools are exposed.

## Manual weighing

To reweigh an active spool, call `update_spool_weight` with its exact ID and
either `gross_weight` or `remaining_weight` in grams. Gross weighing deducts
the empty spool and any separately specified `accessory_weight`. Specify
`core_weight` only to correct the stored empty-spool weight.

Already locked spools can be weighed again without unlocking them; archived
spools are rejected. Use `dry_run` to check calculations or preview
`update_spool_weights_batch`, and `expected_remaining_weight` to catch a stale
value before writing. A failed batch stops without undoing earlier verified
updates. Read inventory before retrying any uncertain write.

See the [weighing reference](mcp-tools.md#manual-spool-weighing) for inputs,
result states and concurrency limitations.

## Suppliers and purchase prices

Use `list_suppliers` to find and reuse supplier IDs, and
`assign_spool_supplier` to record a purchase source, supplier article number
and optionally the confirmed gross EUR price for one existing spool. Price
calculations use the original nominal fill, not current stock. Preview
multiple assignments with `assign_spool_suppliers_batch` and `dry_run: true`.
No receipts are uploaded and undocumented fields are not written.

See the [supplier reference](mcp-tools.md#suppliers-and-purchase-prices) for
supplier management, link removal, price evidence and partial-write recovery.

## Filament associations

See [filament profile management](filament-management.md) for local presets,
product defaults, spool-aware slicing and read-only AMS checks. Inventory
associations, Slicer references and printer calibration are distinct evidence.
