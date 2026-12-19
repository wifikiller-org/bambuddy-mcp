# 0.30.0 - Independent sequential result validation

## Changes

`validate_sequential_print` can inspect a sliced result without `source_id`.
The source remains optional and backward compatible. Result plates, G-code
configuration, OBJECT_ID marker blocks, slicer warnings and embedded result
configuration are inspected independently of source suitability. Sliced,
missing or damaged sources produce source/scoped limitations without blocking
usable result evidence.

The output includes `validation_status` plus named machine-readable checks.
Mechanical native and geometric collision states remain `unknown` unless
explicit evidence is available. Explicit result slicer collision warnings
remain `collision_detected`; this is not a clearance calculation.

`recover_slice_journal` previews both MCP-created recovery backups and manual
`slice-jobs.json.bak-YYYYMMDD-HHMMSS` backups. Discovery accepts only regular
files in the configured state directory, below 8 MiB, with valid slice-journal
JSON and required fields. It reports SHA-256, timestamp/name evidence and active
historical job IDs. Symlinks, unknown formats, unreadable files and oversized
files are excluded. Recovery remains preview-only by default and requires
explicit confirmation, unchanged journal hash and exact backup hash.

No print start, stop, pause, cancel or queue action is added. Sequential
auto-arrange write guards remain unchanged.

## Acceptance

- Run `go test ./...`.
- Run `go vet ./...`.
- Run `git diff --check`.
- Fixture coverage includes result-only and sliced-source validation, manual
  backup discovery, symlinks, oversized and unknown-format backups.

Production Test A and Test B require production library access and should only
be run read-only. Test C must remain preview-only. This change does not claim
successful production execution unless corresponding evidence is available.
