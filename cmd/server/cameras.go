package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	sdkjson "github.com/segmentio/encoding/json"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
	"github.com/wifikiller-org/bambuddy-mcp/internal/camera"
)

type cameraInput struct {
	CameraID string `json:"camera_id" jsonschema:"Exact stable ID returned by list_cameras; URLs are never accepted"`
}

type cameraImageInput struct {
	cameraInput
	camera.Options
	IncludeBase64 bool `json:"include_base64,omitempty" jsonschema:"Also return standard Base64 of the same full image in structuredContent.base64; default false (field omitted); native MCP image remains"`
}

type cameraAnalysisInput struct {
	cameraImageInput
	ROI       *camera.ROI `json:"roi,omitempty" jsonschema:"Optional pixel rectangle in delivered image coordinates; image stays uncropped"`
	Histogram bool        `json:"histogram,omitempty" jsonschema:"Include 256 luminance-bin counts for the ROI"`
}

type cameraConfigured struct {
	Width  *int     `json:"width"`
	Height *int     `json:"height"`
	FPS    *float64 `json:"fps"`
	Codec  *string  `json:"codec"`
}

type cameraRecord struct {
	ID             string           `json:"camera_id"`
	Name           string           `json:"name"`
	Kind           string           `json:"kind"`
	PrinterID      int              `json:"printer_id,omitempty"`
	Native         bool             `json:"native_snapshot"`
	Fallback       bool             `json:"rtsp_fallback_configured"`
	Configured     cameraConfigured `json:"configured"`
	CaptureSupport string           `json:"capture_support"`
	config         *camera.Config
}

type cameraMeasurement struct {
	Reachable           bool     `json:"reachable"`
	Width               *int     `json:"width"`
	Height              *int     `json:"height"`
	FPS                 *float64 `json:"fps"`
	Codec               *string  `json:"codec"`
	FirstFrameLatencyMS *int64   `json:"first_frame_latency_ms"`
	ReceivedAt          *string  `json:"received_at"`
	SourceTimestamp     *string  `json:"source_timestamp"`
	ResolutionEvidence  string   `json:"resolution_evidence"`
}

type cameraSnapshot struct {
	CameraID     string          `json:"camera_id"`
	Source       string          `json:"source"`
	ReceivedAt   string          `json:"received_at"`
	SourceTime   *string         `json:"source_timestamp"`
	LatencyMS    int64           `json:"first_frame_latency_ms"`
	SourceWidth  int             `json:"captured_width"`
	SourceHeight int             `json:"captured_height"`
	Width        int             `json:"width"`
	Height       int             `json:"height"`
	MIME         string          `json:"mime_type"`
	SHA256       string          `json:"image_sha256"`
	Bytes        int             `json:"bytes"`
	Base64       string          `json:"base64,omitempty" jsonschema:"Optional standard Base64 without a data-URI prefix; exact same full-image bytes as native Image Content; present only with include_base64=true"`
	ColorSpace   string          `json:"color_space"`
	Decode       string          `json:"decode"`
	Metrics      *camera.Metrics `json:"metrics,omitempty"`
	Warnings     []string        `json:"warnings"`
	image        []byte
	decoded      image.Image
}

type cameraService struct {
	client   *bambuddy.Client
	configs  []camera.Config
	slots    chan struct{}
	capture  func(context.Context, camera.Config) ([]byte, error)
	sourceMu sync.Mutex
	inFlight map[string]bool
}

var errNativeCameraLight = errors.New("native snapshot refused: camera_light_mode must be verifiably off; MCP never changes lights or settings")

func newCameraService(c *bambuddy.Client, configs []camera.Config) *cameraService {
	return &cameraService{client: c, configs: configs, slots: make(chan struct{}, 2), capture: camera.Capture, inFlight: make(map[string]bool)}
}

func (s *cameraService) discover(ctx context.Context) ([]cameraRecord, error) {
	var printers []struct {
		ID       int    `json:"id"`
		Name     string `json:"name"`
		External bool   `json:"external_camera_enabled"`
		URL      string `json:"external_camera_url"`
	}
	discoveryErr := s.client.DecodeJSON(ctx, "GET", "/printers/", nil, &printers)
	if discoveryErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		printers = nil
		discoveryErr = cameraError("native camera discovery", discoveryErr)
	}
	out := []cameraRecord{}
	byPrinter := map[int]int{}
	for _, p := range printers {
		if p.ID < 1 {
			return nil, fmt.Errorf("camera discovery returned invalid printer identity")
		}
		if _, exists := byPrinter[p.ID]; exists {
			return nil, fmt.Errorf("camera discovery returned duplicate printer identity")
		}
		kind := "internal"
		if p.External && p.URL != "" {
			kind = "external"
		}
		byPrinter[p.ID] = len(out)
		// Names and URLs from upstream are intentionally not copied into output.
		out = append(out, cameraRecord{ID: fmt.Sprintf("bambuddy:%d:%s", p.ID, kind), Name: fmt.Sprintf("Printer %d %s camera", p.ID, kind),
			Kind: kind, PrinterID: p.ID, Native: true, CaptureSupport: "native active camera only; read-only light guard required"})
	}
	for i := range s.configs {
		cfg := &s.configs[i]
		if err := cfg.Validate(); err != nil {
			return nil, err
		}
		configured := configuredCamera(cfg)
		entry := configured
		if cfg.PrinterID > 0 {
			if discoveryErr != nil {
				continue
			}
			index, ok := byPrinter[cfg.PrinterID]
			if !ok || out[index].Kind != "external" {
				continue
			}
			entry = out[index]
			entry.Fallback, entry.config = true, cfg
		}
		entry.Configured = configured.Configured
		if cfg.PrinterID > 0 {
			out[byPrinter[cfg.PrinterID]] = entry
		} else {
			out = append(out, entry)
		}
	}
	return out, discoveryErr
}

func configuredCamera(cfg *camera.Config) cameraRecord {
	entry := cameraRecord{ID: "configured:" + cfg.ID, Name: cfg.Name, Kind: "external", Fallback: true, config: cfg,
		CaptureSupport: "operator-registered RTSP/TCP single-frame capture; standalone access requires verified shared endpoint"}
	if cfg.Width > 0 {
		entry.Configured.Width = &cfg.Width
	}
	if cfg.Height > 0 {
		entry.Configured.Height = &cfg.Height
	}
	if cfg.FPS > 0 {
		entry.Configured.FPS = &cfg.FPS
	}
	if cfg.Codec != "" {
		entry.Configured.Codec = &cfg.Codec
	}
	return entry
}

func (s *cameraService) resolve(ctx context.Context, id string) (cameraRecord, error) {
	if len(id) > 96 || (!strings.HasPrefix(id, "bambuddy:") && !strings.HasPrefix(id, "configured:")) {
		return cameraRecord{}, fmt.Errorf("unknown camera ID; use list_cameras")
	}
	for i := range s.configs {
		cfg := &s.configs[i]
		if cfg.PrinterID == 0 && id == "configured:"+cfg.ID {
			if err := cfg.Validate(); err != nil {
				return cameraRecord{}, err
			}
			return configuredCamera(cfg), nil
		}
	}
	rows, err := s.discover(ctx)
	if err != nil {
		return cameraRecord{}, err
	}
	for _, r := range rows {
		if r.ID == id {
			return r, nil
		}
	}
	return cameraRecord{}, fmt.Errorf("unknown camera ID; use list_cameras")
}

func cameraError(operation string, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s cancelled or timed out", operation)
	}
	if errors.Is(err, errNativeCameraLight) {
		return errNativeCameraLight
	}
	var status *bambuddy.HTTPError
	if errors.As(err, &status) {
		return fmt.Errorf("%s: BamBuddy HTTP %d; check API availability and read permissions", operation, status.Status)
	}
	return fmt.Errorf("%s failed; check camera configuration and reachability", operation)
}

// Native snapshot GETs may operate the chamber light in recent BamBuddy.
// Fail closed if settings cannot prove that this printer's light stays untouched.
func (s *cameraService) native(ctx context.Context, r cameraRecord) ([]byte, error) {
	var settings struct {
		Mode *string `json:"camera_light_mode"`
	}
	if err := s.client.DecodeJSON(ctx, "GET", "/settings/", nil, &settings); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, errNativeCameraLight
	}
	if settings.Mode == nil || *settings.Mode != "off" {
		return nil, errNativeCameraLight
	}
	path := fmt.Sprintf("/printers/%d/camera/snapshot", r.PrinterID)
	b, err := s.client.Bytes(ctx, path, camera.MaxBytes)
	var status *bambuddy.HTTPError
	if errors.As(err, &status) && status.Status == 401 {
		var token struct {
			Token string `json:"token"`
		}
		// Ephemeral view authorization uses the same API key, not another login.
		if err := s.client.DecodeJSON(ctx, "POST", "/printers/camera/stream-token", nil, &token); err != nil {
			return nil, err
		}
		if token.Token == "" || len(token.Token) > 4096 {
			return nil, fmt.Errorf("invalid camera view authorization")
		}
		b, err = s.client.Bytes(ctx, path+"?token="+url.QueryEscape(token.Token), camera.MaxBytes)
	}
	return b, err
}

func (s *cameraService) captureFrame(ctx context.Context, r cameraRecord) (cameraSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return cameraSnapshot{}, err
	}
	if r.config != nil && !r.config.SharedAccessVerified {
		if err := r.config.Validate(); err != nil {
			return cameraSnapshot{}, err
		}
		u, _ := url.Parse(r.config.RTSPURL)
		ip, _ := netip.ParseAddr(u.Hostname())
		port := u.Port()
		if port == "" {
			port = "554"
		}
		source := net.JoinHostPort(ip.String(), port) + u.EscapedPath()
		s.sourceMu.Lock()
		if s.inFlight[source] {
			s.sourceMu.Unlock()
			return cameraSnapshot{}, fmt.Errorf("camera source capture already in progress; try later")
		}
		s.inFlight[source] = true
		s.sourceMu.Unlock()
		defer func() {
			s.sourceMu.Lock()
			delete(s.inFlight, source)
			s.sourceMu.Unlock()
		}()
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		return cameraSnapshot{}, fmt.Errorf("camera capture concurrency limit reached; try later")
	}
	start := time.Now()
	source, decode := "bambuddy_native", "native decoded RGB; upstream YUV conversion unknown"
	warnings := []string{"Timestamp is MCP frame receipt time, not sensor exposure time; FPS and stream codec cannot be measured from one frame."}
	var data []byte
	var err error
	if r.Native {
		data, err = s.native(ctx, r)
	}
	if !r.Native || err != nil {
		if ctx.Err() != nil {
			return cameraSnapshot{}, ctx.Err()
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return cameraSnapshot{}, err
		}
		var status *bambuddy.HTTPError
		if errors.As(err, &status) && (status.Status == 401 || status.Status == 403) {
			return cameraSnapshot{}, cameraError("camera snapshot permission", err)
		}
		if r.config == nil {
			return cameraSnapshot{}, cameraError("native camera snapshot (no configured fallback)", err)
		}
		if r.Native {
			// A denied native authorization must not be bypassed by direct RTSP.
			var permission struct {
				Active *bool `json:"active"`
			}
			if e := s.client.DecodeJSON(ctx, "GET", fmt.Sprintf("/printers/%d/camera/status", r.PrinterID), nil, &permission); e != nil {
				return cameraSnapshot{}, cameraError("fallback camera view permission", e)
			}
			if !r.config.SharedAccessVerified && (permission.Active == nil || *permission.Active) {
				return cameraSnapshot{}, fmt.Errorf("RTSP fallback refused: active or unknown viewer state requires an operator-verified shared endpoint")
			}
			warnings = append(warnings, "Native snapshot unavailable or unsafe; used explicitly configured RTSP fallback.")
		} else if !r.config.SharedAccessVerified {
			return cameraSnapshot{}, fmt.Errorf("standalone RTSP capture requires an operator-verified shared endpoint")
		}
		source, decode = "configured_rtsp_tcp", r.config.Decode
		if decode == "" {
			decode = "auto"
		}
		data, err = s.capture(ctx, *r.config)
	}
	if err != nil {
		return cameraSnapshot{}, cameraError("camera capture", err)
	}
	if source == "configured_rtsp_tcp" {
		warnings = append(warnings, "RTSP decoded capture is capped at 1920x1080 preserving aspect ratio; original stream resolution is not measured.")
	}
	received := time.Now().UTC().Format(time.RFC3339Nano)
	latency := time.Since(start).Milliseconds()
	img, err := camera.Decode(data)
	if err != nil {
		return cameraSnapshot{}, err
	}
	if err := ctx.Err(); err != nil {
		return cameraSnapshot{}, err
	}
	return cameraSnapshot{CameraID: r.ID, Source: source, ReceivedAt: received, LatencyMS: latency,
		SourceWidth: img.Bounds().Dx(), SourceHeight: img.Bounds().Dy(), ColorSpace: "full-range 8-bit nonlinear decoded RGB; Rec.709 luma coefficients; no linear-light conversion",
		Decode: decode, Warnings: warnings, decoded: img}, nil
}

func (s *cameraService) frame(ctx context.Context, r cameraRecord, options camera.Options) (cameraSnapshot, error) {
	if err := options.Validate(); err != nil {
		return cameraSnapshot{}, err
	}
	f, err := s.captureFrame(ctx, r)
	if err != nil {
		return cameraSnapshot{}, err
	}
	result, mime, decoded, err := camera.Encode(f.decoded, options)
	if err != nil {
		return cameraSnapshot{}, err
	}
	if err := ctx.Err(); err != nil {
		return cameraSnapshot{}, err
	}
	f.Width, f.Height = decoded.Bounds().Dx(), decoded.Bounds().Dy()
	f.MIME, f.SHA256, f.Bytes = mime, camera.Hash(result), len(result)
	f.image, f.decoded = result, decoded
	return f, nil
}

const cameraMaxResponseBytes = 12 << 20

type cameraResponseIDKey struct{}

func cameraImageRequest(data []byte) *jsonrpc.Request {
	message, err := jsonrpc.DecodeMessage(data)
	if err != nil {
		return nil
	}
	request, ok := message.(*jsonrpc.Request)
	if !ok || request.Method != "tools/call" {
		return nil
	}
	var params struct {
		Name string `json:"name"`
	}
	// Match the SDK's exact-case, sequential duplicate-key and null semantics.
	decoder := sdkjson.NewDecoder(bytes.NewReader(request.Params))
	decoder.DontMatchCaseInsensitiveStructFields()
	if decoder.Decode(&params) != nil ||
		(params.Name != "get_camera_snapshot" && params.Name != "analyze_camera_image") {
		return nil
	}
	return request
}

// The SDK does not expose the JSON-RPC ID to typed handlers. Preserve it from
// the bounded HTTP request so the image budget includes the real wire envelope.
func cameraResponseContext(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
			if err != nil {
				http.Error(w, "invalid or oversized MCP request body", http.StatusBadRequest)
				return
			}
			r.Body.Close()
			r.Body = io.NopCloser(bytes.NewReader(data))
			if trimmed := bytes.TrimSpace(data); len(trimmed) > 0 && trimmed[0] == '[' {
				var batch []json.RawMessage
				if json.Unmarshal(data, &batch) != nil {
					http.Error(w, "invalid JSON-RPC batch body", http.StatusBadRequest)
					return
				}
				for _, member := range batch {
					if cameraImageRequest(member) != nil {
						http.Error(w, "camera image tools require individual JSON-RPC requests; batches are not supported", http.StatusBadRequest)
						return
					}
				}
			}
			if request := cameraImageRequest(data); request != nil {
				id, err := json.Marshal(request.ID.Raw())
				if err != nil {
					http.Error(w, "invalid MCP request ID", http.StatusBadRequest)
					return
				}
				r = r.WithContext(context.WithValue(r.Context(), cameraResponseIDKey{}, json.RawMessage(id)))
			}
		}
		next.ServeHTTP(w, r)
	})
}

func cameraImageResult(frame cameraSnapshot, includeBase64 bool) (*mcp.CallToolResult, cameraSnapshot, error) {
	if includeBase64 {
		frame.Base64 = base64.StdEncoding.EncodeToString(frame.image)
	}
	meta, err := json.Marshal(frame)
	if err != nil {
		return nil, cameraSnapshot{}, err
	}
	result := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(meta)}, &mcp.ImageContent{MIMEType: frame.MIME, Data: frame.image}}, StructuredContent: json.RawMessage(meta)}
	return result, frame, nil
}

func checkCameraResponseSize(ctx context.Context, result *mcp.CallToolResult) error {
	id, _ := ctx.Value(cameraResponseIDKey{}).(json.RawMessage)
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	wire, err := json.Marshal(struct {
		Version string              `json:"jsonrpc"`
		ID      json.RawMessage     `json:"id"`
		Result  *mcp.CallToolResult `json:"result"`
	}{"2.0", id, result})
	if err != nil {
		return err
	}
	// Include a possible transport newline. Standard encoding/json escaping is
	// conservative relative to the SDK. Check after SDK output-schema processing.
	if len(wire)+1 > cameraMaxResponseBytes {
		return fmt.Errorf("camera MCP response exceeds %d bytes including image, text, structuredContent and JSON-RPC envelope; reduce max_width/max_height or JPEG quality, or omit include_base64", cameraMaxResponseBytes)
	}
	return nil
}

func cameraResponseLimit(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		result, err := next(ctx, method, req)
		if err != nil || method != "tools/call" {
			return result, err
		}
		params, ok := req.GetParams().(*mcp.CallToolParamsRaw)
		if !ok || (params.Name != "get_camera_snapshot" && params.Name != "analyze_camera_image") {
			return result, nil
		}
		if output, ok := result.(*mcp.CallToolResult); ok {
			if err := checkCameraResponseSize(ctx, output); err != nil {
				failure := &mcp.CallToolResult{}
				failure.SetError(err)
				return failure, nil
			}
		}
		return result, nil
	}
}

func cameraImageSchema[In any]() *jsonschema.Schema {
	schema, err := jsonschema.For[In](nil)
	if err != nil {
		panic(err)
	}
	schema.Properties["include_base64"].Default = json.RawMessage("false")
	return schema
}

func registerCameras(server *mcp.Server, s *cameraService) {
	server.AddReceivingMiddleware(cameraResponseLimit)
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true}
	mcp.AddTool(server, &mcp.Tool{Name: "list_cameras", Description: "Discover active native BamBuddy cameras and operator-configured RTSP cameras with stable IDs. No streams or settings are changed. Internal cameras hidden by an active external camera are not independently accessible through the native API.", Annotations: ro},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ Empty) (*mcp.CallToolResult, Output, error) {
			ctx, cancel := context.WithTimeout(ctx, camera.Timeout)
			defer cancel()
			rows, err := s.discover(ctx)
			if ctx.Err() != nil || (err != nil && len(rows) == 0) {
				return nil, Output{}, err
			}
			message := ""
			if err != nil {
				message = err.Error()
			}
			return nil, Output{map[string]any{"cameras": rows, "native_discovery_error": message}}, nil
		})
	mcp.AddTool(server, &mcp.Tool{Name: "get_camera_status", Description: "Capture one bounded frame to measure reachability, decoded resolution, receipt timestamp and first-frame request latency. Configured FPS/codec are distinct from unmeasured (null) stream FPS/codec. Does not start a persistent stream.", Annotations: ro},
		func(ctx context.Context, _ *mcp.CallToolRequest, in cameraInput) (*mcp.CallToolResult, Output, error) {
			ctx, cancel := context.WithTimeout(ctx, camera.Timeout)
			defer cancel()
			r, err := s.resolve(ctx, in.CameraID)
			if err != nil {
				return nil, Output{}, err
			}
			f, err := s.captureFrame(ctx, r)
			if ctx.Err() != nil {
				return nil, Output{}, ctx.Err()
			}
			measured := cameraMeasurement{Reachable: err == nil, ResolutionEvidence: "decoded bounded capture; RTSP may be reduced to 1920x1080, not a stream metadata probe"}
			message := ""
			if err == nil {
				measured.Width, measured.Height, measured.FirstFrameLatencyMS, measured.ReceivedAt = &f.SourceWidth, &f.SourceHeight, &f.LatencyMS, &f.ReceivedAt
			} else {
				message = err.Error()
			}
			return nil, Output{map[string]any{"camera": r, "measured": measured, "error": message}}, nil
		})
	mcp.AddTool(server, &mcp.Tool{Name: "get_camera_snapshot", Description: "Return one JPEG/PNG as native MCP Image Content with actual dimensions, receipt time and SHA-256. include_base64 (default false) additionally returns the identical full-image bytes as standard Base64 in structuredContent.base64 for clients such as ChatGPT. Native image remains; the complete JSON-RPC response is limited to 12 MiB. Optional bounding size preserves aspect ratio; no upscaling or automatic payload reduction. Only exact registered/configured IDs; never arbitrary URLs.", Annotations: ro, InputSchema: cameraImageSchema[cameraImageInput]()},
		func(ctx context.Context, _ *mcp.CallToolRequest, in cameraImageInput) (*mcp.CallToolResult, cameraSnapshot, error) {
			ctx, cancel := context.WithTimeout(ctx, camera.Timeout)
			defer cancel()
			if err := in.Options.Validate(); err != nil {
				return nil, cameraSnapshot{}, err
			}
			r, err := s.resolve(ctx, in.CameraID)
			if err != nil {
				return nil, cameraSnapshot{}, err
			}
			f, err := s.frame(ctx, r, in.Options)
			if err != nil {
				return nil, cameraSnapshot{}, err
			}
			return cameraImageResult(f, in.IncludeBase64)
		})
	mcp.AddTool(server, &mcp.Tool{Name: "analyze_camera_image", Description: "Capture once and return the exact delivered full image plus same-frame ROI image-quality metrics: Rec.709 luma mean/median/stddev, percentiles, P99-P1, normalized RMS contrast, clipping, RGB statistics, Laplacian variance, 3x3 grid and optional histogram. include_base64 (default false) additionally returns identical full-image standard Base64 in structuredContent.base64; native Image Content remains, even with ROI. The complete JSON-RPC response is limited to 12 MiB; reduce requested dimensions/JPEG quality on limit errors. Metrics describe only the decoded delivered image or requested ROI (including JPEG/size); no automated intervention.", Annotations: ro, InputSchema: cameraImageSchema[cameraAnalysisInput]()},
		func(ctx context.Context, _ *mcp.CallToolRequest, in cameraAnalysisInput) (*mcp.CallToolResult, cameraSnapshot, error) {
			ctx, cancel := context.WithTimeout(ctx, camera.Timeout)
			defer cancel()
			if err := in.Options.Validate(); err != nil {
				return nil, cameraSnapshot{}, err
			}
			if in.ROI != nil {
				if err := in.ROI.Validate(camera.MaxSide, camera.MaxSide); err != nil {
					return nil, cameraSnapshot{}, err
				}
			}
			r, err := s.resolve(ctx, in.CameraID)
			if err != nil {
				return nil, cameraSnapshot{}, err
			}
			f, err := s.frame(ctx, r, in.Options)
			if err != nil {
				return nil, cameraSnapshot{}, err
			}
			metrics, err := camera.Analyze(f.decoded, in.ROI, in.Histogram)
			if err != nil {
				return nil, cameraSnapshot{}, err
			}
			if err := ctx.Err(); err != nil {
				return nil, cameraSnapshot{}, err
			}
			f.Metrics = &metrics
			return cameraImageResult(f, in.IncludeBase64)
		})
}
