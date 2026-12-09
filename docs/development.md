# Development

## Development container

Install Docker and the VS Code Dev Containers extension, open this repository,
then run **Dev Containers: Reopen in Container**. The container provides Go 1.25
and the Go extension, runs as the non-root `vscode` user, and downloads module
dependencies on creation. It does not start the MCP server or connect to BamBuddy
automatically. The production Dockerfile remains separate.

## Checks

Run in the container terminal, or locally with the Go toolchain:

```sh
go test -race ./...
go vet ./...
go build -o /tmp/bambuddy-mcp ./cmd/server
```

Tests use fixtures and mock servers; live acceptance procedures are recorded
separately in the [release notes](releases/README.md).
Camera RTSP/reference tests use a local FFmpeg executable and synthetic/mock
streams only, skipping explicitly if it is absent. CI and the production
image install FFmpeg; native-only local operation does not require it.

## Run locally

Set `BAMBUDDY_URL`, `BAMBUDDY_API_KEY`, and `MCP_TOKEN` (at least 32 characters)
in your terminal, then run:

```sh
go run ./cmd/server
```

Keep credentials out of committed files. Use a BamBuddy URL reachable from the
container; on Docker Desktop, `http://host.docker.internal:8000` reaches a service
on the host. Port 8080 is forwarded to localhost, with the MCP endpoint at
`http://localhost:8080/mcp`.

See the [deployment guide](deployment.md) for authentication, permission
requirements and persistent slice state. Starting, stopping, cancelling,
pausing or resuming a print remains outside the MCP server's scope.
