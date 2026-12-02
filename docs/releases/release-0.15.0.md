# BamBuddy MCP 0.15.0

## Changes

- Allow repeat manual weighing of locked native inventory spools without
  unlocking them, resetting the usage baseline or changing scale metadata.
- Add accessory deduction, dry-run and an expected remaining-weight check to
  `update_spool_weight`.
- Add `update_spool_weights_batch` with whole-batch preflight, per-spool
  readback and stop-on-error reporting.
- Verify weight, tare, lock and spool metadata by independent readback.

## Deployment and acceptance

The server registers 112 tools. Reuse the existing key with Read Status and
Manage Inventory permissions. Refresh the connector catalog and confirm the
version and count with `get_server_info`.

Required checks (not recorded as run here):

1. Preview a measurement for an exact active spool ID with `dry_run: true`.
   Compare tare and accessory deductions with the expected remaining weight.
2. With explicit authorization, weigh a designated test spool and verify the
   resulting weight, lock and unchanged metadata by fresh readback.
3. Preview a batch before writing. If a write is uncertain, read inventory
   before retrying; verified earlier entries are not rolled back.

See [manual weighing](../mcp-tools.md#manual-spool-weighing) for inputs and
recovery behavior.
