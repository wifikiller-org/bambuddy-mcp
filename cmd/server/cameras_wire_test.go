package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
	"github.com/wifikiller-org/bambuddy-mcp/internal/camera"
)

func cameraWireHandler(t *testing.T, capture func(context.Context, camera.Config) ([]byte, error)) http.Handler {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/printers/" {
			t.Errorf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, `[]`)
	}))
	t.Cleanup(upstream.Close)
	service := newCameraService(bambuddy.New(upstream.URL, "key"), []camera.Config{
		{ID: "fixture", RTSPURL: "rtsp://192.168.1.2/cam", SharedAccessVerified: true},
	})
	service.capture = capture
	server := mcp.NewServer(&mcp.Implementation{Name: "camera-wire", Version: "1"}, nil)
	registerCameras(server, service)
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	return protect(cameraResponseContext(handler), "fixture-token")
}

func cameraWireRequest(t *testing.T, handler http.Handler, id, method string, params any) ([]byte, map[string]json.RawMessage) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer fixture-token")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("MCP-Protocol-Version", "2025-06-18")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", response.Code, response.Body.String())
	}
	data := response.Body.Bytes()
	var envelope struct {
		Version string                     `json:"jsonrpc"`
		ID      string                     `json:"id"`
		Result  map[string]json.RawMessage `json:"result"`
		Error   json.RawMessage            `json:"error"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		t.Fatalf("invalid JSON-RPC response: %v", err)
	}
	if envelope.Version != "2.0" || envelope.ID != id || len(envelope.Error) != 0 || envelope.Result == nil {
		t.Fatalf("invalid JSON-RPC envelope: version=%s id matches=%v error=%s", envelope.Version, envelope.ID == id, envelope.Error)
	}
	return data, envelope.Result
}

func cameraWireCall(t *testing.T, handler http.Handler, id, tool string, args map[string]any) ([]byte, map[string]json.RawMessage) {
	t.Helper()
	return cameraWireRequest(t, handler, id, "tools/call", map[string]any{"name": tool, "arguments": args})
}

func cameraRawWireRequest(handler http.Handler, body, protocol string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer fixture-token")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("MCP-Protocol-Version", protocol)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestCameraWireCaseShadowing(t *testing.T) {
	source := cameraNoisePNG(t, 1000)
	var captures atomic.Int32
	handler := cameraWireHandler(t, func(context.Context, camera.Config) ([]byte, error) {
		captures.Add(1)
		return source, nil
	})
	id := strings.Repeat("x", 700000)
	for _, tool := range []string{"get_camera_snapshot", "analyze_camera_image"} {
		for _, shadow := range []string{"id", "method", "params", "name", "duplicate-null-name"} {
			t.Run(tool+"/"+shadow, func(t *testing.T) {
				fields := fmt.Sprintf(`"id":%q,"method":"tools/call","params":{"name":%q,"arguments":{"camera_id":"configured:fixture","format":"png","include_base64":true}`, id, tool)
				if shadow == "name" {
					fields += `,"Name":"list_cameras"`
				} else if shadow == "duplicate-null-name" {
					fields += `,"name":null`
				}
				fields += `}`
				switch shadow {
				case "id":
					fields += `,"ID":"short"`
				case "method":
					fields += `,"Method":"ping"`
				case "params":
					fields += `,"Params":{"name":"list_cameras"}`
				}
				body := `{"jsonrpc":"2.0",` + fields + `}`
				before := captures.Load()
				response := cameraRawWireRequest(handler, body, "2025-06-18")
				var envelope struct {
					ID     string `json:"id"`
					Result struct {
						IsError bool `json:"isError"`
					} `json:"result"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil ||
					response.Code != http.StatusOK || envelope.ID != id || !envelope.Result.IsError ||
					response.Body.Len() > cameraMaxResponseBytes || captures.Load()-before != 1 {
					t.Fatalf("case-shadowed single call bypassed accounting: HTTP %d, bytes=%d, captures=%d",
						response.Code, response.Body.Len(), captures.Load()-before)
				}
				before = captures.Load()
				response = cameraRawWireRequest(handler, "["+body+"]", "2025-03-26")
				if response.Code != http.StatusBadRequest || captures.Load() != before ||
					!strings.Contains(response.Body.String(), "individual JSON-RPC requests") {
					t.Fatalf("case-shadowed camera batch dispatched: HTTP %d, captures=%d", response.Code, captures.Load()-before)
				}
			})
		}
	}
}

func TestCameraWireMalformedLegacyBatchRejected(t *testing.T) {
	var captures atomic.Int32
	handler := cameraWireHandler(t, func(context.Context, camera.Config) ([]byte, error) {
		captures.Add(1)
		return cameraTestImage(t), nil
	})
	for _, tool := range []string{"get_camera_snapshot", "analyze_camera_image"} {
		for _, suffix := range []string{" null", ` {"jsonrpc":"2.0","method":"ping"}`, " garbage"} {
			body := fmt.Sprintf(
				`[{"jsonrpc":"2.0","id":%q,"method":"tools/call","params":{"name":%q,"arguments":{"camera_id":"configured:fixture","format":"png","include_base64":true}}}]%s`,
				strings.Repeat("x", 700000), tool, suffix)
			response := cameraRawWireRequest(handler, body, "2025-03-26")
			if response.Code != http.StatusBadRequest || captures.Load() != 0 ||
				!strings.Contains(response.Body.String(), "invalid JSON-RPC batch body") {
				t.Fatalf("malformed batch dispatched: tool=%s suffix=%q HTTP %d captures=%d",
					tool, suffix, response.Code, captures.Load())
			}
		}
	}
	// Fail closed even when a malformed batch has no identifiable camera call.
	for _, body := range []string{`[`, `[{"jsonrpc":"2.0","id":1,"method":"ping"}] null`} {
		response := cameraRawWireRequest(handler, body, "2025-03-26")
		if response.Code != http.StatusBadRequest ||
			!strings.Contains(response.Body.String(), "invalid JSON-RPC batch body") {
			t.Fatalf("malformed non-camera batch passed through: HTTP %d", response.Code)
		}
	}
}

func TestCameraWireScientificIDBoundary(t *testing.T) {
	for _, tool := range []string{"get_camera_snapshot", "analyze_camera_image"} {
		t.Run(tool, func(t *testing.T) {
			// A deterministic response isolates ID growth at the wire budget,
			// without relying on variable capture timestamps or compression sizes.
			text := &mcp.TextContent{}
			output := &mcp.CallToolResult{Content: []mcp.Content{
				text, &mcp.ImageContent{MIMEType: "image/png", Data: cameraTestImage(t)},
			}}
			wire, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage("1e18"), "result": output})
			if err != nil {
				t.Fatal(err)
			}
			text.Text = strings.Repeat("x", cameraMaxResponseBytes-len(wire)-1)
			server := mcp.NewServer(&mcp.Implementation{Name: "numeric-boundary", Version: "1"}, nil)
			server.AddReceivingMiddleware(cameraResponseLimit)
			server.AddTool(&mcp.Tool{Name: tool, InputSchema: map[string]any{"type": "object"}},
				func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) { return output, nil })
			handler := protect(cameraResponseContext(mcp.NewStreamableHTTPHandler(
				func(*http.Request) *mcp.Server { return server },
				&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})), "fixture-token")
			for _, id := range []string{"1", "1e18"} {
				response := cameraRawWireRequest(handler, fmt.Sprintf(
					`{"jsonrpc":"2.0","id":%s,"method":"tools/call","params":{"name":%q,"arguments":{}}}`, id, tool),
					"2025-06-18")
				var envelope struct {
					ID     json.RawMessage `json:"id"`
					Result struct {
						IsError bool `json:"isError"`
					} `json:"result"`
				}
				wantID := id
				if id == "1e18" {
					wantID = "1000000000000000000"
				}
				if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil ||
					response.Code != http.StatusOK || string(envelope.ID) != wantID ||
					envelope.Result.IsError != (id == "1e18") || response.Body.Len() > cameraMaxResponseBytes {
					t.Fatalf("numeric ID boundary not enforced: id=%s HTTP %d, bytes=%d, isError=%v",
						id, response.Code, response.Body.Len(), envelope.Result.IsError)
				}
			}
		})
	}
}

func TestCameraWireLegacyBatchRejectedBeforeDispatch(t *testing.T) {
	source := cameraNoisePNG(t, 1000)
	var captures atomic.Int32
	handler := cameraWireHandler(t, func(context.Context, camera.Config) ([]byte, error) {
		captures.Add(1)
		return source, nil
	})
	for _, tool := range []string{"get_camera_snapshot", "analyze_camera_image"} {
		for _, include := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/base64=%v", tool, include), func(t *testing.T) {
				cameraCall := map[string]any{
					"jsonrpc": "2.0", "id": strings.Repeat("x", 700000), "method": "tools/call",
					"params": map[string]any{"name": tool, "arguments": map[string]any{
						"camera_id": "configured:fixture", "format": "png", "include_base64": include,
					}},
				}
				// A later camera call must reject the entire batch before any capture.
				body, err := json.Marshal([]any{map[string]any{
					"jsonrpc": "2.0", "id": "malformed-sibling", "method": "tools/call", "params": 42,
				}, map[string]any{
					"jsonrpc": "2.0", "id": "first", "method": "tools/call",
					"params": map[string]any{"name": tool, "arguments": map[string]any{"camera_id": "configured:fixture"}},
				}, cameraCall})
				if err != nil {
					t.Fatal(err)
				}
				request := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
				request.Header.Set("Authorization", "Bearer fixture-token")
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("Accept", "application/json, text/event-stream")
				request.Header.Set("MCP-Protocol-Version", "2025-03-26")
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				if response.Code != http.StatusBadRequest ||
					!strings.Contains(response.Body.String(), "individual JSON-RPC requests") ||
					response.Body.Len() > cameraMaxResponseBytes || captures.Load() != 0 {
					t.Fatalf("camera batch not rejected before dispatch: HTTP %d, bytes=%d, captures=%d",
						response.Code, response.Body.Len(), captures.Load())
				}
			})
		}
	}
	// Legacy batches without camera images still reach the SDK unchanged.
	request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(
		`[{"jsonrpc":"2.0","id":"catalog","method":"tools/list","params":{}}]`))
	request.Header.Set("Authorization", "Bearer fixture-token")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("MCP-Protocol-Version", "2025-03-26")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	var results []struct {
		ID     string          `json:"id"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &results); err != nil ||
		response.Code != http.StatusOK || len(results) != 1 || results[0].ID != "catalog" || len(results[0].Result) == 0 {
		t.Fatalf("non-camera legacy batch changed: HTTP %d, %s", response.Code, response.Body.String())
	}
}

func TestCameraBase64WireSameImage(t *testing.T) {
	source := cameraTestImage(t)
	sourceImage, err := camera.Decode(source)
	if err != nil {
		t.Fatal(err)
	}
	var captures atomic.Int32
	handler := cameraWireHandler(t, func(context.Context, camera.Config) ([]byte, error) {
		captures.Add(1)
		return source, nil
	})
	for _, tool := range []string{"get_camera_snapshot", "analyze_camera_image"} {
		for _, options := range []camera.Options{
			{Format: "png", MaxWidth: 6},
			{Format: "jpeg", MaxWidth: 6, Quality: 25},
			{Format: "jpeg", MaxHeight: 3, Quality: 90},
		} {
			for _, mode := range []string{"missing", "false", "true"} {
				t.Run(fmt.Sprintf("%s/%s/q%d/%s", tool, options.Format, options.Quality, mode), func(t *testing.T) {
					args := map[string]any{"camera_id": "configured:fixture", "format": options.Format}
					if options.MaxWidth != 0 {
						args["max_width"] = options.MaxWidth
					}
					if options.MaxHeight != 0 {
						args["max_height"] = options.MaxHeight
					}
					if options.Quality != 0 {
						args["quality"] = options.Quality
					}
					if mode != "missing" {
						args["include_base64"] = mode == "true"
					}
					roi := &camera.ROI{X: 1, Y: 0, Width: 4, Height: 3}
					if tool == "analyze_camera_image" {
						args["histogram"], args["roi"] = true, roi
					}
					before := captures.Load()
					wire, result := cameraWireCall(t, handler, "same-frame", tool, args)
					if string(result["isError"]) == "true" || len(wire) > cameraMaxResponseBytes {
						t.Fatalf("failed or oversized response: %s", wire)
					}
					if captures.Load()-before != 1 {
						t.Fatal("tool did not capture exactly one frame")
					}
					var content []struct {
						Type string `json:"type"`
						Text string `json:"text"`
						Data []byte `json:"data"`
						MIME string `json:"mimeType"`
					}
					if err := json.Unmarshal(result["content"], &content); err != nil {
						t.Fatal(err)
					}
					if len(content) != 2 || content[0].Type != "text" || content[1].Type != "image" || content[1].MIME != "image/"+options.Format {
						t.Fatal("native image or metadata content changed")
					}
					var metadata map[string]json.RawMessage
					if err := json.Unmarshal(result["structuredContent"], &metadata); err != nil {
						t.Fatal(err)
					}
					var textMetadata, structuredMetadata any
					textErr := json.Unmarshal([]byte(content[0].Text), &textMetadata)
					structuredErr := json.Unmarshal(result["structuredContent"], &structuredMetadata)
					if textErr != nil || structuredErr != nil || !reflect.DeepEqual(structuredMetadata, textMetadata) {
						t.Fatal("text and structured metadata differ")
					}
					var snapshot cameraSnapshot
					if err := json.Unmarshal(result["structuredContent"], &snapshot); err != nil {
						t.Fatal(err)
					}
					delivered := content[1].Data
					want, mime, decoded, err := camera.Encode(sourceImage, options)
					if err != nil || !bytes.Equal(delivered, want) || mime != snapshot.MIME {
						t.Fatalf("size/quality encoding changed: %v", err)
					}
					if snapshot.Width != 6 || snapshot.Height != 3 || snapshot.SourceWidth != 12 || snapshot.SourceHeight != 6 ||
						snapshot.Bytes != len(delivered) || snapshot.SHA256 != fmt.Sprintf("%x", sha256.Sum256(delivered)) {
						t.Fatal("dimensions, byte count or SHA-256 do not describe the native full image")
					}
					if _, present := metadata["base64"]; present != (mode == "true") {
						t.Fatal("base64 must be omitted unless explicitly requested")
					}
					if mode == "true" {
						raw, err := base64.StdEncoding.DecodeString(snapshot.Base64)
						if err != nil || !bytes.Equal(raw, delivered) {
							t.Fatalf("Base64 differs from native image: %v", err)
						}
						config, _, err := image.DecodeConfig(bytes.NewReader(raw))
						if err != nil || config.Width != 6 || config.Height != 3 {
							t.Fatal("Base64 does not contain the full resized image")
						}
					}
					if tool == "analyze_camera_image" {
						expected, err := camera.Analyze(decoded, roi, true)
						if err != nil || snapshot.Metrics == nil || !reflect.DeepEqual(*snapshot.Metrics, expected) {
							t.Fatalf("ROI metrics differ from delivered image: %v", err)
						}
						total := 0
						for _, count := range snapshot.Metrics.Histogram {
							total += count
						}
						if len(snapshot.Metrics.Histogram) != 256 || total != 12 || snapshot.Metrics.Pixels != 12 {
							t.Fatal("histogram is not 256 bins for exactly the ROI")
						}
					} else if snapshot.Metrics != nil {
						t.Fatal("snapshot unexpectedly includes analysis")
					}
				})
			}
		}
	}
}

func TestCameraBase64WireSchemas(t *testing.T) {
	handler := cameraWireHandler(t, func(context.Context, camera.Config) ([]byte, error) {
		t.Fatal("listing schemas captured a frame")
		return nil, nil
	})
	_, result := cameraWireRequest(t, handler, "schemas", "tools/list", map[string]any{})
	var tools []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Annotations struct {
			ReadOnly bool `json:"readOnlyHint"`
		} `json:"annotations"`
		Input  map[string]any `json:"inputSchema"`
		Output map[string]any `json:"outputSchema"`
	}
	if err := json.Unmarshal(result["tools"], &tools); err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, tool := range tools {
		if tool.Name != "get_camera_snapshot" && tool.Name != "analyze_camera_image" {
			continue
		}
		checked++
		for _, test := range []struct {
			schema map[string]any
			field  string
			kind   string
		}{{tool.Input, "include_base64", "boolean"}, {tool.Output, "base64", "string"}} {
			properties := test.schema["properties"].(map[string]any)
			property, ok := properties[test.field].(map[string]any)
			if !ok || property["type"] != test.kind {
				t.Fatalf("%s: missing %s schema", tool.Name, test.field)
			}
			for _, required := range test.schema["required"].([]any) {
				if required == test.field {
					t.Fatalf("%s must be optional", test.field)
				}
			}
			if test.field == "include_base64" && property["default"] != false {
				t.Fatal("include_base64 schema must advertise default false")
			}
			if test.field == "base64" {
				if _, exists := property["default"]; exists {
					t.Fatal("output default would defeat omission")
				}
			}
		}
		if !tool.Annotations.ReadOnly || !strings.Contains(tool.Description, "include_base64") {
			t.Fatal("missing read-only annotation or compatibility description")
		}
	}
	if checked != 2 {
		t.Fatal("missing camera tools")
	}
}

func TestCameraBase64WireFailures(t *testing.T) {
	var captures atomic.Int32
	handler := cameraWireHandler(t, func(context.Context, camera.Config) ([]byte, error) {
		captures.Add(1)
		return nil, fmt.Errorf("offline rtsp://user:secret@192.168.1.2/cam?token=private")
	})
	for _, tool := range []string{"get_camera_snapshot", "analyze_camera_image"} {
		for _, tc := range []struct {
			id      string
			include any
			capture int32
			message string
		}{
			{"configured:missing", true, 0, "unknown camera ID"},
			{"configured:fixture", "true", 0, "boolean"},
			{"configured:fixture", true, 1, "configuration and reachability"},
		} {
			before := captures.Load()
			wire, result := cameraWireCall(t, handler, "error", tool, map[string]any{"camera_id": tc.id, "include_base64": tc.include})
			if string(result["isError"]) != "true" || !bytes.Contains(wire, []byte(tc.message)) ||
				captures.Load()-before != tc.capture {
				t.Fatalf("unexpected failure response or capture count: %s", wire)
			}
			for _, secret := range []string{"rtsp://", "secret", "192.168.1.2", "private"} {
				if bytes.Contains(wire, []byte(secret)) {
					t.Fatal("failure leaked camera credentials or source")
				}
			}
			if _, present := result["structuredContent"]; present {
				t.Fatal("error returned success-shaped metadata")
			}
		}
	}
}

func cameraNoisePNG(t *testing.T, side int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, side, side))
	rng := rand.New(rand.NewSource(42))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = byte(rng.Intn(256)), byte(rng.Intn(256)), byte(rng.Intn(256)), 255
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestCameraBase64WireResponseLimit(t *testing.T) {
	for _, side := range []int{1000, 1024} {
		source := cameraNoisePNG(t, side)
		var captures atomic.Int32
		handler := cameraWireHandler(t, func(context.Context, camera.Config) ([]byte, error) {
			captures.Add(1)
			return source, nil
		})
		for _, tool := range []string{"get_camera_snapshot", "analyze_camera_image"} {
			for _, tc := range []struct {
				include bool
				id      string
				fails   bool
			}{
				{false, "native", false},
				{true, "compatibility", side == 1024},
				{true, strings.Repeat("x", 700000), true},
				{true, strings.Repeat("<", 150000), true},
			} {
				before := captures.Load()
				args := map[string]any{"camera_id": "configured:fixture", "format": "png", "include_base64": tc.include}
				if tool == "analyze_camera_image" {
					args["histogram"] = true
				}
				wire, result := cameraWireCall(t, handler, tc.id, tool, args)
				if len(wire) > cameraMaxResponseBytes || captures.Load()-before != 1 {
					t.Fatal("wire response exceeded limit or capture was repeated")
				}
				if (string(result["isError"]) == "true") != tc.fails {
					t.Fatalf("side=%d include=%v id length=%d: unexpected limit outcome, %d wire bytes", side, tc.include, len(tc.id), len(wire))
				}
				if tc.fails {
					if !bytes.Contains(wire, []byte("12582912 bytes")) || !bytes.Contains(wire, []byte("reduce max_width")) {
						t.Fatal("limit error lacks ceiling or actionable size parameters")
					}
					if _, exists := result["structuredContent"]; exists {
						t.Fatal("oversized output was silently reduced")
					}
				}
			}
		}
	}
}

func TestCameraResponseLimitEncodedBoundary(t *testing.T) {
	// Include escaped text metadata and a string ID in the full envelope budget.
	ctx := context.WithValue(context.Background(), cameraResponseIDKey{}, json.RawMessage(`"boundary"`))
	frame := cameraSnapshot{MIME: "image/png", image: []byte{1, 2, 3}, Warnings: []string{`<quoted "warning">`}}
	result, _, err := cameraImageResult(frame, false)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "boundary", "result": result})
	if err != nil {
		t.Fatal(err)
	}
	// Find the last Base64 quantum that fits, then cross it by three raw bytes.
	padding := cameraMaxResponseBytes - len(wire) - 1
	frame.image = slices.Repeat([]byte{1, 2, 3}, 1+padding/4)
	result, _, err = cameraImageResult(frame, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkCameraResponseSize(ctx, result); err != nil {
		t.Fatal(err)
	}
	frame.image = append(frame.image, 1, 2, 3)
	result, _, err = cameraImageResult(frame, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkCameraResponseSize(ctx, result); err == nil {
		t.Fatal("accepted the first Base64 quantum beyond the full response budget")
	}
}
