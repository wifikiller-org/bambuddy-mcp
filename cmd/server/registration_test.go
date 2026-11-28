package main

import (
 "testing"

 "github.com/modelcontextprotocol/go-sdk/mcp"
 "github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func TestRegisterGcodeTools(t *testing.T) {
 s:=mcp.NewServer(&mcp.Implementation{Name:"schema-test",Version:"0.0.0"},nil)
 c:=bambuddy.New("http://localhost:8000","test")
 registerGcode(s,c)
}

func TestRegisterOtherToolGroups(t *testing.T) {
 s:=mcp.NewServer(&mcp.Implementation{Name:"schema-test",Version:"0.0.0"},nil)
 c:=bambuddy.New("http://localhost:8000","test")
 registerInspection(s,c)
 registerImport(s,c)
 registerLibrary(s,c)
}
