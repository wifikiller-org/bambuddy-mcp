package camera

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const Timeout = 20 * time.Second

type Config struct {
	ID                   string  `json:"id"`
	Name                 string  `json:"name"`
	PrinterID            int     `json:"printer_id,omitempty"`
	RTSPURL              string  `json:"rtsp_url,omitempty"`
	Width                int     `json:"width,omitempty"`
	Height               int     `json:"height,omitempty"`
	FPS                  float64 `json:"fps,omitempty"`
	Codec                string  `json:"codec,omitempty"`
	Decode               string  `json:"decode,omitempty"`
	SharedAccessVerified bool    `json:"shared_access_verified,omitempty"`
}

var identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

func (c Config) Validate() error {
	if !identifier.MatchString(c.ID) || c.PrinterID < 0 || len(c.Name) > 128 || strings.ContainsAny(c.Name, "\r\n") || c.Width < 0 || c.Width > MaxSide || c.Height < 0 || c.Height > MaxSide || c.FPS < 0 || c.FPS > 240 || len(c.Codec) > 32 {
		return fmt.Errorf("invalid camera configuration")
	}
	if c.RTSPURL == "" {
		return fmt.Errorf("configured cameras require an RTSP URL")
	}
	if c.Decode != "" && c.Decode != "auto" && c.Decode != "bt709_limited" {
		return fmt.Errorf("decode must be auto or bt709_limited")
	}
	u, err := url.Parse(c.RTSPURL)
	if err != nil || u.Scheme != "rtsp" || u.Opaque != "" || u.Fragment != "" || u.RawQuery != "" || len(c.RTSPURL) > 2048 || strings.ContainsAny(c.RTSPURL, "\r\n\x00") {
		return fmt.Errorf("camera RTSP URL must be a private LAN literal address without query or fragment")
	}
	ip, err := netip.ParseAddr(u.Hostname())
	// Literal RFC1918/ULA addresses avoid DNS rebinding, .local failures and
	// requests to loopback, link-local metadata or public Internet services.
	if err != nil || !ip.IsPrivate() || ip.Is4In6() || ip.Zone() != "" {
		return fmt.Errorf("camera RTSP URL requires a private LAN literal IP address")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("invalid camera RTSP port")
		}
	}
	return nil
}

func LoadConfig(path string) ([]Config, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("cannot open MCP_CAMERAS_FILE")
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, (64<<10)+1))
	if err != nil || len(raw) == 0 || len(raw) > 64<<10 {
		return nil, fmt.Errorf("camera configuration must be a nonempty JSON array of at most 64 KiB")
	}
	var configs []Config
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&configs); err != nil || configs == nil || len(configs) > 32 {
		return nil, fmt.Errorf("invalid camera configuration JSON (maximum 32 cameras)")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("trailing camera configuration")
	}
	seen := map[string]bool{}
	printers := map[int]bool{}
	for _, cfg := range configs {
		if cfg.Validate() != nil || seen[cfg.ID] || (cfg.PrinterID > 0 && printers[cfg.PrinterID]) {
			return nil, fmt.Errorf("invalid or duplicate configured camera; check IDs and private RTSP addresses")
		}
		seen[cfg.ID] = true
		printers[cfg.PrinterID] = true
	}
	return configs, nil
}

// Capture never invokes a shell, stores recordings or returns FFmpeg stderr
// (which can contain credentials). Only operator-configured addresses enter argv.
func Capture(ctx context.Context, cfg Config) ([]byte, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	relay, err := newRTSPRelay(ctx, cfg.RTSPURL)
	if err != nil {
		return nil, err
	}
	return captureViaRelay(ctx, cfg, relay)
}

func captureViaRelay(ctx context.Context, cfg Config, relay *rtspRelay) ([]byte, error) {
	go relay.run()
	defer relay.close()
	cmd := frameCommand(ctx, cfg, relay.local.String())
	var output boundedBuffer
	cmd.Stdout = &output
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("camera capture cancelled or timed out: %w", ctx.Err())
		}
		return nil, fmt.Errorf("camera capture failed; check FFmpeg installation and configured RTSP reachability")
	}
	return output.Bytes(), nil
}

func frameCommand(ctx context.Context, cfg Config, input string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-hide_banner", "-loglevel", "error", "-nostdin",
		"-filter_threads", "1",
		"-protocol_whitelist", "rtsp,tcp", "-rtsp_transport", "tcp",
		"-timeout", "15000000", "-threads", "1",
		"-analyzeduration", "1000000", "-probesize", "1048576",
		"-max_alloc", "67108864", "-max_pixels", strconv.Itoa(MaxPixels), "-i", input,
		"-map", "0:v:0", "-an", "-sn", "-dn", "-frames:v", "1",
		"-threads", "1", "-vf", decodeFilter(cfg),
		"-pix_fmt", "rgb24", "-c:v", "png", "-f", "image2pipe", "pipe:1")
	cmd.Env = []string{"LC_ALL=C"}
	return cmd
}

func decodeFilter(cfg Config) string {
	filter := "scale=w='min(1920,iw)':h='min(1080,ih)':force_original_aspect_ratio=decrease:out_range=full:flags=bilinear+accurate_rnd+full_chroma_int"
	if cfg.Decode == "bt709_limited" {
		filter += ":in_range=limited:in_color_matrix=bt709"
	}
	return filter
}
