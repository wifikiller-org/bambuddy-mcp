# BamBuddy MCP 0.16.0

## Changes

- Add native supplier listing, exact-ID lookup, creation, updates and
  reference-guarded deletion with dry-run.
- Add verified spool supplier assignment, edits and removal, plus a batch
  that validates every entry before writing and reports partial results.
- Accept confirmed gross EUR purchase prices and calculate `cost_per_kg`
  from nominal fill weight using integer cents.

## Deployment and acceptance

The server registers 122 tools. Reuse the existing key with Read Status and
Manage Inventory permissions. Refresh the connector catalog and confirm the
version, count and supplier tools with `get_server_info`.

Required checks (not recorded as run here):

1. List suppliers and resolve exact supplier and test-spool IDs.
2. Preview assignments with `assign_spool_suppliers_batch` and `dry_run: true`.
   Compare purchase-source changes and any confirmed EUR price calculation.
3. With explicit authorization, apply a designated test assignment and verify
   links, cost and unaffected associations by fresh readback.
4. Preview deletion of a referenced supplier and require rejection. Never
   automatically repeat an uncertain write; reconcile partial steps first.

See the [supplier reference](../mcp-tools.md#suppliers-and-purchase-prices) for
price evidence, permissions and recovery.
