# BamBuddy MCP 0.12.1

## Changes

- Project imports validate ZIP manifests and require explicit folder placement
  when linked folders are present.
- An omitted BOM quantity keeps the native default of one; explicit zero
  remains valid.
- Failed import readback reports created file and folder IDs for recovery.
- Folder creation rejects case-insensitive collisions and requires managed,
  writable parents.

## Deployment and acceptance

Refresh the connector so both import tools advertise `folder_destinations`.
The tool count remains 94. Follow the [0.12.0 acceptance procedure](release-0.12.0.md)
with expected version `0.12.1`, and the
[mapping and recovery examples](../native-project-api.md#import-folder-placement).

These are required acceptance steps, not a record that production checks ran.
