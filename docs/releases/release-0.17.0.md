# BamBuddy MCP 0.17.0

> Sanitized historical example: deployment identifiers and network values have been replaced with documentation-only examples. Historical infrastructure observations are not live acceptance evidence.

## Changes

- Add `MCP_MAX_CONCURRENT_REQUESTS` (default 2, range 1–16) so local LAN
  clients and the ChatGPT tunnel can share the single MCP instance. Invalid
  values stop the server at startup.
- Validate `POST /files` completely before writing: required `.3mf` name
  without path separators or line breaks, folder ID, optional
  `expected_sha256`, 3MF package and model part. Oversized bodies return
  `413`. Previously a missing or unsafe name reached BamBuddy.
- Refuse to start when the `MCP_SLICE_STATE_FILE` directory is not writable,
  instead of failing at the first slice submission.
- The image creates `/state` owned by UID/GID 65532, so a new named volume
  for the slice journal is writable without manual `chown`.
- Document direct LAN access, a prepared local HTTPS route, client
  configuration for Codex, VS Code and Claude Code, and local 3MF transfer in
  [Local LAN access](../local-lan-access.md).

No tool was added or removed. The server registers 122 tools.

## Migration and configuration

- Existing deployments work unchanged; the default concurrency stays 2.
- An existing `MCP_SLICE_STATE_FILE` must point to a writable directory, or
  the container exits with "slice state directory is not writable".
- For LAN access, apply the `3dprint` Compose changes in
  [Local LAN access](../local-lan-access.md#phase-1-direct-lan-endpoint):
  port `${NAS_LAN_IP}:8002:8080`, `bambuddy-mcp-state:/state`,
  `MCP_SLICE_STATE_FILE`, `MCP_MAX_CONCURRENT_REQUESTS: "4"` and
  `mem_limit: 1g`. Use the same BamBuddy API key and MCP bearer token.

## Acceptance

Run in development (local binary on `127.0.0.1`, mock BamBuddy, fixture
credentials):

1. `go test -race ./...` and `go vet ./...`.
2. Unauthenticated, wrong-token and `Origin` requests returned `401`, `401`
   and `403`.
3. `initialize`, `tools/list` (122 unique names) and `get_server_info`
   succeeded over HTTP with the documented requests.
4. `POST /files` with `expected_sha256` stored a verified file. A name
   collision returned `502`, a digest mismatch and missing name `400`, and a
   64 MiB + 1 byte body `413`. `GET /files/{id}` returned identical bytes.
5. Startup stopped for a read-only state directory and for
   `MCP_MAX_CONCURRENT_REQUESTS=0`.

Read-only infrastructure checks run from a LAN client on 2026-12-02:

1. NAS ports: 8001, 443 and 3000 open; 8002 closed (free).
2. AdGuard (`192.0.2.10`) resolves `bambuddy-mcp.example.com` to
   `192.0.2.10` via its wildcard rewrite; public DNS returns no record.
   The FRITZ!Box resolver does not resolve the name.
3. Traefik serves a Let's Encrypt certificate for `traefik.example.com`
   and only its default certificate for `bambuddy-mcp.example.com`.
4. `go test -race ./...`, `go vet ./...` and `docker build` succeeded on the
   release branch.

Required on the NAS (not run here):

1. Create the `deployment-config` change (not yet created), confirm port 8002 is
   still free and no slice job is outstanding; deploy the SHA image with the
   Compose changes.
2. `get_server_info` reports 0.17.0 and 122 tools via the tunnel and via
   `http://192.0.2.10:8002/mcp`; tool names match.
3. Authentication, `Origin`, LAN/WireGuard and no-public-access checks from
   [the acceptance list](../local-lan-access.md#acceptance-checks).
4. Read-only tool checks from Codex, VS Code and Claude Code while the
   ChatGPT connector is used.
5. Controlled restart with no outstanding job; the container starts and
   `/state` is writable.
6. Uploads and slicing only after separate approval, into a dedicated test
   folder tree.
