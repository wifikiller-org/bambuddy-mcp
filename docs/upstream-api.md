# BamBuddy upstream API changes

## Preserving process settings while retargeting (BamBuddy 1.4.0)

### Tent Stake: isolated native-slice experiment

**Status: not yet sliced as an experiment.** Read-only inspection of library
file 354 (`Tent Stake.3mf`, folder 78, SHA-256
`c69d557bed425babbd8f829594878707817b046bad3c56efa8b6e1e82ab4a825`)
found four process keys in `different_settings_to_system`:
`enable_support=1`, `sparse_infill_density=25%`,
`support_critical_regions_only=1`, and `support_on_build_plate_only=1`.
The MCP's read-only preview accepted the equivalent typed values below; this
is not evidence that the slicer applies them or preserves other settings.
Spool 11 resolves read-only to standard `SUNLU PETG @BBL A1`, red `#FF0000`.

The existing sliced library file 356 is **not this experiment**: its origin is
unknown and it records gray Bambu PETG Basic, not the requested SUNLU filament.
Its recorded printer and plate are A1 0.4 mm and Textured PEI; its report says
7,120 seconds and 43.26 g. Comparing 354 and 356 shows 225 changed project
entries (168 added, three removed, 54 present in both); these include machine,
filament, metadata and representation differences, not 225 process changes.
For example `elefant_foot_compensation` changed from `0` to `0.075`,
`enable_prime_tower` from `1` to `0`, and `wall_filament`,
`solid_infill_filament`, and `sparse_infill_filament` from `1` to `0`.
Layer height, wall count, sparse infill, the recorded wall/infill speeds,
brim and support settings did not appear in the project-settings diff.
The model-settings comparison matched five object IDs and found added source
file/UUID metadata and plate `filament_volume_maps`, but no reported changed
object/part process overrides. This is recorded metadata, not proof of
effective per-object or per-plate slice behavior.

To reproduce the candidate without touching production, an administrator can:

1. Use an isolated BamBuddy and matching slicer/profile bundle with no printer
   connection. Its `bambuddy-mcp` must be a separate instance with a persistent
   slice journal. Confirm independently that it cannot write to the production
   BamBuddy library: different URLs alone do not prove isolation. Under the
   isolated managed test tree, create or reuse an exact-name project/version
   folder and record its ID. Recreate/resolve the SUNLU spool and preset in
   that environment; IDs are environment-specific. Confirm the A1 process
   preset in its catalog.

   From a host with authenticated access to both MCP servers, `curl`, `jq` and
   `sha256sum`, set `SOURCE_MCP_URL` and `TEST_MCP_URL` to their base URLs
   (without `/mcp` or a trailing slash), `SOURCE_MCP_TOKEN` and
   `TEST_MCP_TOKEN` to their existing bearer tokens, and `TEST_FOLDER_ID` to
   the verified isolated folder ID. Use trusted TLS or a trusted local network;
   never place tokens in URLs or paste them into a shared transcript. Run:

   ```bash
   (
     set -eu
     umask 077
     : "${SOURCE_MCP_URL:?}" "${TEST_MCP_URL:?}" "${SOURCE_MCP_TOKEN:?}" "${TEST_MCP_TOKEN:?}" "${TEST_FOLDER_ID:?}"
     test "$SOURCE_MCP_URL" != "$TEST_MCP_URL" || { echo "Endpoints must differ" >&2; exit 1; }
     case "$TEST_FOLDER_ID" in *[!0-9]*|0*|'') echo "Invalid test folder ID" >&2; exit 1;; esac
     test "$TEST_FOLDER_ID" -gt 0
     for token in "$SOURCE_MCP_TOKEN" "$TEST_MCP_TOKEN"; do
       case "$token" in *'"'*|*\\*|*$'\n'*|*$'\r'*) echo "Unsupported token characters" >&2; exit 1;; esac
     done
     tmp="$(mktemp -d)"
     trap 'rm -f "$tmp/source.conf" "$tmp/test.conf" "$tmp/source.3mf" "$tmp/readback.3mf" "$tmp/upload.json"; rmdir "$tmp"' EXIT
     printf 'header = "Authorization: Bearer %s"\n' "$SOURCE_MCP_TOKEN" > "$tmp/source.conf"
     printf 'header = "Authorization: Bearer %s"\n' "$TEST_MCP_TOKEN" > "$tmp/test.conf"
     sha='c69d557bed425babbd8f829594878707817b046bad3c56efa8b6e1e82ab4a825'
     curl -q --fail --silent --show-error --proto '=http,https' --config "$tmp/source.conf" --output "$tmp/source.3mf" "$SOURCE_MCP_URL/files/354"
     test "$(wc -c < "$tmp/source.3mf" | tr -d ' ')" = 2045376
     test "$(sha256sum "$tmp/source.3mf" | awk '{print $1}')" = "$sha"
     curl -q --fail --silent --show-error --proto '=http,https' --config "$tmp/test.conf" \
       --data-binary @"$tmp/source.3mf" --output "$tmp/upload.json" \
       "$TEST_MCP_URL/files?name=Tent%20Stake.3mf&folder_id=$TEST_FOLDER_ID&expected_sha256=$sha"
     id="$(jq -er --arg sha "$sha" --argjson folder "$TEST_FOLDER_ID" \
       'select(.verified == true and .sha256 == $sha and .filename == "Tent Stake.3mf" and .folder_id == $folder) | .file_id | select(type == "number" and . > 0 and floor == .)' "$tmp/upload.json")"
     curl -q --fail --silent --show-error --proto '=http,https' --config "$tmp/test.conf" --output "$tmp/readback.3mf" "$TEST_MCP_URL/files/$id"
     test "$(sha256sum "$tmp/readback.3mf" | awk '{print $1}')" = "$sha"
     printf 'Verified isolated source file ID: %s; folder ID: %s; SHA-256: %s\n' "$id" "$TEST_FOLDER_ID" "$sha"
   )
   ```

   Both endpoints use their existing authentication and the server's existing
   BamBuddy HTTP client. Upload preflights filename collisions and verifies
   the persisted filename, folder and bytes; the command verifies readback
   again. A successful command prints the isolated source ID, folder and hash;
   no binary passes through the MCP conversation. If an upload or readback
   fails, its outcome may be uncertain: inspect the isolated folder before
   deciding what to do, and never automatically repeat it. Temporary files
   are private and removed on exit.
2. With the isolated server's existing MCP `slice_model`, submit the following
   **once** after replacing the three placeholders with verified isolated IDs.
   This is preset mode, not `preserve_process_settings`; it does not establish
   full preservation and must not be used to bypass that production guard.

   ```json
   {
     "id": 0,
     "folder_id": 0,
     "plate": 1,
     "printer": {"source": "standard", "id": "Bambu Lab A1 0.4 nozzle"},
     "process": {"source": "standard", "id": "0.20mm Standard @BBL A1"},
     "resolution": {
       "printer_model": "A1",
       "nozzle_diameter": "0.4",
       "spools": [{"spool_id": 0, "preset": {"source": "standard", "id": "SUNLU PETG @BBL A1"}}]
     },
     "bed_type": "Textured PEI Plate",
     "process_overrides": {
       "enable_support": true,
       "sparse_infill_density": 25,
       "support_critical_regions_only": true,
       "support_on_build_plate_only": true
     },
     "output_filename": "Tent_Stake_Rot_PETG_0.4_Original.gcode.3mf"
   }
   ```

   The zeroes are placeholders, not production IDs. Use the source and folder
   IDs printed above and the isolated spool ID. Check the isolated destination
   for collisions first, and
   poll the returned exact job until the output's ID, name and folder are
   verified. Never repeat an uncertain submission automatically.
3. Retrieve the following read-only MCP results from the isolated server,
   substituting the verified isolated IDs. Save the JSON responses as the
   validation result to share with the investigator; do not include tokens.

   | Tool | Arguments |
   | --- | --- |
   | `inspect_3mf` | `{"id": RESULT_ID}` |
   | `validate_3mf` | `{"id": RESULT_ID}` |
   | `export_3mf` | `{"id": RESULT_ID}` |
   | `compare_settings` | `{"original": SOURCE_ID, "result": RESULT_ID}` |
   | `compare_model_settings` | `{"original": SOURCE_ID, "result": RESULT_ID}` |
   | `validate_slice_filament_profiles` | `{"id": RESULT_ID, "expected_names": ["SUNLU PETG @BBL A1"], "nozzle_diameter": "0.4"}` |
   | `get_slice_report` | `{"id": RESULT_ID}` |

   Also save the exact completed `get_slice_status` response with verified
   placement. Check result `printer_settings_id` is `Bambu Lab A1 0.4 nozzle`
   and `filament_colour` is `#FF0000`; the filament-profile validator alone
   does not verify those identities. Check `curr_bed_type` and the job's
   G-code and layout validation for the requested bed and instance placement,
   retaining any failures or unknowns. Compare all source process values,
   including defaults and scoped settings, not just the four keys above;
   examine output G-code/config and scope evidence. Distinguish machine/material
   changes, serialization and unknowns from unexpected process changes. Reject
   incomplete evidence. If a concrete mismatch occurs, investigate the
   smallest supported override and repeat only as a separately authorized
   experiment. Never infer effective scoped settings merely from unchanged XML.

The current MCP accepts at most 64 allowlisted process overrides, while native
BamBuddy can discard unsupported values; neither establishes complete
preservation. Bambu Studio 02.09.02.65 is installed locally and exposes
`--datadir`, `--load-settings`, `--load-filaments` and `--slice`, but the
authenticated library resource could not be materialized by this client and
that application is not the deployed OrcaSlicer sidecar. No local acceptance
slice or new production slice was performed.

If the isolated experiment succeeds, the minimum production change must be
determined from the observed diff and include verification before unblocking the
preservation guard. The experimental `cmd/retarget-project`, `retarget.go`,
profile-provider/bundle and ownership-generation machinery are candidates for
removal if the simple path proves sufficient; shared inspection and validation
must remain. Do not extend or remove them on the assumption that this experiment
has succeeded.

The native MCP `slice_library_file` calls
`POST /api/v1/library/files/{file_id}/slice`; poll the returned job through
`GET /api/v1/slice-jobs/{job_id}`. The
[1.4.0 request schema](https://github.com/maziggy/bambuddy/blob/a3b38bce639bc0033e1ba58c105809531428d97c/backend/app/schemas/slicer.py#L220-L345)
accepts printer, process and ordered filament presets, `bed_type`, `plate`,
`design_overrides`, `process_overrides` and `use_embedded_settings`.
The [implementation](https://github.com/maziggy/bambuddy/blob/a3b38bce639bc0033e1ba58c105809531428d97c/backend/app/api/routes/library.py#L4673-L4898)
applies the bed to the resolved process profile and selected design overrides
only where the source identifies them as changed. `process_overrides` are
applied last and can supersede the requested `bed_type` through
`curr_bed_type`.

Embedded mode passes the model without the selected profiles to the slicer;
it does not retarget the printer, filament or bed. Preset mode passes the
selected profiles and may replace other embedded process values.
[Override normalization](https://github.com/maziggy/bambuddy/blob/a3b38bce639bc0033e1ba58c105809531428d97c/backend/app/services/process_overrides.py)
can discard unsupported values, and an unreadable process JSON leaves the
preset unchanged. On certain slicer server errors the
[fallback](https://github.com/maziggy/bambuddy/blob/a3b38bce639bc0033e1ba58c105809531428d97c/backend/app/api/routes/library.py#L5480-L5565)
can use embedded settings for a matching source and target model; it refuses
that fallback when models differ or cannot be established. Neither path
establishes complete effective plate, object and modifier preservation.

Read-only inspection of the connected 1.4.0 instance's file 354 confirmed
the A1 mini preset, 0.2 mm layers, two walls, 25% grid, auto brim (5 mm,
0.1 mm gap), tree support and Supertack plate. This is source metadata,
not evidence of a successful retargeted slice. No live slice or project write
was performed. Native retargeting with complete process preservation remains
unverified. This MCP server's `slice_model` with
`preserve_process_settings: true` therefore fails closed; it does not silently
substitute the preset path. The native `slice_library_file` has no such guard.

The [preset-values endpoint](https://github.com/maziggy/bambuddy/blob/a3b38bce639bc0033e1ba58c105809531428d97c/backend/app/api/routes/slicer_presets.py#L669-L700)
only resolves the process slot; printer and filament slots return HTTP 400.
The preset catalog identifies profiles but does not supply their flattened
effective values. The source project's embedded printable area describes the
source printer, not necessarily the requested target. Consequently, these
APIs cannot establish a complete target printer and filament configuration
or target-bed compatibility for a transformed embedded project.

Additional profile sources were investigated:

* BamBuddy's [standard preset resolver](https://github.com/maziggy/bambuddy/blob/a3b38bce639bc0033e1ba58c105809531428d97c/backend/app/services/preset_resolver.py#L280-L302)
  sends a name and inheritance stub to the sidecar, rather than returning a
  flattened printer or filament profile to the API client.
* The sidecar's [profile index](https://github.com/maziggy/orca-slicer-api/blob/a6357139e4d952186fd00983264db28d378d4e12/src/routes/slicing/profile-index.ts)
  uses vendor manifests and subpaths, with separate vendor and Orca filament
  library lookup scopes. Its [resolver](https://github.com/maziggy/orca-slicer-api/blob/a6357139e4d952186fd00983264db28d378d4e12/src/routes/slicing/profile-resolver.ts)
  merges parent and child values and loads machine companion templates, but
  silently drops missing parents. Its
  [slicing path](https://github.com/maziggy/orca-slicer-api/blob/a6357139e4d952186fd00983264db28d378d4e12/src/routes/slicing/slicing.service.ts)
  materializes profiles for the slicer's `--load-settings` and
  `--load-filaments` options. Direct unauthenticated sidecar access would not
  preserve the shared BamBuddy API-key boundary.
* Versioned [Bambu Studio profiles and configuration definitions](https://github.com/bambulab/BambuStudio/tree/5b343460213bc727baa66b34008751083d38da7b/resources/profiles)
  are an alternative input, but choosing a repository tag does not establish
  that it matches the deployed sidecar's slicer and installed profile bundle.
  The slicer CLI can consume profiles; that alone does not provide an
  authenticated export of the exact running bundle or prove scoped settings
  preservation.

An optional local provider indexes a supplied bundle's vendor manifest,
flat vendor profiles, filament library and companion templates. It resolves
scoped inheritance and rejects missing parents, cycles, category/version
mismatches and ambiguous companion values while retaining unknown keys.
Its digest checks local contents against an administrator-configured value;
the version and running-sidecar identity remain administrator assertions.
It does not establish compatibility, transform a project or enable
preservation slicing. Run its tests with
`go test ./internal/analysis -run 'Test(LocalProfileProvider|ResolveProfileBundle)' -count=1`.

An authenticated native bundle-identity/export API could independently
establish which bundle a running sidecar uses, but is not required for the
administrator-attested local-bundle approach. Both approaches still need
authoritative configuration ownership, temporary-project construction and
end-to-end verification; profile export alone is not sufficient.

Still required before supporting this workflow: a complete preflight diff,
verified per-scope effective settings and geometry, a way to rule out
unintended fallback, and post-slice 3MF/G-code, usage, duration and
destination readback. A live test must use an authorized instance and the
managed test-folder layout.

## Native suppliers and purchase cost (BamBuddy 1.3.2)

| Route | Native behavior and MCP use |
|---|---|
| `GET /api/v1/inventory/suppliers` | Master list with reference counts spanning both inventories, without an archive filter. No separate master detail GET; MCP matches an exact ID in this list. |
| `POST /api/v1/inventory/suppliers` | Create master. Native case-normalized name uniqueness also protects against concurrent duplicates. |
| `PATCH /api/v1/inventory/suppliers/{supplier_id}` | Update explicitly supplied master fields. |
| `DELETE /api/v1/inventory/suppliers/{supplier_id}` | Upstream checks references; MCP sends DELETE only when list readback shows zero references, including archived spools. |
| `GET /api/v1/inventory/spools/{spool_id}` | Read nested `suppliers` and protected spool fields. No separate supplier-link GET. |
| `PUT /api/v1/inventory/spools/{spool_id}/suppliers` | Replaces the entire link set and may regenerate link IDs. MCP rechecks the previous set and verifies all retained fields by supplier ID. |
| `PATCH /api/v1/inventory/spools/{spool_id}` | Update only `cost_per_kg`; never send weight or note fields. |
| `GET /api/v1/inventory/spools/{spool_id}/filament-presets` | Independently verify stored per-printer overrides remain unchanged. |

Reads require Read Status and writes require Manage Inventory on the same
key. See the FastAPI [route declarations](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/inventory.py#L837),
[supplier OpenAPI models](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/schemas/supplier.py),
and [spool OpenAPI models](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/schemas/spool.py#L181).
`quoted_price_per_kg` is independent of `cost_per_kg`, the spool's cost
basis. These writes do not edit usage events or their recorded costs.
BamBuddy groups usage by the current purchase-source link, so changing a
source can change which supplier historical events are grouped under.

## Manual native-inventory weighing (BamBuddy 1.3.2)

| Route | Permission and use |
|---|---|
| `GET /api/v1/inventory/spools/{id}` | Inventory read; exact ID, archive state, label, tare, weight, lock, baseline and spool metadata including stored K associations. |
| `GET /api/v1/inventory/spools/{id}/filament-presets` | Inventory read; independent per-printer filament overrides, checked before and after the write. |
| `PATCH /api/v1/inventory/spools/{id}` | Manage Inventory; native manual edit with `weight_used` and optional `core_weight`. |

The [inventory route](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/inventory.py#L1740)
and [OpenAPI request/response models](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/schemas/spool.py#L181)
define the contract. The PATCH does not reject a previously locked spool;
providing `weight_used` sets `weight_locked` to `true` in the same update.
The lock protects manual values from automatic AMS weight synchronization.
`weight_used` is nominal fill minus remaining; the UI floors historic
remaining values at zero. Legacy negative `weight_used` values can be read
and corrected, but are never sent in a new measurement. The manual
correction can change the displayed
consumed amount (`weight_used - weight_used_baseline`, floored at zero),
but does not reset `weight_used_baseline` or write per-print usage events.

The separate [SpoolBuddy scale route](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/spoolbuddy.py#L1219)
records gross `last_scale_weight` and its `last_weighed_at` timestamp. It
uses the saved tare, clamps calculated weights and can target Spoolman
instead of the native spool with the same ID. It is not used for manual
MCP inventory corrections; any prior scale metadata is preserved.

## Conditional AMS inventory assignment

BamBuddy 1.3.2's assignment POST replaces a slot and publishes or defers
configuration. The slot-configuration route requires Control Printer.
The separate safe endpoint would accept printer, unit, tray and spool IDs,
and an expected association ID/revision, or an explicit empty expectation.
It would derive printer scope from the same key, check an inventory-only
permission, and compare and update within the existing per-printer lock and
database transaction. A mismatch returns HTTP 409 with a safe current revision.
An unassignment similarly requires the current association ID. The inventory
operation must suppress MQTT publishes and the deferred replay for that row.
Physical identity and connected, fresh idle state would be checked independently.
If a separate narrow slot-configuration route is added, it should whitelist
only material/color and existing K references, require fresh locked idle state,
reject changes to other slots, and return device acknowledgement and telemetry
evidence independently of any database commit.

References are the [inventory route](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/inventory.py)
and [printer route](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/printers.py).

## Original filament profile import

The 1.3.2 JSON create and multipart import routes require `settings:update`,
which the API-key allowlist excludes. The existing importer can resolve base
settings during upload. A narrow `local_filament_presets:import` API-key grant
should cover only a filament import route, never general settings writes.
A dry run should identify exact names, hashes, target printer constraints
and dependencies. Writing should require an explicit expected absence or
revision for every name and an atomic batch transaction. Return original
and resolved settings separately, with stable IDs and a readback endpoint;
existing profiles should require a separate explicit replacement capability.
The ordinary read scope can verify the original and resolved JSON after commit.
A single-key workflow can then reuse existing verified inventory assignment and
product default tools independently.

References are the [local preset routes](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/local_presets.py)
and [API-key allowlist](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/core/auth.py).

## Local process profile writes

BamBuddy 1.3.2 uses the same `Permission.SETTINGS_UPDATE` dependency for
create, update and delete of all local preset types, including `process`.
`SETTINGS_UPDATE` is deliberately absent from the API-key permission map, and
the key authorization layer returns HTTP 403 even when the key owner is an
administrator. Process reads remain available through `GET /local-presets/`,
`GET /local-presets/{id}` and the unified Slicer catalog.

The same gates are present in the [1.3.3 beta daily from 2026-12-05](https://github.com/maziggy/bambuddy/blob/v1.3.3b1-daily.20261205/backend/app/api/routes/local_presets.py)
and its [API-key denial list](https://github.com/maziggy/bambuddy/blob/v1.3.3b1-daily.20261205/backend/app/core/auth.py#L254).
There is no alternate scoped preset-write route in the reviewed releases.
The [official user login](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/auth.py#L469)
returns a time-limited user bearer JWT; authorization checks the active user,
permission, session freshness and revocation. The credential is a request
header rather than a browser cookie. Login's 2FA challenge cookie is a
different flow and is not automated. `/auth/tokens` issues camera/camwall
credentials, not general-purpose preset-write tokens. MCP uses the supported
user login only when [explicitly configured](deployment.md#optional-local-preset-write-authentication).

For API-key-only writes, a narrow upstream fix is still needed: add an opt-in API-key scope dedicated to
local preset management, migrate and expose that scope, and replace the three
local-preset write gates with a scoped permission check that still accepts
authorized users. Leave the broad administrative `settings:update` routes
unchanged. The scope should be type-aware on creation and on the stored row
for update/delete. Keep import and bulk reclassification outside this grant,
and add tests for unscoped, deactivated, wrong-owner and authorized keys.

## Library slice precedence (1.3.2)

The [library API matrix](library-folders.md#versioned-api-contract) documents
the native rename/move operations, safe folder-deletion limitation and the
fallback for naming job results.

In [the library slice route](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/library.py#L4479),
the selected printer, process and ordered filament presets provide the
sidecar's settings inputs. For 3MFs in preset mode, BamBuddy overlays its
source support carry-over and any accepted `design_overrides`. MCP does not
send `design_overrides`. It sends `process_overrides`, when supplied, which
BamBuddy applies last to the global process JSON. MCP allowlists these keys;
machine G-code is not a process override. Object/part overrides are separate.
Embedded mode instead asks BamBuddy to retain project settings and is not a
printer retargeting mode. There is no equivalent explicit per-slot
temperature override in the spool-mode request; check material temperatures
from recorded output rather than changing a shared profile.

## Print failure diagnostics

`get_print_errors` is read-only. Supply `printer_id`, optionally `archive_id`
and an exact `run_id` within that archive. The returned run timestamps and
statuses are context, not proof that a notification or current fault caused a
run to fail. Runs without the requested printer ID are not returned; select an
exact run to check it. More than 100 matching runs requires an exact run ID.
Notification and run timestamps accept RFC3339 and BamBuddy's timezone-less
UTC format, including fractional seconds. Timezone-less values are returned
with an explicit `Z` suffix; invalid or missing run timestamps remain null.

| Backend evidence | Availability |
| --- | --- |
| BamBuddy 1.3.2 `GET /printers/{id}/status` | Current `hms_errors`, with short and canonical codes, severity and optional catalogue description; no fault timestamp. Eight-character canonical codes represent `print_error` faults. Offline or missing fields are unavailable, not empty. Requires printer read and printer scope. |
| BamBuddy 1.3.2 `GET /notifications/logs` | Indirect `printer_error` notifications, not a structured HMS history. Requires notification read and printer scope. |
| BamBuddy 1.3.2 `GET /archives/{id}/runs` | Run IDs, status and timestamps; no structured historical HMS code. Requires archive read and printer scope. |
| Other backend versions | Not verified; missing routes, fields, permission failures and malformed responses are reported as unavailable, denied, unverified or errors, not as empty history. |

Source: upstream [printer status and schema](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/schemas/printer.py),
[notification logs](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/notifications.py),
and [archive runs](https://github.com/maziggy/bambuddy/blob/v1.3.2/backend/app/api/routes/archives.py).
Check the installed backend version with `get_server_info`; no live backend was
used to verify these contracts.

Notification history depends on configured providers, may suppress unmapped
faults, may contain duplicates and may have been deleted. An empty page does
not mean no error occurred. `days` is 1–90 (default 7), `limit` 1–100
(default 25), and `offset` is a global upstream offset **before** filtering
by printer. Follow `next_offset` even when a filtered page is empty.
Notification messages, destinations and provider details are intentionally
omitted because they are user-configurable and may contain secrets. HMS
descriptions are conservatively filtered and can be null even when upstream
supplies text. Codes are retained even without a description. No conclusion
about transfer success follows from missing errors.

Historical raw HMS codes appearing only in backend logs are inaccessible
through these APIs. A configured read-only, narrowly filtered log source could
be considered upstream, but safe authentication, sensitive-data filtering,
rotation, time bounds and reliable run correlation require a separate design.
This server does not read local logs, execute shell commands or access Docker.
