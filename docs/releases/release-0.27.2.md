# Release 0.27.2

This patch completes the read-only evidence path for reconstruction from
historical Bambu Studio G-code 3MF files that no longer contain a standard
model build.

## User-visible changes

- Object and part metadata is classified as metadata, geometry, filament
  assignment, print override or unknown. Names and transform/provenance data
  are preserved without becoming slicer-override conflicts.
- Historical `model_settings.config` plate data remains inspectable when it
  contains no `<object>` nodes.
- Historical identities are joined across `slice_info.config`, G-code
  `OBJECT_ID` markers and `plate_<n>.json`. A unique, corroborated mapping can
  be derived; names or IDs alone are never mapped implicitly. Repeated
  plate-local runtime IDs are ambiguous, and duplicate historical plate
  settings require explicit acknowledgement instead of taking the last value.
- XML evidence rejects duplicate attributes and does not let namespaced
  extensions overwrite Bambu fields. Malformed model settings block
  reconstruction rather than falling back to permissive parsing.
- Conservative list and G-code-template serialization equivalence is reported.
  A literal backslash followed by `n` stays distinct from a newline.
  Real process/boolean deviations, including
  `independent_support_layer_height` and `enable_prime_tower`, remain visible
  deviations.
- Object and part support-filament selections are checked after remapping;
  without historical object records, they must match the historical globals
  to pass without acknowledgement.
- Unnamed vendor metadata nodes are preserved by merge without relaxing the
  duplicate-key checks for referenced metadata.

## Safety and compatibility

The MCP catalog remains at 144 tools. Historical object overrides that cannot
be recovered stay blockers unless the existing explicit acknowledgement is
provided. Geometry and settings source SHA-256 preconditions, no-overwrite
behavior and independent readback are unchanged. No print, queue, filament-load
or calibration action is exposed.

## Acceptance checks

Executed for this change:

- `go test -race ./...`
- `go vet ./...`
- `go mod tidy` with no module diff and Go formatting checks
- `govulncheck` with no vulnerabilities
- Docker image build
- A temporary server running this revision completed four read-only
  reconstruction previews against production data from BamBuddy 1.4.0.
  The previews did not modify any files or BamBuddy records.

| Case | Preview result | Reason |
| --- | --- | --- |
| Name metadata only | `ready` | The name was correctly classified as metadata, not a print override. |
| Ambiguous part identities | Blocked | Two parts shared a filename and could not be matched uniquely. Historical overrides were also missing for a mapped object. |
| Paired components | Blocked | Historical support overrides were unavailable for both components. |
| Missing support settings | Blocked | The historical per-object support overrides could not be recovered. |

Still required after deployment:

- Repeat the four cases through the deployed MCP tunnel. Compare the
  outcomes with the table and record the deployed version and image digest.
- Re-slice the reconstructed project only after all relevant object overrides
  are independently verified; the preview is not proof of identical toolpaths.
