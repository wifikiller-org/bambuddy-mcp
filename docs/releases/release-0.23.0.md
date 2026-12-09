# 0.23.0 - Read-only camera images and quality metrics

## Changes

The catalog contains **138 tools**, including four new camera tools:
`list_cameras`, `get_camera_status`, `get_camera_snapshot` and
`analyze_camera_image`. Native BamBuddy camera discovery/snapshots use the
shared API key and, where required, ephemeral camera-view authorization.
A fail-closed settings read prevents native snapshot calls with active or
unverifiable light automation. MCP never changes lights or camera settings.

Snapshots return native MCP JPEG/PNG Image Content, SHA-256, actual delivered
dimensions, receipt time and bounded first-frame request latency. Analysis
uses the exact delivered bytes, including output scaling/JPEG artifacts,
with optional ROI and histogram, luminance/RGB statistics, percentile range,
normalized RMS contrast, clipping fractions, Laplacian variance and 3x3 grid.
Source exposure timestamp, stream FPS and codec remain unknown rather than
being inferred from a single frame.

Optional private `MCP_CAMERAS_FILE` registration provides RTSP/TCP fallback
when native capture is unavailable and supports standalone configured cameras.
FFmpeg runs once, without a shell or recordings, through a bounded local
relay that rejects redirects and foreign control origins. Sources are
operator-registered literal private LAN addresses, never tool-provided URLs.
Camera tools have fixed capture/time/payload/concurrency limits.
Capture stdout enforces its ceiling during subprocess copying. RTSP fallback
refuses active/unknown viewers unless `shared_access_verified: true` records
operator verification of the exact shared endpoint; standalone capture always
requires that evidence. An inactive native viewer check is point-in-time only.
Standalone IDs remain usable during native discovery outages/denials, which
list results report through `native_discovery_error`. A denied settings read
blocks native light-sensitive capture but not a separately camera-authorized
fallback. Status measures capture/decode without delivery encoding, and the
relay accepts equivalent implicit/explicit RTSP default ports.
Stale fallback associations no longer hide unrelated cameras. Unverified
sources reject overlapping captures per source in this MCP process, with
exclusion released on every outcome. Failed status captures leave frame
receipt time null. Relay origin checks compare parsed literal IPs, accepting
equivalent expanded/compressed IPv6 while retaining destination/port isolation.

The non-root runtime image changes from distroless to Debian slim with
FFmpeg and CA certificates. Existing endpoint, API key, token, tunnel and
persistent slice journal remain unchanged. No mandatory input migration;
native snapshots require `printers:read`, `camera:view` and applicable
`settings:read` evidence that `camera_light_mode` is off. Do not change
production settings or deploy without authorization. RTSP fallback registration
requires a separately mounted private configuration file and container LAN
reachability; `.local` names are intentionally unsupported.

This release also includes previously unreleased read-only printer storage
inspection and blocked cleanup dry-runs. Storage cleanup execution remains
unsupported; no direct FTPS access or storage writes are added.

See [camera configuration, formulas and acceptance](../cameras.md) and
[storage limitations](../printer-storage.md). No print control, filament
actions, calibration, camera-setting changes or automated intervention.

## Acceptance

### Local evidence

Focused Go/MCP tests exercise native Image Content, exact-frame metrics,
synthetic black/white/gradient/contrast/RGB images, ROI/histogram/scaling,
invalid inputs, payload ceilings, light/permission guards, cancellation,
concurrency and credential redaction. Real local FFmpeg tests exercise a
mock RTSP H264 source, one-frame capture through the pinned relay and
limited-range BT.709 reference conversion. No production camera is used.
Review regressions also cover bounded subprocess stdout, active/unknown
viewer refusal and verified shared endpoints, standalone access during
403/503 native discovery failures, settings-read versus camera-view denial,
status for a valid JPEG whose PNG exceeds 4 MiB, and default-port SDP controls.
Additional regressions cover disabled/removed/invisible fallback printers,
overlapping aliases of an unshared source and cancellation cleanup, absent
receipt timestamps for offline/denied/busy captures, and IPv6 SDP equivalence.

Ran locally: `go test ./...`, `go test -race ./...`, `go vet ./...`,
the Go server build, dependency checksum/unchanged-lock checks and
`git diff --check`. A Linux/amd64 production image built successfully;
all camera-package tests passed inside that non-root image with a read-only
filesystem and external networking disabled, including actual Debian FFmpeg
RTSP and reference-pattern tests. FFmpeg-dependent tests explicitly skip when
it is unavailable elsewhere; they were not skipped in these local checks.

### Pending production and cross-repository acceptance

1. Actual ChatGPT image rendering through the existing authenticated tunnel.
2. Current external-camera identity/freshness and independent same-returned-
   frame metric comparison, with actual station endpoint and range metadata.
3. Uninterrupted existing streams plus continued BamBuddy/Home Assistant
   functionality during bounded capture.
4. Station-side source resolution/FPS/codec/latency and known-pattern
   JPEG-full-range to BT.709-limited-range checks.
5. EMEET C960 and Camera Module 3 Wide hardware checks, when available.

These are **not verified** by local fixtures. No production deployment or
station-repository changes were performed. Coordinate
[bambuddy-mcp#52](https://github.com/wifikiller-org/bambuddy-mcp/issues/52)
with
[wifikiller-org/3d-print-station#2](https://github.com/wifikiller-org/3d-print-station/issues/2).
