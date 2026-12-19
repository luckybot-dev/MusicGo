package tools

import (
	"reflect"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// outputSchemas 按输出类型保存 schema（reflect.Type → *jsonschema.Schema），每种只生成一次。
// 远程入口每个请求都重新注册工具，而 SDK 的 SchemaCache 按指针记住传给它的 schema、
// 从不淘汰：每次都给新指针，就会每次都漏一份。放进来以后不能再改。
var outputSchemas sync.Map

// addTool 与 mcp.AddTool 相同，只是输出 schema 允许多出来的字段。
// SDK 推断的 schema 带 additionalProperties: false：服务端以后给结果加字段时，
// 还缓存着旧工具列表的客户端会把新结果当成不合法而整条拒收。
func addTool[In, Out any](s *mcp.Server, tool *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	if tool.OutputSchema == nil {
		t := reflect.TypeFor[Out]()
		if sch, ok := outputSchemas.Load(t); ok {
			tool.OutputSchema = sch
		} else if sch, err := jsonschema.For[Out](nil); err == nil {
			openObjects(sch)
			// 同时注册时只留先存进去的那份，保证指针唯一
			tool.OutputSchema, _ = outputSchemas.LoadOrStore(t, sch)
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
