# Changelog

## 0.14.0

- Add read-only archive tools: `list_archives`, `get_archive`, `get_archive_print_runs`, `get_archive_image` and `inspect_archive_3mf`. Separate planned slicer values from recorded run values, mark missing data as unavailable and link library files only by identical SHA-256.
- Add `preview_editable_project` and `create_editable_project`: rebuild a re-sliceable 3MF from a sliced library file, a G-code 3MF, a print archive or an editable project on the server. Only G-code, its checksums, the slice report and their references are removed; everything else is copied byte for byte and verified.
- Select exact objects/instances or plates for a reprint, optionally on one plate or centred, keeping parts, modifiers, overrides and painting.
- Add project-specific `filament_changes` per filament position and extend process and object/part allowlists (infill patterns, wall overlap, support base spacing, bridge and overhang speeds).
- Validate slice results against recorded object labels and, in embedded-settings mode, against the G-code configuration block.
- Add process profile listing, reading, comparison, compatibility checks and guarded local profile writes.

## 0.13.0

- Add exact standard filament lookup, cloning, targeted patching, deletion with an inventory reference scan, and bulk spool assignment with per-write verification.
- Resolve effective material settings through the running Slicer when BamBuddy exposes filament preset values. Report unsupported and unresolved profiles before sending a dependent write.
- Preserve existing target K assignments when saving product filament defaults. Skip copying K assignments from the source spool.

## 0.12.1

- Preserve the native default of one required BOM unit when the import omits the quantity. Explicit zero remains valid.
- Require explicit parent mapping for linked-folder imports, validate ZIP manifest files before writing, and report created file and folder IDs if import readback fails.
- Reject case-insensitive folder collisions and require managed writable parents for child folders.

## 0.12.0

- Added 35 native BamBuddy project tools for metadata, covers, library files and folders, existing print history, progress, BOM, templates, timeline, import and export.
- Added project API read probes to `get_server_info` and retained the dynamically enumerated tool inventory.
- Added typed partial updates, independent mutation readback, guarded attachment transfer and authenticated binary exports using the existing credentials.
- Added the [API coverage matrix](docs/native-project-api.md) and [release acceptance procedure](docs/release-0.12.0.md).

Previous changes are recorded in the [README release notes](README.md).
