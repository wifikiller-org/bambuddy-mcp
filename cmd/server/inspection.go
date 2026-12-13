package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image/png"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type PreviewData struct {
	MIMEType string `json:"mime_type"`
	Base64   string `json:"base64"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
}

func registerInspection(s *mcp.Server, c *bambuddy.Client) {
	registerGeometry(s, c)
	registerInstanceLayout(s, c)
	registerPlateLayout(s, c)
	mcp.AddTool(s, &mcp.Tool{Name: "get_plate_preview", Description: "Return embedded PNG plate preview as structured base64 and MCP image content. Not a layer rendering."}, func(ctx context.Context, _ *mcp.CallToolRequest, in Preview) (*mcp.CallToolResult, PreviewData, error) {
		if in.Plate < 1 {
			return nil, PreviewData{}, fmt.Errorf("invalid plate")
		}
		b, e := c.Download(ctx, in.ID)
		if e != nil {
			return nil, PreviewData{}, e
		}
		p, e := analysis.Member(b, fmt.Sprintf("Metadata/plate_%d.png", in.Plate), 512<<10)
		if e != nil {
			return nil, PreviewData{}, e
		}
		cfg, e := png.DecodeConfig(bytes.NewReader(p))
		if e != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 2048 || cfg.Height > 2048 {
			return nil, PreviewData{}, fmt.Errorf("invalid or oversized PNG")
		}
		v := PreviewData{"image/png", base64.StdEncoding.EncodeToString(p), cfg.Width, cfg.Height}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.ImageContent{Data: p, MIMEType: "image/png"}}}, v, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "inspect_model_settings", Description: "Read explicit Bambu object/part metadata and plates plus recorded setting provenance. For sliced exports without model objects, return read-only historical identity evidence from model, slice-report, plate JSON and G-code markers. Profile defaults and per-object effective slicer values stay unknown without independent evidence."}, func(ctx context.Context, _ *mcp.CallToolRequest, in ID) (*mcp.CallToolResult, analysis.ModelSettings, error) {
		b, e := c.Download(ctx, in.ID)
		if e != nil {
			return nil, analysis.ModelSettings{}, e
		}
		v, e := analysis.ReadInspectableModelSettings(b)
		return nil, v, e
	})
	mcp.AddTool(s, &mcp.Tool{Name: "compare_model_settings", Description: "Compare explicit object/part settings and plates by exact IDs, with original/result recorded setting provenance. Not a geometry or per-object effective slice comparison."}, func(ctx context.Context, _ *mcp.CallToolRequest, in Compare) (*mcp.CallToolResult, analysis.ModelComparison, error) {
		a, e := c.Download(ctx, in.Original)
		if e != nil {
			return nil, analysis.ModelComparison{}, e
		}
		x, e := analysis.ReadModelSettings(a)
		if e != nil {
			return nil, analysis.ModelComparison{}, e
		}
		b, e := c.Download(ctx, in.Result)
		if e != nil {
			return nil, analysis.ModelComparison{}, e
		}
		y, e := analysis.ReadModelSettings(b)
		if e != nil {
			return nil, analysis.ModelComparison{}, e
		}
		return nil, analysis.CompareModels(x, y), nil
	})
}
