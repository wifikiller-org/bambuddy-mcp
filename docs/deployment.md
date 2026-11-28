# Initial integration (draft)

Run inside the 3dprint network with BAMBUDDY_URL=http://bambuddy:8000,
BAMBUDDY_API_KEY (library:read_own and library:upload; use library:read_all only if access to existing other-owned files is required), MCP_TOKEN (random at least
32 characters), LISTEN_ADDR=:8080. Do not expose BamBuddy or the slicer.
MCP uses stateless Streamable HTTP at /mcp with a static bearer token.
This is not OAuth discovery; verify client compatibility before exposing
anything remotely. TLS and a supported authentication gateway are required
for remote access. No printer control or Docker socket.

Binary transfer: authenticated POST /files?name=example.3mf with raw 3MF
body, GET /files/{id}. Maximum 64 MiB each. Example:
curl --fail -H "Authorization: Bearer $MCP_TOKEN" --data-binary @example.3mf 'http://localhost:8080/files?name=example.3mf'
The ChatGPT attachment-to-server bridge is not implemented; these endpoints
are a manual/client-side transport, not proof of automatic ChatGPT upload.

Legacy slice requests use embedded settings and require local or standard
printer, process, and filament references. Spool-aware requests send resolved
filament references with embedded mode disabled. Poll the job and verify the
actual library 3MF before relying on the selected profiles.
Recorded warnings are not an exhaustive validation guarantee.
First-layer estimates outside (0,total] are null.

Before deployment: generate and commit go.sum (go mod tidy), format source,
review auth, test actual API with restricted key, verify preset discovery,
job concurrency across restarts and file transfer compatibility. The process-local guard admits one outstanding MCP slice job and fails closed on ambiguous submissions. It does not survive restart or constrain jobs submitted outside MCP. Inspect BamBuddy before restarting after an ambiguous submission.
No automated Portainer deploy until these checks pass.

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
