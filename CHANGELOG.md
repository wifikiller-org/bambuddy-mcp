# Changelog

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
