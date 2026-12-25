package gen

import (
	"bytes"
	_ "embed"
	"fmt"
	"strconv"
	"text/template"

	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/types/pluginpb"

	annotationsv1 "github.com/flightzw/protoc-gen-go-mcp/annotations/v1"
)

const (
	contextPackage   = protogen.GoImportPath("context")
	jsonPackage      = protogen.GoImportPath("encoding/json")
	mcpPackage       = protogen.GoImportPath("github.com/modelcontextprotocol/go-sdk/mcp")
	protojsonPackage = protogen.GoImportPath("google.golang.org/protobuf/encoding/protojson")
	runtimePackage   = protogen.GoImportPath("github.com/flightzw/protoc-gen-go-mcp/runtime")
)

//go:embed mcp.go.tmpl
var mcpFileTemplateRaw string

var mcpFileTemplate = template.Must(
	template.New("mcp.go.tmpl").
		Funcs(template.FuncMap{
			"quote":    strconv.Quote,
			"rawQuote": rawQuote,
		}).
		Parse(mcpFileTemplateRaw),
)

func rawQuote(s string) string {
	if strconv.CanBackquote(s) {
		return "`" + s + "`"
	}
	return strconv.Quote(s)
}

type toolMethodSpec struct {
	method          *protogen.Method
	toolName        string
	operation       string
	httpMethod      string
	httpPath        string
	description     string
	inputSchemaJSON string
	options         *annotationsv1.ToolOptions
}

type toolServiceSpec struct {
	service *protogen.Service
	methods []*toolMethodSpec
}

type fileTemplateData struct {
	SourcePath               string
	PackageName              string
	UseProtoNames            bool
	UseEnumNumbers           bool
	ContextType              string
	JSONRawMessageType       string
	ToolRegistrarType        string
	MCPToolType              string
	MCPToolAnnotationsType   string
	MarshalOptionsType       string
	UnmarshalOptionsType     string
	ToolMetaType             string
	RegisterOptionType       string
	RegisterOptionsType      string
	ApplyRegisterOptionsFunc string
	RegisterToolFunc         string
	BoolPtrFunc              string
	Services                 []serviceTemplateData
}

type serviceTemplateData struct {
	ServiceName   string
	InterfaceName string
	Methods       []methodTemplateData
}

type methodTemplateData struct {
	GoName             string
	ToolConstName      string
	OperationConstName string
	ToolName           string
	Operation          string
	HTTPMethod         string
	HTTPPath           string
	ReadOnly           bool
	Description        string
	InputSchemaJSON    string
	InputType          string
	OutputType         string
	Annotations        *annotationTemplateData
}

type annotationTemplateData struct {
	Title          string
	ReadOnly       bool
	Idempotent     bool
	HasDestructive bool
	Destructive    bool
	HasOpenWorld   bool
	OpenWorld      bool
}

// Run validates cfg and generates *_mcp.pb.go files for all requested proto files.
func Run(plugin *protogen.Plugin, cfg Config) error {
	plugin.SupportedFeatures = uint64(pluginpb.CodeGeneratorResponse_FEATURE_PROTO3_OPTIONAL)
	if err := cfg.Validate(); err != nil {
		return err
	}
	for _, f := range plugin.Files {
		if !f.Generate {
			continue
		}
		if err := generateFile(plugin, f, cfg); err != nil {
			return err
		}
	}
	return nil
}

func generateFile(gen *protogen.Plugin, file *protogen.File, cfg Config) error {
	services, err := collectToolServices(file, cfg)
	if err != nil {
		return err
	}
	if len(services) == 0 {
		return nil
	}

	filename := file.GeneratedFilenamePrefix + "_mcp.pb.go"
	g := gen.NewGeneratedFile(filename, file.GoImportPath)

	data := buildFileTemplateData(g, file, services, cfg)
	var buf bytes.Buffer
	if err := mcpFileTemplate.Execute(&buf, data); err != nil {
		return fmt.Errorf("render mcp template for %s: %w", file.Desc.Path(), err)
	}
	if _, err := g.Write(buf.Bytes()); err != nil {
		return fmt.Errorf("write generated file %s: %w", filename, err)
	}
	return nil
}

func buildFileTemplateData(
	g *protogen.GeneratedFile,
	file *protogen.File,
	services []*toolServiceSpec,
	cfg Config,
) fileTemplateData {
	data := fileTemplateData{
		SourcePath:               file.Desc.Path(),
		PackageName:              string(file.GoPackageName),
		UseProtoNames:            cfg.Naming == NamingProto,
		UseEnumNumbers:           cfg.EnumType == EnumTypeInteger,
		ContextType:              g.QualifiedGoIdent(contextPackage.Ident("Context")),
		JSONRawMessageType:       g.QualifiedGoIdent(jsonPackage.Ident("RawMessage")),
		ToolRegistrarType:        g.QualifiedGoIdent(runtimePackage.Ident("ToolRegistrar")),
		MCPToolType:              g.QualifiedGoIdent(mcpPackage.Ident("Tool")),
		MCPToolAnnotationsType:   g.QualifiedGoIdent(mcpPackage.Ident("ToolAnnotations")),
		MarshalOptionsType:       g.QualifiedGoIdent(protojsonPackage.Ident("MarshalOptions")),
		UnmarshalOptionsType:     g.QualifiedGoIdent(protojsonPackage.Ident("UnmarshalOptions")),
		ToolMetaType:             g.QualifiedGoIdent(runtimePackage.Ident("ToolMeta")),
		RegisterOptionType:       g.QualifiedGoIdent(runtimePackage.Ident("RegisterOption")),
		RegisterOptionsType:      g.QualifiedGoIdent(runtimePackage.Ident("RegisterOptions")),
		ApplyRegisterOptionsFunc: g.QualifiedGoIdent(runtimePackage.Ident("ApplyRegisterOptionsFor")),
		RegisterToolFunc:         g.QualifiedGoIdent(runtimePackage.Ident("RegisterTool")),
		BoolPtrFunc:              g.QualifiedGoIdent(runtimePackage.Ident("BoolPtr")),
		Services:                 make([]serviceTemplateData, 0, len(services)),
	}

	for _, svc := range services {
		svcData := serviceTemplateData{
			ServiceName:   svc.service.GoName,
			InterfaceName: svc.service.GoName + "MCPServer",
			Methods:       make([]methodTemplateData, 0, len(svc.methods)),
		}
		for _, m := range svc.methods {
			methodData := methodTemplateData{
				GoName:             m.method.GoName,
				ToolConstName:      toolConstName(svc.service, m.method),
				OperationConstName: operationConstName(svc.service, m.method),
				ToolName:           m.toolName,
				Operation:          m.operation,
				HTTPMethod:         m.httpMethod,
				HTTPPath:           m.httpPath,
				ReadOnly:           m.options.GetReadOnly(),
				Description:        m.description,
				InputSchemaJSON:    m.inputSchemaJSON,
				InputType:          g.QualifiedGoIdent(m.method.Input.GoIdent),
				OutputType:         g.QualifiedGoIdent(m.method.Output.GoIdent),
				Annotations:        buildAnnotationTemplateData(m.options),
			}
			svcData.Methods = append(svcData.Methods, methodData)
		}
		data.Services = append(data.Services, svcData)
	}

	return data
}

func buildAnnotationTemplateData(opts *annotationsv1.ToolOptions) *annotationTemplateData {
	if !hasToolAnnotations(opts) {
		return nil
	}
	ann := &annotationTemplateData{
		Title:      opts.GetTitle(),
		ReadOnly:   opts.GetReadOnly(),
		Idempotent: opts.GetIdempotent(),
	}
	if opts.Destructive != nil {
		ann.HasDestructive = true
		ann.Destructive = *opts.Destructive
	}
	if opts.OpenWorld != nil {
		ann.HasOpenWorld = true
		ann.OpenWorld = *opts.OpenWorld
	}
	return ann
}

func collectToolServices(file *protogen.File, cfg Config) ([]*toolServiceSpec, error) {
	seenTools := make(map[string]string)
	var services []*toolServiceSpec

	for _, service := range file.Services {
		var methods []*toolMethodSpec
		for _, method := range service.Methods {
			toolOpts, ok := parseToolOptions(method)
			if !ok {
				continue
			}
			if method.Desc.IsStreamingClient() || method.Desc.IsStreamingServer() {
				return nil, fmt.Errorf(
					"rpc %s: streaming RPC is not supported by protoc-gen-go-mcp",
					method.Desc.FullName(),
				)
			}

			toolName, err := resolveToolName(method, toolOpts, cfg.ToolPrefix)
			if err != nil {
				return nil, err
			}
			if prevRPC, dup := seenTools[toolName]; dup {
				return nil, fmt.Errorf(
					"duplicate MCP tool name %q in %s (conflicts between %s and %s)",
					toolName,
					file.Desc.Path(),
					prevRPC,
					method.Desc.FullName(),
				)
			}
			seenTools[toolName] = string(method.Desc.FullName())

			schemaJSON, err := buildInputSchemaJSON(method.Input, cfg)
			if err != nil {
				return nil, fmt.Errorf("rpc %s: %w", method.Desc.FullName(), err)
			}

			httpMethod, httpPath := resolveHTTPBinding(method)

			methods = append(methods, &toolMethodSpec{
				method:          method,
				toolName:        toolName,
				operation:       fmt.Sprintf("/%s/%s", service.Desc.FullName(), method.Desc.Name()),
				httpMethod:      httpMethod,
				httpPath:        httpPath,
				description:     resolveToolDescription(method, toolOpts),
				inputSchemaJSON: schemaJSON,
				options:         toolOpts,
			})
		}

		if len(methods) > 0 {
			services = append(services, &toolServiceSpec{
				service: service,
				methods: methods,
			})
		}
	}

	return services, nil
}

func hasToolAnnotations(opts *annotationsv1.ToolOptions) bool {
	if opts == nil {
		return false
	}
	return opts.GetTitle() != "" ||
		opts.GetReadOnly() ||
		opts.GetIdempotent() ||
		opts.Destructive != nil ||
		opts.OpenWorld != nil
}

func toolConstName(service *protogen.Service, method *protogen.Method) string {
	return "MCPTool" + service.GoName + method.GoName
}

func operationConstName(service *protogen.Service, method *protogen.Method) string {
	return "MCPOperation" + service.GoName + method.GoName
}
