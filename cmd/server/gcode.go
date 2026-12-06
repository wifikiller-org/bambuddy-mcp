package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
	"strconv"
)

type GcodeInput struct {
	ID        int              `json:"id"`
	Plate     int              `json:"plate"`
	Layer     int              `json:"layer,omitempty"`
	Travel    bool             `json:"travel,omitempty"`
	ColorMode string           `json:"color_mode,omitempty"`
	View      *analysis.Bounds `json:"view,omitempty"`
}
type LayerImage struct {
	PreviewData
	Stats           analysis.LayerStat `json:"stats"`
	UnsupportedArcs int                `json:"unsupported_arc_moves_on_plate"`
	Legend          map[string]string  `json:"legend"`
	View            analysis.Bounds    `json:"view"`
}

func registerGcode(s *mcp.Server, c *bambuddy.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "get_layer_statistics", Description: "Analyze Bambu G-code layer markers and XY paths including supported I/J arcs on one sliced plate. Separates confirmed model, support/interface, brim and explicit raft features, reports first model extrusion Z, and marks raft/support ambiguity. Marker layers include additional support layers; not a print safety validation."}, func(ctx context.Context, _ *mcp.CallToolRequest, in GcodeInput) (*mcp.CallToolResult, analysis.LayerReport, error) {
		b, e := c.Download(ctx, in.ID)
		if e != nil {
			return nil, analysis.LayerReport{}, e
		}
		g, e := analysis.PlateGcode(b, in.Plate)
		if e != nil {
			return nil, analysis.LayerReport{}, e
		}
		r, _, e := analysis.ParseLayers(ctx, g, 0)
		return nil, r, e
	})
	mcp.AddTool(s, &mcp.Tool{Name: "get_layer_preview", Description: "Render one-based Bambu G-code layer as a cropped XY centerline PNG with feature, filament or commanded speed colors, optional fixed XY viewport in mm and travel paths. Supported XY I/J arcs are rendered; unsupported arcs are counted and omitted."}, func(ctx context.Context, _ *mcp.CallToolRequest, in GcodeInput) (*mcp.CallToolResult, LayerImage, error) {
		if in.Layer < 1 {
			return nil, LayerImage{}, fmt.Errorf("positive layer required")
		}
		b, e := c.Download(ctx, in.ID)
		if e != nil {
			return nil, LayerImage{}, e
		}
		g, e := analysis.PlateGcode(b, in.Plate)
		if e != nil {
			return nil, LayerImage{}, e
		}
		r, p, e := analysis.ParseLayers(ctx, g, in.Layer)
		if e != nil {
			return nil, LayerImage{}, e
		}
		opt := analysis.RenderOptions{Travel: in.Travel, Mode: in.ColorMode, View: in.View}
		legend := map[string]string{"blue": "model", "green": "support", "dark_green": "support interface", "purple": "explicit raft base", "light_purple": "explicit raft interface", "orange": "brim/other", "gray": "travel"}
		if in.ColorMode == "filament" {
			raw, err := analysis.Member(b, "Metadata/project_settings.config", 8<<20)
			if err != nil {
				return nil, LayerImage{}, err
			}
			var cfg struct {
				Colors []string `json:"filament_colour"`
			}
			if err = json.Unmarshal(raw, &cfg); err != nil {
				return nil, LayerImage{}, err
			}
			opt.ToolColors = map[string]string{}
			legend = map[string]string{"travel": "gray", "unknown_tool": "gray"}
			for i, col := range cfg.Colors {
				k := strconv.Itoa(i)
				opt.ToolColors[k] = col
				legend["T"+k] = col
			}
		} else if in.ColorMode == "speed" {
			legend = map[string]string{"speed": "commanded feed rate, blue 0 to red 300 mm/s; clamped", "travel": "gray"}
		}
		img, view, e := analysis.RenderLayerWithOptions(p, opt)
		if e != nil {
			return nil, LayerImage{}, e
		}
		if len(img) > 512<<10 {
			return nil, LayerImage{}, fmt.Errorf("rendered image exceeds limit")
		}
		v := LayerImage{PreviewData: PreviewData{"image/png", base64.StdEncoding.EncodeToString(img), 768, 768}, Stats: r.Layers[in.Layer-1], UnsupportedArcs: r.UnsupportedArcs, Legend: legend, View: view}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.ImageContent{Data: img, MIMEType: "image/png"}}}, v, nil
	})
}
