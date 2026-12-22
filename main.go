package main

import (
	"flag"

	"google.golang.org/protobuf/compiler/protogen"

	"github.com/flightzw/protoc-gen-go-mcp/internal/gen"
)

func main() {
	var flags flag.FlagSet
	cfg := gen.Config{
		Naming:   gen.NamingJSON,
		EnumType: gen.EnumTypeString,
	}
	flags.StringVar(&cfg.Naming, "naming", gen.NamingJSON, "property naming style: json or proto")
	flags.StringVar(&cfg.EnumType, "enum_type", gen.EnumTypeString, "enum schema/encoding style: string or integer")
	flags.StringVar(&cfg.ToolPrefix, "tool_prefix", "", "optional prefix added to all generated MCP tool names")

	protogen.Options{
		ParamFunc: flags.Set,
	}.Run(func(plugin *protogen.Plugin) error {
		return gen.Run(plugin, cfg)
	})
}
