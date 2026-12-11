package main

import (
	"context"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func registerGeometry(s *mcp.Server, c *bambuddy.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "inspect_geometry", Description: "Read mesh dimensions and candidate vertical circular bore measurements from 3MF geometry; not CAD exact. Returns warnings for unsupported geometry."}, func(ctx context.Context, _ *mcp.CallToolRequest, in ID) (*mcp.CallToolResult, Output, error) {
		b, e := c.Download(ctx, in.ID)
		if e != nil {
			return nil, Output{}, e
		}
		v, e := analysis.Geometry(b)
		return nil, Output{v}, e
	})
}
