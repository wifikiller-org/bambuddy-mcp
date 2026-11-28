# bambuddy-mcp
MCP server for Bambu Studio server-side slicing and 3MF analysis


## Native inventory (BamBuddy 1.3.2)
The existing BAMBUDDY_API_KEY must also have Manage Inventory permission. No second key or container is required. Keep the existing slicing permissions and MCP_TOKEN. Replace the key in Portainer, redeploy, verify both inventory and slicing, then revoke the old key.

Tools: list_spools, get_spool, search_spools, create_spool, update_spool, update_spool_weight, list_filament_profiles.
Inventory is native BamBuddy, not Spoolman. Weight inputs are grams; specify exactly one of gross_weight or remaining_weight. Gross minus total tare gives remaining filament; label_weight minus remaining gives weight_used. For creation, supply original label_weight and core_weight, or explicitly select tare_reference (bambu-petg 251g, sunlu-gen3 220g, elegoo-petg-pro 148g; approximate references, override with measured tare). Updates use the stored tare unless overridden. Locked or archived spool weights are not changed. Matching brand/material/color blocks creation unless allow_duplicate is explicitly requested for another physical spool. This is a best-effort check within one MCP process, not a database uniqueness constraint. After uncertain POST results, read inventory before retrying. No deletion, archive, or counter reset tools. Weight PATCH does not submit a scale reading or alter the consumption baseline explicitly. Actual backend behavior must be verified after deployment.

Tests: go test ./... (mock inventory client; no live inventory writes).

## Library deletion
`delete_file` requires a positive library file ID and exact filename. It checks live metadata and confirms the matching ID, exact filename, and explicit `is_external: false` in `/library/files?include_root=false` before deletion; file details alone can default that flag incorrectly. It rejects external or unconfirmed files and uses the existing API key to move one managed library file to BamBuddy's trash (soft-delete). It verifies absence from the active library; it never purges trash, deletes folders or retries a DELETE automatically. If deletion or verification is uncertain, inspect BamBuddy before retrying. Metadata checking is not atomic with deletion; avoid concurrent edits to the target. No additional key or deployment configuration is required if the existing key has deletion permission.
