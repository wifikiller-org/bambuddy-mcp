package main

import (
	"context"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

var geometryInspectionSlot = make(chan struct{}, 1)

func registerGeometry(s *mcp.Server, c *bambuddy.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "inspect_geometry", Description: "Read global millimetre bounds, candidate vertical circular bores and triangulated-mesh topology/mass properties for exact object and zero-based instance references. Closed-volume results require edge closure, edge manifoldness and consistent winding; resource-limit skips and unsupported proofs are explicit. Measurements are mesh-derived, not analytic CAD."}, func(ctx context.Context, _ *mcp.CallToolRequest, in ID) (*mcp.CallToolResult, Output, error) {
		b, e := c.Download(ctx, in.ID)
		if e != nil {
			return nil, Output{}, e
		}
		select {
		case geometryInspectionSlot <- struct{}{}:
			defer func() { <-geometryInspectionSlot }()
		case <-ctx.Done():
			return nil, Output{}, ctx.Err()
		}
		v, e := analysis.GeometryContext(ctx, b)
		return nil, Output{v}, e
	})
}
