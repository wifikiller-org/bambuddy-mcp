package bambuddy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/wifikiller-org/bambuddy-mcp/internal/limits"
	"io"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

const MaxFile = 64 << 20

type Client struct {
	Base, Key   string
	HTTP        *http.Client
	presetWrite *presetWriteAuth
}

func New(base, key string) *Client {
	return &Client{Base: strings.TrimRight(base, "/"), Key: key, HTTP: &http.Client{Timeout: 90 * time.Second, CheckRedirect: refuseRedirect}}
}

func refuseRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

type HTTPError struct {
	Method, Path string
	Status       int
}

func (e *HTTPError) Error() string {
	hint := map[int]string{
		401: "check the configured BamBuddy API key",
		403: "check the endpoint's API-key permissions",
		404: "check the resource ID and BamBuddy endpoint availability",
		422: "check the request against the BamBuddy OpenAPI schema",
	}[e.Status]
	if hint != "" {
		hint = ": " + hint
	}
	return fmt.Sprintf("BamBuddy HTTP %d (%s %s)%s", e.Status, e.Method, strings.SplitN(e.Path, "?", 2)[0], hint)
}

type sizedBody struct {
	io.Reader
	size int64
}

func (c *Client) request(ctx context.Context, method, path, kind string, body io.Reader, limit int64) ([]byte, error) {
	return request(ctx, c.HTTP, c.Base, method, path, kind, body, limit, "X-API-Key", c.Key)
}

func request(ctx context.Context, client *http.Client, base, method, path, kind string, body io.Reader, limit int64, header, credential string) ([]byte, error) {
	req, e := http.NewRequestWithContext(ctx, method, base+"/api/v1"+path, body)
	if e != nil {
		return nil, e
	}
	if sized, ok := body.(*sizedBody); ok {
		req.ContentLength = sized.size
	}
	if header != "" {
		req.Header.Set(header, credential)
	}
	if kind != "" {
		req.Header.Set("Content-Type", kind)
	}
	res, e := client.Do(req)
	if e != nil {
		return nil, e
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, &HTTPError{Method: method, Path: path, Status: res.StatusCode}
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("BamBuddy HTTP response: read at least %d bytes, limit %d bytes", len(b), limit)
	}
	return b, e
}
func (c *Client) JSON(ctx context.Context, method, path string, input any) (any, error) {
	var out any
	err := c.DecodeJSON(ctx, method, path, input, &out)
	return out, err
}

func (c *Client) DecodeJSON(ctx context.Context, method, path string, input, out any) error {
	var body io.Reader
	if input != nil {
		b, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	b, err := c.request(ctx, method, path, "application/json", body, 4<<20)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

// Bytes performs an authenticated GET for a binary resource such as an
// archive 3MF or image. The response is bounded by limit.
func (c *Client) Bytes(ctx context.Context, path string, limit int64) ([]byte, error) {
	if !strings.HasPrefix(path, "/") || limit < 1 {
		return nil, fmt.Errorf("invalid binary request")
	}
	return c.request(ctx, "GET", path, "", nil, limit)
}

func (c *Client) Download(ctx context.Context, id int) ([]byte, error) {
	return c.DownloadLimited(ctx, id, limits.Archive.Value())
}
func (c *Client) DownloadLimited(ctx context.Context, id int, limit int64) ([]byte, error) {
	if id < 1 {
		return nil, fmt.Errorf("invalid file ID")
	}
	b, err := c.request(ctx, "GET", fmt.Sprintf("/library/files/%d/download", id), "", nil, limit)
	if err != nil {
		return nil, fmt.Errorf("3MF download for Library ID %d (archive ceiling: %s): %w", id, limits.Archive.Env, err)
	}
	return b, nil
}
func (c *Client) Upload(ctx context.Context, name string, data []byte) (any, error) {
	return c.UploadToFolder(ctx, name, data, nil)
}
func (c *Client) UploadToFolder(ctx context.Context, name string, data []byte, folder *int) (any, error) {
	path := "/library/files"
	if folder != nil {
		if *folder < 1 {
			return nil, fmt.Errorf("invalid folder ID")
		}
		path += fmt.Sprintf("?folder_id=%d", *folder)
	}
	if int64(len(data)) > limits.Archive.Value() || len(data) == 0 || filepath.Base(name) != name || strings.ContainsAny(name, "\\\r\n") || !strings.HasSuffix(strings.ToLower(name), ".3mf") {
		return nil, fmt.Errorf("invalid 3MF name or size")
	}
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	if _, e := w.CreateFormFile("file", name); e != nil {
		return nil, e
	}
	headerLen := b.Len()
	if e := w.Close(); e != nil {
		return nil, e
	}
	framing := b.Bytes()
	body := &sizedBody{Reader: io.MultiReader(bytes.NewReader(framing[:headerLen]), bytes.NewReader(data), bytes.NewReader(framing[headerLen:])), size: int64(len(framing) + len(data))}
	raw, e := c.request(ctx, "POST", path, w.FormDataContentType(), body, 4<<20)
	if e != nil {
		return nil, e
	}
	var out any
	e = json.Unmarshal(raw, &out)
	return out, e
}
