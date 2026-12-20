# Deployment

Run inside the 3dprint network with BAMBUDDY_URL=http://bambuddy:8000,
BAMBUDDY_API_KEY (library:read_own and library:upload; use library:read_all only if access to existing other-owned files is required), MCP_TOKEN (random at least
32 characters), LISTEN_ADDR=:8080. Do not expose BamBuddy or the slicer.
MCP uses stateless Streamable HTTP at /mcp with a static bearer token.
This is not OAuth discovery; verify client compatibility before exposing
anything remotely. TLS and a supported authentication gateway are required
for remote access. No printer control or Docker socket.

Binary transfer: authenticated POST /files?name=example.3mf with raw 3MF
body, GET /files/{id}. Maximum 64 MiB each. Since 0.17.0 the name is required
and validated, and an optional `expected_sha256` is checked before writing.
Example:
curl --fail -H "Authorization: Bearer $MCP_TOKEN" --data-binary @example.3mf 'http://localhost:8080/files?name=example.3mf'
For local clients see [Local LAN access](local-lan-access.md#local-3mf-transfer).
The ChatGPT attachment-to-server bridge is not implemented; these endpoints
are a manual/client-side transport, not proof of automatic ChatGPT upload.

Legacy slice requests use embedded settings and require local or standard
printer, process, and filament references. Spool-aware requests send resolved
filament references with embedded mode disabled. Poll the job and verify the
actual library 3MF before relying on the selected profiles.
Recorded warnings are not an exhaustive validation guarantee.
First-layer estimates outside (0,total] are null.

Before deployment: verify the committed dependency lock (`go mod tidy` must
leave `go.mod` and `go.sum` unchanged), format source,
review auth, test actual API with restricted key, verify preset discovery,
job concurrency across restarts and file transfer compatibility. The guard admits one outstanding MCP slice job. For restart recovery, configure the persistent slice journal described below.
No automated Portainer deploy until these checks pass.

### Experimental read-only slicing profile preflight

The local profile provider supplies only a partial preflight. **Preservation
slicing is not implemented**: `preserve_process_settings: true` remains
blocked before upload or submission, even when profiles resolve.

The reviewed BamBuddy 1.4.0
[sidecar compose](https://github.com/maziggy/bambuddy/blob/a3b38bce639bc0033e1ba58c105809531428d97c/slicer-api/docker-compose.yml)
uses a separately updated sidecar image. The reviewed
[sidecar Dockerfile](https://github.com/maziggy/orca-slicer-api/blob/a6357139e4d952186fd00983264db28d378d4e12/Dockerfile)
sets `BUNDLED_PROFILES_PATH=/app/bundled-profiles/BBL`. In some images
`/app/bundled-profiles` is a symlink to the AppImage's profile directory;
in newer images it is a directory assembled from a version-matched source.
Do not assume that this reviewed revision or its default version matches
the image actually deployed.

An administrator can inspect the sidecar's image ID and immutable image digest,
confirm the installed slicer version and provenance from that image's release
or build records, and export the **resolved** profile directory containing
`BBL.json`, `BBL/` and, when present, `OrcaFilamentLibrary.json` and
`OrcaFilamentLibrary/`. First identify the container configured as the active
slicer in BamBuddy, not merely a container that happens to be running. For
example, on the Docker host:

```sh
set -eu
SLICER_CONTAINER='<active BamBuddy slicer container>'
EXPORT_DIR='/path/to/new/profile-export'
SLICER_VERSION='<version verified from image release or build records>'
IMAGE_ID="$(docker inspect --format '{{.Image}}' "$SLICER_CONTAINER")"
docker image inspect --format '{{.Id}} {{json .RepoDigests}}' "$IMAGE_ID"
PROFILE_DIR="$(docker exec "$SLICER_CONTAINER" printenv BUNDLED_PROFILES_PATH)"
test -n "$PROFILE_DIR" && test "$PROFILE_DIR" != /
PROFILE_VENDOR="$(docker exec "$SLICER_CONTAINER" readlink -f "$PROFILE_DIR")"
PROFILE_PATH="$(docker exec "$SLICER_CONTAINER" readlink -f "$PROFILE_DIR/..")"
test -n "$PROFILE_PATH" && test "$PROFILE_PATH" != /
test "$PROFILE_VENDOR" = "$PROFILE_PATH/BBL"
docker exec "$SLICER_CONTAINER" test -f "$PROFILE_PATH/BBL.json"
docker exec "$SLICER_CONTAINER" test -d "$PROFILE_PATH/BBL"
docker exec "$SLICER_CONTAINER" sh -c 'test ! -e "$1/OrcaFilamentLibrary.json" || test -d "$1/OrcaFilamentLibrary"' sh "$PROFILE_PATH"
printf 'Resolved profile root: %s\n' "$PROFILE_PATH"
mkdir "$EXPORT_DIR" # must not already exist
docker cp "$SLICER_CONTAINER:$PROFILE_PATH/." "$EXPORT_DIR/"
printf 'Record image ID %s, repository digest(s) above, slicer version %s and bundle digest below.\n' "$IMAGE_ID" "$SLICER_VERSION"
```

Inspect the export for completeness and symlinks; the provider rejects
symlinks. Never reuse an export directory across image versions. Use an immutable, access-controlled directory readable by UID/GID
65532. Calculate its local digest with the candidate MCP image:

```sh
docker run --rm -v "$EXPORT_DIR:/profiles:ro" "$MCP_IMAGE" \
  --profile-bundle-digest /profiles BBL "$SLICER_VERSION" "$PROVENANCE"
```

On Podman hosts replace `docker` with `podman`; use
`podman cp --archive=false` if ownership preservation is undesirable.

The reported `bundle_sha256` covers every regular file in the export, including
its relative path, with deterministic length framing. Record it independently
and configure the existing `bambuddy-mcp` service, preserving all its existing
environment and volumes:

```yaml
services:
  bambuddy-mcp:
    environment:
      MCP_PROFILE_BUNDLE_DIR: /profiles
      MCP_PROFILE_VENDOR: BBL
      MCP_PROFILE_SLICER_VERSION: "2.5.3" # replace with the actual installed version
      MCP_PROFILE_BUNDLE_SHA256: "<recorded lowercase sha256>"
      MCP_PROFILE_PROVENANCE: "<sidecar image digest and export record>"
    volumes:
      - /path/to/immutable/profile-export:/profiles:ro
```

An incomplete configuration, changed bundle, missing vendor manifest,
symlink, unsafe manifest path or oversized bundle prevents startup. The
digest establishes local integrity relative to the configured value, **not**
the identity of the running sidecar. Version and provenance are administrator
attestations; repeat the export and digest verification whenever the sidecar
changes. No container socket, host-wide filesystem, SSH or direct sidecar API
access is granted to MCP. Do not deploy this experimental preflight as a
completed solution to #75.

### Read-only cameras

The [camera tools](cameras.md) use the existing `/mcp` endpoint, shared
BamBuddy API key and ChatGPT tunnel. Native capture requires applicable
printer/camera/settings read permissions and verifiable disabled native
light automation; MCP never changes settings. Optional `MCP_CAMERAS_FILE`
points to a private, read-only-mounted JSON camera registry with literal
private LAN RTSP addresses instead of `.local` names. No new public endpoint,
tunnel or recording service is added. The 0.23.0 non-root Debian slim image
includes FFmpeg for bounded fallback capture; preserve UID/GID 65532 and
the existing journal volume. See [configuration and pending end-to-end
acceptance](cameras.md#acceptance-and-station-coordination) before any
separately authorized deployment.

### Printer storage inspection

The [storage tools](printer-storage.md) reuse `BAMBUDDY_URL` and the same API key;
no direct printer network access, Access Code, FTPS password, environment
variable, volume or migration is added. BamBuddy itself must reach the printer.
On the reviewed BamBuddy 1.3.2 contract, printer identity/status/storage GETs
require Read Status (`can_read_status`). File listing uses `printers:files`,
mapped upstream to Control Printer (`can_control_printer`), even for GET.
The MCP tools never invoke printer control, but do not bypass that permission
gate. Do not silently broaden the production key: a denied listing is a
supported result. A narrowly scoped read-only file permission is an upstream
improvement.

After normal review/merge/image publication, an operator can update the existing
MCP image and refresh the client catalog (138 tools). Test read-only inspection
on the exact A1 firmware before relying on its results. Cleanup stays blocked
regardless of permissions. Plans are per server process, expire after 15 minutes
and disappear on restart; replicas do not share them. No production deployment
or destructive acceptance is part of this implementation.

For MCP 0.8.0, merge the preset preflight, spool resolution, and AMS changes in
that order. Retarget each dependent pull request to main after its predecessor
merges, and verify its diff before merging if the repository uses squash merges.
Wait for the main workflow to publish the GHCR image and verify the resulting
commit tag. Redeploy the existing Portainer stack with that image and refresh
the tools in ChatGPT. Use the existing key with Read, Inventory and Library.
The local preset import is manual through BamBuddy's signed-in Profiles page.
AMS assignment and device configuration are also manual with this key.

Upstream:
https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/schemas/slicer.py
https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/library.py
https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/slice_jobs.py

## MCP 0.9.0

Merge stacked feature PRs in order and retarget the next PR to main if needed.
Wait for the final main workflow to publish the GHCR commit tag. Redeploy the
existing Portainer stack with that tag and refresh the ChatGPT connector tools.
The image build embeds `VERSION` in the MCP binary. Compare the version and tool
inventory reported by `get_server_info` with the connector UI. Use the same
BamBuddy key and the existing MCP bearer configuration.

### Scope matrix for 0.9.0

| Surface | BamBuddy permission | Other conditions |
|---|---|---|
| Version and printer diagnostics | Read Status for printer; Library for Slicer probes | The version endpoint can answer independently of keyed access |
| Managed 3MF export, validation and preview | Read Status and file visibility | Existing MCP bearer required for HTTP downloads |
| Create edited 3MF copies | Library upload and source-file visibility | Preview source SHA-256, distinct destination name and result readback |
| AMS preview and profile checks | Read Status | Library for optional Slicer preset resolution |
| Filament attachment preflight and readback | Read Status for local presets | Client must supply authorized file parameters |
| Direct AMS configuration and local preset writes | Upstream restrictions apply | Operator uses BamBuddy UI |

## MCP 0.10.1

Use the existing Portainer stack and permissions. The 53 tools retain the
same permission matrix. Spool-aware slicing uses the existing Library slice
permission and the supported BamBuddy `bed_type` request field. Import
integrity checks run before the existing Library upload. Follow the
[0.10.1 acceptance procedure](releases/release-0.10.1.md).


### Persistent slice journal

In the current single-replica Portainer stack, mount a writable persistent
directory at `/state` and set `MCP_SLICE_STATE_FILE=/state/slice-jobs.json`.
The runtime UID/GID 65532 needs write access to the directory. Keep that mount
across container updates. The file stores job, source and target IDs, the upstream creation time and
uncertain write state. A new replica reloads the exact job. BamBuddy itself
keeps jobs in memory. If it restarts, loses the job or reuses its ID,
reconcile the original request before resubmitting. An interrupted
move is verified by readback if the file is already in the destination.
An unconfirmed move is held for manual reconciliation. An unconfirmed
submission blocks new slices for that MCP replica.

Named slice output requires this journal and records the requested filename.
If the naming/placement PUT might already have been sent and was not verified,
reconcile the exact file ID in BamBuddy before taking another action. Polling
does not retry that write. The journal remains compatible with older state
files; no manual migration is required for the upgrade.

For library file/folder renames and result placement with naming, use the
same API key with the Manage Library scope (`can_manage_library`) and an owner
holding `library:update_own` for owned records or `library:update_all` when
required. Slicing additionally needs `library:upload`; previews require only
library read access. A key scoped to `library:read_own` does not see other
owners' files in collision checks. No preset write account or administrator
rights are required for owned rows. See [library workflows](library-folders.md)
for capability diagnostics and the unsupported empty-folder delete.

Keep one writer to the journal. After reconciling an unresolved submission
in BamBuddy, stop MCP and preserve the old journal before clearing it.
If an exact result exists, use readback and the normal library move workflow
to reconcile the file before resuming new submissions. The optional journal
has no effect on jobs submitted directly to BamBuddy. An unset path retains
the process-local behavior.

For in-service journal diagnosis, use the read-only preview of
[`recover_slice_journal`](slice-journal-recovery.md). It checks the exact
recorded job, source and possible result files. Recovery requires the preview's
unchanged SHA-256, creates a verified backup and preserves `last_placement`.
It never removes files, retries a slice or automatically clears an unresolved
job. No journal recovery is performed at startup or implicitly before a new
slice.

## MCP 0.11.0

| Surface | BamBuddy permission | Conditions |
| --- | --- | --- |
| Inspect instances, preview layout edits, validate geometry | Library file visibility | Reads a bounded 3MF |
| Apply a transform or plate change | Source-file visibility and Library upload | Exact version folder, preview source SHA-256, distinct name and verified readback |
| Edit expanded process parameters | Existing global or model edit access | Typed Bambu Studio allowlists and verified copy |
| Slice and place a result | Existing Library read, upload/slice and applicable move permissions | Persistent slice journal in the single-replica deployment |

Keep the existing BamBuddy key and bearer configuration. Follow the
[0.11.0 acceptance procedure](releases/release-0.11.0.md).

## MCP 0.11.1

| Surface | BamBuddy permission | Conditions |
| --- | --- | --- |
| Completed slice validation and consumption | Existing Library file visibility | Reads the exact result archive. The optional persistent journal also contains the latest submitted source structure and profile evidence. |
| Normalize Bambu multi-plate metadata | Existing Library upload and source-file visibility | Uses the versioned plate-change preview, source hash and verified readback |
| Optional resolved preset evidence | Existing Library and local preset read access | Unavailable values are reported explicitly |

Use the same API key and persistent journal mount. See the
[0.11.1 acceptance procedure](releases/release-0.11.1.md).

## MCP 0.12.0

After review and merge, wait for the main workflow to publish the image.
Redeploy the existing Portainer stack with the GHCR tag for the reviewed
merge commit. Use the existing BamBuddy API key and MCP bearer. Any
required project, library or archive scopes must be granted to that key
where applicable. See [the project API matrix](native-project-api.md).

Refresh the tool inventory for the existing ChatGPT connector. Compare
the connector's catalog with the 94 tools returned by `get_server_info`.
Confirm the MCP and BamBuddy versions and the project list/detail probe
states before considering write checks. The probes report no evidence
about write permissions.

The [0.12.0 acceptance procedure](releases/release-0.12.0.md) requires separate
authorization before productive writes.

## MCP 0.12.1

Use the 0.12.0 acceptance procedure with expected version `0.12.1` and 94
tools. Refresh the connector so both import tools advertise the new
`folder_destinations` argument. For linked-folder imports, follow the
[placement rules](native-project-api.md#import-folder-placement).

## MCP 0.13.0

The expected tool count is 99. Check the [filament readiness and acceptance
procedure](filament-management.md) before deploying for production filament
profile changes. BamBuddy 1.3.2 allows catalog inspection and blocks the
effective-filament and local profile write steps.

## MCP 0.14.0

Use the same image workflow, Portainer stack, API key and MCP bearer.

| Surface | BamBuddy permission | Conditions |
| --- | --- | --- |
| Archive list, detail, runs, images and 3MF inspection | Archive read own/all and printer scope of the key's owner | Read-only |
| SHA-256 library matching | Library read | Reads candidate file records |
| Editable project preview | Archive or library read | Read-only, bounded 64 MiB input |
| Editable project write | Library upload | Preview SHA-256, managed version folder, distinct name, verified readback |
| Process profile reads | Library upload (Slicer value resolver) and settings read | Slicer sidecar must be reachable |
| Local process profile writes | `settings:update` | Unavailable to API keys in BamBuddy 1.3.2 |

No new environment variable, key or volume is required. Follow the
[0.14.0 acceptance procedure](releases/release-0.14.0.md).

## MCP 0.17.0

Use the same image workflow, Portainer stack, API key and MCP bearer. The
tool catalog (122 tools) and permissions are unchanged.

| Variable | Default | Purpose |
| --- | --- | --- |
| `MCP_MAX_CONCURRENT_REQUESTS` | `2` | Simultaneous HTTP requests (1–16), plus at most the same number waiting up to 15 s. A full waiting queue or expired wait returns `429` with `Retry-After: 1`. Use `4` when the tunnel (2 requests) and LAN clients share the instance, and raise `mem_limit` accordingly. |
| `MCP_SLICE_STATE_FILE` | unset | Existing journal option. The directory must now be writable at startup. |

The image provides `/state` owned by UID/GID 65532. Direct LAN access, the
local HTTPS route, client setup and rollback are described in
[Local LAN access](local-lan-access.md). Follow the
[0.17.0 acceptance procedure](releases/release-0.17.0.md).

## Optional local preset write authentication

Off by default. Keep one `BAMBUDDY_API_KEY` with its existing read, library
and inventory scopes. With BamBuddy authentication enabled, the key cannot
hold `settings:update`; use a dedicated non-admin BamBuddy user in a group
with `settings:update` and no printer, queue or other unnecessary permissions.
That permission is broader than presets in BamBuddy; MCP limits its use to
JSON create, update and delete of local process/filament presets. Do not grant
it to a general-purpose administrator account for this integration.

| Variable | Default | Purpose |
| --- | --- | --- |
| `BAMBUDDY_PRESET_WRITE_AUTH_ENABLED` | `false` | Optional; set `true` to enable. |
| `BAMBUDDY_PRESET_WRITE_USERNAME` | unset | Required when enabled; dedicated BamBuddy login. |
| `BAMBUDDY_PRESET_WRITE_PASSWORD_FILE` | unset | Required when enabled; path inside the container to a read-only password secret. |
| `BAMBUDDY_URL` | unset; already required | Must use HTTPS with a hostname and certificate trusted by the MCP container when enabled. |

The documented production `http://bambuddy:8000` upstream URL will not work
with this option. Before enabling, provision a trusted HTTPS route from the
MCP container to the same BamBuddy backend; HTTPS on the client-to-MCP tunnel
is not enough. Do not disable certificate checks. In the existing Portainer
`3dprint` stack, mount a Docker secret on Swarm or a read-only NAS file on
standalone Docker (for example at `/run/secrets/bambuddy_preset_write_password`).
Keep the host file outside Git and readable only by the intended service
(container UID/GID `65532:65532`); set the three variables above on
`bambuddy-mcp` and change `BAMBUDDY_URL` to the trusted HTTPS endpoint. No
separate stack or image carrying secrets is needed. Keep the MCP bearer
restricted to clients authorized to use the newly writable tools.

The operator deploys the change and refreshes the MCP catalog. A fresh
official login runs only for each actual preset write; no session is cached
and neither a write nor a failed login is retried. To rotate a standalone
bind-mounted secret, update the mounted file or remount it if replacing its
inode; on Swarm, update the service to use the replacement secret. Logins
requiring interactive MFA fail closed. Do not disable MFA on an existing
account for this workflow; use the BamBuddy UI if policy requires MFA for
every account. To roll back, disable the option and remove the mount and
username; API-key reads and dry runs continue to work.

## Server and hardware diagnostics

- `get_server_info` describes the built version, exact tool inventory and
  selected upstream read probes. When the process catalog supplies a preset,
  a read-only profile-resolution probe checks sidecar reachability. Sidecar
  version is unknown in BamBuddy 1.3.2. `local_preset_management` reports
  read evidence and the configured write authentication mode without
  logging in or testing writes. Its write permissions remain `unverified`.
- `get_printer_status` reports BamBuddy's connected snapshot by `printer_id`.
  Offline printers return no live hardware or job values.
- `get_printer_configuration` reports allowlisted stored hardware properties
  by `printer_id`. Compare with the live snapshot to confirm installed parts.

For current release deployment checks, use the [release notes](releases/README.md).
The versioned deployment sections above retain their historical tool counts
and permission requirements.
