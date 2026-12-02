# BamBuddy MCP 0.11.1

MCP checks the project before submitting a slice and validates the result
archive when the job completes. A technically completed job includes
`result_validation.state` and records upstream and archive-derived filament
usage separately. Generator-less Bambu-layout projects can be normalized with
a previewed, hash-checked version copy before multi-plate slicing.
The tool inventory stays at 59.

## Findings

The read-only production comparison reproduced the one-plate export in file
47. It contained both objects and the original object overrides, but object
2's rotation changed and both objects occupied plate 1. The local precursor
of the source, with the same object, component and part identities, has
Bambu `model_settings.config` and plate metadata but no
`Application=BambuStudio-…` entry in `3D/3dmodel.model`.

Bambu Studio 02.09.01.70 determines whether to use Bambu project importing
from that entry. It treats an unmarked file as a generic model and enables
arrangement on generic imports. BamBuddy 1.3.2 sends false layout flags by
omitting them from its sidecar form, so the CLI can apply that import
behavior. Both legacy and spool-aware transport use `plate=0` as slice-all.
Adding the identification metadata to a compatible copy addresses the
import classification. With the same 02.09.01.70 CLI and repeated preset selection, the unmarked
reconstruction entered arrangement and the macOS run produced only plate 1.
The Go-normalized copy loaded as a two-plate project on Linux and exported
both G-code files. The full exported archive passed MCP validation against
the normalized source and a native unsliced Bambu Studio export. A separate
positive selection of plate 2 exported only that plate's G-code. Both the
root build and model-settings metadata confirmed the assembly and rotation.
The exporter recenters component meshes in Z and offsets the build items
accordingly. Plate-relative mesh bounds account for that representation change.
See the [versioned import code](https://github.com/bambulab/BambuStudio/blob/v02.09.01.70/src/libslic3r/Format/bbs_3mf.cpp)
and [versioned CLI](https://github.com/bambulab/BambuStudio/blob/v02.09.01.70/src/BambuStudio.cpp).

BamBuddy favors the sidecar's nonzero filament headers over independently
calculated archive metadata. Older sidecar parsing matched only the first
number in comma-separated G-code comments for both grams and millimeters.
Job 5 returned 6.13 g while the archived plate recorded 22.82 g. MCP reports
both sources and calculates authoritative totals from the archived slice
metadata. The upstream sidecar already has a fix for both units in
[commit 005283e](https://github.com/maziggy/orca-slicer-api/commit/005283e).
Use an image containing it if BamBuddy's own job totals also need correction.

## Local verification

The standard Go suite includes mock-server and synthetic archive regressions.
For native readback, run `TestBambuStudioExportReadback` with
`BAMBU_STUDIO_REGRESSION_SOURCE` (unmarked input) and
`BAMBU_STUDIO_REGRESSION_RESULT` (normalized input exported by the real CLI
with `--slice 0 --export-3mf result.3mf`).
`BAMBU_STUDIO_REGRESSION_NATIVE` can supply the unsliced native export and
`BAMBU_STUDIO_REGRESSION_SINGLE` the positive plate-2 slice.
The real CLI compatibility test continues to accept `BAMBU_STUDIO_CLI` and
`BAMBU_STUDIO_BBL_PROFILES`.

## Production acceptance after merge

1. Wait for the main-branch workflow to publish the GHCR image. Verify the
   image SHA against the merge commit and select that image in the existing
   Portainer stack. Keep the existing key and persistent journal. Deployment
   requires the operator's normal authorization.
2. Refresh the MCP tool inventory. Verify version `0.11.1`, 59 server tools
   and 59 client tools using `get_server_info`. Record the BamBuddy and
   sidecar image IDs and the slicer version from the resulting archive.
3. Under project 5, look up or create `V09_Bugfix_0111` by exact name. Read
   ID 46 and confirm SHA-256
   `5748e4c545a59b81d5f74c748083ff8fb4bf0bcaf474417df4515de584f6e99c`.
   Preview `normalize_bambu_layout`. Apply the preview to a distinct,
   unsliced copy in V09 if supported. If ID 46 has a native application
   marker, copy it unchanged. If normalization is inapplicable, capture
   the root model metadata and compare with a fresh native Studio export.
4. Check both names and the exact object assignments. Object 2 must be at
   (98, 133, 0) mm on MCP Test and object 4 at (143, 128, 0) mm on MCP
   Ueberhang with its 90° Z rotation. Verify the wall count, tree support
   and filament assignments on the source copy. Slice it with the A1 0.4
   nozzle, the named 0.16 mm process, five explicit spool 7 entries,
   `plate=0` and the V09 folder ID. Poll the exact job.
5. Require verified folder placement, `result_validation.state=validated`,
   both indices in `get_slice_report`, and unique readable G-code on
   both plates. Inspect the artifact for the same layout, rotation and
   overrides. Compare both archive-derived usage units with the per-plate
   positions and investigate any raw upstream discrepancy. Compare the
   source 70 °C embedded bed value, resolved profile evidence, stored result
   values and explicit G-code setpoints separately.
6. Use distinct V09 variants for single-plate selection and an empty plate.
   Confirm only selected nonempty plates require sliced artifacts. Recheck
   ID 46's SHA and preserve result IDs 39 and 47. If validation fails,
   retain the files and record job ID, archive metadata, and sidecar CLI
   arguments before investigating. Keep the acceptance scoped to slicing
   and library readback.

## Limitations

The exact product job's CLI arguments and raw root-model XML must be confirmed
from the production archive or logs. The inference about file 46 is based on
its local precursor, production metadata and versioned importer behavior.
Structural validation reports unresolved identities when matching is
ambiguous. Its scope covers selected metadata and G-code presence. Applied inheritance, tool changes,
non-temperature G-code effects and physical setpoint attainment require
independent evidence. Older jobs lack a pre-slice snapshot.
