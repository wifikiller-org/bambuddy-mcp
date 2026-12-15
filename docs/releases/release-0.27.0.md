# 0.27.0 - Historical settings reconstruction

## Changes

Adds `preview_reconstruct_3mf_project`, `reconstruct_3mf_project` and
`compare_sliced_gcode` (catalog: **144 tools**). See
[the reconstruction guide](../3mf-reconstruction.md). Merge and reconstruction
now reject a used filament with no mapping instead of defaulting to filament 1.
No migration or configuration change is required; refresh the MCP catalog after
deployment. The published image digest is shown in the release build's
"Digest" step summary and must be pinned for GitOps deployment.

## Acceptance

Run: synthetic unit tests (verbatim settings, filament permutation, paint,
blockers, determinism, G-code evidence, comparison classes), MCP mock-HTTP
tests (preview read-only, stale hashes, collision, verified readback),
registration tests. Required before release: `go test -race ./...`, vet,
format, tidy, vulnerability check, Docker build (see PR).

Pending at release: compare a Bambu Studio re-slice with the historical
print and run the full reconstruction workflow after deployment.
Transferring object-level overrides and resolving process conflicts at
object or plate level remained blocked.
