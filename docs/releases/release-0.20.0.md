# 0.20.0 - Raft, extended support and G-code evidence

## Changes

Five raft parameters (`raft_layers`, `raft_expansion`, `raft_contact_distance`,
`raft_first_layer_density`, `raft_first_layer_expansion`) and six support
parameters (`support_remove_small_overhang`, `support_expansion`,
`support_critical_regions_only`, `support_interface_not_for_body`,
`support_object_first_layer_gap`, `support_interface_loop_pattern`) share the
existing preview, patch, editable reconstruction and slice-override rules.
`support_bottom_interface_spacing` was already editable and now also receives
G-code evidence. Object overrides conservatively add `raft_layers`, support
expansion, small-overhang removal, critical regions and first-layer XY gap;
parts do not receive these options. Other new fields remain global.

Bounds and option types were checked against Bambu Studio 02.08.02.61
[PrintConfig.cpp](https://github.com/bambulab/BambuStudio/blob/v02.08.02.61/src/libslic3r/PrintConfig.cpp)
and [PrintObjectConfig](https://github.com/bambulab/BambuStudio/blob/v02.08.02.61/src/libslic3r/PrintConfig.hpp).
There are no arbitrary maxima for unbounded slicer floats. Negative normal
support expansion and the -1 first-raft-layer auto value remain valid.
Percentages use numeric percentage points at input and percent strings in
the project; booleans use `"1"`/`"0"`. Original package members and independent
filament/printer override groups are preserved. Explicit unchanged requests
can now create an override-only copy; previews flag `explicit_override_added`.

Source/result/G-code comparisons include all these fields and all three brim
fields. Missing G-code is never verification, even when the result JSON agrees.
Embedded-mode mismatches fail and unavailable evidence remains unknown.
Preset-mode comparisons stay informational; explicit overrides are enforced.
The global CONFIG_BLOCK cannot prove object-specific settings.

Existing layer statistics, previews, archive inspection and slice reports
report confirmed model, support/interface, brim and explicit raft paths.
The reviewed slicer's
[feature roles](https://github.com/bambulab/BambuStudio/blob/v02.08.02.61/src/libslic3r/ExtrusionEntity.cpp)
use Support/Support interface for raft too. Those paths remain ambiguous:
no invented raft count, height list, length or positive presence claim.
Explicit raft labels are tested synthetically. First model extrusion Z is
commanded evidence, not the metadata layer height or a physical measurement.
Unknown features now count as other, not confirmed model; unsupported arcs
make the path evidence incomplete. Marker counts include support-only layers.
Relative Z moves retain unknown origin until an absolute Z or G92 establishes
it. Earlier model extrusion with unresolved XY keeps the first-extrusion
height unavailable. Canceled slice-report requests do not extract remaining
plates; their path evidence explicitly reports the context error.

Still **126 tools**, no new configuration or migration. Existing JSON fields
remain; the evidence fields are additive. Clients should accept the more
conservative model classification and inspect the new per-parameter states.
No live files, profiles, printer/AMS settings or queue operations were changed.

## Acceptance

Local checks run: focused parameter/reconstruction/MCP tests, full Go suite,
race suite, vet, server build, dependency lock verification and Linux/amd64
container build with the repository's Go 1.25 Dockerfile. Changed Go sources
are formatted. The existing CI normalizes all Go sources before checking;
unrelated pre-existing formatting was not changed.

Fixtures/mock servers cover raft on/off, bounds and types, percentages,
booleans, negative expansion, mixed support changes, reconstruction,
preview/readback, original member preservation, override metadata, stale
hashes, folder/collision safeguards, config mismatches and missing evidence.
The synthetic reference path fixture has five support-only marker layers and
the first model extrusion at Z=1.06 mm. This is not a live reproduction.

GitHub PR [#47](https://github.com/wifikiller-org/bambuddy-mcp/pull/47)
[CI](https://github.com/wifikiller-org/bambuddy-mcp/actions/runs/47637559439)
passed the Go 1.25 test/race/vet/dependency checks and Linux/amd64 image build
for implementation commit `314106b`.

Still required: deployed client catalog checks, actual installed slicer
version/behavior and the operator acceptance below. No production requests
or real-slicer acceptance were run for the supplied reference IDs.

### Deployment and operator MCP check

1. Merge only after PR checks pass. Deploy the resulting image using the
   existing [deployment workflow](../deployment.md), preserving the API key,
   authentication, permission gates, resource limits and slice-state volume.
   This release needs no environment-variable changes.
2. Refresh/reconnect the MCP client and call `get_server_info` with `{}`.
   Require version 0.20.0 and the unchanged 126-tool catalog.
3. Read `inspect_archive_3mf` with
   `{"source_type":"library","source_id":130}`. Verify the exact reference name,
   folder, unsliced state and current hash. IDs 116, 128, 129, 131, 133 and
   134 and jobs 8/9 are historical reference IDs, not automatic write targets.
   Compare files 131 and 134 read-only using `layer_statistics_plate: 1`.
   The supplied 0.20/1.06 mm first-extrusion heights are case-specific,
   not universal acceptance thresholds.
4. Under a separate test tree, look up/reuse an exact project folder and an
   exact version subfolder; stop on ambiguous siblings. Follow the
   [raft preview example](../3mf-workflows.md#raft-and-support).
   Inspect before/after values, global scope, validation and source SHA.
5. Patch only to a new distinct filename in that version folder, with the
   preview hash and exact `folder_id`. Require readback of file ID, filename,
   folder and bytes; then inspect every changed value and process override
   group. Stop on an uncertain write; do not automatically retry.
6. Slice only the new exact ID using the embedded-settings path with explicit
   references (no spool resolution), placing the result in the same folder.
   Poll the exact returned job ID through `get_slice_status` until terminal
   and require verified placement. If using resolution, explicitly provide
   `process_overrides`; do not assume embedded defaults win.
7. Review all source/result/G-code states, `get_slice_report`,
   `get_layer_statistics` and optional `get_layer_preview`. Separate matching
   parameter configuration from actual extrusion evidence. A `result_only`
   check is not G-code verification, and ambiguous Support labels do not
   verify a raft. Record actual time/material values instead of treating the
   supplied 2926/2946 seconds or 13.35/13.45 grams as universal thresholds.

Do not start, stop, cancel, pause or resume a print; do not alter queues,
hardware, AMS, calibration, shared profiles or existing library files.
