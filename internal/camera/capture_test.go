package camera

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConfigurationSecurity(t *testing.T) {
	for _, raw := range []string{
		"http://192.168.1.1/cam", "file:///etc/passwd", "rtsp://127.0.0.1/cam",
		"rtsp://169.254.169.254/cam", "rtsp://8.8.8.8/cam", "rtsp://camera.local/cam",
		"rtsp://[::1]/cam", "rtsp://[::ffff:192.168.1.1]/cam",
		"rtsp://192.168.1.1/cam?url=http://secret", "rtsp://192.168.1.1:0/cam",
		"rtsp://192.168.1.1/cam\n", "rtsp://192.168.1.1/cam#fragment",
	} {
		if err := (Config{ID: "test", RTSPURL: raw}).Validate(); err == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
	for _, raw := range []string{"rtsp://192.168.1.10:8554/cam", "rtsp://user:secret@[fd00::1]:8554/cam"} {
		if err := (Config{ID: "test", RTSPURL: raw}).Validate(); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "cameras.json")
	for _, body := range []string{
		`[{"id":"a","rtsp_url":"rtsp://192.168.1.2/cam"},{"id":"a","rtsp_url":"rtsp://192.168.1.3/cam"}]`,
		`[{"id":"a","rtsp_url":"rtsp://192.168.1.2/cam","typo":true}]`,
		`[] {}`, `[] garbage`, strings.Repeat(" ", 65537),
	} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(path); err == nil {
			t.Fatalf("accepted invalid config %q", body[:min(100, len(body))])
		}
	}
	if err := os.WriteFile(path, []byte(`[{"id":"station","rtsp_url":"rtsp://192.168.1.2/cam","decode":"bt709_limited"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil || len(cfg) != 1 || cfg[0].Decode != "bt709_limited" {
		t.Fatalf("valid config: %v %v", cfg, err)
	}
}

func TestBoundedSubprocessOutput(t *testing.T) {
	if os.Getenv("CAMERA_OUTPUT_LIMIT_HELPER") == "1" {
		os.Stdout.Write(bytes.Repeat([]byte{1}, MaxBytes+65536))
		os.Exit(0)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestBoundedSubprocessOutput$")
	cmd.Env = append(os.Environ(), "CAMERA_OUTPUT_LIMIT_HELPER=1")
	var output boundedBuffer
	cmd.Stdout = &output
	if err := cmd.Run(); err == nil {
		t.Fatal("subprocess stdout bypassed the encoded capture limit")
	}
	if output.Len() > MaxBytes {
		t.Fatalf("buffer grew beyond capture limit: %d", output.Len())
	}
}

func TestRTSPDefaultPortControls(t *testing.T) {
	local, _ := url.Parse("rtsp://127.0.0.1:12345/cam")
	for _, registered := range []string{"rtsp://192.168.1.2/cam", "rtsp://192.168.1.2:554/cam"} {
		from, _ := url.Parse(registered)
		for _, control := range []string{"rtsp://192.168.1.2/cam/track1", "rtsp://192.168.1.2:554/cam/track1"} {
			got, err := controlURL(control, from, local)
			if err != nil || got != "rtsp://127.0.0.1:12345/cam/track1" {
				t.Fatalf("equivalent authority %s / %s: %s %v", registered, control, got, err)
			}
			body := "v=0\r\na=control:" + control + "\r\n"
			input := fmt.Sprintf("RTSP/1.0 200 OK\r\nContent-Base: %s\r\nContent-Length: %d\r\n\r\n%s", control, len(body), body)
			var output bytes.Buffer
			relayMessages(&output, strings.NewReader(input), from, local, false)
			if strings.Contains(output.String(), "192.168.1.2") || !strings.Contains(output.String(), "a=control:rtsp://127.0.0.1:12345/cam/track1") {
				t.Fatalf("equivalent SDP authority rejected: %s", output.String())
			}
		}
		for _, foreign := range []string{"rtsp://192.168.1.2:555/cam", "rtsp://192.168.1.3:554/cam"} {
			if _, err := controlURL(foreign, from, local); err == nil {
				t.Fatalf("accepted foreign control %s", foreign)
			}
		}
	}
}

func TestRTSPIPv6ControlEquivalence(t *testing.T) {
	local, _ := url.Parse("rtsp://127.0.0.1:12345/cam")
	for _, registered := range []string{"rtsp://[fd00:0:0:0:0:0:0:1]:8554/cam", "rtsp://[fd00::1]:8554/cam"} {
		from, _ := url.Parse(registered)
		for _, control := range []string{"rtsp://[fd00::1]:8554/cam/track1", "rtsp://[fd00:0:0:0:0:0:0:1]:8554/cam/track1"} {
			got, err := controlURL(control, from, local)
			if err != nil || got != "rtsp://127.0.0.1:12345/cam/track1" {
				t.Fatalf("equivalent IPv6 control %s / %s: %s %v", registered, control, got, err)
			}
			body := "v=0\r\na=control:" + control + "\r\n"
			input := fmt.Sprintf("RTSP/1.0 200 OK\r\nContent-Base: %s\r\nContent-Length: %d\r\n\r\n%s", control, len(body), body)
			var output bytes.Buffer
			relayMessages(&output, strings.NewReader(input), from, local, false)
			if strings.Contains(output.String(), "fd00") || !strings.Contains(output.String(), "a=control:rtsp://127.0.0.1:12345/cam/track1") {
				t.Fatalf("equivalent IPv6 SDP control rejected: %s", output.String())
			}
		}
		for _, foreign := range []string{"rtsp://[fd00::2]:8554/cam", "rtsp://[fd00::1]:8555/cam"} {
			if _, err := controlURL(foreign, from, local); err == nil {
				t.Fatalf("foreign IPv6 control accepted: %s", foreign)
			}
		}
	}
}

func TestRTSPRelayRestrictions(t *testing.T) {
	remote, _ := url.Parse("rtsp://192.168.1.2:8554/cam")
	local, _ := url.Parse("rtsp://127.0.0.1:12345/cam")
	for _, input := range []string{
		"RTSP/1.0 302 Found\r\nLocation: rtsp://169.254.169.254/secret\r\n\r\n",
		"RTSP/1.0 200 OK\r\nContent-Base: rtsp://8.8.8.8/cam\r\n\r\n",
		"RTSP/1.0 200 OK\r\nContent-Length: 1048577\r\n\r\n",
		strings.Repeat("A", 8193),
	} {
		var dst bytes.Buffer
		err := relayMessages(&dst, strings.NewReader(input), remote, local, false)
		if err == nil || dst.Len() != 0 {
			t.Fatalf("forwarded unsafe response: %q, %v", dst.String(), err)
		}
	}
	for _, control := range []string{"rtsp://169.254.169.254/secret", "http://192.168.1.2:8554/cam", "//8.8.8.8/cam", "file:/etc/passwd", "\\\\8.8.8.8", "rtsp://user:secret@192.168.1.2:8554/cam"} {
		body := "v=0\r\na=control:" + control + "\r\n"
		input := fmt.Sprintf("RTSP/1.0 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
		var dst bytes.Buffer
		if err := relayMessages(&dst, strings.NewReader(input), remote, local, false); err == nil || dst.Len() != 0 {
			t.Fatalf("forwarded foreign SDP %q", control)
		}
	}
	body := "v=0\r\na=control:rtsp://192.168.1.2:8554/cam/track1\r\n"
	input := fmt.Sprintf("RTSP/1.0 200 OK\r\nContent-Base: rtsp://192.168.1.2:8554/cam/\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
	var dst bytes.Buffer
	relayMessages(&dst, strings.NewReader(input), remote, local, false)
	if strings.Contains(dst.String(), "192.168.1.2") || !strings.Contains(dst.String(), "a=control:rtsp://127.0.0.1:12345/cam/track1") {
		t.Fatalf("controls not pinned: %s", dst.String())
	}
	dst.Reset()
	if err := relayMessages(&dst, strings.NewReader("SET_PARAMETER rtsp://127.0.0.1:12345/cam RTSP/1.0\r\n\r\n"), local, remote, true); err == nil || dst.Len() != 0 {
		t.Fatal("camera setting write forwarded")
	}
	rtp := []byte{'$', 0, 0, 3, 1, 2, 3}
	dst.Reset()
	relayMessages(&dst, bytes.NewReader(rtp), remote, local, false)
	if !bytes.Equal(dst.Bytes(), rtp) {
		t.Fatal("interleaved RTP changed")
	}
}

func TestRelayCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	relay, err := newRTSPRelay(ctx, "rtsp://192.168.1.2/cam")
	if err != nil {
		t.Fatal(err)
	}
	dialStarted := make(chan struct{})
	relay.dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
		close(dialStarted)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	go relay.run()
	conn, err := net.Dial("tcp", relay.listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	<-dialStarted
	cancel()
	select {
	case <-relay.done:
	case <-time.After(time.Second):
		t.Fatal("relay ignored cancellation")
	}
	relay.close()
}

func TestFFmpegCancellationAndRedaction(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("FFmpeg not installed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	_, err := Capture(ctx, Config{ID: "test", RTSPURL: "rtsp://user:secret@192.168.1.2:8554/cam"})
	if err == nil || !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "secret") || time.Since(start) > time.Second {
		t.Fatalf("capture cancellation/redaction: %v", err)
	}
}

func TestFFmpegCancellationDuringCapture(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("FFmpeg not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cfg := Config{ID: "test", RTSPURL: "rtsp://user:secret@192.168.1.2/cam"}
	relay, err := newRTSPRelay(ctx, cfg.RTSPURL)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	relay.dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	finished := make(chan error, 1)
	go func() {
		_, err := captureViaRelay(ctx, cfg, relay)
		finished <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("FFmpeg did not initiate bounded capture")
	}
	cancel()
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "secret") {
			t.Fatalf("capture cancellation: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("FFmpeg/relay not terminated after cancellation")
	}
}

func TestFFmpegSingleFrameThroughPinnedRelay(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("FFmpeg not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	encoded, err := exec.CommandContext(ctx, "ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=white:size=16x16",
		"-frames:v", "1", "-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency", "-f", "h264", "pipe:1").Output()
	if err != nil {
		t.Fatalf("H264 fixture encoder: %v", err)
	}
	encoded = bytes.ReplaceAll(encoded, []byte{0, 0, 0, 1}, []byte{0, 0, 1})
	var nals [][]byte
	for _, nal := range bytes.Split(encoded, []byte{0, 0, 1}) {
		if len(nal) > 0 {
			nals = append(nals, nal)
		}
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(8 * time.Second))
		reader := bufio.NewReader(conn)
		for {
			start, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			seq := ""
			for {
				line, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				if strings.HasPrefix(line, "CSeq:") {
					seq = strings.TrimSpace(strings.TrimPrefix(line, "CSeq:"))
				}
				if line == "\r\n" {
					break
				}
			}
			method := strings.Fields(start)[0]
			body := ""
			headers := "Session: fixture\r\n"
			switch method {
			case "OPTIONS":
				headers += "Public: OPTIONS, DESCRIBE, SETUP, PLAY, TEARDOWN\r\n"
			case "DESCRIBE":
				body = "v=0\r\no=- 0 0 IN IP4 192.168.1.2\r\ns=Fixture\r\nc=IN IP4 192.168.1.2\r\nt=0 0\r\nm=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=control:rtsp://192.168.1.2:8554/cam/track1\r\n"
				headers += "Content-Type: application/sdp\r\nContent-Base: rtsp://192.168.1.2:8554/cam/\r\n"
			case "SETUP":
				headers += "Transport: RTP/AVP/TCP;unicast;interleaved=0-1\r\n"
			}
			fmt.Fprintf(conn, "RTSP/1.0 200 OK\r\nCSeq: %s\r\n%sContent-Length: %d\r\n\r\n%s", seq, headers, len(body), body)
			if method == "PLAY" {
				sequence := uint16(0)
				for frame := 0; frame < 60; frame++ {
					for i, nal := range nals {
						packet := make([]byte, 12+len(nal))
						packet[0], packet[1] = 0x80, 96
						if i == len(nals)-1 {
							packet[1] |= 0x80
						}
						binary.BigEndian.PutUint16(packet[2:], sequence)
						binary.BigEndian.PutUint32(packet[4:], uint32(frame*3600))
						binary.BigEndian.PutUint32(packet[8:], 12345)
						sequence++
						copy(packet[12:], nal)
						header := []byte{'$', 0, 0, 0}
						binary.BigEndian.PutUint16(header[2:], uint16(len(packet)))
						if _, err := conn.Write(append(header, packet...)); err != nil {
							return
						}
					}
					time.Sleep(10 * time.Millisecond)
				}
				return
			}
		}
	}()
	cfg := Config{ID: "test", RTSPURL: "rtsp://192.168.1.2:8554/cam", Decode: "bt709_limited"}
	relay, err := newRTSPRelay(ctx, cfg.RTSPURL)
	if err != nil {
		t.Fatal(err)
	}
	relay.dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", listener.Addr().String())
	}
	data, err := captureViaRelay(ctx, cfg, relay)
	if err != nil {
		t.Fatal(err)
	}
	img, err := Decode(data)
	if err != nil || img.Bounds().Dx() != 16 || img.Bounds().Dy() != 16 {
		t.Fatalf("captured fixture: %v %v", img, err)
	}
	m, err := Analyze(img, nil, false)
	if err != nil || m.Luminance.Mean != 255 {
		t.Fatalf("decoded reference: %v %v", m.Luminance, err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("RTSP fixture connection not released")
	}
}

func TestFFmpegBT709LimitedRange(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("FFmpeg not installed")
	}
	// Planar YUV420 BT.709 black and white reference values. The same scale
	// conversion used by Capture must expand limited-range exactly once.
	for _, reference := range []struct {
		y, u, v byte
		rgb     [3]float64
	}{
		{16, 128, 128, [3]float64{0, 0, 0}},
		{235, 128, 128, [3]float64{255, 255, 255}},
		{63, 102, 240, [3]float64{255, 0, 0}},
		{173, 42, 26, [3]float64{0, 255, 0}},
		{32, 240, 118, [3]float64{0, 0, 255}},
	} {
		cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "rawvideo", "-pixel_format", "yuv420p", "-video_size", "4x4",
			"-i", "pipe:0", "-frames:v", "1", "-vf", decodeFilter(Config{Decode: "bt709_limited"}), "-pix_fmt", "rgb24", "-c:v", "png", "-f", "image2pipe", "pipe:1")
		input := append(bytes.Repeat([]byte{reference.y}, 16), bytes.Repeat([]byte{reference.u}, 4)...)
		input = append(input, bytes.Repeat([]byte{reference.v}, 4)...)
		cmd.Stdin = bytes.NewReader(input)
		data, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		img, err := Decode(data)
		if err != nil {
			t.Fatal(err)
		}
		m, err := Analyze(img, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		for i, expected := range reference.rgb {
			if math.Abs(m.RGB[i].Mean-expected) > 2 {
				t.Fatalf("BT709 reference %+v channel %d -> %v", reference, i, m.RGB[i].Mean)
			}
		}
		if reference.y == 16 && m.Luminance.Mean != 0 || reference.y == 235 && m.Luminance.Mean != 255 {
			t.Fatalf("BT709 black/white not full range: %+v -> %v", reference, m.Luminance.Mean)
		}
	}
}
