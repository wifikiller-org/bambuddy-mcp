# bambuddy-mcp

MCP server for BamBuddy: server-side slicing, 3MF analysis and editing,
native projects, inventory and filament profiles.

## Scope

- Prepare and validate versioned 3MF copies, slice them and verify results.
- [Reconstruct a project](docs/3mf-reconstruction.md) from an editable
  geometry 3MF and the stored settings of a historical G-code 3MF, and
  compare re-sliced G-code semantically.
- [Merge compatible 3MF projects](docs/3mf-merge.md) into a new editable
  multi-plate copy with a read-only preview and hash-verified save.
- Edit raft and extended support settings with three-way configuration
  evidence and G-code path analysis. See [raft workflows](docs/3mf-workflows.md#raft-and-support).
- Configure typed process overrides including `print_sequence` (`by layer`
  or `by object`). Sequential auto-arrange offers an XY-only, non-writable
  preview; toolhead and gantry collision safety remains unverified. Use
  `validate_sequential_print` to inspect result-only or source/result plate,
  G-code and OBJECT_ID evidence without treating missing warnings as proof
  of clearance.
- Recover a blocked slice journal through a hash-bound, read-only preview and
  explicitly confirmed recovery; see [slice journal recovery](docs/slice-journal-recovery.md).
- Set tree parameters, automatic or explicit support filament positions and
  targeted object overrides in verified project copies. Inspect shadowing,
  recorded setting provenance and actual Support/Interface/Brim feature tools;
  see [support settings and evidence limits](docs/support-settings.md).
- Translate mirrored or sheared instances without changing their linear
  transforms. Arrange existing instances with conservative bounding boxes or
  nest parts by their projected contours, including maximum-copy searches.
- Inspect triangulated mesh topology and run read-only, multi-source geometry
  previews with parametric primitives, transforms and real mesh Booleans. See
  the [geometry engine operations, limits and evidence](docs/geometry-engine.md).
  Geometry previews never persist or upload a model.
- Manage library files, native project records, spools and supported profiles.
- Read printer status, current HMS faults and print archives; reconstruct editable project copies.
  [Diagnostics limitations](docs/upstream-api.md#print-failure-diagnostics) explain incomplete history.
- Read registered camera snapshots as native MCP images and analyze the same
  frame's ROI, histogram and image quality without controlling cameras.
  Optional `include_base64: true` adds the same full image to structured output
  for clients such as ChatGPT while preserving native images for Copilot;
  see [camera examples and response limits](docs/cameras.md#tools-and-frame-evidence).
- Inspect printer SD/external storage and review blocked cleanup dry-runs.
  [Storage inspection](docs/printer-storage.md) explains why deletion is
  unsupported until upstream safety guarantees exist.

**No print control:** starting, stopping, cancelling, pausing, resuming or
queueing prints, filament load/unload and printer calibration are out of scope.
Writes use guarded workflows and readback verification; upstream permission
restrictions still apply.

## Quick start

Use the [development container](docs/development.md), or a local Go toolchain.
Set `BAMBUDDY_URL`, `BAMBUDDY_API_KEY` and `MCP_TOKEN` (at least 32 characters)
in your environment, then run:

```sh
go run ./cmd/server
```

Connect a compatible Streamable HTTP MCP client to `http://localhost:8080/mcp`
with `Authorization: Bearer <MCP_TOKEN>`. Reuse one BamBuddy API key with the
permissions required by your workflow. Never commit credentials.

For production, follow the [deployment guide](docs/deployment.md), including
TLS/authentication requirements and persistent slice state. After deployment,
refresh the client tool catalog and check `get_server_info` for the live
version, tool inventory and upstream read probes.

For larger 3MF ZIP entries, explicitly pass the Portainer/Compose variable to
the MCP service; defining a stack variable alone does not put it in the
container:

```yaml
environment:
  MCP_3MF_ENTRY_BYTES: ${MCP_3MF_ENTRY_BYTES:-134217728}
```

For example, set `MCP_3MF_ENTRY_BYTES=268435456` in Portainer and redeploy
the updated stack. Verify with
`docker exec bambuddy-mcp printenv MCP_3MF_ENTRY_BYTES`. Model XML, total
expansion, archive and transport limits remain independent; see
[large 3MF limits](docs/large-3mf-projects.md).

On BamBuddy 1.3.2, local process and filament preset writes require a signed-in
user with `settings:update`. [Optional preset write authentication](docs/deployment.md#optional-local-preset-write-authentication)
is off by default; all other workflows keep using the existing API key.

## Documentation

| Topic | Guide |
| --- | --- |
| Development and checks | [Development](docs/development.md) |
| Deployment, authentication and diagnostics | [Deployment](docs/deployment.md) |
| LAN clients (Codex, VS Code, Claude Code), local HTTPS and 3MF transfer | [Local LAN access](docs/local-lan-access.md) |
| MCP tool reference | [Tools](docs/mcp-tools.md) |
| Library, 3MF editing and slicing | [3MF workflows](docs/3mf-workflows.md) |
| Large 3MF files, resource limits and regression checks | [Large 3MF projects](docs/large-3mf-projects.md) |
| Tree/support parameters, object overrides and filament/path evidence | [Support settings](docs/support-settings.md) |
| Instance duplication and contour-based plate arrangement | [Plate arrangement](docs/plate-arrangement.md) |
| Managed library folders, safe renames, cleanup preview and named slices | [Library workflows](docs/library-folders.md) |
| Native projects, BOM, imports and exports | [Project API](docs/native-project-api.md) |
| Spools, weighing and suppliers | [Inventory](docs/inventory.md) |
| Filament presets, spool resolution and AMS checks | [Filament management](docs/filament-management.md) |
| Archives and editable reconstruction | [Archive workflows](docs/archive-reprint.md) |
| Multi-source editable 3MF merges | [3MF merge workflow](docs/3mf-merge.md) |
| Camera snapshots, configuration and same-frame quality analysis | [Read-only cameras](docs/cameras.md) |
| Printer SD storage inspection and cleanup limitations | [Printer storage](docs/printer-storage.md) |
| API limitations and required upstream changes | [Upstream API](docs/upstream-api.md) |

## Releases

See the [changelog](CHANGELOG.md) for version summaries and the
[release notes](docs/releases/README.md) for detailed notes and acceptance
procedures.

## Project policy

Licensed under [MIT](LICENSE). Public visibility and the license do not grant
write or merge access: maintainers explicitly choose collaborators.
Bug reports and feature requests are welcome from anyone with a GitHub
account. Code contributions are by invitation; see
[CONTRIBUTING.md](CONTRIBUTING.md). Report vulnerabilities privately as
described in [SECURITY.md](SECURITY.md), not in a public issue.
Maintainers can follow the [publication checklist](docs/publication.md)
to configure access and verify the disclosure boundary before changing visibility.
