# Library and 3MF workflows

## Project folders

Use one managed project folder and one subfolder per version. Look up and reuse
exact-name folders under the intended parent; stop if names or IDs are ambiguous.
Keep the unsliced project and its sliced output together, and put test variants
in a separate folder tree. See the [folder tools and API contract](library-folders.md).

Native project records are separate from library folders. See the
[native project API guide](native-project-api.md) for linking folders, metadata,
BOM, templates, imports and exports.

## Managed 3MF export

Call `export_3mf` with a library file `id`. It reads the actual bytes to report
the original filename, MIME type, size and SHA-256. Use a compatible MCP resource
client to fetch files up to 4 MiB or the existing bearer-protected
`GET /files/{id}` for files up to 64 MiB. Both paths use bounded buffering.
The MCP URI by itself does not create a ChatGPT Library file or a browser
download. Verify support in the deployed client. The authenticated HTTP route
requires the existing MCP bearer.

For export/reimport, pass `expected_size` and `expected_sha256` to `import_3mf`.
See [slicing and file transfer](mcp-tools.md#slicing-and-file-transfer).

## Global project settings

Use `validate_3mf`, then `preview_3mf_changes` with an unsliced library ID and
typed settings, for example `{"wall_loops":3,"sparse_infill_density":20}`.
Pass that plan's source hash and an explicit new filename to
`patch_3mf_settings`. Check the destination for collisions and preserve the
original. The copy is uploaded and read back byte for byte. All ZIP entries
outside the requested settings members are copied verbatim. Optional
`model_changes` explicitly changes exact object/part/plate overrides in the
same copy; without it, existing overrides remain intact.

Use the normal slicing workflow to choose printer, process and filament
presets. Direct profile, nozzle, temperature and cooling rewrites are outside
the global project editor's allowlist. Existing G-code yields a rejection.
See the [Bambu Studio process schema](https://github.com/bambulab/BambuStudio/blob/master/src/libslic3r/PrintConfig.hpp)
for the underlying setting families, and the separate
[archive reconstruction workflow](archive-reprint.md) for sliced sources.

### Raft and support

Use exact source and version-folder IDs. For a sliced source use
`preview_editable_project` / `create_editable_project` instead of patching
its G-code. Put experimental variants under a separate test folder tree.

Example read-only preview for the reference unsliced library file (confirm
its current identity first):

```json
{"id":130,"changes":{"raft_layers":3,"raft_expansion":3,"raft_contact_distance":0.1,"raft_first_layer_density":90,"raft_first_layer_expansion":-1,"support_remove_small_overhang":false,"support_expansion":1}}
```

Then call `patch_3mf_settings` with the same `id` and `changes`, the returned
`expected_source_sha256`, a distinct `filename`, and the exact `folder_id`.
Require verified byte/name/folder readback before slicing the new ID.
No original, shared process preset or filament profile is changed.
Setting `raft_layers` to 0 disables the raft.

For the embedded-settings slicing path use exact printer, process and
filament references, without spool `resolution`. Put the slice in the same
version folder and poll only its returned job ID. In resolution mode the
selected profiles take precedence; use explicit `process_overrides`.
Inspect `get_slice_status.result_validation.gcode_config`, then
`get_layer_statistics` or `get_slice_report` for actual path evidence.
See [supported parameters and evidence states](mcp-tools.md#expanded-process-settings).
Matching raft parameters alone do not prove raft extrusion.

For tree-support strength parameters and the global/object conflict workflow,
see [support settings](support-settings.md). Optional `model_changes` lets a
preview explicitly change or remove object overrides alongside process and
per-position filament edits in one verified new copy. A matching global value
alone does not establish that it was effective for an object.

## Scoped model and plate settings

Read IDs with `inspect_model_settings`. Call `preview_model_settings_changes`
with the source ID, exact object and optional part ID, or exact plate ID.
For supported model scopes, set wall/shell and infill overrides or an existing
one-based filament position. Plate scope supports `bed_type`. Use
`remove: true` to remove a supported explicit override and restore inheritance.
Apply with `patch_model_settings`, the preview hash and a new filename.
The byte-preserving XML edit targets only the selected metadata element.
Other scope/setting combinations are rejected. Use `compare_model_settings`
afterward and slice the new copy to evaluate effective settings.
See the [Bambu 3MF implementation](https://github.com/bambulab/BambuStudio/blob/master/src/libslic3r/Format/bbs_3mf.cpp).

For translations, rotations and plate changes, see the
[instance tools](mcp-tools.md#project-instances) and
[layout validation](mcp-tools.md#plate-layout-and-geometric-validation).
Resolve object and zero-based instance identities before editing. Geometric
evidence is bounding-box based; unsupported geometry and toolpath-dependent
conditions remain unknown.

## Duplication and plate arrangement

To add copies of an instance or to arrange a plate, use the preview and patch
pairs described in [Instance duplication and plate arrangement](plate-arrangement.md).
They follow the same rules as other 3MF edits. They work on an unsliced
source, require exact IDs and the preview hashes, and save a distinct file
in the version folder. Every write is verified by readback. Slice the saved
project and validate the slice report before relying on the arrangement.

## Slicing and result verification

Use exact source, folder and job IDs. Poll the returned job until placement in
the intended version folder is verified. Inspect `result_validation.state` and
the actual result archive; a completed upstream job alone is not validation.
See [slice result evidence](mcp-tools.md#slice-result-evidence-in-0111) and the
[persistent slice journal](deployment.md#persistent-slice-journal).

Use [spool-aware resolution](filament-management.md#spool-aware-slicing) when
selecting inventory filaments. See [archive reconstruction](archive-reprint.md)
to prepare an editable copy from a sliced source without controlling a print.

## Library deletion

`delete_file` requires a positive library file ID and exact filename. It checks
live metadata and confirms the matching ID, exact filename, and explicit
`is_external: false` in `/library/files?include_root=false` before deletion;
file details alone can default that flag incorrectly.

It rejects external or unconfirmed files and uses the existing API key to move
one managed library file to BamBuddy's trash (soft-delete). It verifies absence
from the active library; it never purges trash, deletes folders or retries a
DELETE automatically. If deletion or verification is uncertain, inspect
BamBuddy before retrying. Metadata checking is not atomic with deletion; avoid
concurrent edits to the target. No additional key or deployment configuration
is required if the existing key has deletion permission.

## Scope and recovery

Stop when readback is unclear. Never automatically repeat a failed or uncertain
write. Starting, stopping, cancelling, pausing, resuming or queueing prints,
filament load/unload and calibration are outside these workflows.
