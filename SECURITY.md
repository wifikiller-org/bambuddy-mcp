# Security policy

## Supported versions

Security fixes target the latest version on `main`. Older releases are not
maintained as separate security branches. Use a patched Go toolchain meeting
`go.mod`, update container images, and run the checks in the
[development guide](docs/development.md).

## Reporting a vulnerability

Do not disclose vulnerabilities, credentials, private network details or
customer files in public issues or pull requests.

Use the repository's **Security > Advisories > Report a vulnerability**
button when private vulnerability reporting is enabled:
<https://github.com/wifikiller-org/bambuddy-mcp/security/advisories/new>.
If that option is unavailable, arrange a private reporting channel with a
maintainer before sending sensitive details. Do not post the details publicly
as a fallback.

Include affected versions, impact, a minimal reproduction with synthetic
data, and any proposed mitigation. Do not test against installations you do
not own or have explicit permission to assess. There is no guaranteed
response time or paid bug bounty.

## Deployment boundary

The HTTP MCP endpoint requires a strong bearer token. Use TLS outside
loopback/isolated diagnostic environments and keep BamBuddy and camera
credentials out of client configuration, logs and public reports. See
[deployment](docs/deployment.md) and [LAN access](docs/local-lan-access.md).

The server does not provide printer start, stop, cancel, pause, resume,
print-queue, filament load/unload or calibration controls.
