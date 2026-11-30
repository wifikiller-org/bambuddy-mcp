package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

const projectUploadLimit = 700 << 10
const projectBinaryLimit = 4 << 20
const projectAttachmentLimit = 16 << 20

type projectUpload struct {
	Filename string      `json:"filename,omitempty" jsonschema:"Safe basename with file extension. Defaults to the ChatGPT attachment filename when provided."`
	Base64   string      `json:"base64,omitempty" jsonschema:"Standard base64 bytes without a data URL; decoded maximum 700 KiB"`
	File     *OpenAIFile `json:"file,omitempty" jsonschema:"ChatGPT-authorized attachment, alternative to base64"`
}
type projectCoverUpload struct {
	projectID
	projectUpload
	ExpectedFilename *string `json:"expected_filename,omitempty" jsonschema:"Optional precondition. Use the current filename, or an empty string to require no cover."`
}
type projectCoverDelete struct {
	projectID
	Filename string `json:"filename" jsonschema:"Exact current cover filename from get_project"`
}

func projectSafeName(name string) bool {
	return name != "" && name != "." && name != ".." && len(name) <= 255 && strings.TrimSpace(name) == name && !strings.ContainsAny(name, "/\\:") && strings.IndexFunc(name, unicode.IsControl) < 0
}

func projectAttachmentSchema(tool *mcp.Tool) {
	tool.Meta = mcp.Meta{"openai/fileParams": []string{"file"}}
}

func (u *projectUpload) decode(ctx context.Context, attachmentLimit int64) ([]byte, error) {
	if u.File != nil && u.Filename == "" {
		u.Filename = u.File.FileName
	}
	if !projectSafeName(u.Filename) {
		return nil, fmt.Errorf("invalid filename")
	}
	if u.File != nil {
		if u.Base64 != "" || u.File.FileID == "" {
			return nil, fmt.Errorf("provide exactly one valid file reference or base64 payload")
		}
		return downloadChatFileLimited(ctx, u.File.DownloadURL, attachmentLimit)
	}
	if len(u.Base64) > base64.StdEncoding.EncodedLen(projectUploadLimit) {
		return nil, fmt.Errorf("upload exceeds 700 KiB")
	}
	data, err := base64.StdEncoding.Strict().DecodeString(u.Base64)
	if err != nil || len(data) == 0 || len(data) > projectUploadLimit {
		return nil, fmt.Errorf("invalid base64 or upload size")
	}
	return data, nil
}

func coverType(name string, data []byte) (string, error) {
	expected := map[string]string{".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".gif": "image/gif", ".webp": "image/webp"}[strings.ToLower(path.Ext(name))]
	if expected == "" || http.DetectContentType(data) != expected {
		return "", fmt.Errorf("cover extension and image signature must match (JPEG, PNG, GIF, WebP)")
	}
	return expected, nil
}

func projectBinary(data []byte, name, mediaType string) map[string]any {
	out := map[string]any{"filename": name, "mime_type": mediaType, "size": len(data), "sha256": fmt.Sprintf("%x", sha256.Sum256(data))}
	if len(data) <= projectBinaryLimit {
		out["base64"] = base64.StdEncoding.EncodeToString(data)
	}
	return out
}

func registerProjectMedia(s *mcp.Server, c *bambuddy.Client) {
	registerProjectTool(s, "get_project_cover", "Download the native project's single cover as base64. The same image is used as its preview.", true, false, func(ctx context.Context, in projectID) (any, error) {
		record, err := projectGet(ctx, c, in.ProjectID)
		if err != nil {
			return nil, err
		}
		name := projectValue[string](record, "cover_image_filename")
		if name == "" {
			return map[string]any{"exists": false}, nil
		}
		data, err := c.Binary(ctx, nativePath(in.ProjectID)+"/cover-image", projectBinaryLimit)
		if err != nil {
			return nil, err
		}
		mediaType, err := coverType(name, data)
		if err != nil {
			return nil, err
		}
		return projectBinary(data, name, mediaType), nil
	})
	registerProjectTool(s, "set_project_cover", "Upload or replace the single native cover. Pass JPEG, PNG, GIF or WebP via a ChatGPT attachment (4 MiB) or base64 (700 KiB).", false, true, func(ctx context.Context, in projectCoverUpload) (any, error) {
		before, err := projectGet(ctx, c, in.ProjectID)
		if err != nil {
			return nil, err
		}
		if in.ExpectedFilename != nil && projectValue[string](before, "cover_image_filename") != *in.ExpectedFilename {
			return nil, fmt.Errorf("current cover filename does not match precondition")
		}
		data, err := in.decode(ctx, projectBinaryLimit)
		if err != nil {
			return nil, err
		}
		mediaType, err := coverType(in.Filename, data)
		if err != nil {
			return nil, err
		}
		path := nativePath(in.ProjectID) + "/cover-image"
		var ack struct {
			Filename string `json:"filename"`
		}
		writeErr := c.Multipart(ctx, path, in.Filename, mediaType, data, &ack)
		got, err := projectGet(ctx, c, in.ProjectID)
		if writeErr == nil && err == nil && (ack.Filename == "" || projectValue[string](got, "cover_image_filename") != ack.Filename) {
			err = fmt.Errorf("cover filename differs")
		}
		if writeErr == nil && err == nil {
			var downloaded []byte
			downloaded, err = c.Binary(ctx, path, projectBinaryLimit)
			if err == nil && !bytes.Equal(data, downloaded) {
				err = fmt.Errorf("cover bytes differ")
			}
		}
		return projectEvidence(in.ProjectID, got, errors.Join(writeErr, err)), nil
	}, projectAttachmentSchema)
	registerProjectTool(s, "remove_project_cover", "Remove the single cover after verifying its exact filename. Verify absence by reading the project again.", false, true, func(ctx context.Context, in projectCoverDelete) (any, error) {
		before, err := projectGet(ctx, c, in.ProjectID)
		if err != nil {
			return nil, err
		}
		if in.Filename == "" || projectValue[string](before, "cover_image_filename") != in.Filename {
			return nil, fmt.Errorf("current cover filename does not match")
		}
		_, writeErr := c.JSON(ctx, "DELETE", nativePath(in.ProjectID)+"/cover-image", nil)
		after, err := projectGet(ctx, c, in.ProjectID)
		if err == nil {
			err = projectMatches(after, map[string]any{"cover_image_filename": nil})
		}
		return projectEvidence(in.ProjectID, after, errors.Join(writeErr, err)), nil
	})
}
