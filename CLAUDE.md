# Repository instructions

## Mandatory MCP scope boundary

**Start, Stop und Pause bleiben ausdrücklich außerhalb des MCP-Funktionsumfangs.**

Starting, stopping/cancelling/aborting, pausing, and resuming a print are explicitly outside the scope of this MCP server. Do not implement, expose, or invoke MCP tools, API proxies, MQTT commands, queue actions, or indirect mechanisms that perform these operations. This applies to new features, refactoring, tests, and examples. Preparing, slicing, validating, monitoring, and configuring print workflows is permitted provided these actions do not trigger or control an actual print. Keep this boundary in all future changes.

## Profile and AMS changes

Use one BamBuddy API key and respect the permission gates. Verify supported
writes by fresh readback and keep independent associations intact. Treat
local preset IDs, Slicer references, spool filament IDs, stored K assignments
and reported printer calibration as distinct evidence. Test with fixtures
and mock servers. Review the production MCP tool allowlist when adding tools.
