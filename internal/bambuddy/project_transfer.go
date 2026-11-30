package bambuddy

import (
	"bytes"
	"context"
	"encoding/json"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
)

func (c *Client) Binary(ctx context.Context, path string, limit int64) ([]byte, error) {
	return c.request(ctx, http.MethodGet, path, "", nil, limit)
}

func (c *Client) Multipart(ctx context.Context, path, name, contentType string, data []byte, out any) error {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	headers := make(textproto.MIMEHeader)
	headers.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": "file", "filename": name}))
	headers.Set("Content-Type", contentType)
	part, err := writer.CreatePart(headers)
	if err != nil {
		return err
	}
	if _, err = part.Write(data); err != nil {
		return err
	}
	if err = writer.Close(); err != nil {
		return err
	}
	raw, err := c.request(ctx, http.MethodPost, path, writer.FormDataContentType(), &body, 4<<20)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
