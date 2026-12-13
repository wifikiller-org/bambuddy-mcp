# Historical settings reconstruction

`preview_reconstruct_3mf_project` / `reconstruct_3mf_project` build a new
editable Bambu Studio project from two explicit sources:

- `geometry_source`: editable 3MF. Authoritative for meshes, components,
  instances, transforms, mirroring, paint, modifiers, negative volumes,
  positional sidecars and plate positions (reuses the merge pipeline).
- `settings_source`: historical G-code 3MF or archive. Its
  `Metadata/project_settings.config` is copied **verbatim**. No build structure
  is required. Only `wipe_tower_x/y` come from the geometry (warning issued).

Arguments: `geometry_source` (`source_type`, `source_id`, optional `selection`),
`settings_source`, `filament_mapping`, `object_mapping`,
`accept_untransferred_object_overrides`, `target_plates`, `filename`,
`folder_id`, optional `project_id` / `link_archive_ids`. The write tool adds
`expected_source_sha256` (`[geometry, settings]`) and `expected_result_sha256`.

## Evidence classification

`settings_evidence.classification` is `stored_settings_only`,
`stored_settings_confirmed_by_gcode`, `stored_settings_partly_confirmed_by_gcode`
or `stored_settings_deviate_from_gcode`. Keys differing from the embedded
G-code CONFIG_BLOCK are listed as possible manual changes. Settings that
neither source records are not reconstructable and are never claimed.

## Blockers

- Filament tables differ and no unique identical full profile match exists:
  pass `filament_mapping` (one historical position per geometry position,
  0 = unused; unused only). A used, unmapped filament blocks.
- Historical object-level overrides are **never** transferred. Unmapped objects
  with overrides, or mapped objects whose overrides differ, block unless
  `accept_untransferred_object_overrides` is set (reported as a warning).
  Mappings are explicit; names and numeric IDs are never matched implicitly,
  ambiguous or unknown pairs block.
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
- Historical settings that are `null` are rejected as missing.
- Historical plate overrides and height-range settings are reported and block unless `accept_untransferred_object_overrides` is set; they are never transferred.
- Unmapped selected geometry objects whose overrides shadow historical global values block unless acknowledged.
- G-code comparison additionally requires both layer parsers to succeed for `semantically_equivalent`.
- Merge filament remapping no longer rejects an unmapped default filament when every part of an object declares its own extruder.
