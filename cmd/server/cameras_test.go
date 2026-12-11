package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand"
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
	if measured["reachable"] != true || measured["width"] != json.Number("12") || measured["height"] != json.Number("6") || measured["fps"] != nil || measured["codec"] != nil || measured["source_timestamp"] != nil || measured["first_frame_latency_ms"] == nil || measured["received_at"] == nil || measured["received_at"] == "" {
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
		name           string
		mode           string
		snapshot       int
		tokenStatus    int
		viewStatus     int
		fallback       bool
		settingsDenied bool
		active         string
		shared         bool
	}{
		{name: "native preferred", mode: "off", snapshot: 200, tokenStatus: 200, viewStatus: 200},
		{name: "native absent", mode: "off", snapshot: 404, tokenStatus: 200, viewStatus: 200, fallback: true, active: "false"},
		{name: "native offline", mode: "off", snapshot: 503, tokenStatus: 200, viewStatus: 200, fallback: true, active: "false"},
		{name: "light all", mode: "all", snapshot: 200, tokenStatus: 200, viewStatus: 200, fallback: true, active: "false"},
		{name: "light unknown", snapshot: 200, tokenStatus: 200, viewStatus: 200, fallback: true, active: "false"},
		{name: "native forbidden", mode: "off", snapshot: 403, tokenStatus: 200, viewStatus: 200},
		{name: "token forbidden", mode: "off", snapshot: 401, tokenStatus: 403, viewStatus: 200},
		{name: "fallback view forbidden", mode: "all", snapshot: 200, tokenStatus: 200, viewStatus: 403},
		{name: "active single-reader refused", mode: "off", snapshot: 503, tokenStatus: 200, viewStatus: 200, active: "true"},
		{name: "unknown viewer state refused", mode: "off", snapshot: 503, tokenStatus: 200, viewStatus: 200},
		{name: "verified shared active fallback", mode: "off", snapshot: 503, tokenStatus: 200, viewStatus: 200, fallback: true, active: "true", shared: true},
		{name: "settings denial camera allowed", settingsDenied: true, snapshot: 200, tokenStatus: 200, viewStatus: 200, fallback: true, active: "false"},
		{name: "settings denial camera denied", settingsDenied: true, snapshot: 200, tokenStatus: 200, viewStatus: 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			captures, nativeCalls := 0, 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/settings/":
					if tc.settingsDenied {
						w.WriteHeader(403)
						return
					}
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
					if tc.active == "" {
						fmt.Fprint(w, `{}`)
					} else {
						fmt.Fprintf(w, `{"active":%s}`, tc.active)
					}
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer upstream.Close()
			service := newCameraService(bambuddy.New(upstream.URL, "key"), nil)
			service.capture = func(context.Context, camera.Config) ([]byte, error) { captures++; return data, nil }
			cfg := camera.Config{ID: "test", RTSPURL: "rtsp://192.168.1.2/cam", SharedAccessVerified: tc.shared}
			_, err := service.frame(context.Background(), cameraRecord{ID: "bambuddy:7:external", Native: true, PrinterID: 7, config: &cfg}, camera.Options{Format: "png"})
			if (captures > 0) != tc.fallback {
				t.Fatalf("fallback calls=%d err=%v", captures, err)
			}
			if (tc.mode != "off" || tc.settingsDenied) && nativeCalls != 0 {
				t.Fatal("native snapshot could change light")
			}
			if (tc.snapshot == 403 || tc.tokenStatus == 403 || tc.viewStatus == 403) && err == nil {
				t.Fatal("permission denial hidden")
			}
			if !tc.fallback && tc.snapshot != 200 && err == nil {
				t.Fatal("unsafe fallback refusal not reported")
			}
		})
	}
}

func TestCameraConcurrencyCancellationAndInvalidFrames(t *testing.T) {
	service := newCameraService(bambuddy.New("http://unused", "key"), nil)
	cfg := camera.Config{ID: "test", RTSPURL: "rtsp://user:secret@192.168.1.2/cam", SharedAccessVerified: true}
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

func cameraTestSession(t *testing.T, service *cameraService) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	server := mcp.NewServer(&mcp.Implementation{Name: "camera-regression", Version: "1"}, nil)
	registerCameras(server, service)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "camera-regression", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func TestStandaloneCamerasSurviveNativeDiscoveryFailure(t *testing.T) {
	data := cameraTestImage(t)
	for _, status := range []int{403, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			requests := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				if r.URL.Path != "/api/v1/printers/" {
					t.Errorf("unexpected request %s", r.URL.Path)
				}
				w.WriteHeader(status)
			}))
			defer upstream.Close()
			service := newCameraService(bambuddy.New(upstream.URL, "key"), []camera.Config{
				{ID: "standalone", RTSPURL: "rtsp://192.168.1.2/cam", SharedAccessVerified: true},
				{ID: "associated", PrinterID: 7, RTSPURL: "rtsp://192.168.1.3/cam", SharedAccessVerified: true},
			})
			captures := 0
			service.capture = func(context.Context, camera.Config) ([]byte, error) { captures++; return data, nil }
			r, err := service.resolve(context.Background(), "configured:standalone")
			if err != nil || r.ID != "configured:standalone" || requests != 0 {
				t.Fatalf("standalone resolution contacted BamBuddy: %+v %v, requests=%d", r, err, requests)
			}
			cs := cameraTestSession(t, service)
			listed, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_cameras", Arguments: map[string]any{}})
			if err != nil || listed.IsError {
				t.Fatalf("standalone listing: %v %v", listed, err)
			}
			out := listed.StructuredContent.(map[string]any)["data"].(map[string]any)
			rows := out["cameras"].([]any)
			if len(rows) != 1 || rows[0].(map[string]any)["camera_id"] != "configured:standalone" || !strings.Contains(out["native_discovery_error"].(string), fmt.Sprint(status)) {
				t.Fatalf("standalone camera hidden or native failure omitted: %v", out)
			}
			before := requests
			for _, name := range []string{"get_camera_snapshot", "get_camera_status", "analyze_camera_image"} {
				result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: map[string]any{"camera_id": "configured:standalone"}})
				if err != nil || result.IsError {
					t.Fatalf("%s without native discovery: %v %v", name, result, err)
				}
			}
			if requests != before || captures != 3 {
				t.Fatalf("standalone tools depend on native access: requests=%d captures=%d", requests, captures)
			}
			for _, id := range []string{"configured:associated", "bambuddy:7:external"} {
				if _, err := service.resolve(context.Background(), id); err == nil {
					t.Fatalf("associated camera bypassed native visibility: %s", id)
				}
			}
			if captures != 3 {
				t.Fatal("associated camera captured without native visibility")
			}
			service.configs[0].SharedAccessVerified = false
			r, err = service.resolve(context.Background(), "configured:standalone")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := service.captureFrame(context.Background(), r); err == nil || captures != 3 {
				t.Fatal("standalone unverified single-reader endpoint was captured")
			}
		})
	}
}

func TestCameraStatusDoesNotEncodeDeliveryImage(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	rng := rand.New(rand.NewSource(42))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = uint8(rng.Intn(256)), uint8(rng.Intn(256)), uint8(rng.Intn(256)), 255
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	data := encoded.Bytes()
	decoded, err := camera.Decode(data)
	if err != nil {
		t.Fatalf("valid bounded native JPEG: %v", err)
	}
	if _, _, _, err := camera.Encode(decoded, camera.Options{Format: "png"}); err == nil {
		t.Fatal("regression fixture does not exceed PNG delivery limit")
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/printers/":
			fmt.Fprint(w, `[{"id":7}]`)
		case "/api/v1/settings/":
			fmt.Fprint(w, `{"camera_light_mode":"off"}`)
		case "/api/v1/printers/7/camera/snapshot":
			w.Write(data)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	cs := cameraTestSession(t, newCameraService(bambuddy.New(upstream.URL, "key"), nil))
	result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_camera_status", Arguments: map[string]any{"camera_id": "bambuddy:7:internal"}})
	if err != nil || result.IsError {
		t.Fatalf("status: %v %v", result, err)
	}
	out := result.StructuredContent.(map[string]any)["data"].(map[string]any)
	measured := out["measured"].(map[string]any)
	if measured["reachable"] != true || measured["width"] != json.Number("1920") || measured["height"] != json.Number("1080") || out["error"] != "" {
		t.Fatalf("delivery PNG limit marked valid native capture unreachable: %v", out)
	}
}

func TestStaleCameraFallbackDoesNotHideHealthyCameras(t *testing.T) {
	for _, printers := range []string{
		`[{"id":7,"external_camera_enabled":false},{"id":8}]`,
		`[{"id":7,"external_camera_enabled":true,"external_camera_url":""},{"id":8}]`,
		`[{"id":8}]`,
	} {
		t.Run(printers, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/printers/" {
					t.Errorf("unexpected request %s", r.URL.Path)
					w.WriteHeader(404)
					return
				}
				fmt.Fprint(w, printers)
			}))
			defer upstream.Close()
			service := newCameraService(bambuddy.New(upstream.URL, "key"), []camera.Config{
				{ID: "stale", PrinterID: 7, RTSPURL: "rtsp://192.168.1.2/cam"},
				{ID: "standalone", RTSPURL: "rtsp://192.168.1.3/cam", SharedAccessVerified: true},
			})
			rows, err := service.discover(context.Background())
			if err != nil || len(rows) < 2 {
				t.Fatalf("stale registration aborted discovery: %+v %v", rows, err)
			}
			r, err := service.resolve(context.Background(), "bambuddy:8:internal")
			if err != nil || r.config != nil || !r.Native {
				t.Fatalf("healthy camera hidden or misassociated: %+v %v", r, err)
			}
			if _, err := service.resolve(context.Background(), "configured:standalone"); err != nil {
				t.Fatalf("standalone camera hidden: %v", err)
			}
			if _, err := service.resolve(context.Background(), "bambuddy:7:external"); err == nil {
				t.Fatal("stale external ID resolved")
			}
			for _, row := range rows {
				if row.PrinterID == 7 && (row.config != nil || row.Fallback) {
					t.Fatal("stale fallback attached to internal camera")
				}
			}
		})
	}
}

func TestUnsharedCameraSourceRejectsOverlappingCaptures(t *testing.T) {
	data := cameraTestImage(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/settings/":
			fmt.Fprint(w, `{"camera_light_mode":"off"}`)
		case "/api/v1/printers/7/camera/snapshot", "/api/v1/printers/8/camera/snapshot":
			w.WriteHeader(503)
		case "/api/v1/printers/7/camera/status", "/api/v1/printers/8/camera/status":
			fmt.Fprint(w, `{"active":false}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	service := newCameraService(bambuddy.New(upstream.URL, "key"), nil)
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	var captures atomic.Int32
	service.capture = func(ctx context.Context, _ camera.Config) ([]byte, error) {
		captures.Add(1)
		select {
		case started <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		select {
		case <-release:
			return data, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	cfg := camera.Config{ID: "first", RTSPURL: "rtsp://192.168.1.2/cam"}
	alias := camera.Config{ID: "alias", RTSPURL: "rtsp://192.168.1.2:554/cam"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan error, 1)
	first := cameraRecord{ID: "bambuddy:7:external", Native: true, PrinterID: 7, config: &cfg}
	go func() { _, err := service.captureFrame(ctx, first); finished <- err }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("initial capture did not start")
	}
	second := cameraRecord{ID: "bambuddy:8:external", Native: true, PrinterID: 8, config: &alias}
	_, err := service.captureFrame(context.Background(), second)
	if err == nil || !strings.Contains(err.Error(), "already in progress") || captures.Load() != 1 {
		t.Fatalf("overlapping alias capture opened RTSP: %v, captures=%d", err, captures.Load())
	}
	cancel()
	select {
	case err := <-finished:
		if err == nil {
			t.Fatal("initial capture cancellation lost")
		}
	case <-time.After(time.Second):
		t.Fatal("initial capture did not cancel")
	}
	service.capture = func(context.Context, camera.Config) ([]byte, error) {
		captures.Add(1)
		return data, nil
	}
	if _, err := service.captureFrame(context.Background(), second); err != nil || captures.Load() != 2 {
		t.Fatalf("cancelled capture retained source exclusion: %v", err)
	}
	service.capture = func(context.Context, camera.Config) ([]byte, error) {
		return nil, fmt.Errorf("offline")
	}
	if _, err := service.captureFrame(context.Background(), first); err == nil {
		t.Fatal("offline capture succeeded")
	}
	service.capture = func(context.Context, camera.Config) ([]byte, error) { return data, nil }
	if _, err := service.captureFrame(context.Background(), second); err != nil {
		t.Fatalf("successful or failed capture retained source exclusion: %v", err)
	}
}

func TestFailedCameraStatusHasNoFrameReceiptTime(t *testing.T) {
	for _, state := range []string{"offline", "permission", "busy"} {
		t.Run(state, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/printers/":
					fmt.Fprint(w, `[{"id":7}]`)
				case "/api/v1/settings/":
					fmt.Fprint(w, `{"camera_light_mode":"off"}`)
				case "/api/v1/printers/7/camera/snapshot":
					if state == "permission" {
						w.WriteHeader(403)
					} else {
						w.WriteHeader(503)
					}
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer upstream.Close()
			service := newCameraService(bambuddy.New(upstream.URL, "key"), nil)
			if state == "busy" {
				service.slots <- struct{}{}
				service.slots <- struct{}{}
			}
			cs := cameraTestSession(t, service)
			result, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_camera_status", Arguments: map[string]any{"camera_id": "bambuddy:7:internal"}})
			if err != nil || result.IsError {
				t.Fatalf("status: %v %v", result, err)
			}
			out := result.StructuredContent.(map[string]any)["data"].(map[string]any)
			measured := out["measured"].(map[string]any)
			if measured["reachable"] != false || measured["received_at"] != nil || measured["width"] != nil || measured["first_frame_latency_ms"] != nil || out["error"] == "" {
				t.Fatalf("failed capture contains frame evidence: %v", out)
			}
		})
	}
}
func TestCameraLightGuardCancellationDoesNotFallBack(t *testing.T) {
	started := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/settings/" {
			t.Errorf("cancellation triggered another upstream request: %s", r.URL.Path)
			w.WriteHeader(500)
			return
		}
		close(started)
		<-r.Context().Done()
	}))
	defer upstream.Close()
	service := newCameraService(bambuddy.New(upstream.URL, "key"), nil)
	service.capture = func(context.Context, camera.Config) ([]byte, error) {
		t.Error("cancelled light guard triggered RTSP fallback")
		return nil, context.Canceled
	}
	cfg := camera.Config{ID: "test", RTSPURL: "rtsp://192.168.1.2/cam", SharedAccessVerified: true}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		_, err := service.captureFrame(ctx, cameraRecord{Native: true, PrinterID: 7, config: &cfg})
		finished <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("light guard request not started")
	}
	cancel()
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("light guard lost cancellation: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("light guard ignored cancellation")
	}
}
