# 0.29.0 - Sequential evidence and slice journal recovery

## Changes

Adds read-only `validate_sequential_print` for exact unsliced and sliced
Library 3MF files. It reports requested, embedded, per-plate override, G-code
and `OBJECT_ID` marker-order evidence independently. It surfaces explicit
slicer collision warnings as `collision_detected`, but missing warnings and
successful slicing are never interpreted as proof of collision freedom.
Sequential auto-arrange remains non-writable and its existing write guard is
unchanged.

Adds `recover_slice_journal`, read-only by default. An explicit recovery
requires an unchanged journal SHA-256, an identity/status/source/result
inspection, a verified backup, atomic write and independent readback.
Uncertain submissions, active or mismatched jobs, possible result files and
started file moves remain blocked. Recovery preserves `last_placement` and
does not delete files or submit slices. Blocked slice errors now include
structured recovery details.

No automatic startup recovery, printer actions, production journal changes or
configuration migration.

## Native collision investigation

Bambu Studio contains native sequential-clearance validation:
[`Print.cpp`, `sequential_print_clearance_valid`](https://github.com/bambulab/BambuStudio/blob/e80c5de18619d4a242c687fe2684c53fe4501ed9/src/libslic3r/Print.cpp#L779)
and its invocation from
[`Print::validate`](https://github.com/bambulab/BambuStudio/blob/e80c5de18619d4a242c687fe2684c53fe4501ed9/src/libslic3r/Print.cpp#L1435-L1443).
The native check consumes machine-preset clearance geometry. The arrange job
also uses printer preset clearance inputs in
[`ArrangeJob.cpp`](https://github.com/bambulab/BambuStudio/blob/e80c5de18619d4a242c687fe2684c53fe4501ed9/src/slic3r/GUI/Jobs/ArrangeJob.cpp#L1204-L1206).
This is preferable to a separate approximate MCP collision model.

The current BamBuddy API/job response does not expose a durable structured
result for that validation. A sliced 3MF may preserve warnings in
`Metadata/slice_info.config`; an explicit recognizable collision warning is
reported, but the absence of one is not evidence that the check ran or passed.
The [Bambu Studio command-line documentation](https://wiki.bambulab.com/en/software/bambu-studio/command-line)
documents slicing, arranging, debug output and pipe progress, but does not
specify a machine-readable sequential-clearance report or a stable
clearance-specific exit-code contract. It does not document an API for
extracting native arrange/collision results from the generated 3MF.

The deployed BamBuddy server did not report its Slicer executable version.
The inspected reference result did embed slicer version `02.09.02.65`, which
is evidence for that file's recorded slicing run, not a way to identify the
current server binary. No slicer-version probe or unsupported CLI-log parser
was added.

## Read-only production reference

The previously sliced AntiVibrationPads reference (source file 328, result
334) was inspected read-only. The result records two plates, eight objects,
`by object`, 47.05 g and 10,931 seconds, with slicer warnings on both plates.
The source and result settings report different A1 nozzle presets (0.4 mm
and 0.6 mm respectively), so settings were not conflated. The recorded file
contains no independently established native clearance result; collision
status therefore remains `unknown`. No production file or journal was
changed.

## Acceptance

Run: `go test ./...` — passed; `go vet ./...` — passed;
`git diff --check` — passed. Fixture/mock-server tests cover missing collision
evidence, explicit collision warnings, multi-plate overrides,
requested/G-code sequence consistency, changed journal hashes, network and
HTTP failures, active/reused jobs, pending results, uncertain submissions,
started moves, corrupt-journal backup restoration, atomic-write failure,
preserved placement history and serialized slice submission.

Still required for stronger collision evidence: an upstream BamBuddy/API
result that exposes the native Slicer validation outcome, plus confirmation
of the exact deployed Slicer version. No geometric approximation is promoted
as a substitute. Production-reference inspection was read-only; no live
recovery or production slice was performed.
