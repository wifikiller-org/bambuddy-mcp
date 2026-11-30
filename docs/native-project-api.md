# Native project API coverage in BamBuddy 1.3.2

This matrix uses the OpenAPI from the running upstream `ghcr.io/maziggy/bambuddy:1.3.2` image and cross-checks the implementation and UI at tag `v1.3.2`. The NAS connector also reports BamBuddy 1.3.2. Access to the NAS copy of `/openapi.json` and its existing key's project permissions still needs to be confirmed by the operator.

Sources are the [project routes](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/projects.py), [Pydantic schemas](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/schemas/project.py), [web client](https://github.com/maziggy/bambuddy/blob/v1.3.2/frontend/src/api/client.ts), [library routes](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/library.py), [archives routes](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/archives.py), and [API-key permission mapping](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/core/auth.py).

The release covers all 23 distinct project operations in scope through MCP.
For ZIP import, MCP combines the metadata import with explicit folder
creation and file upload. The OpenAPI lists 26 method/path combinations,
including a duplicate list alias and two queue operations.

All paths below are relative to `/api/v1`. **Release** means exercised through MCP against a disposable 1.3.2 container. **Mock** means exercised through MCP with a mock upstream. **Contract** means checked against the versioned routes and OpenAPI. The isolated release test uses an empty database with auth disabled. Every registered tool is checked against the production allowlist.

| Function | Method and path | Request and response | MCP tool | Required permissions | Implementation / test | Limits |
|---|---|---|---|---|---|---|
| List/search/sort | GET `/projects/` (also `/projects`) | Optional upstream `status`, returns `ProjectListResponse[]` | `list_projects` | `projects:read` | Implemented / Mock, Release | Search in name, description and tags, parent filter, sorting and pagination in MCP |
| Project detail | GET `/projects/{id}` | `ProjectResponse` including full metadata, attachments reference, children, stats and subtree rollup | `get_project` | `projects:read` | Implemented / Mock, Release | Stats can aggregate records outside the visible archive list |
| Create | POST `/projects/` | Required `name`, optional description, color, target_count, target_parts_count, target_sets, notes, tags, due_date, priority, budget, parent_id and url. Returns `ProjectResponse` | `create_project` | `projects:create` + project readback | Implemented / Mock, Release | Starts active. Default priority normal |
| Patch / archive / reparent | PATCH `/projects/{id}` | Same editable fields plus `status`, returns `ProjectResponse` | `update_project` | `projects:update` + project readback | Implemented / Mock, Release | See field rules below |
| Delete | DELETE `/projects/{id}` | Returns message. MCP requires exact ID and `confirm:true`, verifies 404 | `delete_project` | `projects:delete` + project readback | Implemented / Mock, Release | See deletion effects |
| Read cover / card preview | GET `/projects/{id}/cover-image` | Image bytes. Cover filename is in detail | `get_project_cover` | `projects:read`; upstream accepts existing API-key header | Implemented / Mock, Release via upload readback | Single image, up to 4 MiB via MCP. A dangling upstream reference can be cleared by BamBuddy on GET |
| Set/replace cover | POST `/projects/{id}/cover-image` | Multipart `file`, returns status, generated filename and size | `set_project_cover` | `projects:update` + project/media readback | Implemented / Mock, Release | JPEG, PNG, GIF, WebP. Replaces the old image |
| Remove cover | DELETE `/projects/{id}/cover-image` | Exact current filename from project detail is an MCP precondition | `remove_project_cover` | `projects:update` + project readback | Implemented / Mock, Release | Fresh detail must show a null filename |
| List linked folders | GET `/library/folders/by-project/{id}` | `FolderResponse[]` | `list_project_folders` | Library read own/all | Implemented / Release via import checks | Explicit links; visibility scoped |
| Create linked folder | POST `/library/folders` | `name`, optional `parent_id`, linked `project_id`. Returns `FolderResponse` | `create_project_folder` | Library upload and writable parent, project and library readback | Implemented / Release | Uses managed folders. Reuses one exact existing match already linked to the project |
| Link/detach folder | PUT `/library/folders/{id}`, GET detail | `project_id`, 0 unlinks. Returns `FolderResponse` | `add_project_folder`, `remove_project_folder` | `library:update_all`, project/library readback | Implemented / Mock, Release | Refuses to take over a folder linked to another project |
| List related files | GET `/library/files?project_id={id}` or `?include_root=false` and GET detail | `FileListResponse[]` or a bounded scan of `FileResponse` | `list_project_files` | Library read own/all. Direct scan also verifies project visibility | Implemented / Mock, Release | Folder scope and direct scope. Direct scan can return empty pages with a next offset |
| Read file | GET `/library/files/{id}` and optional folder detail | Full file metadata. Direct or explicitly linked-folder membership checked by ID | `get_project_file` | Library read own/all | Implemented / Release via upload readback | No inheritance from ancestor folders |
| Link/detach file | PUT `/library/files/{id}`, GET detail | `project_id`, 0 unlinks | `add_project_file`, `remove_project_file` | Library update own/all + project/library readback | Implemented / Mock, Release | Folder membership and original bytes stay in place. A file may still be listed via its linked folder |
| Edit file metadata | PUT `/library/files/{id}` | `filename`, `notes`, `external_url`. Readback on the original record | `update_project_file` | Library update own/all + library readback | Implemented / Mock, Release | Filename changes use a sibling collision check. Note and link clear with empty string. Use the existing library move tool for folder changes |
| Upload file | POST `/library/files?folder_id={id}` | Multipart `file`, returns `FileUploadResponse` | `upload_project_file` | Library upload + library readback | Implemented / Release | Explicitly linked managed folder. See byte/type limits |
| Download file | GET `/library/files/{id}/download` | Raw bytes, MCP adds SHA-256 | `download_project_file` | Library read own/all | Implemented / Release via upload readback | Up to 64 MiB, base64 up to 4 MiB |
| List archive history | GET `/projects/{id}/archives` | `limit`, `offset`, scoped archive records with print metrics | `list_project_prints` | `projects:read` + archive read own/all and printer scope | Implemented / Mock | Only visible archive records |
| Read archived runs | GET `/archives/{id}/runs` | `PrintLogResponse` with runs and estimates | `get_project_print_runs` | Archive read own/all and printer scope | Implemented / Mock | Verifies exact project membership, paginates results locally |
| Link/detach archive | POST `/projects/{id}/add-archives`, `/remove-archives`, GET `/archives/{id}` | `archive_ids:[id]`. Ack count then separate archive readback | `add_project_print`, `remove_project_print` | `projects:update` and archive update own/all + project/archive readback | Implemented / Mock | One exact existing archive per call. Refuses reassignment from another project |
| File progress | GET `/projects/{id}/file-progress` | `file_id`, `completed_count` | `get_project_file_progress` | `projects:read` | Implemented / Release | Files with zero runs are omitted |
| List bill of materials | GET `/projects/{id}/bom` | `BOMItemResponse[]`, includes acquired quantity, sorting, completion and archive name if visible | `list_project_bom` | `projects:read` | Implemented / Release | Sort order is server controlled |
| Create BOM row | POST `/projects/{id}/bom` | Required `name`; optional quantity_needed, unit_price, sourcing_url, archive_id, stl_filename, remarks | `add_project_bom_item` | `projects:update` + project readback; referenced archive must be visible | Implemented / Release | Default quantity needed 1; acquired starts at 0 |
| Update BOM row | PATCH `/projects/{id}/bom/{item_id}` | Create fields and `quantity_acquired` | `update_project_bom_item` | Same as create | Implemented / Release | Clear archive/price with 0 and optional text with empty strings |
| Delete BOM row | DELETE `/projects/{id}/bom/{item_id}` | Returns message; exact row verified before and absent after | `delete_project_bom_item` | `projects:update` + project readback | Implemented / Release | Does not delete its linked archive |
| List templates | GET `/projects/templates` | `ProjectListResponse[]` | `list_project_templates` | `projects:read` | Implemented / Release | Local pagination |
| Make template | POST `/projects/{id}/create-template` | New `ProjectResponse` | `create_project_template` | `projects:create` + project/BOM readback | Implemented / Release | Copies reusable fields and BOM, resets acquired counts and archive links |
| Instantiate template | POST `/projects/from-template/{id}` | Optional query `name`. New `ProjectResponse` | `create_project_from_template` | Same as make template | Implemented / Release | Ordinary duplication is available as a two-step reusable template copy |
| Timeline | GET `/projects/{id}/timeline` | Optional `limit`, returns `TimelineEvent[]` | `get_project_timeline` | `projects:read`, event visibility also depends on underlying records | Implemented / Release | Upstream exposes only the most recent events without offset |
| JSON/ZIP export | GET `/projects/{id}/export?format=json` or `format=zip` | Export manifest and optionally ZIP members. MCP checks ZIP paths, CRCs, expansion and manifest and normalizes ZIP headers | `export_project` | `projects:read`; library own/all controls contents | Implemented / Mock, Release | BOM and explicitly linked folders, files and thumbnails. Cover, URL, raw histories, attachments, direct-only files, children and nested exports are omitted by upstream |
| Structured import | POST `/projects/import` | Name, description, color, status, plate/part/set targets, notes, tags, due_date, priority, budget, BOM rows and linked-folder names | `import_project` | `projects:create` + project/BOM readback. Folder import also needs library upload and visibility for created folders and files | Implemented / Release | Import BOM fields include acquired quantity; upstream omits archive links. Provide explicit folder destinations when linked folders are present |
| JSON/ZIP import file | POST `/projects/import`, then POST `/library/folders` and multipart POST `/library/files` as needed | Typed manifest plus safe content in `files/<folder>/<filename>`; each newly created ID is independently verified | `import_project_file` | Same as structured import | Implemented / Mock, Release | MCP skips bundled thumbnails. BamBuddy may generate thumbnails during library upload. Visible root name collisions are rejected case-insensitively. An unseen same-name folder is preserved and a new folder is created |
| Project-specific queue | GET `/projects/{id}/queue`, POST `/projects/{id}/add-queue` | Queue records and queue assignment | — | Project read/update; queue own/all | Excluded / Contract | The MCP release is limited to archived print history |
| Other background relationships | Pending-upload and queue batch routes | Can attach to projects during pending-archive or queue workflows | — | Upstream scope varies | Excluded / Contract | These routes perform operations outside project/history curation |
| Image gallery and attachments | Single cover route; legacy `attachments` metadata in project detail | Gallery titles, descriptions, sorting and independent attachment operations have no native project routes in 1.3.2 | Cover tools; linked library files for documents | See corresponding rows | Upstream limit / Contract | There is no separate cover thumbnail endpoint or UI gallery to call with an API key |
| Other project fields/features | Project, BOM, timeline and export schemas | No distinct short description, categories, license, author, multiple links, version history, tasks or checklist | Native fields only | See corresponding rows | Upstream limit / Contract | Budget and calculated costs are native. A MakerWorld link is an ordinary `url` |

## Field and response rules

- Names require visible text. Status accepts `active`, `completed`, `archived`. Priority accepts `low`, `normal`, `high`, `urgent`. Links accept HTTP(S). The link is stored and is never fetched by the project tools.
- Patch sends only supplied fields. `null` or `clear_fields` clears `target_sets`, `tags`, `due_date`, `budget` and `url`. `parent_id:0`, `parent_id:null` and clearing `parent_id` all detach the parent. The upstream route ignores null description, color, notes and plate/part targets. Use empty strings for the first three. Upstream provides no way to restore a populated plate/part target to null in this release. Due dates with an offset are converted to UTC before being sent as database wall time. Unicode, line breaks and notes HTML are passed through.
- `id`, timestamps, statistics, rollups, parent display name, children, descendant count, legacy attachment metadata and template provenance are system values. Cover filename is managed by the binary cover tools.
- Use the existing key with `can_read_status` and `can_manage_projects` according to the action. Library work additionally uses `can_manage_library` for writes, with ownership and folder rules. Archive association additionally uses `can_manage_archives`, underlying own/all permissions, and printer scope. Folder linking requires `library:update_all` at the route. JSON/ZIP import with folders requires library upload and read access to the newly created records. MCP sends metadata separately because BamBuddy’s combined import can reassign an existing folder by name. Read probes are evidence of reads only.
- Lists use `limit` and `offset` where supported by the implementation. Follow `next_offset` until it is null. BamBuddy's non-paginated JSON responses are limited to the existing client's 4 MiB upstream bound. For direct file discovery, `limit` bounds a scan of up to 20 candidates sorted by ID. Mutations between pages can shift offset-based results.
- JSON API failures report the HTTP status where available. After a write, require `state:verified` before a dependent write. `state:unverified` preserves the identity when known, any fresh observation and the failure detail. Stop and reconcile manually. Native project writes share the process lock used by existing library mutations that check destination names. BamBuddy 1.3.2 lacks atomic conditional updates between the preflight and mutation, so avoid competing modifications on the same records during multi-step workflows, especially folder imports.
- Inline base64 input accepts up to 700 KiB decoded. Tools also accept the existing ChatGPT-authorized attachment reference with up to 4 MiB for covers or 16 MiB for files/imports. The server uses the existing OpenAI origin allowlist, public-address validation, DNS pinning, no redirects and bounded binary reads. Arbitrary URLs and server paths are unavailable. File upload accepts 3MF, STL, PDF, common image formats and selected plain text formats. ZIPs accept a bounded set of regular entries with a 64 MiB aggregate expansion cap. Client attachment support still needs to be verified after refreshing the connector.
- Authenticated binary HTTP paths use the existing MCP bearer, omit query credentials and return attachment headers and `no-store`. ZIP and file downloads cap at 64 MiB, with base64 up to 4 MiB. ZIP entries are encoded in a fixed order without upstream timestamps. The ZIP URL includes the expected SHA-256 and returns HTTP 409 if the current content differs. Compare the downloaded SHA-256 to the tool result. An intervening library file update may change its digest.

## Deletion effects

- Removing a direct file association preserves the original library record, folder and bytes. Detaching a folder preserves its files. Removing print membership preserves the source archive and runs.
- Removing a cover deletes the active cover file and clears the reference. Replacing a cover also deletes the old file. BamBuddy deletes the old cover before storing its replacement. An interrupted replacement can leave a stale cover reference.
- Deleting a project cascades to BOM rows, moves direct children to the deleted project's parent, and clears related project foreign keys (library files and folders, archives, pending uploads and queue records where present). The source files and print archives remain. The project DELETE code does not clean the cover directory, so remove the cover separately when cleanup is required. Inspect project detail, BOM and related lists before confirming deletion.

## Import folder placement

BamBuddy 1.3.2 exports folder names without parent identifiers. Supply
`folder_destinations` for every linked folder. Use the exact source name as
the key and the exact name of another imported folder as its parent. An
empty string explicitly places a folder at the library root. For example,
`{"Workshop":"","v1":"Workshop"}` creates the project folder and its version
subfolder. Supply this map as a tool argument alongside the attachment or
base64 for file imports, or alongside `linked_folders` for structured imports.
An import with no linked folders needs no map.

ZIP imports require every file declared in the manifest to exist under its
exact `files/<folder>/<filename>` path. JSON imports carry metadata only.
For an unverified partial import, `imported_folders` lists the known
`folder_id` and `file_ids` for reconciliation before continuing.

## Example workflow

Substitute exact IDs from tool responses. Every mutation must return
`state:verified` before using its ID in the next call.

```text
list_projects {"search":"Werkstatt","limit":10}
create_project {"name":"Werkstatt","description":"## Montage\nDrei Teile","priority":"high"}
get_project {"project_id":20}
update_project {"project_id":20,"notes":"<p>Probelauf geprüft</p>","target_sets":3,"url":"https://makerworld.com/","budget":null}
set_project_cover {"project_id":20,"filename":"cover.png","file":{"file_id":"<attachment ID>","download_url":"<ChatGPT-authorized URL>"}}
get_project_cover {"project_id":20}
create_project_folder {"project_id":20,"name":"Werkstatt"}
create_project_folder {"project_id":20,"parent_id":31,"name":"v1"}
add_project_file {"project_id":20,"file_id":145}
list_project_files {"project_id":20,"scope":"direct"}
upload_project_file {"project_id":20,"folder_id":32,"filename":"assembly.3mf","file":{"file_id":"<attachment ID>","download_url":"<ChatGPT-authorized URL>"}}
add_project_print {"project_id":20,"archive_id":156}
list_project_prints {"project_id":20,"limit":5}
get_project_print_runs {"project_id":20,"archive_id":156}
export_project {"project_id":20,"format":"json"}
export_project {"project_id":20,"format":"zip"}
```

To include existing version files in the ZIP, link their exact containing
folder using `add_project_folder`, or upload a copy to a managed linked
version folder. A direct association alone leaves the original in place and
is omitted from upstream export. Use the existing folder/3MF tools to manage
version layouts and sliced/unsliced variants. A generic MCP client can use
`"base64":"<standard base64>"` in place of the attachment object.

```text
remove_project_print {"project_id":20,"archive_id":156}
remove_project_file {"project_id":20,"file_id":145}
remove_project_cover {"project_id":20,"filename":"<current generated filename>"}
delete_project {"project_id":20,"confirm":true}
```

For a manual ZIP download, use the `authenticated_http_path` returned by
`export_project`, where `MCP_BASE` ends before `/mcp` and `EXPORT_PATH` is the returned path including its digest.

```sh
curl --fail --header "Authorization: Bearer $MCP_TOKEN" \
  --output project_20.zip "$MCP_BASE$EXPORT_PATH"
shasum -a 256 project_20.zip
unzip -t project_20.zip
```
