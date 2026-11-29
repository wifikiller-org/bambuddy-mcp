package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type OpenAIFile struct {
	DownloadURL string `json:"download_url"`
	FileID      string `json:"file_id"`
	MimeType    string `json:"mime_type,omitempty"`
	FileName    string `json:"file_name,omitempty"`
}
type ImportInput struct {
	FolderTarget
	File         OpenAIFile `json:"file"`
	Name         string     `json:"name,omitempty"`
	ExpectedSHA  string     `json:"expected_sha256,omitempty" jsonschema:"Optional SHA-256 from the source export"`
	ExpectedSize *int       `json:"expected_size,omitempty" jsonschema:"Optional byte count from the source export"`
}

func allowedFileHost(host string) bool {
	switch strings.ToLower(host) {
	case "files.oaiusercontent.com",
		"oaisdmntprdenmarkeast.blob.core.windows.net",
		"sdmntprdenmarkeast.oaiusercontent.com":
		return true
	default:
		return false
	}
}

func allowedFileURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.User == nil && u.Fragment == "" &&
		allowedFileHost(u.Hostname()) && (u.Port() == "" || u.Port() == "443")
}

func publicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(ip)
}

func downloadChatFile(ctx context.Context, raw string) ([]byte, error) {
	return downloadChatFileLimited(ctx, raw, bambuddy.MaxFile)
}

func downloadChatFileLimited(ctx context.Context, raw string, limit int64) ([]byte, error) {
	if !allowedFileURL(raw) {
		u, err := url.Parse(raw)
		if err == nil && u.Hostname() != "" {
			return nil, fmt.Errorf("unsupported file download origin (scheme=%q, host=%q, port=%q)", u.Scheme, u.Hostname(), u.Port())
		}
		return nil, fmt.Errorf("unsupported or missing file download origin")
	}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil || !allowedFileHost(host) || port != "443" {
				return nil, fmt.Errorf("invalid download destination")
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, fmt.Errorf("file host lookup failed")
			}
			d := net.Dialer{Timeout: 10 * time.Second}
			for _, ip := range ips {
				if !publicIP(ip) {
					continue
				}
				conn, err := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if err == nil {
					return conn, nil
				}
			}
			return nil, fmt.Errorf("file host unavailable")
		},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		DisableCompression:    true,
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, fmt.Errorf("invalid file reference")
	}
	res, err := client.Do(req)
	if err != nil {
		slog.Warn("3mf download", "stage", "transport_failed")
		return nil, fmt.Errorf("file download failed")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		slog.Warn("3mf download", "stage", "http_rejected", "status", res.StatusCode)
		return nil, fmt.Errorf("file download HTTP %d", res.StatusCode)
	}
	return readFileDownload(res.Body, res.ContentLength, limit)
}

func readFileDownload(body io.Reader, contentLength, limit int64) ([]byte, error) {
	if contentLength > limit {
		return nil, fmt.Errorf("file exceeds %d bytes", limit)
	}
	b, err := io.ReadAll(io.LimitReader(body, limit+1))
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("file exceeds %d bytes", limit)
	}
	if contentLength >= 0 && int64(len(b)) != contentLength {
		return nil, fmt.Errorf("file download length mismatch: received %d of %d bytes", len(b), contentLength)
	}
	if err != nil {
		return nil, fmt.Errorf("file download interrupted")
	}
	if len(b) == 0 {
		return nil, fmt.Errorf("file download is empty")
	}
	return b, nil
}

func registerImport(s *mcp.Server, c *bambuddy.Client) {
	registerImportTool(s, c, downloadChatFile)
}

func registerImportTool(s *mcp.Server, c *bambuddy.Client, download func(context.Context, string) ([]byte, error)) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "import_3mf",
		Description: "Import a ChatGPT-authorized 3MF file into the BamBuddy library. Creates a library file; does not slice or print. Maximum 64 MiB. Optional name overrides the file name. Optional exact folder_id selects the version folder. Verifies the saved name, folder and bytes.",
		Meta:        mcp.Meta{"openai/fileParams": []string{"file"}},
		Annotations: &mcp.ToolAnnotations{DestructiveHint: new(bool), OpenWorldHint: new(bool)},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in ImportInput) (*mcp.CallToolResult, Output, error) {
		started := time.Now()
		host := ""
		if u, err := url.Parse(in.File.DownloadURL); err == nil {
			host = u.Hostname()
		}
		slog.Info("3mf import", "stage", "received", "has_file_id", in.File.FileID != "", "has_download_url", in.File.DownloadURL != "", "has_filename", in.File.FileName != "", "host", host, "origin_allowed", allowedFileURL(in.File.DownloadURL))
		name := in.Name
		if name == "" {
			name = in.File.FileName
		}
		if name == "" || !strings.HasSuffix(strings.ToLower(name), ".3mf") || strings.ContainsAny(name, "/\\\r\n") || in.File.FileID == "" {
			slog.Warn("3mf import", "stage", "reference_rejected")
			return nil, Output{}, fmt.Errorf("valid 3MF filename and file reference required")
		}
		if in.ExpectedSize != nil && (*in.ExpectedSize < 1 || *in.ExpectedSize > bambuddy.MaxFile) {
			return nil, Output{}, fmt.Errorf("expected_size must be between 1 and %d bytes", bambuddy.MaxFile)
		}
		if in.ExpectedSHA != "" {
			if decoded, err := hex.DecodeString(in.ExpectedSHA); err != nil || len(decoded) != sha256.Size {
				return nil, Output{}, fmt.Errorf("expected_sha256 must be a 64-digit hex digest")
			}
		}
		slog.Info("3mf import", "stage", "download_started")
		b, err := download(ctx, in.File.DownloadURL)
		if err != nil {
			slog.Warn("3mf import", "stage", "download_failed", "elapsed_ms", time.Since(started).Milliseconds())
			return nil, Output{}, err
		}
		if in.ExpectedSize != nil && len(b) != *in.ExpectedSize {
			return nil, Output{}, fmt.Errorf("received %d bytes, expected %d", len(b), *in.ExpectedSize)
		}
		if in.ExpectedSHA != "" && !strings.EqualFold(digest(b), in.ExpectedSHA) {
			return nil, Output{}, fmt.Errorf("received file SHA-256 differs from expected_sha256")
		}
		slog.Info("3mf import", "stage", "download_completed", "bytes", len(b), "elapsed_ms", time.Since(started).Milliseconds())
		if _, err = analysis.Member(b, "[Content_Types].xml", 1<<20); err != nil {
			slog.Warn("3mf import", "stage", "package_rejected")
			return nil, Output{}, fmt.Errorf("invalid 3MF package")
		}
		if _, err = analysis.Member(b, "3D/3dmodel.model", 32<<20); err != nil {
			slog.Warn("3mf import", "stage", "model_rejected")
			return nil, Output{}, fmt.Errorf("missing or oversized 3MF model")
		}
		slog.Info("3mf import", "stage", "upload_started")
		v, err := uploadVerified(ctx, c, 0, name, b, in.FolderID)
		if err != nil {
			slog.Warn("3mf import", "stage", "upload_failed", "elapsed_ms", time.Since(started).Milliseconds())
		} else {
			slog.Info("3mf import", "stage", "upload_completed", "elapsed_ms", time.Since(started).Milliseconds())
		}
		return nil, Output{v}, err
	})
}
