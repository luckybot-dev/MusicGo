package tools

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestOutputSchemaAllowsNewFields(t *testing.T) {
	tool := &mcp.Tool{Name: "q"}
	addTool(mcp.NewServer(&mcp.Implementation{Name: "t2"}, nil), tool, (&toolset{}).getQueue)
	raw, _ := json.Marshal(tool.OutputSchema)
	if strings.Contains(string(raw), `"additionalProperties":false`) || strings.Contains(string(raw), `"additionalProperties":{"not":{}}`) {
		t.Fatalf("输出 schema 不应拒收新字段: %s", raw)
	}
}
