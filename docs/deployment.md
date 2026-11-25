# Initial integration (draft)

Run inside the 3dprint network with BAMBUDDY_URL=http://bambuddy:8000,
BAMBUDDY_API_KEY (library read and upload only), MCP_TOKEN (random at least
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

Slice requests use embedded settings and still require local/standard
printer, process and filament preset references per BamBuddy v1.3.2 schema.
Check actual job result used_embedded_settings before trusting fidelity.
Recorded warnings are not an exhaustive validation guarantee.
First-layer estimates outside (0,total] are null.

Before deployment: generate and commit go.sum (go mod tidy), format source,
review auth, test actual API with restricted key, verify preset discovery,
job concurrency/queue policy and file transfer compatibility. The HTTP
request concurrency limit is not a background slice-job limit.
No automated Portainer deploy until these checks pass.

Upstream:
https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/schemas/slicer.py
https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/library.py
https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/slice_jobs.py
