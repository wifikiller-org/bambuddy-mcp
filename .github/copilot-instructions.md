# Repository instructions

## Mandatory release notes

Whenever a new minor or major version is created, including `0.x` minor
releases, create or update `docs/releases/release-<version>.md` and the matching
`CHANGELOG.md` entry in the same change set as the `VERSION` update.
Keep both current as the release changes; a version bump alone is not complete.

Summarize user-visible features, fixes, breaking changes and any required
migration or configuration steps. Follow the existing release-document format
and include relevant acceptance checks, clearly distinguishing checks that
were run from those still required. Preserve notes for previous releases.

## Mandatory MCP scope boundary

**Start, Stop und Pause bleiben ausdrücklich außerhalb des MCP-Funktionsumfangs.**

Starting, stopping/cancelling/aborting, pausing, and resuming a print are explicitly outside the scope of this MCP server. Do not implement, expose, or invoke MCP tools, API proxies, MQTT commands, queue actions, or indirect mechanisms that perform these operations. This applies to new features, refactoring, tests, and examples. Preparing, slicing, validating, monitoring, and configuring print workflows is permitted provided these actions do not trigger or control an actual print. Keep this boundary in all future changes.

## Profile and AMS changes

Use one BamBuddy API key and respect the permission gates. Verify supported
writes by fresh readback and keep independent associations intact. Treat
local preset IDs, Slicer references, spool filament IDs, stored K assignments
and reported printer calibration as distinct evidence. Test with fixtures
and mock servers. Review the production MCP tool allowlist when adding tools.

## Mandatory BamBuddy project layout

Create one managed library folder per project and one subfolder per version.
Look up and reuse existing exact-name folders under the intended parent
before creating anything. Stop if sibling names or IDs are ambiguous.

Place the unsliced project and its sliced output in the same version folder.
Keep experimental and test variants under a separate test folder tree.
Use exact IDs for all folders, files, objects and jobs. Preview 3MF edits
before writing, use the previewed source hash and save to a distinct file.
Check the destination for collisions, preserve originals and verify new
file IDs, names, folders and available byte evidence by readback. Stop when
a readback is unclear. Never automatically repeat a failed or uncertain write.
For a targeted slice, poll the exact job until its placement is verified.

Keep printer start, stop, pause, resume, cancel, print-queue operations,
filament load/unload and calibration outside library workflows.


For layout edits, resolve each Bambu object and zero-based instance identity
against the build and plate metadata. Preserve component and paint payloads,
clear stale known preview resources, and validate the new archive before
upload. Report geometric evidence as bounding-box checks. Unsupported
plate shapes, transforms and toolpath-dependent conditions stay explicitly
unknown.

## Native BamBuddy project records

Use native project IDs and the versioned project API matrix. Preserve the
managed library version layout when linking project folders. Use the shared
BamBuddy API key, retain the archive-only history scope, and require fresh
readback before dependent writes. ChatGPT attachments use the existing
validated attachment transport. Update the regression test's production
tool allowlist when changing the catalog.

## Archives and reconstructed projects

Archive IDs, library file IDs, slice job IDs and per-file object/instance
IDs are separate namespaces; take explicit source types. Archive tools are
read-only. Reconstruction removes only slicing artifacts and their package
references, copies all other members byte for byte and verifies the result
before the existing verified library upload. Filament values are edited per
filament position inside the project, never in shared profiles.
