# Historical settings reconstruction

`preview_reconstruct_3mf_project` / `reconstruct_3mf_project` build a new
editable Bambu Studio project from two explicit sources:

- `geometry_source`: editable 3MF. Authoritative for meshes, components,
  instances, transforms, mirroring, paint, modifiers, negative volumes,
  positional sidecars and plate positions (reuses the merge pipeline).
- `settings_source`: historical G-code 3MF or archive. Its
  `Metadata/project_settings.config` supplies the stored values. No build
  structure is required. `wipe_tower_x/y` come from the geometry. Only the
  explicitly supported G-code override below can replace a stored value.

Arguments: `geometry_source` (`source_type`, `source_id`, optional `selection`),
`settings_source`, `filament_mapping`, `object_mapping`,
`accept_untransferred_object_overrides`, `target_plates`, `filename`,
`folder_id`, optional `project_id` / `link_archive_ids`. The write tool adds
`expected_source_sha256` (`[geometry, settings]`) and `expected_result_sha256`.

## Evidence classification

`settings_evidence.classification` is `stored_settings_only`,
`stored_settings_confirmed_by_gcode`, `stored_settings_partly_confirmed_by_gcode`
or `stored_settings_deviate_from_gcode`. Deviations remain visible even when
applied; unapplied discrepancies are candidates for review, not proof of
manual changes. Settings that neither source records are not reconstructable.

`settings_evidence.historical_metadata` independently audits the package
without requiring a standard 3MF build:

- `Metadata/model_settings.config` supplies recorded plate metadata and, when
  present, explicit object/part overrides.
- `Metadata/slice_info.config` supplies the source identify ID and object name.
- `Metadata/plate_<n>.json` supplies the plate-local runtime object ID and
  bounding-box record.
- Embedded G-code `; OBJECT_ID: ...` markers must repeat the identify ID on the
  same plate.

Every source and object receives a `verified`, `derived`, `ambiguous` or
`not_reconstructable` classification. A geometry mapping may be derived
automatically only when the historical identify ID agrees in `slice_info` and
G-code, exactly one plate JSON object has the same name, and exactly one
selected geometry object has that name. The model settings and slice-info
readers reject duplicate XML attributes and ignore namespace extensions
instead of letting them replace Bambu metadata. Slice-info with invalid
identify IDs or invalid indices on plates with object labels is unavailable
for mapping; no partial labels are used.
The matching plate JSON runtime ID must also be unique on its plate.
Duplicate JSON properties make the plate
JSON source ambiguous and unusable for automatic mapping. Identify IDs and
plate-local runtime IDs remain separate namespaces; neither is invented or
rewritten.
Missing model objects no longer make this read-only evidence unavailable.
Object-level overrides are still unreconstructable when the historical
`model_settings.config` has no object records.

Stored settings and G-code CONFIG_BLOCK values are normalized only for
documented serializations: a single-element array versus its scalar, a JSON
array versus an equivalent delimiter-separated list, and escaped newlines in
keys ending in `_gcode`. Template escapes are decoded once: a literal
backslash followed by `n` is not a newline, and delimiters in raw commands
do not make them lists. `serialization_normalizations` records the key
and rule. Boolean or process values such as `enable_prime_tower` and
`independent_support_layer_height` are not normalized beyond their established
typed comparison.

`independent_support_layer_height` is an allowlisted scalar boolean. If the
stored value differs and every embedded plate G-code has exactly one complete
CONFIG_BLOCK with one unambiguous, matching boolean assignment, the recorded
G-code value takes precedence. The preview reports the override in
`applied_gcode_settings` alongside the original discrepancy. An observed
conflict blocks reconstruction if the evidence is incomplete or inconsistent,
including when additional compressed or noncanonical G-code members cannot be
checked. This does not convert arbitrary G-code fields to project settings:
`different_settings_to_system` is preserved as stored override metadata,
an equivalent `filament_dev_value_count` list is serialization evidence,
and blank `filament_diameter_map` G-code entries do not prove an explicit
diameter or justify replacing the stored map.

## Blockers

- Reconstruction's lower-Z check accepts a partly submerged printable part
  without lifting or clipping the model. A printable part entirely at or below
  the plate does not pass, even if a modifier extends above it. Identified
  support blockers, enforcers, negative volumes and parameter modifiers may
  extend below the plate without counting as printable geometry. The preview
  reports `printable_parts_z` and whether a nonprinting part extends below
  the plate. Unknown part types and nonprintable build items retain the
  original strict bounds check. Upper-Z, XY, exclusion and overlap checks
  still use the full geometry and are unchanged, as are ordinary merge checks.
  These are mesh bounding-box checks, not proof of sliceability.
- Filament tables differ and no unique identical full profile match exists:
  pass `filament_mapping` (one historical position per geometry position,
  0 = unused; unused only). A used, unmapped filament blocks.
- Historical object-level overrides are **never** transferred. Unmapped objects
  with overrides, or mapped objects whose overrides differ, block unless
  `accept_untransferred_object_overrides` is set (reported as a warning).
  Explicit mappings remain authoritative. Safe automatic mapping uses the
  corroborating evidence above; a name or numeric ID alone is never sufficient,
  and ambiguous or unknown pairs block.
  When historical object records are unavailable, scoped `support_filament`
  and `support_interface_filament` are print overrides: their remapped values
  must match the historical globals to pass without acknowledgement. This does
  not apply to the model's `extruder` assignment.
- Duplicate historical plate or instance metadata is reported, not flattened
  into a last-wins value. It blocks reconstruction unless acknowledged.
  Malformed `model_settings.config` XML cannot be bypassed by acknowledgement.
- Model object and part entries are classified as metadata, geometry,
  filament assignments, slicer overrides or unknown. `name`, source provenance
  and transform metadata are preserved but do not cause override conflicts.
  Unknown entries are reported rather than silently treated as overrides.
- Missing required settings keys, corrupt archives, stale hashes, filename
  collisions.

Printer, nozzle, layer height and printable-area differences are warnings.

## G-code comparison

`compare_sliced_gcode` classifies `byte_identical`, `semantically_equivalent`
(only documented normalisation differs: free-text comments, version, time),
`deviating`, or `not_fully_verifiable` (equal statistics but differing
commands, or unparseable). Estimated time and filament are informational.

## Limits

Extending merge compatibility to object/plate-level process overrides is not
implemented: such conflicts stay merge blockers. Re-slicing equivalence against
real historical prints was not validated here.

## Review hardening

- G-code comparison is `semantically_equivalent` only when every compared setting is present on both sides; absent or candidate-only settings yield `not_fully_verifiable`.
- A setting counts as confirmed by G-code only if every embedded plate records it with the stored value.
- Object/part overrides are inventoried beyond the editing allowlist, geometry-only overrides on mapped objects block, and geometry filament references are compared after remapping.
- Plate-scoped settings of selected geometry plates (e.g. `bed_type`) that differ from the historical config block unless `accept_untransferred_object_overrides` is set.
- `inspect_model_settings` and `inspect_3mf` expose the historical metadata
  evidence for sliced exports with plate-only `model_settings.config`; they do
  not manufacture model geometry or object records.
- Historical settings that are `null` are rejected as missing.
- Historical plate overrides and height-range settings are reported and block unless `accept_untransferred_object_overrides` is set; they are never transferred.
- Unmapped selected geometry objects whose overrides shadow historical global values block unless acknowledged.
- G-code comparison additionally requires both layer parsers to succeed for `semantically_equivalent`.
- Merge filament remapping no longer rejects an unmapped default filament when every part of an object declares its own extruder.
