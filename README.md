# bambuddy-mcp
MCP server for Bambu Studio server-side slicing and 3MF analysis

## Development container

Install Docker and the VS Code Dev Containers extension, open this repository,
then run **Dev Containers: Reopen in Container**. The container provides Go 1.25
and the Go extension, runs as the non-root `vscode` user, and downloads module
dependencies on creation. It does not start the MCP server or connect to BamBuddy
automatically. The production Dockerfile remains separate.

Run checks in the container terminal:

```sh
go test -race ./...
go vet ./...
go build -o /tmp/bambuddy-mcp ./cmd/server
```

To run the MCP server manually, set `BAMBUDDY_URL`, `BAMBUDDY_API_KEY`, and
`MCP_TOKEN` (at least 32 characters) in that terminal, then run
`go run ./cmd/server`. Keep credentials out of committed files. Use a BamBuddy
URL reachable from the container; on Docker Desktop,
`http://host.docker.internal:8000` reaches a service on the host. Port 8080 is
forwarded to localhost, with the MCP endpoint at `http://localhost:8080/mcp`.
See [deployment notes](docs/deployment.md) for authentication and permission
requirements. Starting, stopping, pausing, or resuming a print remains outside
the MCP server's scope.


## Native inventory (BamBuddy 1.3.2)
Reuse the existing `BAMBUDDY_API_KEY` with Read Status and Manage Inventory
permissions. No second key or container is required. Keep the existing
slicing permissions and `MCP_TOKEN`.

Tools: `list_spools`, `get_spool`, `search_spools`, `create_spool`,
`update_spool`, `update_spool_weight`, `update_spool_weights_batch`,
`list_filament_profiles`.

Inventory is native BamBuddy, not Spoolman. To reweigh an active spool,
call `update_spool_weight` with its exact ID and either `gross_weight` or
`remaining_weight` in grams. Gross weighing deducts the empty spool and any
separately specified `accessory_weight`. Specify `core_weight` only to
correct the stored empty-spool weight. Already locked spools can be weighed
again without unlocking them; archived spools are rejected. Use `dry_run`
to check calculations or preview a batch, and `expected_remaining_weight`
to catch a stale value before writing. A failed batch stops without undoing
earlier verified updates. Read inventory before retrying any uncertain write.
See the [weighing tool reference](docs/mcp-tools.md#manual-spool-weighing).

Use `list_suppliers` to find and reuse supplier IDs, and
`assign_spool_supplier` to record a purchase source, supplier article number
and optionally the confirmed gross EUR price for one existing spool. Price
calculations use the original nominal fill, not current stock. Preview
multiple assignments with `assign_spool_suppliers_batch` and `dry_run: true`.
No receipts are uploaded and undocumented fields are not written. See the
[supplier tool reference](docs/mcp-tools.md#suppliers-and-purchase-prices).

For creation, supply the original `label_weight` and `core_weight`, or select
an approximate `tare_reference` (`bambu-petg` 251 g, `sunlu-gen3` 220 g, or
`elegoo-petg-pro` 148 g). Matching brand/material/color blocks creation unless
`allow_duplicate` is explicitly requested for another physical spool. This
is a best-effort check within one MCP process, not a database uniqueness
constraint. After an uncertain POST, read inventory before retrying. No
deletion, archive, or counter-reset tools are exposed.

Tests: go test ./... (mock inventory client; no live inventory writes).

## Filament profile management
Use the existing API key with inventory and local preset access, plus printer read access. No new credential. Tools: list_printers, get_local_filament_profile, save_local_filament_profile, list_spool_filament_presets, set_spool_filament_preset, list_printer_k_profiles, list_spool_k_profiles, assign_spool_k_profile, list_profile_defaults, save_spool_as_profile_default.
Import a single exported filament JSON by passing its complete setting object and name to save_local_filament_profile; use an explicit local ID for updates. ZIP and multipart file import are not supported yet. Use the actual inventory-compatible filament identifier, not an assumed local database ID. Verify nozzle compatibility before assigning. K selection is by exact existing printer profile name and extruder; no printer calibration is triggered. Default copying trims brand, material, subtype, and color before checking scope and matches product keys case-insensitively, as BamBuddy does. It is color-specific unless all_colors is explicitly requested, including when the source color is whitespace-only; replacing an existing default requires replace=true. Does not apply defaults retroactively. Writes read back the saved data. Failed local-preset or default writes report an uncertain outcome; failed readbacks report a sent write with verification failure. Read local presets or profile defaults before retrying either failure, since data may already have been saved. Read-modify-write protects other entries within one MCP instance; concurrent edits via the UI or another instance can still race. Do not retry uncertain writes before reading back. Slicing still requires explicit preset references; AMS configuration and actual print-time K selection are separate follow-up work. Start, stop, pause and equivalent print-control actions remain excluded.

## Project folders

Use one managed project folder and one subfolder per version. Keep the project
and its sliced output together and put test variants in a separate tree.
See [folder tools and API contract](docs/library-folders.md).

## Library deletion
`delete_file` requires a positive library file ID and exact filename. It checks live metadata and confirms the matching ID, exact filename, and explicit `is_external: false` in `/library/files?include_root=false` before deletion; file details alone can default that flag incorrectly. It rejects external or unconfirmed files and uses the existing API key to move one managed library file to BamBuddy's trash (soft-delete). It verifies absence from the active library; it never purges trash, deletes folders or retries a DELETE automatically. If deletion or verification is uncertain, inspect BamBuddy before retrying. Metadata checking is not atomic with deletion; avoid concurrent edits to the target. No additional key or deployment configuration is required if the existing key has deletion permission.

### Original filament preset exports

See [ZIP attachment diagnosis](docs/filament-zip-transport.md) for the
read-only size and checksum comparison.

- `validate_filament_profile_import` checks original base64 `.json` or
  `.zip` exports (maximum 512 KiB) and checks existing local preset names.
  Filament type may be explicit or identified by `filament_settings_id` or
  a `filament/` ZIP directory; conflicting type, ID or directory evidence is
  rejected. ZIP `bundle_structure.json` metadata is not treated as a preset
  and remains subject to archive safety and size checks.
- `verify_filament_profile_import` takes the local numeric preset ID and the
  original export as `archive`. It compares all original parameters by name,
  preserving JSON number precision while ignoring equivalent decimal and
  exponent spellings, and lists added fields separately.

BamBuddy routes for local preset writes require `settings:update`. The
installed OpenAPI 1.3.2 exposes JSON create/update and multipart file import,
but the upstream API-key permission gate excludes that permission. Use the
signed-in Profiles page for manual import, then run readback verification.
BamBuddy's upload importer can resolve inheritance, so check changed and
added fields before assigning the profile. Existing MCP save calls surface
the permission rejection immediately.

Supporting direct import with one key requires an upstream narrowly scoped
local-preset permission, an atomic create-if-absent path for each name, and
raw original-setting readback independent of inherited values.

### Spool-aware slicing

- `resolve_spool_filament_profile` previews Slicer references for 1–32
  ordered positions using a printer Slicer reference, BamBuddy model and
  nozzle diameter. For each spool it checks explicit selection, nozzle
  override, whole-model override, general association, product default,
  then opt-in Generic. Product defaults also prefer exact-nozzle overrides
  over whole-model overrides. Blank overrides fail rather than falling back.
  Ambiguous, incompatible and incomplete selections stop resolution.
- `slice_model` accepts the same `resolution` object alongside `printer`
  and `process`. Use either `resolution` or legacy `filaments`. In spool
  mode the selected presets take precedence over the input file's embedded
  settings. The output includes the ordered plan alongside the job ID.
- `validate_slice_filament_profiles` reads the resulting library 3MF and
  compares embedded names and nozzle data with the plan. It reports
  available embedded material, temperature, flow, cooling, retraction
  and static pressure advance. Use `inspect_model_settings` for recorded
  object/part overrides. Exact inheritance provenance, effective values
  beyond the file evidence and printer K calibration remain unverified.

Keep Slicer references ({source, id}), numeric local preset IDs and stored
BamBuddy spool filament references distinct. Catalog entries require scoped
compatibility metadata or a matching model-and-nozzle suffix.
Use BamBuddy's model code `X1C` for X1 Carbon; printer preset names may use
`X1 Carbon`, while spool overrides and filament suffixes retain `X1C`.

### AMS, AMS Lite, and external holders (0.8.0)

- `list_ams_slots` joins live status and inventory records by printer,
  unit, and tray IDs. External holders are represented by unit 255 and
  the BamBuddy inventory tray index. An assignment can exist while the
  associated hardware is absent or offline.
- `validate_ams_mapping` takes a completed sliced library file, a spool
  resolution input and one exact AMS address per filament position.
  Positions may share an address only if they select the same spool.
  It requires sliced-plate metadata and nonempty G-code for those plates
  in the same 3MF. For a connected single-nozzle printer it compares exact
  embedded Slicer names separately from tray material, color and device
  labels, which may omit a bundled `@BBL` suffix.
  Stored K, printer table evidence and slot status are distinct. BamBuddy
  can fill status K from that table, so even matching status K leaves
  `checks_match` false when a stored K assignment needs verification.
  The operator confirms physical loading and identity.

The direct slot configuration API requires BamBuddy's Control Printer
scope. The inventory assignment write also publishes configuration
automatically (including deferred configuration on insertion) and
replaces the target association without a conditional update. Both
operations remain manual with the existing key. A narrower upstream
assignment endpoint with conditional updates and no automatic device
effects could support explicit MCP assignment in a future version.

### Server and hardware status

- `get_server_info` describes the built version, exact tool inventory,
  and selected upstream read probes. When the process catalog supplies a
  preset, a read-only profile-resolution probe checks sidecar reachability.
  Sidecar version is unknown in BamBuddy 1.3.2.
- `get_printer_status` reports BamBuddy's connected snapshot by `printer_id`.
  Offline printers return no live hardware or job values.
- `get_printer_configuration` reports allowlisted stored hardware properties
  by `printer_id`. Compare with the live snapshot to confirm installed parts.

### Managed 3MF export

Call `export_3mf` with a library file `id`. It reads the actual bytes to
report the original filename, MIME type, size and SHA-256. Use a compatible
MCP resource client to fetch files up to 4 MiB or the existing bearer-protected
`GET /files/{id}` for files up to 64 MiB. Both paths use bounded buffering.
The MCP URI by itself does not create a ChatGPT Library file or a browser
download. Verify ChatGPT support in the deployed client. The authenticated
HTTP route works with an HTTP client that supplies the existing MCP bearer.

### Global 3MF project settings

Use `validate_3mf`, then `preview_3mf_changes` with an unsliced library ID
and typed settings, for example `{"wall_loops":3,"sparse_infill_density":20}`.
Pass that plan's source hash and an explicit new filename to
`patch_3mf_settings`. The copy is uploaded and read back byte for byte.
All ZIP entries outside the global settings member are copied verbatim.
Use the normal slicing workflow to choose printer, process and filament
presets. Direct profile, nozzle, temperature and cooling rewrites are
outside the project editor's allowlist. Existing G-code yields a rejection.
See the [Bambu Studio process schema](https://github.com/bambulab/BambuStudio/blob/master/src/libslic3r/PrintConfig.hpp)
for the underlying setting families.

### Scoped model and plate settings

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

Use `preview_ams_assignment` with exact `printer_id`, `slot`, `spool_id`
and `operation` (`assign` or `unassign`) to see current inventory and
telemetry conflicts. An optional single-spool Slicer plan is checked against
the target printer. This tool reads only and exposes reasons such as stale
telemetry, busy/unknown printer state or conflicting assignments.

### Filament attachment preflight

`preview_filament_profile_attachment` accepts an authorized ChatGPT file
when the connector supplies file parameters. It reports declared compatible
printers, parent candidates and existing name conflicts. After signed-in UI
import, supply `verify_local_preset_id` and the same attachment for readback.
Existing base64 tools remain available. Preserve exact exports and verify the
stored profile before associating an inventory spool or setting defaults.
See [upstream API changes](docs/upstream-api.md) for the required write scope.

See the [complete MCP tool inventory](docs/mcp-tools.md) and the
[deployment guide and scope matrix](docs/deployment.md).

## MCP 0.10.1

Spool-aware slicing forwards the project's global plate type to BamBuddy.
Export/reimport can check the original byte count and SHA-256 before upload.
See the [0.10.1 acceptance procedure](docs/release-0.10.1.md).

## MCP 0.11.0

Inspect object instances, preview translations and rotations, add or rename
plates, move instances across plates, and validate the layout. Apply a preview
to a verified new 3MF in the intended version folder. The process editors
also cover more support, brim, wall and infill parameters.

The server registers 59 tools. See the [tool reference](docs/mcp-tools.md)
and [release acceptance procedure](docs/release-0.11.0.md).

## MCP 0.11.1

MCP checks the project before submitting a slice and validates the result
archive when the job completes. A technically completed job includes
`result_validation.state` and records upstream and archive-derived filament
usage separately. Generator-less Bambu-layout projects can be normalized with
a previewed, hash-checked version copy before multi-plate slicing.

The tool inventory stays at 59. See the [tool reference](docs/mcp-tools.md)
and [0.11.1 acceptance procedure](docs/release-0.11.1.md).

## MCP 0.12.0

Manage native BamBuddy projects, their metadata, cover, library links,
existing print archives, BOM and templates. Create a project with
`create_project`, edit its fields with `update_project`, then attach a
cover with `set_project_cover`. Link a managed folder containing the
version's 3MF files, associate existing archives with `add_project_print`,
and use `export_project` for JSON or ZIP. Check for `state:verified` after
every mutation.

The release registers 94 tools. `get_server_info` lists the live catalog
and reports project read probes. See the [tool reference](docs/mcp-tools.md),
[API coverage and examples](docs/native-project-api.md),
and [deployment acceptance procedure](docs/release-0.12.0.md).

## MCP 0.12.1

Project imports validate ZIP manifests and require explicit folder placement when
linked folders are present. See the [mapping and recovery examples](docs/native-project-api.md#import-folder-placement).

## MCP 0.13.0

Preview filament cloning, parameter edits and bulk nozzle-specific spool
assignments. Local preset deletion checks inventory references. Saving a
product default copies filament associations and preserves the target's
existing K profiles. The release registers 99 tools. BamBuddy 1.3.2 cannot
serve effective filament values or authorize API-key profile writes. See
the [filament API requirements and acceptance procedure](docs/filament-management.md).

## MCP 0.14.0

Read print archives and their runs, inspect the archived 3MF without a
library file, and rebuild a re-sliceable project from a sliced file or an
archive on the server. Optionally keep only selected objects or plates, move
them to one plate or centre them, and change process or per-position filament
values in the same verified copy. Slicing with embedded settings checks the
result's object labels and G-code configuration. Process profiles can be
listed, read, compared and checked for compatibility. The release registers
111 tools. See [archive and reprint workflow](docs/archive-reprint.md) and
the [acceptance procedure](docs/release-0.14.0.md).

## MCP 0.14.1

Local filament patches use BamBuddy's directly readable stored profile JSON
instead of the process-only value resolver, preserve unchanged settings and
verify stored readback. Local process discovery includes direct numeric local
records. Slicing can record an explicitly desired build-plate type and
compare selected-profile temperatures with G-code evidence without
inferring the physically installed plate. See the
[0.14.1 production acceptance](docs/release-0.14.1.md). BamBuddy 1.3.2 still
denies local-preset writes to API keys because `settings:update` is not
grantable to them.

## MCP 0.15.0

The server registers 112 tools. Refresh the connector's tool catalog and
check `get_server_info` after deployment. Manual weighing supports locked
spools and an optional dry-run batch before making inventory changes.

## MCP 0.16.0

The server registers 122 tools, including verified supplier and procurement
updates for native inventory. Refresh the connector's tool catalog and
confirm the version and count via `get_server_info` after deployment.
