# Repository instructions

## Mandatory MCP scope boundary

**Start, Stop und Pause bleiben ausdrücklich außerhalb des MCP-Funktionsumfangs.**

Starting, stopping/cancelling/aborting, pausing, and resuming a print are explicitly outside the scope of this MCP server. Do not implement, expose, or invoke MCP tools, API proxies, MQTT commands, queue actions, or indirect mechanisms that perform these operations. This applies to new features, refactoring, tests, and examples. Preparing, slicing, validating, monitoring, and configuring print workflows is permitted provided these actions do not trigger or control an actual print. Keep this boundary in all future changes.
