package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
	"github.com/wifikiller-org/bambuddy-mcp/internal/camera"
)

func cameraTestImage(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 12, 6))
	for y := 0; y < 6; y++ {
		for x := 0; x < 12; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x * 20), uint8(y * 40), 64, 255})
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestCameraMCPNativeImageAndSameFrameMetrics(t *testing.T) {
	data := cameraTestImage(t)
	var snapshots atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "shared-key" {
			t.Error("API key not shared")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/printers/":
			fmt.Fprint(w, `[{"id":7,"name":"rtsp://secret:password@camera","external_camera_enabled":true,"external_camera_url":"rtsp://secret:password@192.168.1.3/live"}]`)
		case "GET /api/v1/settings/":
			fmt.Fprint(w, `{"camera_light_mode":"off"}`)
		case "GET /api/v1/printers/7/camera/snapshot":
			if r.URL.Query().Get("token") != "private-token" {
				w.WriteHeader(401)
				return
			}
			snapshots.Add(1)
			w.Write(data)
		case "POST /api/v1/printers/camera/stream-token":
			fmt.Fprint(w, `{"token":"private-token"}`)
		default:
			t.Errorf("unexpected camera request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	s := mcp.NewServer(&mcp.Implementation{Name: "camera-test", Version: "1"}, nil)
	registerCameras(s, newCameraService(bambuddy.New(upstream.URL, "shared-key"), nil))
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "camera-test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	list, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_cameras", Arguments: map[string]any{}})
	if err != nil || list.IsError {
		t.Fatalf("discovery: %v %v", list, err)
	}
	raw, _ := json.Marshal(list)
	if strings.Contains(string(raw), "password") || strings.Contains(string(raw), "rtsp://") || !strings.Contains(string(raw), "bambuddy:7:external") {
		t.Fatalf("unsafe or missing discovery: %s", raw)
	}
	for _, format := range []string{"png", "jpeg"} {
		response, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "analyze_camera_image", Arguments: map[string]any{
			"camera_id": "bambuddy:7:external", "format": format, "max_width": 6, "histogram": true,
			"roi": map[string]any{"x": 1, "y": 0, "width": 4, "height": 3},
		}})
		if err != nil || response.IsError {
			t.Fatalf("analysis: %v %v", response, err)
		}
		var delivered []byte
		for _, content := range response.Content {
			if image, ok := content.(*mcp.ImageContent); ok {
				delivered = image.Data
				if image.MIMEType != "image/"+format {
					t.Fatalf("wrong MIME: %s", image.MIMEType)
				}
			}
		}
		if len(delivered) == 0 {
			t.Fatal("missing native MCP image content")
		}
		raw, _ := json.Marshal(response.StructuredContent)
		var result cameraSnapshot
		if err := json.Unmarshal(raw, &result); err != nil {
			t.Fatal(err)
		}
		if result.Width != 6 || result.Height != 3 || result.SHA256 != camera.Hash(delivered) || result.SourceWidth != 12 || result.SourceHeight != 6 || result.ReceivedAt == "" || result.SourceTime != nil {
			t.Fatalf("frame evidence: %+v", result)
		}
		img, err := camera.Decode(delivered)
		if err != nil {
			t.Fatal(err)
		}
		expected, err := camera.Analyze(img, &camera.ROI{X: 1, Width: 4, Height: 3}, true)
		if err != nil || result.Metrics == nil {
			t.Fatal("missing same-frame metrics")
		}
		gotJSON, _ := json.Marshal(result.Metrics)
		wantJSON, _ := json.Marshal(expected)
		if !bytes.Equal(gotJSON, wantJSON) {
			t.Fatalf("metrics do not describe delivered %s: %s != %s", format, gotJSON, wantJSON)
		}
	}
	if snapshots.Load() != 2 {
		t.Fatalf("analysis captured more than once: %d", snapshots.Load())
	}
	for _, args := range []map[string]any{
		{"camera_id": "http://169.254.169.254"},
		{"camera_id": "bambuddy:7:external/../stop"},
		{"camera_id": "bambuddy:8:external"},
		{"camera_id": "bambuddy:7:external", "roi": map[string]any{"x": -1, "y": 0, "width": 1, "height": 1}},
		{"camera_id": "bambuddy:7:external", "max_width": 5000},
	} {
		response, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "analyze_camera_image", Arguments: args})
		if err == nil && !response.IsError {
			t.Fatalf("accepted invalid request: %v", args)
		}
	}
	if snapshots.Load() != 2 {
		t.Fatal("invalid ID/options triggered capture")
	}
	status, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "get_camera_status", Arguments: map[string]any{"camera_id": "bambuddy:7:external"}})
	if err != nil || status.IsError {
		t.Fatalf("status: %v %v", status, err)
	}
	measured := status.StructuredContent.(map[string]any)["data"].(map[string]any)["measured"].(map[string]any)
	if measured["reachable"] != true || measured["width"] != float64(12) || measured["height"] != float64(6) || measured["fps"] != nil || measured["codec"] != nil || measured["source_timestamp"] != nil || measured["first_frame_latency_ms"] == nil {
		t.Fatalf("invented or missing measurements: %v", measured)
	}
	snapshot, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "get_camera_snapshot", Arguments: map[string]any{"camera_id": "bambuddy:7:external", "format": "png"}})
	if err != nil || snapshot.IsError {
		t.Fatalf("snapshot: %v %v", snapshot, err)
	}
	if _, ok := snapshot.Content[1].(*mcp.ImageContent); !ok {
		t.Fatal("snapshot missing native MCP image")
	}
	if snapshots.Load() != 4 {
		t.Fatalf("status and snapshot should each capture once, got %d", snapshots.Load())
	}
}

func TestNativeCameraGuardAndPermissionFallback(t *testing.T) {
	data := cameraTestImage(t)
	for _, tc := range []struct {
		name        string
		mode        string
		snapshot    int
		tokenStatus int
		viewStatus  int
		fallback    bool
	}{
		{"native preferred", "off", 200, 200, 200, false},
		{"native absent", "off", 404, 200, 200, true},
		{"native offline", "off", 503, 200, 200, true},
		{"light all", "all", 200, 200, 200, true},
		{"light unknown", "", 200, 200, 200, true},
		{"native forbidden", "off", 403, 200, 200, false},
		{"token forbidden", "off", 401, 403, 200, false},
		{"fallback view forbidden", "all", 200, 200, 403, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			captures, nativeCalls := 0, 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/settings/":
					if tc.mode == "" {
						fmt.Fprint(w, `{}`)
					} else {
						fmt.Fprintf(w, `{"camera_light_mode":%q}`, tc.mode)
					}
				case "/api/v1/printers/7/camera/snapshot":
					nativeCalls++
					w.WriteHeader(tc.snapshot)
					if tc.snapshot == 200 {
						w.Write(data)
					}
				case "/api/v1/printers/camera/stream-token":
					w.WriteHeader(tc.tokenStatus)
					fmt.Fprint(w, `{"token":"test"}`)
				case "/api/v1/printers/7/camera/status":
					w.WriteHeader(tc.viewStatus)
					fmt.Fprint(w, `{"active":true}`)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer upstream.Close()
			service := newCameraService(bambuddy.New(upstream.URL, "key"), nil)
			service.capture = func(context.Context, camera.Config) ([]byte, error) { captures++; return data, nil }
			cfg := camera.Config{ID: "test", RTSPURL: "rtsp://192.168.1.2/cam"}
			_, err := service.frame(context.Background(), cameraRecord{ID: "bambuddy:7:external", Native: true, PrinterID: 7, config: &cfg}, camera.Options{Format: "png"})
			if (captures > 0) != tc.fallback {
				t.Fatalf("fallback calls=%d err=%v", captures, err)
			}
			if tc.mode != "off" && nativeCalls != 0 {
				t.Fatal("native snapshot could change light")
			}
			if (tc.snapshot == 403 || tc.tokenStatus == 403 || tc.viewStatus == 403) && err == nil {
				t.Fatal("permission denial hidden")
			}
		})
	}
}

func TestCameraConcurrencyCancellationAndInvalidFrames(t *testing.T) {
	service := newCameraService(bambuddy.New("http://unused", "key"), nil)
	cfg := camera.Config{ID: "test", RTSPURL: "rtsp://user:secret@192.168.1.2/cam"}
	r := cameraRecord{ID: "configured:test", config: &cfg}
	started := make(chan struct{}, 2)
	service.capture = func(ctx context.Context, _ camera.Config) ([]byte, error) {
		started <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { _, err := service.frame(ctx, r, camera.Options{}); finished <- err }()
	}
	<-started
	<-started
	if _, err := service.frame(context.Background(), r, camera.Options{}); err == nil || !strings.Contains(err.Error(), "concurrency") {
		t.Fatalf("unbounded concurrency: %v", err)
	}
	cancel()
	for i := 0; i < 2; i++ {
		select {
		case err := <-finished:
			if err == nil || strings.Contains(err.Error(), "secret") {
				t.Fatalf("unsafe cancellation: %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("capture ignored cancellation")
		}
	}
	for _, raw := range [][]byte{[]byte("invalid image"), make([]byte, camera.MaxBytes+1)} {
		service.capture = func(context.Context, camera.Config) ([]byte, error) { return raw, nil }
		if _, err := service.frame(context.Background(), r, camera.Options{}); err == nil {
			t.Fatal("invalid/oversized capture accepted")
		}
	}
	service.capture = func(context.Context, camera.Config) ([]byte, error) {
		return nil, fmt.Errorf("offline rtsp://user:secret@192.168.1.2/cam")
	}
	if _, err := service.frame(context.Background(), r, camera.Options{}); err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "192.168") {
		t.Fatalf("capture error leaked source: %v", err)
	}
}
