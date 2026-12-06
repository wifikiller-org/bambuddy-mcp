# 0.22.0 - Library management and named slice output

## Changes

The MCP catalog now has **130 tools**. `rename_file` and `rename_folder`
support exact-ID renames, expected names, dry-run checks and readback.
`move_file` remains unchanged for its original arguments. Supply both
`expected_filename` and `new_filename` for a combined managed move/rename
with one native metadata update.

`preview_empty_folder_cleanup` lists visible occupancy and blockers.
`delete_folder` never calls the native recursive permanent delete:
BamBuddy v1.3.2 and the reviewed development revision have no atomic
empty-only operation. A preview cannot authorize deletion.

`slice_model` optionally accepts an explicit `.gcode.3mf` output filename
or a plate-based strategy. `get_slice_status` locates the exact completed
job result and applies the requested name and destination. Technical slice
completion, placement and G-code validation remain separate results.

No breaking input changes or mandatory migration. Named slice results
require a writable persistent journal. Keep the existing journal volume
and use the same API key, with Manage Library and applicable owner update
rights. Review the [native API and capability matrix](../library-folders.md#versioned-api-contract)
and [deployment instructions](../deployment.md#persistent-slice-journal).
Concurrent updates and restricted visibility can still produce duplicate
display names; the managed metadata route does not overwrite file bytes.

## Acceptance

Local checks passed on Go 1.25: formatting, vet, the full test suite
(including MCP integration and the exact production allowlist), race tests,
the dependency lock check and a Linux/amd64 container build. Mock and
synthetic fixtures cover metadata and byte preservation, permission denial,
conflict handling, dry runs, refusal to call native folder deletion and exact
slice placement across MCP restarts. Production acceptance and the optional
real-slicer regressions were not run.

### Pending deployment and operator acceptance

1. Once the PR is approved and merged, deploy the published image by exact
   commit tag with the existing authentication and journal volume. Refresh
   the MCP connector and confirm `get_server_info` reports 0.22.0 and 130
   tools. Confirm the backend and read-only capability states. Do not
   deploy or touch the production library without explicit approval.
2. Inspect the exact project tree, the destination folder, each file ID,
   names, associations and the available SHA-256 evidence. Keep original
   and editable projects unchanged. Preview eligible empty-folder candidates.
3. Dry-run each intended rename with its exact current name. Proceed only
   after approval and verify the same ID, intended name, expected folder
   and unchanged content evidence. Move only the intended pending
   results; leave already printed plates in their current folders.
4. Recheck the destination by exact IDs and the original IDs independently.
   Check candidate folders again. Empty-looking folders must remain in
   place: `delete_folder` reports unsupported and sends no DELETE. Stop
   on any ambiguity or unexpected movement, and reconcile uncertain writes
   by readback rather than trying again.
5. If separately approved, check named slices with a synthetic multi-plate
   model in a test tree. Poll each exact job and verify distinct result
   IDs and `_P03`/`_P05` names in the same version folder. Verify G-code
   evidence separately. No physical printer or queue operations.
