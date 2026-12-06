# Project folders in BamBuddy 1.3.2

Use one managed library folder per project and one subfolder per version.
Keep the unsliced project and its sliced output together, for example
`Helmet/V2/Helmet_V2.3mf` and `Helmet/V2/Helmet_V2.gcode.3mf`. Put test
variants under a separate tree such as `MCP tests/0.10.0/Global override`.

1. Call `list_folders` and identify the exact project and version IDs.
2. Use `create_folder` with `name` for the project and with `name` and
   `parent_id` for the version. It reuses an exact sibling, rejects ambiguity
   and case-only conflicts, and verifies the returned ID, name and parent.
3. Pass the version ID as `folder_id` to `import_3mf`,
   `patch_3mf_settings` or `patch_model_settings`. For either patch, preview
   first and pass its source SHA-256 plus a distinct filename. The server
   verifies the new file ID, name, folder and exact uploaded bytes. Omitting
   the folder retains root upload behavior. The authenticated binary upload
   endpoint also accepts `folder_id` as a query parameter.
4. Pass the same version ID to `slice_model`, then poll its exact job ID
   with `get_slice_status` until it returns a verified `placement`. A
   destination different from the source authorizes a single move of the
   completed output during polling. An omitted destination retains the
   upstream source-folder behavior. With the [persistent journal](deployment.md#persistent-slice-journal), restart and poll the same job to resume verified placement. With an unset journal path, inspect the job and exact result ID before using `move_file` after restart.
5. Use `move_file` with the exact file `id` and destination `folder_id`.
   It checks the destination and verifies the resulting file ID, name and
   folder. Moving a file already in that folder is a verified no-op.

Folder and file reads require library visibility. Creating folders, importing
and slicing require library upload permission. Moving requires the appropriate
library update permission. A targeted slice across folders needs both.
Destinations must be managed folders. If a write or readback is uncertain,
inspect the IDs and files before taking another action. In particular, a
slice can succeed in its source folder even if its final placement fails.

## Renames and cleanup

Read the current ID, name and folder first. Require `state: validated` on
preview or `state: already_applied` for a verified no-op. After a write, require
`state: updated` and `verified: true`. Do not reissue a write with uncertain
readback; inspect the exact record and its bytes first.
An expected filename mismatch blocks the operation, including move previews.
Only an explicit new filename already present in the requested folder can
bypass the mismatch as a no-op.

| Tool | Example arguments |
| --- | --- |
| `rename_file` | `{"id":7,"expected_filename":"Source.gcode.3mf","new_filename":"Source_P05.gcode.3mf","dry_run":true}` |
| `move_file` | `{"id":7,"folder_id":12,"expected_filename":"Source.gcode.3mf","new_filename":"Source_P05.gcode.3mf","dry_run":true}` |
| `rename_folder` | `{"id":12,"expected_name":"Version 2","new_name":"V2","dry_run":true}` |
| `preview_empty_folder_cleanup` | `{"root_folder_id":12,"recursive":true}` |
| `delete_folder` | `{"id":13,"expected_name":"Unused","expected_parent_id":12,"dry_run":true}` |

Only managed records are eligible for rename. A new filename must be a valid
basename of at most 255 UTF-8 bytes, with the original `.3mf` or `.gcode.3mf`
suffix. On readback, MCP checks the ID, name, folder, size, type, stored path,
visible link fields and metadata. It distinguishes unchanged stored SHA-256
from independent hash verification using before/after downloads (when there is
no usable stored SHA-256 and the file is at most 64 MiB). Missing byte evidence
is explicit. Renaming a folder compares the visible subtree and its files.

Names are checked case-insensitively among visible siblings, before and after
the metadata update. Within this MCP replica checks and writes are serialized.
BamBuddy has no conditional filename/name update or unique name constraint for
these operations; concurrent clients or keys with partial visibility can
still introduce duplicate display names. Use `library:read_all` when collision
checks must include other owners' rows, and avoid concurrent writers. Managed
file updates don't write to the underlying file path, even if display names
collide. Use exact IDs, never names alone.

The cleanup preview starts below the requested root and reports visible files,
children and links. `visibly_empty` does not prove the folder is empty: limited
visibility, trashed rows or concurrent writes may hide content. A parent can
be marked as potentially empty after removing its visible empty children.
Every row is non-deletable through MCP. No native DELETE, bulk cleanup, or
trash purge is sent, including when `dry_run` is false.

## Named slice output

On the existing `slice_model` request, optionally add
`"output_filename":"Source_P05.gcode.3mf"`, or `"output_naming":"plate"` with
`"plate":5` for `Source_P05.gcode.3mf`. The same source on plate 3 gets
`Source_P03.gcode.3mf`. An explicit name wins. `plate:0` supports an explicit
name such as `Source_All.gcode.3mf` but cannot infer a single plate name.
Omit both options for the old behavior. Without `folder_id` the result stays
beside the source, including at the library root.

Named output requires the [persistent journal](deployment.md#persistent-slice-journal).
The requested name is checked before submission and again before placement.
BamBuddy initially writes under its own name. Poll `get_slice_status` with
the exact job ID: MCP identifies the result by `result.library_file_id` plus
its source metadata and uses one native managed metadata update. Inspect
`technical_status`, `placement` (requested/original/current name and folder,
`state`, `renamed`, `moved`, `verified`) and `result_validation` separately.
A blocked placement preserves the file and does not make a successful slice
technically failed. Resolve a preflight conflict by inspecting both IDs;
if a write may have been sent, it is not repeated, even after an MCP restart.
Only the latest verified placement is retained by the existing journal.

## Versioned API contract

The FastAPI OpenAPI declarations for BamBuddy v1.3.2 specify these routes
under `/api/v1`:

| Route | Contract |
| --- | --- |
| `GET /library/folders`, `GET /library/folders/{folder_id}` | Tree with children and exact parent IDs, and individual folder details. |
| `POST /library/folders` | JSON `name` and optional `parent_id`. |
| `GET /library/files` | Direct folder listing with `folder_id`, `recursive=false` and `include_root`. |
| `POST /library/files` | Multipart field `file`, query parameter `folder_id`, response file ID. |
| `GET /library/files/{file_id}`, `GET /library/files/{file_id}/download` | File identity and placement metadata, and original bytes. |
| `PUT /library/files/{file_id}` | `FileUpdate` -> `FileResponse`; MCP sends only `filename` and/or `folder_id`, in one transaction for a combined managed move/rename. `400` invalid name/external move; `403` ownership/permission; `404` unavailable file/folder; `422` invalid schema. No native collision rejection or conditional update. |
| `PUT /library/folders/{folder_id}` | `FolderUpdate` -> `FolderResponse`; MCP sends only `name`. `403` ownership/permission; `404` missing/invisible folder; `422` invalid schema. Native route also accepts parent, sharing, project and archive changes; MCP does not send those fields. |
| `POST /library/files/move` | JSON `file_ids` and `folder_id`, response counters `moved` and `skipped`. |
| `DELETE /library/folders/{folder_id}` | **Not called.** Native `status`/`message` success means a permanent recursive cascade, not trash or empty-only. Requires `library:delete_own` or `library:delete_all`; may return `403` or `404`. |
| `DELETE /library/files/{file_id}`, `GET /library/trash` | Existing managed file deletion is soft-delete (`trashed: true`). External files bypass trash upstream and are excluded by MCP. No purge is offered. |
| `POST /library/files/{file_id}/slice`, `GET /slice-jobs/{job_id}` | `SliceRequest` -> `202` with job ID; no output-name request field. Status includes job kind/source/creation time and, on success, `result.library_file_id` and `result.name`. Missing, expired or non-visible job: `404`. |

The contracts were checked against v1.3.2 and development commit
[`d469ee6`](https://github.com/maziggy/bambuddy/commit/d469ee6edffdfe112ef68aa87a8fe1ce0e0341c8);
the backend implementation was unchanged between them. Other versions are
unverified. `get_server_info.library_management` exposes the following
read-only capability matrix. No write or login is attempted.

| Capability | With v1.3.2 and a successful read probe |
| --- | --- |
| File rename, move, combined move/rename, folder rename | `unverified` until an actual authorized operation; native route evidence is reported separately. |
| Empty folder delete | `unsupported` |
| Empty folder cleanup preview | `available` when the folder tree is readable |
| Custom slice output filename | `unavailable` without journal; otherwise `unverified` write access |

Read failures can report `not_authenticated` (401), `permission_denied` (403),
or `unavailable` (404). Shared folders can be writable without changing
ownership of individual file rows. External folders and files are not
eligible for these writes. Archive/project reference evidence is scoped to
links visible through the key; unchanged IDs preserve ID-based references.

The 1.3.2 folder create route has no atomic create-if-absent. Name checks
use visible rows and are serialized within one MCP instance. Concurrent
changes from the UI, other clients or another MCP instance can race those
checks. BamBuddy stores new managed files under UUID-based paths, preserving
existing file bytes even in a concurrent same-name upload. External
destinations are excluded because their filesystem paths use file names.

Sources: [BamBuddy library routes](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/library.py)
and [slice job route](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/slice_jobs.py).
