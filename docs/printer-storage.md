# Printer SD / external storage inspection

Refs [#51](https://github.com/wifikiller-org/bambuddy-mcp/issues/51).
**Inspection is implemented; destructive cleanup is not supported.**
All files are protected on every printer model and firmware. A dry-run is a
reviewable **blocked** plan with an exact empty deletion list, not authorization
to remove heuristically identified files. No API DELETE, direct FTPS client,
MQTT command, queue operation, formatter, scheduler, print action, settings
change, library/archive deletion or history mutation is implemented.

## Verified upstream contracts

Reviewed BamBuddy `v1.3.2`, commit
`b7d894b57c0a373f66dc0de49680865b02b3aae5`, and the corresponding storage/file
implementation on main at `d469ee6edffdfe112ef68aa87a8fe1ce0e0341c8`.
Source review is not live A1 acceptance.

| Actual API route | Use / permission |
| --- | --- |
| `GET /api/v1/printers/{id}` | Exact ID and stored model; Read Status. Decode only allowlisted fields, never return credentials. |
| `GET /api/v1/printers/{id}/status` | Cached connection, state and reported SD presence; Read Status. No usable general telemetry-observation timestamp. |
| `GET /api/v1/printers/{id}/storage` | Read Status. BamBuddy's FTPS adapter attempts AVBL; its STAT fallback does not parse capacity. |
| `GET /api/v1/printers/{id}/files?path=...` | Directory entries and availability warnings; `printers:files`, mapped to `can_control_printer` in the API-key permission map. No permission bypass. |

The existing upstream `DELETE /printers/{id}/files?path=...` is **not called**.
It accepts a path and performs FTPS deletion without an atomic freshness,
metadata, provenance and active/pending-job guard. Rechecking idle status in
MCP cannot prevent a print from beginning between GET and DELETE.

Sources:
[routes](https://github.com/maziggy/bambuddy/blob/b7d894b57c0a373f66dc0de49680865b02b3aae5/backend/app/api/routes/printers.py#L1703),
[storage/deletion routes](https://github.com/maziggy/bambuddy/blob/b7d894b57c0a373f66dc0de49680865b02b3aae5/backend/app/api/routes/printers.py#L2251),
[FTPS adapter](https://github.com/maziggy/bambuddy/blob/b7d894b57c0a373f66dc0de49680865b02b3aae5/backend/app/services/bambu_ftp.py#L956),
[storage implementation](https://github.com/maziggy/bambuddy/blob/b7d894b57c0a373f66dc0de49680865b02b3aae5/backend/app/services/bambu_ftp.py#L1472),
[permissions](https://github.com/maziggy/bambuddy/blob/b7d894b57c0a373f66dc0de49680865b02b3aae5/backend/app/core/auth.py#L151),
[status schema](https://github.com/maziggy/bambuddy/blob/b7d894b57c0a373f66dc0de49680865b02b3aae5/backend/app/schemas/printer.py#L453).

### A1 LAN-only and FTPS

BamBuddy already owns the LAN FTPS connection (implicit TLS, port 990,
`bblp` user and configured printer Access Code), model-specific connection
behavior, bounded worker pool and connection-failure handling. The
[adapter](https://github.com/maziggy/bambuddy/blob/b7d894b57c0a373f66dc0de49680865b02b3aae5/backend/app/services/bambu_ftp.py)
uses CWD/LIST for directories and implements the A1 data-channel quirks.
MCP adds no second connection or fallback protocol and never receives FTPS
credentials. An FTPS failure can surface through BamBuddy as an HTTP error or a
directory warning. Neither is returned as an empty successful listing.

FTPS exposes external media, not a complete printer filesystem. The
[print storage evidence](https://github.com/maziggy/bambuddy/blob/b7d894b57c0a373f66dc0de49680865b02b3aae5/backend/app/services/print_storage.py)
records A1/P1 uploads at `/`, H2D copies under `/cache`, and historical search
paths `/model`, `/data`, `/data/Metadata`. These are **observed lookup
locations, not deletion allowlists**. `/model` may contain manually stored
models; root or cache placement and a `.gcode.3mf` extension do not prove that
a file is disposable or no longer referenced by a job.

Categories are conservative path/extension hints: print files (`.gcode`,
`.gcode.3mf`), temporary cache (`/cache/*.tmp`), timelapse videos,
camera recordings, diagnostic logs, firmware, system data, user models and
unknowns. Protected status never depends on trusting these hints. Directories,
unknown types and all timestamps remain protected. The upstream LIST parser
does not expose reliable symlink/provenance evidence and can silently omit
unparsed lines; even a successful bounded scan is not a filesystem audit.

### Actual automatic retention

BamBuddy has its own
[post-print SD cleanup](https://github.com/maziggy/bambuddy/blob/b7d894b57c0a373f66dc0de49680865b02b3aae5/backend/app/main.py#L9344)
for dispatched files; this MCP feature neither invokes nor configures it.
Upstream comments describe an A1 whose file was already gone at cleanup time.
That observation does **not** establish a firmware-versioned automatic age,
count, capacity or successful-print deletion policy. A 550 can also reflect
an incorrect candidate path. No general A1 microSD auto-retention guarantee
was verified; do not infer storage faults or a need for deletion from an
individual print-file read error.

Bambu's documented [internal model cache](https://wiki.bambulab.com/en/knowledge-sharing/how-to-use-internal-model-cache-space)
describes FIFO eviction at eight files / 500 MB for that feature. It must not
be applied to A1 external microSD storage or used to invent card capacity.
Exact A1 firmware behavior still requires read-only operator observation and
vendor confirmation; no productive deletion is needed or authorized here.

## Storage evidence

`get_printer_storage` returns:

- Exact `printer_id`, stored `printer_model`, `connected`, `reported_state`,
  `sd_card_reported_present`, and explicit unverified status/job scope.
- `source`, `queried_at` (query observation, **not** MQTT freshness), and
  `limitations`.
- `total_bytes`, `used_bytes`, `utilization_percent`: **null**. There is no
  verified filesystem allocation/capacity source.
- `sd_card_available`: **null**; cached presence, including upstream's default
  `false`, does not prove fresh availability/absence.
- `free_bytes`: BamBuddy's nonnegative parsed AVBL value if returned, otherwise
  null. A1 AVBL support is **not** certified.
- `upstream_listed_file_bytes`: upstream `used_bytes`, explicitly only a
  best-effort sum from selected directories (possibly incomplete/aliased), or
  null. Never presented as actual card usage or added to free bytes to invent
  capacity.

Offline printers and a reported absent SD skip the storage FTPS query and
return null values plus an explicit limitation. A file listing can still be
requested independently; its actual endpoint result governs availability.
Malformed capacities fail explicitly. Endpoint 404/405/501 is unavailable,
401/403 is denied, and other transport/response errors are distinct failures.
No alternative guessed endpoint or direct connection is attempted.

## Tool parameters and bounded scans

All tools require `printer_id` in `1..2147483647`.

| Tool | Additional parameters |
| --- | --- |
| `get_printer_storage` | None. |
| `list_printer_files` | `directory` (default `/`), `file_type`, `offset` (0..2000), `limit` (1..200; omitted/0 = 100), `sort_by` (`name`, `size`, `modified`), `descending`, `recursive`, `max_depth` (0..3; recursive default 1). |
| `analyze_printer_storage` | `directory`, `recursive`, `max_depth`, `min_age_days` (1..3650; default 7), `keep_latest` (1..1000; default 5). |
| `cleanup_printer_storage` | Analysis parameters for dry-run. For execution attempts, only `printer_id`, `execute: true`, `cleanup_plan_id`; changing plan scope/retention is rejected. |

No recursion by default. Recursion scans only discovered directories, with
hard ceilings of 32 directories / 2000 entries. Each upstream GET has a
35-second context timeout; an entire scan/storage query has a 90-second
deadline and respects caller cancellation. Exceeding scan limits is an
error, not a truncated analysis presented as complete. `complete: false`
signals discovered unvisited directories at the selected depth.
Absolute paths must already be canonical, without trailing slash (except
`/`), dot segments, repeated separators, percent escapes, backslashes or
control characters. Response paths must be exact direct children, with no
duplicates or negative sizes.

`file_type` accepts `gcode`, `gcode.3mf`, `3mf` (also matches `.gcode.3mf`),
`mp4`, `avi`, `log`, `bin`, `tmp`. Filtering and pagination happen after the
bounded scan. Each call rescans; pages are not a stable shared snapshot.
Sort ties use exact path; unknown values sort last in either direction.
Time ordering is best-effort, never authorization evidence.

Each entry includes name, normalized path, nullable size/modification date,
directory marker, category hint/basis, `modification_time_reliable: false`,
`protected: true` and exclusion reasons.
Analysis includes file count, unknown sizes, listed byte sums by direct-parent
directory/category, up to 20 largest and oldest print-file hints, all protected
entries, an empty `potentially_deletable` list and zero estimated reclaimable
bytes. These are **not actual free-space measurements**.

Retention exclusions are cumulative: age must be **strictly greater** than the
minimum AND a file must be outside the latest N reliably timestamped print
files. All ties at the Nth timestamp are retained. Missing, unreliable or future
timestamps prevent safe ordering. Even a timestamp with an explicit offset
does not turn upstream LIST into verified provenance. Production data therefore
never passes retention/provenance checks; fixture tests exercise the age/count
policy independently without enabling deletion.

## Example review and authorization workflow

These are MCP tool names and argument objects (printer `1` is illustrative).

1. Inspect storage:
   `get_printer_storage {"printer_id":1}`.
2. List print-file hints, largest first:
   `list_printer_files {"printer_id":1,"directory":"/","file_type":"gcode.3mf","sort_by":"size","descending":true,"limit":100}`.
   Use `next_offset` only if non-null; changing files can change pages.
3. Analyze a bounded subtree:
   `analyze_printer_storage {"printer_id":1,"directory":"/","recursive":true,"max_depth":1,"min_age_days":7,"keep_latest":5}`.
4. Create a dry-run:
   `cleanup_printer_storage {"printer_id":1,"min_age_days":7,"keep_latest":5}`.
5. Review `cleanup_plan_id`, exact `files: []`, exclusions, printer status,
   `created_at`, `expires_at`, `validity_seconds: 900`,
   `status: "blocked_unsupported"` and `execution_supported: false`.
   **There are no approved deletions. Stop here in ordinary operation.**
6. Explicit authorization is syntactically:
   `cleanup_printer_storage {"printer_id":1,"execute":true,"cleanup_plan_id":"<exact ID from step 4>"}`.
   Even after explicit user approval this returns an MCP error
   `data.error.code: "cleanup_execution_unsupported"`. No DELETE or other
   printer action is issued. A valid authorization attempt consumes the ID;
   repeating it returns `cleanup_plan_already_used`. Invalid/mismatched IDs
   are refused, expired IDs cannot execute, and scope cannot be expanded.
7. Query storage/listing again if desired. This is a new **inspection**, not
   post-deletion readback. There is no claimed cleanup success, deleted-byte
   total or actual reclaimed-space figure.

Plans use cryptographic 256-bit IDs, server-instance mutex protection, a
15-minute TTL and a maximum of 32 retained plan identities, including consumed
ones. Expired identities are pruned on new plans. Plans disappear on restart
and are not shared across replicas. Concurrency cannot authorize two attempts;
all attempts remain non-destructive. The map stores only printer/expiry/use
state because there is no executable file list or write implementation.
Capacity exhaustion returns an explicit error; no background cleanup exists.

Errors are MCP `isError: true` plus `data.error.code` and, for HTTP errors,
`http_status`. Raw upstream bodies, warnings, parser errors and transport URLs
are not included. Common codes: `invalid_list_parameters`,
`invalid_retention_parameters`, `printer_offline`,
`invalid_or_unverifiable_directory_response`, `listing_unavailable_or_timed_out`,
`endpoint_unavailable`, `permission_denied`, `query_cancelled_or_timed_out`,
`invalid_cleanup_plan`, `unknown_cleanup_plan`, `cleanup_plan_expired`,
`cleanup_plan_printer_mismatch`, `cleanup_plan_already_used`,
`cleanup_execution_unsupported`.

## Required upstream work before any deletion implementation

- Narrow API-key read-only file permission rather than the existing broad
  `can_control_printer` gate; keep the same key and respect existing gates.
- Reliable file identity/revision, origin and ownership (distinguish manual
  models from disposable print/cache data), trustworthy timestamp basis and
  authoritative active/pending job file references.
- A printer-side/backend atomic conditional operation bound to exact reviewed
  paths/metadata, fresh positively idle telemetry and job exclusion, including
  externally initiated prints. A local MCP lock is insufficient.
- Explicit model/firmware capability evidence and verified delete
  directory/type allowlists; no implicit enablement from successful reads.
- Defined disconnect/partial-outcome semantics, no automatic write retries,
  per-file results and mandatory directory readback. Actual filesystem space
  delta must remain separate from removed file-size sums.

Until these exist, there is no safe successful-execution, partial-delete,
mid-delete status-change or post-delete-readback path to test or expose.
The mock integration tests instead assert **zero upstream requests on execute**
even after status/file/connection changes. This is an intentional incomplete
dependency of #51, not a claimed fulfillment of its destructive acceptance.

## Acceptance and deployment

Automated tests cover mocked HTTP storage and listing, missing SD, unavailable
capacity, offline/unknown/busy/stale-reported state, malformed responses,
permission/endpoint/FTPS failures, credential redaction, path traversal,
bounded recursion, pagination/sorting, classification/protection, age/count
boundaries and timestamp ties, empty dry-runs, plan identity/expiry/reuse/
printer binding, cancellation and concurrent authorization refusal.
MCP in-memory integration validates input schemas, structured results/errors,
the workflow and production catalog (138 tools in 0.23.0).

Checks run for this change:

| Check | Result |
| --- | --- |
| `gofmt` on touched/new Go files | Passed |
| `go vet ./...` | Passed |
| `go mod tidy -diff` | Passed, no dependency changes |
| `go test ./...` | Passed, including existing fixture/mock integration tests and MCP schema/catalog checks |
| `go test -race ./...` | Passed on macOS/arm64 |
| Native `go build ./cmd/server` (output outside repository) | Passed |
| Production Dockerfile build, `linux/amd64` | Passed using the local Docker-compatible Podman runtime; no push or deployment |

No separate linter configuration or standalone external integration runner is
present in the repository; the CI checks are Go formatting, module consistency,
race tests, vet and container build.

Still required, **not run by these tests**: read-only A1 LAN-only validation on
the installed firmware, observed SD presence/listing and AVBL support, vendor
retention confirmation and any upstream safety implementation. No production
connection was configured during implementation, and no production writes or
deployment were performed.

No configuration or migration is required. See [deployment and permission
notes](deployment.md#printer-storage-inspection). Operator rollout should
refresh the MCP catalog and check `get_server_info`; new read tools can return
permission errors without expanding the key's grants.
