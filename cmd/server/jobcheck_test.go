package main
import("testing";"github.com/modelcontextprotocol/go-sdk/mcp";"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy")
func TestJobCheckRegistration(t *testing.T){registerJobCheck(mcp.NewServer(&mcp.Implementation{Name:"test",Version:"0"},nil),bambuddy.New("http://localhost:8000","test"))}
