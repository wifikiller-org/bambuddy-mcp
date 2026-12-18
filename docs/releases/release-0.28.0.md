# 0.28.0 - Process overrides and sequential slice evidence

## Changes

Adds typed process settings for print sequence, timelapse, wall generation,
compensation and fuzzy skin, shared by project edits, profiles and preset-mode
slicing. Smooth timelapse and by-object sequence cannot be selected together.
Completed slice validation includes recorded slicer warnings and, where
identities are unambiguous, reports per-plate G-code object marker order.
It explicitly leaves sequential clearance and arbitrary custom toolpaths
unverified. Missing G-code sequence evidence remains unknown even when a
selected preset or result project records a sequence. Resolved preset conflicts
are checked even without overrides. Conflicting plate and G-code sequences
are reported as unknown, and slice warnings are limited to selected plates.
No configuration migration is required; refresh the MCP catalog after deployment.

## Limitations

This is not a complete sequential-arrangement implementation. Auto-arrange
returns a non-writable XY-only candidate for sequential projects; no toolhead,
rod or gantry collision check is available through the existing arrangement
path. Marker blocks are not proof of actual extrusion or collision freedom.
Native slicer collision results have not been independently verified.
Prime-tower compatibility depends on actual extruder use. The
deployed slicer version is not exposed by the server; enum definitions were
checked against Bambu Studio 02.09.01.70, not a confirmed deployed version.
An independent test-environment slice of the A1/0.6 mm TPU case remains needed.

## Acceptance

Run: `go test ./...` and mock-server checks for preset submission and sequence
readback. Still required before release: end-to-end testing against the
deployed slicer, sequential collision validation, and verification of object
ordering, plate overrides and incompatible prime-tower configurations.
