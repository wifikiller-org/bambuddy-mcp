# 0.26.0 - Editable multi-source 3MF merges

## Changes

`preview_merge_3mf_projects` plans a read-only merge by exact source, object,
instance and plate identities. `merge_3mf_projects` verifies that preview's
source and result hashes, creates a new editable Library copy, verifies it
independently and optionally associates it with an existing native project.
Supported positional cut, layer height, height-range and brim data follow
retained objects, including during editable reconstruction selection.

See [the merge workflow](../3mf-merge.md) for compatibility, photo and
readback limits. The catalog has **141 tools**. No database migration,
credential change, new BamBuddy endpoint or printer control is required.
Refresh the MCP catalog after deployment.

## Acceptance

Local synthetic fixtures and mock HTTP coverage exercise compatible sources,
explicit selections, collisions, mirroring, paint, modifier/blocker and
positional sidecars, filament permutation and profile conflicts, unsupported
metadata, deterministic output, read-only preview, stale sources, filename
collisions, verified readback and native associations.

Bambu Studio **02.09.02.65** ran locally against a two-plate synthetic A1
project and its four merged targets. Each target matched its source's
197 model layers and selected G-code configuration fields; package layout
checks matched the instance count and plate-local bounds. In the recorded run
the maximum absolute centerline length deltas were 0.107 mm for model paths
and 0.002 mm for brim. No support paths were observed in either output.
Total estimated times differed by up to three seconds. Direct G-code did not
report comparable filament consumption; native ZIP export did not complete.
This is not proof of identical toolpaths, nonzero support equivalence,
or equivalence for historical successful prints.

Local `go test -race ./...` (including the opt-in Bambu Studio test),
`go vet ./...`, `go build ./...`, `go mod tidy -diff`, formatting and
whitespace checks passed.

Read-only reconstruction of each of the two reference successful archives
matched the SHA-256 of its existing editable Library counterpart. These are
duplicate sources, not additional confirmed parts. The complete Master file
was inspected for provenance, not taken as evidence of successful prints.
Native re-slicing against the historical G-code and ChatGPT tunnel discovery
of the two new tools remain release checks. No production project, Library
folder, archive, printer or queue was changed.
