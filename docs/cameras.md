# Read-only camera snapshots and image quality

The four camera tools use the existing authenticated `/mcp` endpoint and
ChatGPT tunnel. They add no public stream, HTTP route, recording or tunnel.
They never change printer/camera settings, lights, exposure, calibration,
filament state or print state. Image quality is diagnostic, not a basis for
automatic intervention.

## Discovery, permissions and native API

`list_cameras` reads `GET /api/v1/printers/` using the existing BamBuddy API
key. Native IDs are `bambuddy:<printer ID>:internal` or
`bambuddy:<printer ID>:external`. These identify the **active** configured
camera, not an arbitrary source URL. BamBuddy selects its external camera
when enabled with a stored URL; otherwise it selects the internal camera.
An internal camera hidden by an active external camera is not separately
addressable through the reviewed snapshot API. MCP never switches that setting.
Operator-defined cameras have IDs `configured:<id>`. Names and source URLs
from BamBuddy are not returned; credentials never appear in tool results.
The list result contains `cameras` and `native_discovery_error`. A native
outage or discovery denial is reported explicitly without hiding standalone
configured cameras. Standalone IDs resolve without contacting BamBuddy;
associated fallbacks still require fresh native printer visibility.
Fallback registrations whose printer is no longer visible or no longer has
an active external camera are skipped without hiding unrelated cameras.
Their stale external IDs do not resolve and are never attached to an
internal camera.

Native capture prefers `GET /api/v1/printers/{id}/camera/snapshot`.
If needed, `POST /api/v1/printers/camera/stream-token` obtains ephemeral
view authorization using the **same API key**; it does not change settings,
start a stream or sign in as another user. Tokens stay internal.
Grant `printers:read`, `camera:view` and `settings:read` as applicable.
Upstream 401/403 camera denials do not authorize a direct RTSP fallback.

**Light guard:** recent native snapshot implementations can operate the
chamber light. MCP first reads `GET /api/v1/settings/` and requires an explicit
`camera_light_mode: "off"`. Unknown, missing or active modes refuse native
capture, without changing settings. Settings need to remain off while native
capture is used; upstream's briefly cached light settings and concurrent
operator changes cannot be made atomic with a snapshot. Older installations
without this evidence need an explicitly registered RTSP source. MCP will not
silently assume an older native route has no side effects.
An unavailable or denied settings read refuses only native capture, not
camera access itself: a configured fallback still requires a fresh successful
camera-status permission check. Snapshot/token 401/403 denials remain fatal;
cancellation is never converted into permission to fall back.

The reviewed native contract is BamBuddy `maziggy/bambuddy` revision
`d469ee6edffdfe112ef68aa87a8fe1ce0e0341c8`, specifically
`backend/app/api/routes/camera.py`, `printers.py`, `core/auth.py` and
`services/camera_light.py`. Version-dependent availability and read permissions
are checked at runtime. Native capture may reuse an upstream live-view frame;
its original exposure time and age are not available in the snapshot response.

## Optional registered RTSP cameras

Native-only use needs no new configuration. To register a fallback or a
standalone external camera, mount a private JSON file read-only and set
`MCP_CAMERAS_FILE` to its container path. Restart MCP to load changed
registration. The file must contain one JSON array, at most 64 KiB / 32
cameras; unknown fields, duplicate IDs and duplicate printer mappings fail
startup. Store credentials outside the repository and restrict file access
to the non-root server user (UID/GID 65532 in the image).

```json
[
  {
    "id": "station-external",
    "name": "Station external camera",
    "printer_id": 1,
    "rtsp_url": "rtsp://192.168.10.20:8554/camera",
    "width": 1920,
    "height": 1080,
    "fps": 15,
    "codec": "h264",
    "decode": "auto"
  }
]
```

Replace the example IDs, address and metadata with verified local values;
none describe the production station. `printer_id` is optional: with it,
this record adds a fallback to that exact visible native **external** camera
ID, without adding an alias or changing its ID. Without it, it registers
`configured:station-external` and captures directly via RTSP.
Configured metadata is optional and is never represented as a measurement.
The operator must ensure the fallback URL identifies the same camera as the
associated printer. Native APIs provide no byte-level identity proof.

Fallback is attempted only if native capture is unavailable, unsafe or fails;
it requires a fresh successful native camera-status permission check when
associated with a printer. An active or unknown viewer state blocks fallback
unless the private registration explicitly sets `shared_access_verified: true`.
Leave this false (the default) for direct single-reader cameras. Set it true
only after independently verifying the exact endpoint supports simultaneous
clients, such as the station's existing MediaMTX fan-out. A false/inactive
status is a point-in-time check, not an atomic exclusion against viewers
connecting afterward; prefer a verified shared endpoint when viewers may connect.
Unverified configured sources also have per-source in-flight exclusion inside
this server process: overlapping requests fail before native or RTSP capture,
including aliases using equivalent IP spellings or omitted/explicit port 554.
The exclusion is released after success, failure or cancellation. It does not
coordinate multiple MCP replicas or other clients.
Standalone capture always requires this shared-access verification, because
there is no native viewer state to check. The flag is operator evidence, not
an automatic test or a camera setting; it cannot be supplied by an MCP caller.
An unassociated configured camera is explicitly
authorized by local server configuration, not by an upstream camera record.
Only trusted operators should edit this file. No MCP argument can register a
camera, choose a URL or override its address.

Use a literal RFC1918 IPv4 or private ULA IPv6 LAN address reachable from the
MCP container instead of `.local`, which often fails in containers. Public,
loopback, link-local, IPv4-mapped IPv6, DNS names, URL queries/fragments and
non-RTSP schemes are rejected. This also prevents DNS rebinding and metadata
endpoint requests. RTSP credentials, if required, are URL-encoded userinfo in
this private file, never tool arguments. Like other process arguments, they
can be visible to privileged local process inspection; isolate the container
and do not enable FFmpeg command logging.
The child process does not inherit the MCP server's credential environment.

FFmpeg receives an argument vector, never a shell command, and captures one
video frame over RTSP/TCP. A short-lived loopback relay pins the configured
private destination, rejects redirects and foreign SDP/control origins,
rewrites permitted control URLs back to the relay, and refuses RTSP write
methods. There are no persistent listeners or files. Some vendor-specific
RTSP/digest-auth implementations may reject rewritten control URIs; native
snapshots remain preferable and such compatibility needs real-camera
acceptance. The station's existing LAN MediaMTX endpoint should be used;
no new externally accessible proxy or router forwarding is needed.
Equivalent omitted/explicit RTSP port 554 authorities are accepted; different
hosts or effective ports are still rejected. Expanded and compressed spellings
of the same literal IPv6 address compare as the same destination.

Bounds are fixed: two concurrent captures per server, 20-second overall tool
deadline (including discovery), 15-second RTSP socket timeout, 32 MiB per
relay direction, 64 KiB RTSP headers, 1 MiB RTSP body, 64 MiB per FFmpeg
allocation, one decoder/encoder thread, and 4 MiB each for captured and returned
encoded images. Decoded images are limited to 4096 pixels per side and
8,847,360 pixels total. FFmpeg reduces captures to fit 1920x1080 without
upscaling. This does **not** measure the original stream resolution. Busy,
invalid or oversized requests fail explicitly rather than queueing captures
or silently dropping metrics. No retry loop or persistent FFmpeg process runs.
The complete camera image JSON-RPC response also has a 12 MiB ceiling;
see the accounting below, especially when requesting Base64 compatibility.

The production image includes FFmpeg and CA certificates on Debian slim and
still runs as non-root. Local native capture does not require FFmpeg; local
RTSP capture does. No extra credentials, endpoints or deployment authorization
are implied by adding this configuration.

## Tools and frame evidence

```json
{"camera_id":"bambuddy:1:external","format":"png","max_width":1280}
```

Use those arguments with `get_camera_snapshot`, or with `analyze_camera_image`
and optional `"histogram": true` and
`"roi": {"x":100,"y":50,"width":400,"height":300}`.

The default format is JPEG, quality 90. PNG is lossless; `quality` applies
only to JPEG (1..100). Optional `max_width` / `max_height` are bounding
dimensions (1..4096), preserve aspect ratio with integer rounding, and never
upscale. Scaling uses nearest-neighbor sampling in the Go output stage;
the RTSP decoder's initial bounded reduction uses bilinear interpolation.
Transparency in PNG inputs is flattened onto black.

Both tools return **native MCP Image Content** (`type: "image"`, actual
`mimeType` and bytes), plus text and structured metadata, not JSON base64
alone. Evidence includes captured decoded dimensions, actual delivered
dimensions/byte count, SHA-256 of exactly the delivered encoded image,
capture source, first-frame request latency and UTC `received_at`. Latency
starts after ID discovery and includes capture authorization and frame receipt,
but not output encoding or analysis.
`source_timestamp` is null: receipt time must not be presented as sensor
exposure time or proof of freshness. The frame is decoded once from capture,
scaled/encoded for delivery and decoded again for analysis. Thus even JPEG
artifacts are included in metrics, and the delivered bytes can independently
reproduce them. Analysis captures **once**, not once for the image and again
for measurements. ROI does not crop the returned image; coordinates refer
to that delivered image. Record the SHA-256 when comparing outside metrics.

### Native clients and optional Base64 compatibility

Native-image clients such as Copilot can use the tools unchanged. Both tools
now accept optional `include_base64` with JSON Schema type `boolean` and
default `false`. When omitted or false, the optional output field `base64`
is **absent**, not null or empty. When true, `structuredContent.base64` is a
standard Base64 string **without a data-URI prefix**, following the existing
`get_archive_image` representation. The output schema advertises this
optional string, including for structuredContent-only clients. The text
metadata contains the same field for clients using that fallback.

Recommended ChatGPT `get_camera_snapshot` arguments, after resolving the
registered camera ID:

```json
{"camera_id":"bambuddy:1:external","format":"jpeg","max_width":1280,"quality":90,"include_base64":true}
```

For `analyze_camera_image`:

```json
{"camera_id":"bambuddy:1:external","format":"jpeg","max_width":1280,"quality":90,"include_base64":true,"histogram":true,"roi":{"x":100,"y":50,"width":400,"height":300}}
```

An ROI restricts **only analysis**, never the transmitted image. PNG also
supports `include_base64: true`; omit the JPEG-only `quality` for PNG.
Decode `structuredContent.base64`, verify its length equals `bytes` and its
SHA-256 equals `image_sha256`, and use `mime_type`, `width` and `height` to
interpret it. Native image data and optional Base64 decode to exactly the
same bytes, from one capture and one delivery encoding. The metrics include
that delivery encoding's effects and still describe only the chosen ROI.

This is an opt-in compatibility mode, not a proven fix for an OpenAI bug.
ChatGPT has been observed to receive camera metadata without accessible
native images, while archive Base64 was accessible. Whether native images
become inaccessible in the OpenAI MCP tunnel or ChatGPT tool integration is
not established. Actual ChatGPT rendering/decoding remains separate acceptance.

### Complete response budget

Captured and delivered encoded images each remain limited to **4,194,304
bytes (4 MiB)**, with the existing pixel, time and concurrency ceilings.
The complete serialized camera image JSON-RPC response must additionally fit
**12,582,912 bytes (12 MiB)**. The server checks the final SDK-processed result,
including every content block, structuredContent and the actual JSON-RPC ID:

```text
budgeted_bytes = len(JSON({"jsonrpc":"2.0","id":actual_id,"result":final_result})) + 1
budgeted_bytes <= 12,582,912
```

The extra byte reserves a transport newline. Standard Go JSON escaping gives
a conservative bound on the SDK serialization, including escaped metadata
inside text. The authenticated HTTP request remains limited to 1 MiB;
its ID is canonicalized for response accounting, not replaced with a fixed
placeholder. Envelope decoding uses the SDK's own JSON-RPC decoder, including
exact-case keys and numeric ID normalization (for example `1e18` is returned
as `1000000000000000000`). Tool-name lookup also uses the exact lowercase
`name` key with the SDK's sequential duplicate-key/null decoding semantics.
Mixed-case shadow fields cannot shorten the budgeted ID or hide a
camera call. This guard runs for both image tools, with or without Base64.
JSON-RPC batches containing either camera image tool are rejected with HTTP
400 before any call in the batch is dispatched, including legacy protocol
`2025-03-26`. Send camera image calls individually so their actual IDs and
complete response budgets can be accounted for. Other legacy batches are
passed through unchanged.
Malformed batch bodies, including data following the closing array, are
rejected with HTTP 400 before dispatch rather than passed to the SDK's
permissive legacy batch reader.
It does not change archive tools or the catalog.

For N encoded image bytes, Base64 has `4 * ceil(N / 3)` characters, about
**33% overhead per copy** relative to the binary image. Native MCP Image
Content already serializes that way. Opting in retains that native copy and
adds one in structuredContent and one in the JSON text metadata: roughly
`3 * 4 * ceil(N / 3)` image characters, plus metadata, JSON framing and
escaping. Without the option there is only the native image copy plus
metadata. A 4 MiB image can therefore exceed the 12 MiB full-response ceiling
in compatibility mode; the ceiling is not a guarantee that every individually
valid image fits.

An over-budget response becomes a controlled MCP tool error suggesting
smaller `max_width` / `max_height`, lower JPEG `quality`, or omission of
`include_base64`. Nothing is silently resized, re-encoded, cropped or
recaptured to fit. Prefer the 1280-wide JPEG/quality-90 example above, reducing
explicit parameters if needed; lossless PNG and histogram metadata can cost
more. No image Base64, camera URL, credentials or view token is logged.

`get_camera_status` captures one bounded frame and separates `configured`
width/height/FPS/codec from `measured` values. Measured resolution describes
the decoded bounded capture. Status stops after capture/decode: it does not
encode a delivery image, so valid native JPEGs do not become "unreachable"
merely because their PNG re-encoding would exceed the output limit.
FPS and original stream codec remain null:
neither can be honestly inferred from one JPEG/PNG. No ffprobe connection or
additional frame is opened. `reachable` means this bounded capture succeeded,
not an independent network-health diagnosis. Offline, blocked, busy or
invalid-frame status returns `reachable: false`, null measurements and an
explicit error string; snapshot/analysis tools instead return tool errors.
Failed status captures leave `received_at` null rather than substituting the
status-check time for a frame that was never received.
Unknown IDs are errors, never arbitrary network probes.

## Formulas and color interpretation

All statistics operate on **full-range 8-bit, nonlinear decoded RGB**,
not linear-light luminance, radiometric exposure or color-calibrated data.
Native JPEG YCbCr is decoded by Go's JPEG decoder; native PNG samples are
already decoded color values. They are **never** expanded from studio range
again. Upstream JPEG color conversion/encoder metadata remains unknown.

FFmpeg converts RTSP YUV to full-range RGB before PNG encoding. `decode:
"auto"` uses the stream/decoder's range and matrix metadata; untagged or
incorrectly tagged streams remain an explicit color-interpretation
uncertainty. Only when independently confirmed, configure `decode:
"bt709_limited"` to set BT.709 input matrix and limited input range. This
overrides, rather than adds to, that one YUV-to-RGB conversion.
For limited-range references, Y 16..235 and Cb/Cr 16..240 map through normalized
Y = (code-16)/219 and chroma = (code-128)/224; BT.709 conversion uses
R' = Y + 1.5748 Cr, G' = Y - 0.187324 Cb - 0.468124 Cr,
B' = Y + 1.8556 Cb, clipped to 0..1. Decoder rounding may vary.
Use known reference patterns before forcing an untagged station stream.

Let N be ROI pixel count and
L = round(0.2126 R' + 0.7152 G' + 0.0722 B'), on 0..255. All luminance
statistics use these quantized L values. RGB statistics, in R/G/B order, use
the original decoded channel code values.

| Metric | Definition |
| --- | --- |
| Mean, median, standard deviation | Arithmetic mean; nearest-rank P50; population standard deviation sqrt(mean((v-mean)^2)); RGB also includes min/max |
| P1/P5/P50/P95/P99 | Nearest rank: smallest value whose cumulative count reaches ceil(pN), at least rank 1 |
| Dynamic range | P99 minus P1, in 8-bit code values; not exposure stops |
| RMS contrast | Population luminance standard deviation / 255; not stddev/mean |
| Dark / bright fractions | Count(L <= 32)/N and count(L >= 223)/N |
| Clipped black / white fractions | Count(L <= 1)/N and count(L >= 254)/N; luma clipping, not any-channel clipping |
| Laplacian variance | Population variance of left+right+up+down-4*center on interior ROI pixels, excluding the boundary; null for an ROI smaller than 3x3 |
| 3x3 luminance grid | Mean L per relative ROI cell, cell index floor(3*x/width), floor(3*y/height); empty cells are null |
| Optional histogram | Exactly 256 counts indexed by L; sum equals N |

Thresholds are diagnostic definitions, **not** universal pass/fail criteria.
Laplacian variance depends on scale, JPEG compression, texture and noise; it
does not independently prove focus. Compare like-sized lossless frames with
consistent ROI, lighting and decoder interpretation. Check the entire bed
and grid for shadows/glare; do not automatically change lighting or exposure.

## Acceptance and station coordination

Local tests use synthetic constant/gradient/contrast/color images, exact
same-delivered-frame recomputation through MCP, invalid IDs/images/options,
ROI/histogram/scaling/ceilings, authentication, light guards, cancellation,
concurrency, redaction and malicious RTSP redirects/control URLs. When FFmpeg
is installed, tests exercise actual one-frame H264 decoding through a local
RTSP fixture and known limited-range reference conversion; they explicitly
skip these subprocess checks if FFmpeg is unavailable.
Full HTTP MCP JSON-RPC fixture tests cover both image tools' schemas, omitted/
false/true Base64, JPEG quality and resize, PNG, exact native/Base64/hash/byte
identity, full-image ROI/histogram evidence, one capture, errors and complete
response limits including long request IDs.

The following remain **open, not demonstrated by local tests**:

1. With authorized production deployment, refresh the existing ChatGPT MCP
   connector; confirm version 0.24.0, 138 tools and both updated input/output
   schemas. Use the ChatGPT JPEG example above with each tool. Decode
   `structuredContent.base64`, verify bytes/hash/dimensions and visually
   inspect the image. Compare ROI metrics/histogram against that decoded
   full image. Confirm omitted/false removes the field, PNG also decodes,
   and native Image Content still renders in Copilot. Use explicitly smaller
   dimensions/quality on limit errors. Do not equate local wire tests with
   successful ChatGPT or Copilot rendering over the **existing** tunnel.
2. Resolve actual registered camera IDs and the station's current MediaMTX
   LAN address/path, permissions, native light mode and container reachability.
   Keep settings unchanged. Read an external-camera PNG with analysis, verify
   it is current by a visible reference and compare independent metrics with
   the **same returned bytes/hash**, ROI and formulas.
3. Keep existing BamBuddy and Home Assistant viewers connected. Confirm a
   single capture does not interrupt their streams or normal functionality;
   record actual latency, source-resolution/FPS/codec evidence separately,
   failures and concurrent-viewer observations.
4. On the station, verify JPEG full-range to BT.709 limited-range YUV420
   conversion using black/white/color reference patterns and record missing
   metadata. Test EMEET C960 and Camera Module 3 Wide only when available;
   unavailable hardware checks remain pending.

Track station integration in
[wifikiller-org/3d-print-station#2](https://github.com/wifikiller-org/3d-print-station/issues/2)
and MCP acceptance in
[#52](https://github.com/wifikiller-org/bambuddy-mcp/issues/52).
No concrete station code change is established by the reviewed API contracts;
that repository was not modified and no deployment was performed. If its
actual MediaMTX address/path or range metadata differs, report the evidence
before requesting any separately authorized station change.
