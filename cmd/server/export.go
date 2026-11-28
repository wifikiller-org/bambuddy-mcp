package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

const type3MF = "model/3mf"
const resourceMax = 4 << 20

func canonicalFileID(raw string) (int, error) {
	id, err := strconv.Atoi(raw)
	if err != nil || id < 1 || strconv.Itoa(id) != raw {
		return 0, fmt.Errorf("invalid library file ID")
	}
	return id, nil
}

func exportName(ctx context.Context, c *bambuddy.Client, id int) (string, error) {
	if id < 1 {
		return "", fmt.Errorf("invalid library file ID")
	}
	var file struct {
		ID       int    `json:"id"`
		Filename string `json:"filename"`
	}
	if err := c.DecodeJSON(ctx, "GET", fmt.Sprintf("/library/files/%d", id), nil, &file); err != nil {
		return "", err
	}
	name := file.Filename
	if file.ID != id || len(name) > 255 || !strings.HasSuffix(strings.ToLower(name), ".3mf") || strings.ContainsAny(name, "/\\\r\n\x00") {
		return "", fmt.Errorf("invalid managed 3MF metadata")
	}
	return name, nil
}

func registerExport(s *mcp.Server, c *bambuddy.Client) {
	const prefix = "bambuddy://library/"
	s.AddResourceTemplate(&mcp.ResourceTemplate{Name: "Managed 3MF", URITemplate: prefix + "{id}", MIMEType: type3MF, Description: "Authenticated 3MF resource, maximum 4 MiB."}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		raw, ok := strings.CutPrefix(req.Params.URI, prefix)
		if !ok {
			return nil, fmt.Errorf("unsupported resource")
		}
		id, err := canonicalFileID(raw)
		if err != nil {
			return nil, err
		}
		if _, err = exportName(ctx, c, id); err != nil {
			return nil, err
		}
		b, err := c.DownloadLimited(ctx, id, resourceMax)
		if err != nil {
			return nil, err
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: type3MF, Blob: b}}}, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "export_3mf", Description: "Read managed library 3MF filename, MIME, byte size and SHA-256. Returns an MCP resource link for files up to 4 MiB and an authenticated HTTP path for all files up to 64 MiB. Resource handling depends on the client.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, _ *mcp.CallToolRequest, in ID) (*mcp.CallToolResult, Output, error) {
		name, err := exportName(ctx, c, in.ID)
		if err != nil {
			return nil, Output{}, err
		}
		b, err := c.Download(ctx, in.ID)
		if err != nil {
			return nil, Output{}, err
		}
		result := &mcp.CallToolResult{}
		output := map[string]any{"filename": name, "mime_type": type3MF, "size": len(b), "sha256": fmt.Sprintf("%x", sha256.Sum256(b)), "authenticated_http_path": fmt.Sprintf("/files/%d", in.ID)}
		if len(b) <= resourceMax {
			uri := prefix + strconv.Itoa(in.ID)
			output["resource_uri"] = uri
			metadata, err := json.Marshal(Output{output})
			if err != nil {
				return nil, Output{}, err
			}
			result.Content = []mcp.Content{&mcp.TextContent{Text: string(metadata)}, &mcp.ResourceLink{URI: uri, Name: name, MIMEType: type3MF}}
		}
		return result, Output{output}, nil
	})
}

func serveExport(c *bambuddy.Client, w http.ResponseWriter, r *http.Request) {
	id, err := canonicalFileID(r.PathValue("id"))
	if err != nil {
		http.Error(w, "invalid ID", 400)
		return
	}
	name, err := exportName(r.Context(), c, id)
	if err != nil {
		http.Error(w, "download unavailable", 502)
		return
	}
	b, err := c.Download(r.Context(), id)
	if err != nil {
		http.Error(w, "download failed", 502)
		return
	}
	w.Header().Set("Content-Type", type3MF)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(b)
}
