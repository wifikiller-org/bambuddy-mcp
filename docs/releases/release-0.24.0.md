# 0.24.0 - Optional Base64 camera compatibility

## Changes

`get_camera_snapshot` and `analyze_camera_image` accept optional
`include_base64` (boolean, schema default false). Only true adds the
optional `base64` string to structuredContent and text metadata, using standard
Base64 without a data-URI prefix, as in `get_archive_image`. Omitted/false
leaves the field absent. Native MCP JPEG/PNG Image Content remains present.

Capture still occurs once per tool call. Native image, Base64, SHA-256,
byte count, delivered dimensions and analysis share the same encoded image.
ROI restricts metrics but does not crop the transmitted image. Existing
resolution/JPEG-quality controls and all metrics are retained.

Both tools enforce a **12,582,912-byte (12 MiB)** full JSON-RPC response
budget after SDK output processing: serialized envelope with actual request
ID, native image, text metadata and structuredContent, plus one reserved
newline byte. Existing capture and encoded-image ceilings remain **4 MiB**
each. Base64 uses `4 * ceil(N / 3)` characters per copy (~33% overhead);
compatibility mode retains the native copy and adds structured and text
copies. An oversized response returns a controlled tool error, never a
second capture or silently reduced image. Use explicit smaller size/quality
parameters when necessary. See [examples and accounting](../cameras.md).
Camera image calls must be sent individually: batches containing either image
tool are rejected with HTTP 400 before dispatch, including legacy protocol
`2025-03-26`, preventing batch IDs from bypassing the response budget.
Other legacy batches remain supported as before.
Request envelopes use the SDK's decoder for exact-case keys and numeric ID
normalization; tool names are read by exact-case key too. Mixed-case shadow
fields and scientific notation cannot bypass ID accounting or batch rejection.
Name decoding uses the same JSON decoder/settings as the SDK, including
duplicate keys followed by null. Malformed legacy batch bodies and trailing
data after an array fail closed with HTTP 400 before dispatch.

This additive opt-in feature follows the repository's 0.x minor-release
convention. The catalog remains **138 tools**. There are no breaking input
changes, mandatory migrations, new configuration, credentials or endpoints.
Existing clients retain native images without opting in. The new response
budget can reject large compatibility outputs or an unusually large envelope.
No printer actions, camera settings, station/Home Assistant or tunnel changes,
deployment, release publication or automatic merge are included.

The precise cause of inaccessible native camera images in ChatGPT along the
OpenAI tunnel/integration path remains unproven. This compatibility option
does not claim to repair an OpenAI defect.

## Acceptance

### Local evidence

Fixture/mock HTTP JSON-RPC tests cover both tools and their input/output
schemas, omitted/false/true Base64, PNG, JPEG quality and resize, native
Image Content, byte identity, SHA-256, byte length, dimensions, full-image
delivery with ROI-only metrics, 256-bin histogram and exactly one capture.
They also cover unknown camera IDs, boolean validation, offline redaction,
controlled oversized responses, native-only outputs near the limit and
request IDs large enough to exceed the budget only with the full envelope.
A focused boundary test crosses the final fitting Base64 quantum.
Legacy-protocol wire regressions cover both image tools, with and without
Base64, a 700,000-character ID and a roughly 3 MB PNG fixture. Camera batches
are rejected without capturing any frame; non-camera legacy batches pass through.
Additional wire regressions cover case-shadowed `ID`, `Method`, `Params` and
`Name` fields for both tools, individually and in legacy batches. A deterministic
near-limit wire response verifies that numeric `1` fits while `1e18`, returned
by the SDK as `1000000000000000000`, triggers the response-budget error.
Duplicate-null name regressions cover both image tools individually and in
legacy batches; trailing JSON/garbage and malformed batch bodies are also
rejected without capture.

Ran successfully:

- `go test ./...`
- `go test -race ./...`
- `go vet ./...`
- Native server build and `GOOS=linux GOARCH=amd64 CGO_ENABLED=0` server build.
- `go mod tidy -diff`, `go mod verify` and `git diff --check`.
- Focused full-wire camera tests and verbose FFmpeg/RTSP/BT.709 reference
  fixture tests; FFmpeg-dependent checks ran, not skipped.
- `docker build --platform linux/amd64 -t localhost/bambuddy-mcp:camera-base64 .`
  (local Podman Docker-compatible engine, no push).
- The compiled Linux/amd64 camera MCP tests also passed inside that production
  image as its non-root user, with a read-only filesystem and external
  networking disabled, including the complete JSON-RPC wire cases.

No production camera, printer or external stream was used for these tests.

### Pending production acceptance after separate merge/deployment

1. With separate authorization, deploy the merged version and refresh the
   existing connector. Require `get_server_info` version 0.24.0, 138 tools,
   optional input `include_base64` and optional output `base64`.
2. Resolve the real registered ID with `list_cameras`. For
   `get_camera_snapshot`, use
   `{"camera_id":"bambuddy:1:external","format":"jpeg","max_width":1280,"quality":90,"include_base64":true}`
   only if that exact ID was confirmed. Decode structured Base64, compare
   length/SHA-256/dimensions, and visually inspect a current visible reference.
3. Repeat with `analyze_camera_image`, adding `histogram:true` and optionally
   an in-bounds ROI. Independently recompute the documented metrics from those
   returned bytes/ROI. Require 256 bins summing to ROI pixels and full image
   dimensions unchanged by ROI.
4. Verify omitted/false Base64 omission, PNG decoding (omit `quality`) and
   unchanged native Image Content rendering in Copilot. Record actual
   ChatGPT decoding/rendering, not just metadata receipt.
5. Keep existing viewers connected and confirm uninterrupted BamBuddy and
   Home Assistant functionality without changing settings. Follow the
   outstanding hardware/color-range checks in [camera acceptance](../cameras.md#acceptance-and-station-coordination).

These production checks are **not run** here. No merge or deployment is
authorized by this procedure. Continue tracking
[#52](https://github.com/wifikiller-org/bambuddy-mcp/issues/52); the original
camera implementation was merged separately in
[#55](https://github.com/wifikiller-org/bambuddy-mcp/pull/55).
