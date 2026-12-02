# BamBuddy MCP 0.13.0

## Changes

- Add exact standard filament lookup, cloning, targeted patching and local
  preset deletion with an inventory reference scan.
- Preview bulk nozzle-specific spool assignments and verify each write.
- Resolve effective material settings through the running Slicer when
  supported, reporting unsupported or unresolved profiles before dependent writes.
- Product defaults copy filament associations while preserving the target's
  existing K profiles; source-spool K assignments are not copied.

## Deployment and acceptance

The release registers 99 tools. Refresh the connector and confirm the version
and catalog with `get_server_info`. BamBuddy 1.3.2 cannot serve effective
filament values or authorize API-key profile writes.

Follow the [filament API requirements and acceptance procedure](../filament-management.md).
Those production checks require a supporting upstream API and sidecar; this
note does not record them as run.
