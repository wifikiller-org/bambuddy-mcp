# Experimental local 3MF retargeting

`internal/analysis.RetargetProject` produces an unsliced archive copy and a
diff of the settings actually read back from that copy. It is not connected to
the MCP slicing path. Preservation slicing remains blocked.

The current subset requires a single plate, a rectangular machine bed, an
explicitly compatible target filament profile per existing filament position,
one nozzle, and a Textured PEI Plate. Filament variants and nonempty
filament/machine override groups are rejected. The source process profile name
must match the embedded `print_settings_id`. Scoped settings and all ZIP
members except `Metadata/project_settings.config` are retained byte-for-byte.
The source remains unchanged. Layout is checked using bounding boxes, not
toolpaths; supports, brim, collisions and slicer compatibility remain unknown.
Package members are checked for corruption and unchanged content; this is not
a complete verification of every package relationship.

## Ownership

The caller supplies a version-matched `RetargetOwnership` JSON object with
`slicer_version`, `provenance`, and `keys`, mapping configuration keys to
`machine` or `filament`. Only changed target-profile keys with an exact owner
are accepted. Keys in the resolved source process profile, its recorded
process overrides, or the existing process-edit rules cannot be changed by
either profile. Conflicting profile ownership and changed scoped overrides
are rejected. Unknown original settings are retained. The explicitly requested
bed, colors and profile identities are handled separately.

**Important:** the repository does not yet include a verified, complete
version-matched ownership schema. The caller must derive and review it against
the matching slicer configuration definitions. The implementation records
the supplied provenance but cannot authenticate or prove that schema or
profile bundle matches a running slicer. A wrongly classified key not present
in the source process profile or recorded overrides could still overwrite a
process setting. The synthetic regression fixture does not establish that
real Bambu Studio profiles are fully supported.

## Developer command

The local command uses the existing profile bundle provider described in
`deployment.md`, and accepts one target filament. Construct an ownership JSON
file from the matching slicer configuration definitions; for example its
shape is:

```json
{
  "slicer_version": "02.08.02.61",
  "provenance": "source and revision of the reviewed ownership schema",
  "keys": {
    "printer_model": "machine",
    "printable_area": "machine",
    "filament_vendor": "filament"
  }
}
```

This example is deliberately incomplete and will fail closed for additional
changed keys. With a complete reviewed schema, preview using:

```sh
go run ./cmd/retarget-project \
  -source /path/source.3mf -bundle /path/profiles \
  -bundle-sha256 "$BUNDLE_SHA256" -version "$SLICER_VERSION" \
  -provenance "$PROFILE_PROVENANCE" -ownership /path/ownership.json \
  -machine 'Bambu Lab A1 0.4 nozzle' \
  -process '0.20mm Standard @BBL A1M' \
  -filament 'SUNLU PETG @BBL A1' -color '#FF0000' \
  -bed 'Textured PEI Plate'
```

The JSON output contains source/output hashes, the actual diff, profile and
ownership provenance, geometry checks and warnings. Review it, then repeat
the command with `-source-sha256 <previewed-hash> -output /path/new.3mf`.
The output must not already exist. The command rechecks the source hash,
creates the destination exclusively and verifies the output digest by
readback. If writing or readback fails, inspect the destination before any
retry. It does not upload, slice or control a printer.
