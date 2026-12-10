# 0.25.0 - Scoped support settings and slice evidence

## Changes

The shared typed process registry now includes Bambu Studio 02.09.01.70 tree
diameter, wall count, branch/diameter angles, branch distance and tip diameter,
support line width/base pattern, and support/raft base and interface filament
positions. Existing general support fields remain available. Automatic walls
use -1; automatic/current support material uses 0. Positive positions must
exist in the project and fit preset slicing's selected vector. Unused but
defined project positions are allowed. Preset validation checks explicit
global overrides before support-enabled source carry-over and profile
fallback, and validates explicit object assignments separately. Profile
positions stay unbound until a concrete project is supplied.

The requested `tree_support_auto_brim` is not a key in this Bambu version;
`tree_support_brim_width` is explicitly obsolete/ignored. They fail clearly,
as does an invented `brim_filament`. No arbitrary configuration keys are
released. See the [complete parameter contract and versioned source
references](../support-settings.md).

Optional `model_changes` on both global preview/write and editable
reconstruction tools applies exact object/part/plate edits/removals together
with global process and per-position filament edits. Support/tree settings
are object-only. No model override is removed automatically. Duplicate targets,
ambiguous identities, invalid types, unsupported scopes and invalid filament
positions fail before upload. Existing preview hash, distinct-name,
destination-collision and independent byte/name/folder readback guards remain.
Settings-only previews resolve the proposed configuration without rebuilding
the ZIP.
Reconstruction maps a retained source plate ID to its new ID after selection
and rejects plate edits when the source plate was removed or several source
plates were merged.

Model inspection/comparison, edit previews and slice results report recorded
provenance and shadowing. Inherited-only part values use the parent object
row; explicit part metadata remains visible. With prime tower enabled, the
support-gap warning uses each object's layer height (falling back to the
project value) and identifies possible rounding, not the actual normalized gap. Source project,
result project, scoped overrides, recorded requests and global G-code
CONFIG_BLOCK evidence remain distinct. All allowlisted process settings join
slice comparisons through the shared registry.

Slice reports, archive inspection and completed-job validation expose feature
lengths by raw G-code T index for Support, Interface, Brim and explicitly
labeled Support brim. Unknown/unselected tools are -1 in this new evidence;
legacy layer tool metrics retain their existing representation. Fixed uniform
support assignments can be checked for a single-nozzle A1 only when printer,
ordered filament names and canonical self-indices corroborate the mapping.
Transitions/ironing are not falsely attributed to base support material.
No AMS or spool identity is inferred.

Existing filament-sequence JSON is exposed read-only and preserved byte for
byte by settings edits and reconstruction without selection. Plate sequence
editing is not exposed. Effective post-normalization per-object settings and
the next sidecar's executable build require upstream evidence:
[maziggy/bambuddy#3952](https://github.com/maziggy/bambuddy/issues/3952).
Global CONFIG_BLOCK equality, extrusion paths and tool use cannot prove
mechanical support stability, adhesion, cooling or material compatibility.

The catalog remains **138 tools**. Inputs are additive; existing clients can
omit `model_changes` and keep their overrides unchanged. Process batch limits
increase from 32 to 64; model edits are bounded to 128. No mandatory migration,
new credentials, endpoint, deployment, printer action or shared-profile change
is included. The version bump follows the existing 0.x minor convention.

## Acceptance

### Local fixture/mock evidence

Automated coverage includes numeric/boolean/enum types, illegal values,
wall/filament automatic sentinels, speed-vector preservation, project versus
object/part scope, explicit removal, duplicate edits, shadowing including a
no-op global request, inherited provenance and prime-tower gap rounding.
It covers unused/repeated filament positions, missing positions, shorter
selected vectors including object assignments, ambiguous tool mappings,
automatic materials, missing tools, mismatches and separate Brim/Support brim
path evidence. New process keys are compared against exported CONFIG_BLOCKs.

The A1 0.2-mm synthetic acceptance fixture uses five project positions with
unused PETG slots and the requested three material identities, 0.10-mm layers,
0.14-mm first layer, Textured PEI at 65 C, 8-mm outer brim with zero gap,
gyroid and prime tower. Existing 0.25-mm object gaps become explicitly 0.10 mm,
branch diameter 3 mm, walls 2 and critical-only false. PLA position 4 becomes
220/210 C and 100% maximum/overhang fan without changing the other positions.
All unrequested config fields, component/paint payloads, positions/transforms,
plate metadata and sequence bytes are compared independently.

MCP fixture calls cover old inputs without model edits, explicit combined
edits, read-only preview, stale hashes, independent upload readback failure
and no automatic retry. Existing regression coverage retains collision,
folder/name verification, permissions, source preservation and production
tool allowlist checks.

Checks run successfully:

- `go test ./...`
- `go test -race ./...`
- `go vet ./...`
- Native and Linux amd64 server builds.
- `go mod tidy -diff` and `git diff --check`.

### Read-only live evidence and pending acceptance

Read `get_server_info` and inspected library **214** without writing. BamBuddy
reported 1.3.2 and the exported slice 02.09.01.70. Inspection confirmed
global 0.10-mm versus explicit object 0.25-mm gaps, object tree diameter 2,
the separate first-layer XY gap, five project filament positions and existing
sequence/painting resources. This verifies the motivating configuration
conflict, not the cause of the physical failure.

**Not run:** a new live slice, production writes, writes to library 214/219,
first-layer sequence edits or physical acceptance. No print was controlled.
After separate deployment/authorization, inspect both current IDs/hashes and
reuse exact-name managed test/version folders. Preview the intended explicit
global/object/filament edits; save a distinct unsliced copy, verify bytes and
metadata, slice that new ID into the same folder and poll its exact job until
placement is verified. Compare config evidence, retained geometry/painting/
layout, actual Support/Interface/Brim tools and any unresolved evidence gaps.
Do not treat technical completion or global equality as proof of the effective
per-object support dimensions. Keep physical strength/curling acceptance
separate; there is no automated print, loading or calibration step.
