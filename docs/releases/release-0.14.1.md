# BamBuddy MCP 0.14.1 production acceptance

## Release summary

Local filament patches use directly readable stored profile JSON instead of
the process-only value resolver, preserve unchanged settings and verify stored
readback. Local process discovery includes direct numeric local records.
Slicing can record an explicitly desired build-plate type and compare selected
profile temperatures with G-code evidence without inferring the physically
installed plate.

BamBuddy 1.3.2 still denies local-preset writes to API keys because
`settings:update` is not grantable to them. See
[filament management](../filament-management.md) for the permission boundary.

## Acceptance procedure

Run after deployment and a connector tool refresh. This procedure changes no
profile in the development environment. Productive profile writes must be
performed only in a separate, explicit MCP function test, one by one.

No step starts, stops, pauses, resumes, cancels or queues a print, changes
filament on a printer, or calibrates it.

## Deployment

1. Confirm `get_server_info` reports version `0.14.1` and 111 tools.
2. Run `patch_local_filament_profile` for local ID 3 with
   `{"id":3,"changes":{"overhang_fan_speed":60},"dry_run":true}`.
   Require one stored-setting read, no write, the `overhang_fan_speed`
   before/after array evidence, and `settings_source=stored_local_preset`.
3. Confirm the dry run does not call `preset-values?slot=filament`; the
   historical HTTP-400 response is not a valid dependency for this tool.

## Existing PETG filament profiles

After each non-dry-run write, perform fresh independent readback and stop if
the result is unclear. Do not create replacement profiles and do not repeat a
failed or uncertain write automatically.

Update IDs 3, 4, 5, 6 and 7 one at a time with only:

```json
{"changes":{"overhang_fan_speed":60}}
```

Verify unchanged IDs, names, temperatures, regular cooling, flow ratio,
volumetric speed, pressure advance, identity metadata and spool references.
Treat 60 % as validated for SUNLU PETG with the 0.4 mm nozzle and as a
starting value requiring validation for other PETG products and 0.2 mm.

## Local process profiles

Discover bases by exact name and current catalog compatibility:

| Local name | Standard base ID |
| --- | --- |
| `0.20mm Standard PETG @BBL A1 0.4` | `0.20mm Standard @BBL A1` |
| `0.16mm High Quality PETG @BBL A1 0.4` | `0.16mm High Quality @BBL A1` |
| `0.12mm Fine PETG @BBL A1 0.2` | `0.12mm Draft @BBL A1 0.2 nozzle` |

The A1 0.2 catalog has no exact `0.12mm Fine` profile; the 0.12 mm exact
nozzle-compatible base is `0.12mm Draft`. Preview with only
`sparse_infill_pattern=gyroid`. Confirm all other settings are unchanged.

Expected current limitation: BamBuddy 1.3.2 maps `settings:update` to no
API-key scope. A non-dry-run create, update or delete therefore returns 403.
The MCP server reports it and does not pretend success. Supporting one-key
writes requires an upstream narrow local-preset capability; widening
`settings:update` or bypassing authorization is not acceptable.

## Slice plate validation

For a regular resolved slice, supply the selected local filament references
and explicit `bed_type`. The server reports a warning if this differs from the
embedded project. It records the selected profile's regular/initial bed
temperature and checks the completed G-code's bed type and M140/M190
setpoints. It never infers the physically installed plate. For historical
comparison, use embedded-settings mode without a `resolution` to retain the
archive's original parameters intentionally.
