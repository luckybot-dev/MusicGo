package tools

import (
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// addTool 与 mcp.AddTool 相同，只是输出 schema 允许多出来的字段。
// SDK 推断的 schema 带 additionalProperties: false：服务端以后给结果加字段时，
// 还缓存着旧工具列表的客户端会把新结果当成不合法而整条拒收。
func addTool[In, Out any](s *mcp.Server, tool *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	if tool.OutputSchema == nil {
		if sch, err := jsonschema.For[Out](nil); err == nil {
			openObjects(sch)
			tool.OutputSchema = sch
		}
	}
	mcp.AddTool(s, tool, h)
}

func openObjects(s *jsonschema.Schema) {
	if s == nil {
		return
	}
	if s.Type == "object" || s.Properties != nil {
		s.AdditionalProperties = nil
	}
	for _, p := range s.Properties {
		openObjects(p)
	}
	openObjects(s.Items)
	for _, d := range s.Defs {
		openObjects(d)
	}
	for _, list := range [][]*jsonschema.Schema{s.AnyOf, s.OneOf, s.AllOf, s.PrefixItems} {
		for _, x := range list {
			openObjects(x)
		}
	}
}
