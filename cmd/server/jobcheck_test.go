package main

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
	"testing"
)

func TestJobCheckRegistration(t *testing.T) {
	registerJobCheck(mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil), bambuddy.New("http://localhost:8000", "test"))
}
