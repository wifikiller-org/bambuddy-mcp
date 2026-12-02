# Local LAN access

> Sanitized historical example: deployment identifiers and network values have been replaced with documentation-only examples. Historical infrastructure observations are not live acceptance evidence.

[Back to the project](../README.md) · [Deployment](deployment.md)

Local MCP clients (OpenAI Codex CLI and desktop app, VS Code with GitHub
Copilot, Claude Code and other Streamable HTTP clients) can use the existing
BamBuddy MCP instance directly from the home network. The ChatGPT tunnel
continues to use the same instance unchanged.

Status markers in this document:

- **Implemented and tested** means automated tests in this repository cover
  it, and the documented HTTP requests were run against a local server
  binary with a mock BamBuddy (see the
  [0.17.0 release notes](releases/release-0.17.0.md#acceptance)).
- **Prepared** means configuration is documented but has not been applied or
  run against the NAS. Live LAN, HTTPS, client and tunnel checks are listed in
  the [acceptance checks](#acceptance-checks) and still have to be run.

## Architecture

```text
LAN / WireGuard client ── http://192.0.2.10:8002/mcp ──┐   (diagnostic, phase 1)
LAN / WireGuard client ── https://bambuddy-mcp.example.com/mcp ─ Traefik ─┤ (phase 2)
ChatGPT ─ OpenAI tunnel ─ bambuddy-tunnel ── http://bambuddy-mcp:8080/mcp ───┤
                                                                             ▼
                                                  bambuddy-mcp (one container, :8080)
                                                     │ BAMBUDDY_API_KEY (one key)
                                                     ▼
                                                  bambuddy:8000 ── bambu-studio-api:3000
```

There is exactly one MCP container in the existing `3dprint` Portainer stack.
All access paths share its tool catalog, BamBuddy API key, slice guard,
library write lock and persistent slice journal. No second container, stack,
BamBuddy installation, API key or slicer is required.

| Credential | Purpose | Where it lives |
| --- | --- | --- |
| `BAMBUDDY_API_KEY` | MCP server → BamBuddy API | Portainer variable `BAMBUDDY_MCP_API_KEY`. Never given to clients. |
| `MCP_TOKEN` | Clients → MCP server (`Authorization: Bearer …`) | Portainer variable `BAMBUDDY_MCP_TOKEN`; shared by the tunnel and local clients. |

## Server behavior relevant to network access

Security review of the Go server (0.17.0):

| Requirement | Result |
| --- | --- |
| Authentication | Every route (`/mcp`, `POST /files`, `GET /files/{id}`, project downloads) is wrapped by one middleware. A missing or wrong bearer token returns `401` with `WWW-Authenticate: Bearer`. |
| Token comparison | `crypto/subtle.ConstantTimeCompare`. Startup requires at least 32 characters. |
| Secrets in logs | Neither the token nor the API key is logged. Import logs record only stages, host names and sizes. |
| Origin / DNS rebinding | Any request with an `Origin` header returns `403`. Native clients (Codex, VS Code, Claude Code, the tunnel) do not send one. A missing `Origin` is accepted, as the MCP specification allows. A browser page cannot read or send the bearer token. |
| Host validation | No Host allowlist. The bearer token and the Origin rejection already block DNS rebinding. The SDK's own Host check covers only loopback connections. Host names therefore differ per path without configuration: `bambuddy-mcp:8080`, `192.0.2.10:8002` and the HTTPS name. |
| CORS | No CORS headers are sent; preflight requests fail authentication. |
| Proxy headers | `X-Forwarded-*` headers are not evaluated by the server. Network restrictions are enforced by the port binding and Traefik. |
| Request size | `/mcp` and other bodies: 1 MiB. `POST /files`: 64 MiB (`413` above). Downloads: 64 MiB. |
| Timeouts | Read header 5 s, read 120 s, write 120 s, idle 60 s. Slicing returns a job ID immediately and is polled with `get_slice_status`. A single tool call longer than about 120 s is cut off by the server. |
| Concurrency | `MCP_MAX_CONCURRENT_REQUESTS` (default 2, range 1–16) limits simultaneous HTTP requests. Excess requests return `429`. The tunnel itself runs up to 2 requests, so set 4 when local clients are added. |
| Concurrent slicing | One outstanding MCP slice job across all clients. Library writes are serialized by one lock. Failed or uncertain writes are never retried automatically. |
| Restart persistence | With `MCP_SLICE_STATE_FILE=/state/slice-jobs.json` and a writable `/state` volume, the slice guard survives restarts. Since 0.17.0 the server refuses to start when that directory is not writable. |
| Print control | No tool or HTTP route starts, stops, pauses, resumes, cancels or queues prints, loads/unloads filament or triggers calibration. LAN access does not change the catalog. |

## Phase 1: direct LAN endpoint

Endpoint: `http://192.0.2.10:8002/mcp`. Status: prepared, not yet
deployed.

Port 8002 is not referenced anywhere in `example/deployment-config`, and a TCP probe
from a LAN client on 2026-12-02 found it closed (8001, 443 and 3000 open).
Confirm on the NAS itself that nothing listens on it immediately before
deploying (`ss -ltn | grep ':8002 '` must print nothing).

Changes to `3dprint/docker-compose.yml` in `example/deployment-config`, service
`bambuddy-mcp` only (other settings remain unchanged):

```yaml
  bambuddy-mcp:
    image: ghcr.io/wifikiller-org/bambuddy-mcp:<0.17.0 merge commit SHA>
    mem_limit: 1g
    environment:
      # existing BAMBUDDY_URL, BAMBUDDY_API_KEY, MCP_TOKEN, LISTEN_ADDR unchanged
      MCP_SLICE_STATE_FILE: /state/slice-jobs.json
      MCP_MAX_CONCURRENT_REQUESTS: "4"
    volumes:
      - bambuddy-mcp-state:/state
    ports:
      # LAN/VPN only: bound to the NAS LAN address, no router forwarding,
      # no Cloudflare or public route.
      - "${NAS_LAN_IP:?Set NAS_LAN_IP in Portainer}:8002:8080"

volumes:
  bambuddy-mcp-state:
```

- The existing Portainer variable `NAS_LAN_IP` (`192.0.2.10`) is reused,
  as for BamBuddy on port 8001. The port is not bound to `0.0.0.0`.
- The `3dprint-internal` network, the tunnel service, BamBuddy and slicer
  ports, existing volumes and secrets are unchanged.
- The 0.17.0 image creates `/state` owned by UID/GID 65532, so a new named
  volume is writable without manual `chown`.
- Memory: each request slot can hold a 64 MiB transfer plus its readback.
  The memory limit is raised with the slot count.

### Who can reach port 8002

Docker publishes ports through its own `nat`/`DOCKER` chains, which bypass
host firewall rules in the `INPUT` chain (including the UGOS firewall). The
restriction therefore relies on:

1. The binding to `192.0.2.10`: only packets addressed to the LAN address
   are forwarded.
2. No router port forwarding (FRITZ!Box): the address is not reachable from
   the internet.
3. Optional host hardening (manual, not persistent across UGOS updates unless
   added to a boot script), applied after the WireGuard range is verified.
   `DOCKER-USER` sees packets after DNAT, so the rules match the original
   destination. Reply packets carry the same conntrack original destination
   but come from the container's bridge address, and `DOCKER-USER` runs
   before Docker's own `ESTABLISHED` rule; `--ctdir ORIGINAL` limits the
   match to client-to-server packets so replies are not dropped. `-I`
   inserts at the top, so add the `DROP` first and the `ACCEPT` exceptions
   afterwards; they then precede the `DROP`:

   ```sh
   M="-p tcp -m conntrack --ctdir ORIGINAL --ctorigdst 192.0.2.10 --ctorigdstport 8002"
   sudo iptables -I DOCKER-USER $M -j DROP
   sudo iptables -I DOCKER-USER $M -s 192.0.2.0/24 -j ACCEPT
   # Only if verified and outside the LAN subnet:
   # sudo iptables -I DOCKER-USER $M -s <WireGuard range> -j ACCEPT
   # Phase 2: Traefik connects from the proxy bridge
   # (docker network inspect proxy --format '{{(index .IPAM.Config 0).Subnet}}'):
   # sudo iptables -I DOCKER-USER $M -s <proxy subnet> -j ACCEPT
   sudo iptables -L DOCKER-USER -n --line-numbers   # ACCEPT lines above DROP
   ```

Allowed networks derived from the existing infrastructure:

- `192.0.2.0/24` – FRITZ!Box LAN containing the NAS (`192.0.2.10`).
- WireGuard: the Traefik allowlist in `proxy/docker-compose.yml` lists
  `198.51.100.0/24`, but its own comment marks it as a value to be checked. It is
  **not** adopted here. Look up the address that FRITZ!Box assigns to a
  WireGuard client (Internet → Permit Access → VPN (WireGuard)). Add that
  range only if it lies outside `192.0.2.0/24`.

## Phase 2: local HTTPS endpoint (prepared)

Target: `https://bambuddy-mcp.example.com/mcp`, reachable only from LAN
and VPN, with a trusted Let's Encrypt certificate.

Existing building blocks:

- Traefik v3 in the `proxy` stack with the certificate resolver `cloudflare`
  (Let's Encrypt, DNS-01 via the Cloudflare API). DNS-01 issues certificates
  without a public A/CNAME record, so the host name does not have to exist
  publicly. Verified on 2026-12-02: `traefik.example.com` on
  `192.0.2.10:443` serves a Let's Encrypt certificate, while
  `bambuddy-mcp.example.com` currently gets Traefik's default certificate
  (no router yet).
- AdGuard Home rewrites `*.example.com` names to the NAS for LAN clients.
  Verified on 2026-12-02: `dig @192.0.2.10 bambuddy-mcp.example.com`
  returns `192.0.2.10` (wildcard rewrite), and public DNS (`1.1.1.1`)
  returns no record.
- Client DNS: the FRITZ!Box resolver (`192.0.2.1`) does **not** resolve
  `bambuddy-mcp.example.com`; a Mac listing it first fails name
  resolution. Clients must resolve through AdGuard (FRITZ!Box: Home Network →
  Network → Network Settings → IPv4 → Local DNS server `192.0.2.10`, or
  set AdGuard as upstream DNS) or use a local hosts entry
  `192.0.2.10 bambuddy-mcp.example.com`. Check with
  `dscacheutil -q host -a name bambuddy-mcp.example.com`.
- `websecure` has unlimited read/write timeouts. Traefik forwards responses
  without buffering unless a buffering middleware is configured; none is used.
  The server returns plain JSON responses (no SSE stream).
- `serversTransport.forwardingTimeouts.responseHeaderTimeout` is 120 s, the
  same as the server's write timeout.

Proposed dynamic configuration (`proxy/traefik/dynamic.yml`, merged into the
existing `http:` section; keep the existing `hsts` middleware):

```yaml
http:
  routers:
    bambuddy-mcp-local:
      rule: Host(`bambuddy-mcp.example.com`)
      entryPoints: [websecure]
      service: bambuddy-mcp-local
      middlewares: [bambuddy-mcp-lan-only, hsts]
      tls:
        certResolver: cloudflare
  middlewares:
    bambuddy-mcp-lan-only:
      ipAllowList:
        # LAN only. Add the verified WireGuard range here. Never add the
        # Docker proxy subnet: requests through cloudflared originate there.
        sourceRange:
          - 192.0.2.0/24
  services:
    bambuddy-mcp-local:
      loadBalancer:
        servers:
          - url: http://192.0.2.10:8002
```

The route uses the phase 1 port, so the `3dprint` stack keeps its networks
and does not join `proxy`. `ipAllowList` evaluates the TCP peer address; no
`ipStrategy` is configured, so a forged `X-Forwarded-For` does not bypass it.
Requests reaching Traefik through `cloudflared` come from the `proxy` bridge
and are rejected with `403`.

Traefik reaches the upstream through the port published on the host LAN
address. Docker allows containers on other networks to reach published ports;
verify it after phase 1 with
`docker exec traefik wget -S -O /dev/null http://192.0.2.10:8002/mcp`
(expect `401 Unauthorized`, which proves reachability without a token).

Manual steps (not performed automatically):

1. AdGuard Home: no change needed while the existing `*.example.com`
   rewrite stays in place (verified above). Make sure clients use AdGuard for
   DNS (see Client DNS above).
2. Cloudflare: do **not** create a DNS record or tunnel public hostname for
   `bambuddy-mcp`. If a wildcard tunnel hostname exists, the allowlist above
   still rejects tunnel traffic; check this with the public test below.
3. Apply the `dynamic.yml` change in the `proxy` stack checkout on the NAS
   and restart the `traefik` container. The file is bind-mounted as a single
   file; Git updates replace the file, which a running container may not see.
4. Wait for the certificate, then run the HTTPS checks below.

After HTTPS works, switch clients to the HTTPS URL. Keep port 8002 because
Traefik uses it as upstream, and restrict it to the LAN, the WireGuard range
and the Traefik bridge with the `DOCKER-USER` rules above (including the
proxy subnet `ACCEPT`). Plain HTTP sends the bearer token unencrypted over the
LAN; use it only for diagnostics.

Do not use a Cloudflare origin certificate for this route: it is trusted only
by Cloudflare, not by local clients.

## Client configuration

Replace `http://192.0.2.10:8002/mcp` with
`https://bambuddy-mcp.example.com/mcp` once HTTPS is verified. Do not put
the real token in examples, repositories or shared configuration.

### Storing the token on macOS

Store the token once in the login keychain. With `-w` as the last option,
`security` prompts for the value, so it does not appear in shell history or
process arguments:

```sh
security add-generic-password -a "$USER" -s bambuddy-mcp-token -U -w
```

Helper script `~/.config/bambuddy-mcp/auth-headers.sh` (mode `700`), used by
Codex and Claude Code:

```sh
#!/bin/sh
# Prints the MCP authorization header as JSON. The token must not contain
# quotes or backslashes (a random hex or base64url token is suitable).
set -eu
token=$(/usr/bin/security find-generic-password -a "$USER" -s bambuddy-mcp-token -w)
printf '{"Authorization":"Bearer %s"}\n' "$token"
```

```sh
mkdir -p ~/.config/bambuddy-mcp && chmod 700 ~/.config/bambuddy-mcp
chmod 700 ~/.config/bambuddy-mcp/auth-headers.sh
~/.config/bambuddy-mcp/auth-headers.sh >/dev/null && echo ok
```

The first run may show a keychain access prompt; allow `security` access.

### OpenAI Codex (CLI and desktop app)

The Codex CLI, IDE extension and the desktop app (now shipped as the ChatGPT
desktop app with Codex) share `~/.codex/config.toml`. The options below are
taken from the official Codex MCP documentation (checked 2026-12-02).

Recommended for CLI and desktop (`~/.codex/config.toml`):

```toml
[mcp_servers.bambuddy]
url = "http://192.0.2.10:8002/mcp"
http_headers_helper = "/Users/<macOS user>/.config/bambuddy-mcp/auth-headers.sh"
enabled = true
startup_timeout_sec = 20
tool_timeout_sec = 300
```

Alternative for terminal-only use, as originally specified:

```toml
[mcp_servers.bambuddy]
url = "http://192.0.2.10:8002/mcp"
bearer_token_env_var = "BAMBUDDY_MCP_TOKEN"
enabled = true
tool_timeout_sec = 300
```

```sh
# ~/.zshrc – reads the keychain entry instead of storing the token in a file
export BAMBUDDY_MCP_TOKEN="$(security find-generic-password -a "$USER" -s bambuddy-mcp-token -w 2>/dev/null)"
```

Notes:

- An app started from Finder or the Dock is launched by `launchd` and does not
  inherit variables exported in `~/.zshrc`. With `bearer_token_env_var` the
  desktop app then sends no token and gets `401`. Use the helper
  (`http_headers_helper`), which runs at connection time. `launchctl setenv`
  would work too, but exposes the token to every GUI process of the user and
  is lost at reboot.
- Do not configure both `bearer_token_env_var` and the helper: an explicit
  bearer token takes precedence over the helper's `Authorization` header.
- `tool_timeout_sec = 300` is a client limit; the server still ends a single
  request after about 120 s. Slicing is asynchronous and unaffected.
- Check: `codex mcp list` and `codex mcp get bambuddy`; in a session `/mcp`
  lists the server and its tools. In the desktop app: Settings → MCP servers →
  Restart after changes.
- MCP connections are made by Codex itself, outside the command sandbox. A
  `curl` upload run as a command inside the `workspace-write` sandbox needs
  network access (`sandbox_workspace_write.network_access = true`) or
  approval.

### VS Code with GitHub Copilot

Use the user configuration (Command Palette → **MCP: Open User Configuration**),
not a repository `.vscode/mcp.json`:

```json
{
  "inputs": [
    {
      "type": "promptString",
      "id": "bambuddy-token",
      "description": "BamBuddy MCP Token",
      "password": true
    }
  ],
  "servers": {
    "bambuddy": {
      "type": "http",
      "url": "http://192.0.2.10:8002/mcp",
      "headers": {
        "Authorization": "Bearer ${input:bambuddy-token}"
      }
    }
  }
}
```

VS Code prompts once and keeps the value in its secret storage, not in
`mcp.json`. Start or restart the server with **MCP: List Servers** →
`bambuddy` → Start/Restart; **Show Output** displays connection errors. To
replace a stored token, hover over `${input:bambuddy-token}` in `mcp.json`,
choose Edit or Clear, and restart the server.

### Claude Code

`claude mcp add … --header "Authorization: Bearer …"` places the token in
process arguments and shell history, and stores it in `~/.claude.json`. Use
the helper instead (user scope):

```sh
claude mcp add-json --scope user bambuddy '{
  "type": "http",
  "url": "http://192.0.2.10:8002/mcp",
  "headersHelper": "/Users/<macOS user>/.config/bambuddy-mcp/auth-headers.sh",
  "timeout": 300000
}'
claude mcp get bambuddy
```

Claude Code runs the helper in a shell on every connection (10 s limit) and
reruns it once after `401`/`403`. Inside a session, `/mcp` shows status and
reconnects.

### Other Streamable HTTP clients

Configure transport `http` / `streamable-http`, URL `…/mcp`, and the header
`Authorization: Bearer <MCP_TOKEN>`. The server is stateless and returns JSON
responses; no OAuth discovery is offered. Clients must not send an `Origin`
header (browser-based clients are rejected with `403`).

## Local 3MF transfer

The existing authenticated HTTP endpoints are reused. `import_3mf` accepts
only ChatGPT file references (OpenAI download hosts), so local clients upload
with `POST /files` and then use the returned **library file ID** with the
regular tools.

| Endpoint | Request | Response |
| --- | --- | --- |
| `POST /files?name=<file>.3mf[&folder_id=<id>][&expected_sha256=<hex>]` | Raw 3MF body (not multipart), up to 64 MiB | JSON with `file_id`, `filename`, `folder_id`, `sha256`, `verified: true` plus BamBuddy's upload fields |
| `GET /files/{file_id}` | – | The library file as `model/3mf`, `Content-Disposition: attachment` |

Before anything is written, `POST /files` checks the name (non-empty, `.3mf`,
no `/`, `\` or line breaks), the folder ID, the optional SHA-256, the size and
the 3MF package (`[Content_Types].xml` and `3D/3dmodel.model`). It then
rejects an existing name in the destination folder, uploads, and verifies the
new file's name, folder and bytes by readback.

| Status | Meaning | Action |
| --- | --- | --- |
| `400` | Invalid name, folder ID, digest, hash mismatch or 3MF | Fix the request; nothing was written |
| `401` / `403` | Missing or wrong token / `Origin` header sent | Check the client configuration |
| `413` | Body above 64 MiB | Reduce the file; nothing was written |
| `429` | All request slots busy | Retry later; uploads were not started |
| `502` | BamBuddy rejected the request, name collision, or readback unconfirmed | Read the message. If it says "inspect … before retrying", check the library with `list_files` first. Never repeat the upload automatically. |

### Workflow

Prepare a private header file once per shell session, so the token is not
passed in process arguments:

```sh
MCP="http://192.0.2.10:8002"
HDR="$(mktemp)"   # created with mode 0600
~/.config/bambuddy-mcp/auth-headers.sh \
  | python3 -c 'import json,sys;print("Authorization: "+json.load(sys.stdin)["Authorization"])' > "$HDR"
# rm "$HDR" when done
```

1. Resolve or create the managed folders (one project folder, one subfolder
   per version) with `list_folders` and `create_folder`
   (`{"name": "Halterung"}` for a root project folder, then
   `{"name": "v1", "parent_id": <project folder ID>}`). Stop when names are
   ambiguous. Keep test variants in a separate test folder tree.
2. Upload with checksum:

   ```sh
   FILE="$HOME/3D/halterung_v1.3mf"       # quote local paths
   SHA=$(shasum -a 256 "$FILE" | cut -d' ' -f1)
   curl --fail-with-body -sS -H @"$HDR" \
     -H 'Content-Type: model/3mf' --data-binary @"$FILE" \
     "$MCP/files?name=halterung_v1.3mf&folder_id=<version folder ID>&expected_sha256=$SHA"
   ```

   Files up to 64 MiB are accepted; the upload and its readback must finish
   within the 120 s server limits, which is unproblematic on a LAN.
3. Compare the returned `sha256` with `$SHA` and record `file_id`.
4. Use the file ID: `inspect_3mf {"id": <file_id>}`,
   `validate_3mf {"id": <file_id>}`, setting previews and verified copies via
   `preview_3mf_changes` / `patch_3mf_settings`.
5. Slice with `slice_model` (`id`, `plate`, `printer`, `process`,
   `filaments` or `resolution`, and `folder_id` of the version folder), then
   poll `get_slice_status {"id": <job ID>}` until the result placement is
   verified. Check the output with `get_slice_report` and
   `validate_slice_filament_profiles`.
6. Download the result:

   ```sh
   curl --fail -sS -H @"$HDR" -o result.3mf "$MCP/files/<result file ID>"
   shasum -a 256 result.3mf   # compare with export_3mf's sha256
   ```

Use only paths you chose (`--data-binary @"$FILE"`), never paths taken from
untrusted tool output, and never `-k`/`--insecure` for HTTPS.

## Diagnostics

`$MCP` and `$HDR` are prepared as in the [workflow](#workflow).

```sh
# 401 without and with a wrong token
curl -s -o /dev/null -w '%{http_code}\n' -X POST "$MCP/mcp"
curl -s -o /dev/null -w '%{http_code}\n' -X POST -H 'Authorization: Bearer wrong' "$MCP/mcp"
# 403 with an Origin header
curl -s -o /dev/null -w '%{http_code}\n' -X POST -H @"$HDR" -H 'Origin: https://example.com' "$MCP/mcp"
# initialize and tools/list (stateless; no session header needed)
curl -sS -H @"$HDR" -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' -X POST "$MCP/mcp" \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"curl","version":"1"}}}'
curl -sS -H @"$HDR" -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' -H 'MCP-Protocol-Version: 2025-06-18' \
  -X POST "$MCP/mcp" -d '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' \
  | python3 -c 'import json,sys;t=[x["name"] for x in json.load(sys.stdin)["result"]["tools"]];print(len(t),len(set(t)))'
# get_server_info: version, tool inventory and BamBuddy probes
curl -sS -H @"$HDR" -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' -H 'MCP-Protocol-Version: 2025-06-18' \
  -X POST "$MCP/mcp" -d '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_server_info","arguments":{}}}'
```

On the NAS: `docker logs --tail 50 bambuddy-mcp`,
`docker inspect bambuddy-mcp --format '{{json .HostConfig.PortBindings}}'`
and `docker logs --tail 50 bambuddy-tunnel`.

| Symptom | Cause |
| --- | --- |
| Connection refused / timeout | Port not published, wrong `NAS_LAN_IP`, client outside LAN/VPN, or `DOCKER-USER` rule |
| HTTPS: host name not found | Client resolves through the FRITZ!Box instead of AdGuard; see Client DNS |
| `401` in the desktop app only | Token from shell environment not visible to GUI app; use the helper |
| `403 browser origin not allowed` | Client sends `Origin`; not supported |
| `403` from Traefik | Source not in `ipAllowList` (check WireGuard range) |
| `429 busy` | All `MCP_MAX_CONCURRENT_REQUESTS` slots in use |
| Container restarts with "slice state directory is not writable" | `/state` volume not writable by UID 65532 |
| Tool call ends after ~120 s | Server write timeout; use asynchronous tools and polling |

## Acceptance checks

Run read-only checks first. Productive uploads and slicing require separate
approval; do not modify existing projects, profiles, spools or files.

Network and authentication: LAN reachability; HTTPS reachability; `401`
without and with a wrong token; success with the token; `403` with `Origin`;
access from WireGuard; no reachability from the internet (mobile network
without VPN, also `https://bambuddy-mcp.example.com` via public DNS); the
ChatGPT tunnel still lists and calls tools.

Protocol: `initialize`, `tools/list`, `tools/call get_server_info`; the
reported version equals the deployed `VERSION`; tool names are identical via
LAN and tunnel and contain no duplicates.

Read-only functions: `list_printers`, `get_printer_status`,
`get_printer_configuration`, `list_spools`, `list_filament_profiles`,
`list_process_profiles`, `list_projects`, `list_folders`, `list_files`,
`list_archives` and the Slicer probe of `get_server_info`.

Concurrency: two local clients and the tunnel read simultaneously and see the
same data; a second `slice_model` while a job is outstanding is rejected for
every client (covered by `TestSliceGate`); the journal survives a controlled
restart while no slice job is outstanding.

## Deployment

The change requires the 0.17.0 image (new variable and `/state` ownership) and
a Compose update. Order:

1. Review and merge the `bambuddy-mcp` pull request. The `Test and build`
   workflow publishes `ghcr.io/wifikiller-org/bambuddy-mcp:<commit SHA>` and
   `:latest`.
2. Apply the [phase 1 Compose changes](#phase-1-direct-lan-endpoint) in a
   `deployment-config` pull request that pins the published SHA tag, then review and
   merge it. Do not deploy the `/state` volume and `MCP_SLICE_STATE_FILE`
   with an older image: before 0.17.0 the directory is root-owned and every
   slice submission fails.
3. Before redeploying, make sure no slice job or write is in progress: no
   running slice job in BamBuddy, no active client sessions, and the tunnel
   idle. Note the current image digest
   (`docker inspect bambuddy-mcp --format '{{.Image}}'`).
4. Portainer → Stacks → `3dprint` → Pull and redeploy (same stack, same
   environment variables). Volumes and secrets are kept.
5. Verify: container running, `/state` writable (no restart loop),
   `get_server_info` reports 0.17.0 and 122 tools via tunnel and LAN, port
   binding `192.0.2.10:8002`.
6. Configure the clients, then phase 2 (AdGuard, Traefik) separately.

## Rollback

1. Ensure no slice job is outstanding.
2. Revert the `deployment-config` change (remove the `ports`, `volumes`,
   `MCP_SLICE_STATE_FILE` and `MCP_MAX_CONCURRENT_REQUESTS` entries and the
   `bambuddy-mcp-state` volume definition, restore the previous image tag and
   `mem_limit`) and redeploy the `3dprint` stack. The ChatGPT tunnel uses the
   internal network and keeps working.
3. Remove the Traefik router from `dynamic.yml`, restart Traefik, and delete
   any AdGuard rewrite that was added only for this name.
4. Remove the `DOCKER-USER` rules: repeat each command with `-D` instead of
   `-I` (same `$M` and source arguments), or delete by line number from
   `sudo iptables -L DOCKER-USER -n --line-numbers`.
5. Keep the `bambuddy-mcp-state` volume until no unresolved job remains;
   0.16.0 ignores it.
6. Remove the client entries (`codex mcp remove bambuddy`, the VS Code user
   `mcp.json` entry, `claude mcp remove bambuddy --scope user`) and, if the
   token may have been exposed, rotate `BAMBUDDY_MCP_TOKEN` in Portainer
   (this also updates the tunnel) and in the keychain.

## Known limitations

- Single tool calls are limited to about 120 s by the server and Traefik.
- `import_3mf` cannot read local files; use `POST /files`.
- Tool results above the client's own output limits should use the HTTP
  download paths (`export_3mf` returns `authenticated_http_path`).
- Port publishing bypasses the host firewall; the effective restriction is
  the LAN binding, the router and the optional `DOCKER-USER` rule.
- The WireGuard address range has not been verified.
