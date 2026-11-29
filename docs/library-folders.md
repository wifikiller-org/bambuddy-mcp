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
| `POST /library/files/move` | JSON `file_ids` and `folder_id`, response counters `moved` and `skipped`. |
| `POST /library/files/{file_id}/slice`, `GET /slice-jobs/{job_id}` | Async job. The upstream slice writes beside the source and returns `result.library_file_id`. File metadata identifies the source ID. |

The 1.3.2 folder create route has no atomic create-if-absent. Name checks
use visible rows and are serialized within one MCP instance. Concurrent
changes from the UI, other clients or another MCP instance can race those
checks. BamBuddy stores new managed files under UUID-based paths, preserving
existing file bytes even in a concurrent same-name upload. External
destinations are excluded because their filesystem paths use file names.

Sources: [BamBuddy library routes](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/library.py)
and [slice job route](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/slice_jobs.py).
