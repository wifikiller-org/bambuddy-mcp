# Release 0.27.3

Historical reconstruction preserves a deliberate partial sink below the plate
without moving the model or changing support blockers. Bounds that reach
above the plate solely because of a modifier cannot pass the printable-part
check. Other package, geometry and write guards remain in effect.

The historical G-code `independent_support_layer_height` boolean takes
precedence over a conflicting stored value only when every embedded plate
records it unambiguously and consistently. The preview distinguishes the
applied override from unresolved differences and serialization evidence.
See [historical reconstruction](../3mf-reconstruction.md) for the limits.
There are no new tools, permissions, environment variables or migrations.

## Deployment

1. Review and merge the PR. Wait for the `Test and build` workflow on `main`
   to publish `ghcr.io/wifikiller-org/bambuddy-mcp:<main-commit-sha>`.
2. Record the currently deployed image for rollback. Once no MCP writes or
   slice jobs are in flight, point the existing Portainer stack's MCP service
   at the published commit tag and redeploy. Keep the existing credentials,
   network, tunnel and persistent slice-journal mount.
3. Check that `get_server_info` reports **0.27.3** and **144 tools** via the
   existing MCP endpoint. Re-run a **read-only** reconstruction preview
   with the exact source references. Check the preserved Z placement,
   geometry evidence, historical override and new source/result hashes.
   Do not reuse hashes from an earlier version. If verification fails,
   redeploy the recorded previous image and investigate before writes.

## Acceptance checks

- Local: reconstruction and merge regression tests, mocked MCP
  preview/hash/write/readback tests, full Go race suite and Go vet.
- Still required: verify the deployed read-only preview and, separately,
  compare a deliberately authorized re-slice against historical G-code.
  No live BamBuddy write, slice, or deployment was performed for this fix.
