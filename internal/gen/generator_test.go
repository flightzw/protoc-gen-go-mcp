package gen

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"strings"
	"testing"

	openapiv3 "github.com/google/gnostic/openapiv3"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"

	annotationsv1 "github.com/flightzw/protoc-gen-go-mcp/annotations/v1"
)

func strPtr(s string) *string { return &s }
func int32Ptr(v int32) *int32 { return &v }
func boolPtr(v bool) *bool    { return &v }

func runGenerator(t *testing.T, files []*descriptorpb.FileDescriptorProto, target string, cfg Config) (*pluginpb.CodeGeneratorResponse, error) {
	t.Helper()
	req := &pluginpb.CodeGeneratorRequest{
		FileToGenerate: []string{target},
		ProtoFile:      files,
	}
	plugin, err := protogen.Options{}.New(req)
	if err != nil {
		t.Fatalf("protogen.New failed: %v", err)
	}
	for _, f := range plugin.Files {
		if !f.Generate {
			continue
		}
		if err := generateFile(plugin, f, cfg); err != nil {
			return nil, err
		}
	}
	return plugin.Response(), nil
}

func makeField(
	name string,
	num int32,
	typ descriptorpb.FieldDescriptorProto_Type,
	jsonName string,
) *descriptorpb.FieldDescriptorProto {
	return &descriptorpb.FieldDescriptorProto{
		Name:     strPtr(name),
		Number:   int32Ptr(num),
		Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
		Type:     typ.Enum(),
		JsonName: strPtr(jsonName),
	}
}

func wktDescriptorFiles() []*descriptorpb.FileDescriptorProto {
	return []*descriptorpb.FileDescriptorProto{
		{
			Name:    strPtr("google/protobuf/timestamp.proto"),
			Package: strPtr("google.protobuf"),
			Syntax:  strPtr("proto3"),
			Options: &descriptorpb.FileOptions{GoPackage: strPtr("google.golang.org/protobuf/types/known/timestamppb")},
			MessageType: []*descriptorpb.DescriptorProto{
				{
					Name: strPtr("Timestamp"),
					Field: []*descriptorpb.FieldDescriptorProto{
						makeField("seconds", 1, descriptorpb.FieldDescriptorProto_TYPE_INT64, "seconds"),
						makeField("nanos", 2, descriptorpb.FieldDescriptorProto_TYPE_INT32, "nanos"),
					},
				},
			},
		},
		{
			Name:    strPtr("google/protobuf/empty.proto"),
			Package: strPtr("google.protobuf"),
			Syntax:  strPtr("proto3"),
			Options: &descriptorpb.FileOptions{GoPackage: strPtr("google.golang.org/protobuf/types/known/emptypb")},
			MessageType: []*descriptorpb.DescriptorProto{
				{Name: strPtr("Empty")},
			},
		},
	}
}

func TestToSnakeCase(t *testing.T) {
	cases := map[string]string{
		"GetAccount":       "get_account",
		"ListAccountRole":  "list_account_role",
		"GetHTTPServer":    "get_http_server",
		"GetAccountID":     "get_account_id",
		"already_snake":    "already_snake",
		"UpdateV2Endpoint": "update_v2_endpoint",
	}
	for in, want := range cases {
		if got := toSnakeCase(in); got != want {
			t.Errorf("toSnakeCase(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGenerateFileSkipsUnannotatedRPCs(t *testing.T) {
	file := &descriptorpb.FileDescriptorProto{
		Name:    strPtr("demo/v1/plain.proto"),
		Package: strPtr("demo.v1"),
		Syntax:  strPtr("proto3"),
		Options: &descriptorpb.FileOptions{GoPackage: strPtr("example.com/demo/v1;v1")},
		MessageType: []*descriptorpb.DescriptorProto{
			{Name: strPtr("PingRequest")},
			{Name: strPtr("PingReply")},
		},
		Service: []*descriptorpb.ServiceDescriptorProto{
			{
				Name: strPtr("PlainService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:       strPtr("Ping"),
						InputType:  strPtr(".demo.v1.PingRequest"),
						OutputType: strPtr(".demo.v1.PingReply"),
					},
				},
			},
		},
	}

	resp, err := runGenerator(t, []*descriptorpb.FileDescriptorProto{file}, "demo/v1/plain.proto", Config{
		Naming:   NamingJSON,
		EnumType: EnumTypeString,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resp.File) != 0 {
		t.Fatalf("expected 0 generated files, got %d", len(resp.File))
	}
}

func TestGenerateFileValidationErrors(t *testing.T) {
	makeMethod := func(name string, toolOpts *annotationsv1.ToolOptions, clientStream, serverStream bool) *descriptorpb.MethodDescriptorProto {
		mOpts := &descriptorpb.MethodOptions{}
		if toolOpts != nil {
			proto.SetExtension(mOpts, annotationsv1.E_Tool, toolOpts)
		}
		return &descriptorpb.MethodDescriptorProto{
			Name:            strPtr(name),
			InputType:       strPtr(".demo.v1.EmptyReq"),
			OutputType:      strPtr(".demo.v1.EmptyReq"),
			ClientStreaming: boolPtr(clientStream),
			ServerStreaming: boolPtr(serverStream),
			Options:         mOpts,
		}
	}

	baseFile := func(methods ...*descriptorpb.MethodDescriptorProto) *descriptorpb.FileDescriptorProto {
		return &descriptorpb.FileDescriptorProto{
			Name:        strPtr("demo/v1/err.proto"),
			Package:     strPtr("demo.v1"),
			Syntax:      strPtr("proto3"),
			Options:     &descriptorpb.FileOptions{GoPackage: strPtr("example.com/demo/v1;v1")},
			MessageType: []*descriptorpb.DescriptorProto{{Name: strPtr("EmptyReq")}},
			Service: []*descriptorpb.ServiceDescriptorProto{
				{Name: strPtr("ErrService"), Method: methods},
			},
		}
	}

	t.Run("streaming RPC fails", func(t *testing.T) {
		f := baseFile(makeMethod("Watch", &annotationsv1.ToolOptions{}, false, true))
		_, err := runGenerator(t, []*descriptorpb.FileDescriptorProto{f}, "demo/v1/err.proto", Config{Naming: NamingJSON, EnumType: EnumTypeString})
		if err == nil || !strings.Contains(err.Error(), "streaming RPC is not supported") {
			t.Fatalf("expected streaming error, got %v", err)
		}
	})

	t.Run("invalid tool name fails", func(t *testing.T) {
		f := baseFile(makeMethod("Bad", &annotationsv1.ToolOptions{Name: "invalid.name"}, false, false))
		_, err := runGenerator(t, []*descriptorpb.FileDescriptorProto{f}, "demo/v1/err.proto", Config{Naming: NamingJSON, EnumType: EnumTypeString})
		if err == nil || !strings.Contains(err.Error(), "does not match") {
			t.Fatalf("expected invalid name error, got %v", err)
		}
	})

	t.Run("name over 64 chars fails", func(t *testing.T) {
		f := baseFile(makeMethod("Long", &annotationsv1.ToolOptions{Name: strings.Repeat("a", 65)}, false, false))
		_, err := runGenerator(t, []*descriptorpb.FileDescriptorProto{f}, "demo/v1/err.proto", Config{Naming: NamingJSON, EnumType: EnumTypeString})
		if err == nil || !strings.Contains(err.Error(), "does not match") {
			t.Fatalf("expected >64 chars error, got %v", err)
		}
	})

	t.Run("duplicate tool name fails", func(t *testing.T) {
		f := baseFile(
			makeMethod("First", &annotationsv1.ToolOptions{Name: "same_name"}, false, false),
			makeMethod("Second", &annotationsv1.ToolOptions{Name: "same_name"}, false, false),
		)
		_, err := runGenerator(t, []*descriptorpb.FileDescriptorProto{f}, "demo/v1/err.proto", Config{Naming: NamingJSON, EnumType: EnumTypeString})
		if err == nil || !strings.Contains(err.Error(), "duplicate MCP tool name") {
			t.Fatalf("expected duplicate name error, got %v", err)
		}
	})
}

func TestGenerateFileFullSchemaAndCodeValidity(t *testing.T) {
	reqIDOpts := &descriptorpb.FieldOptions{}
	proto.SetExtension(reqIDOpts, annotations.E_FieldBehavior, []annotations.FieldBehavior{annotations.FieldBehavior_REQUIRED})
	proto.SetExtension(reqIDOpts, openapiv3.E_Property, &openapiv3.Schema{Description: "账号 ID"})

	methodOpts := &descriptorpb.MethodOptions{}
	proto.SetExtension(methodOpts, annotationsv1.E_Tool, &annotationsv1.ToolOptions{
		Title:       "Update Account",
		ReadOnly:    false,
		Idempotent:  true,
		Destructive: boolPtr(false),
		OpenWorld:   boolPtr(false),
	})
	proto.SetExtension(methodOpts, annotations.E_Http, &annotations.HttpRule{
		Pattern: &annotations.HttpRule_Put{Put: "/demo/v1/accounts/{account_id}"},
	})
	proto.SetExtension(methodOpts, openapiv3.E_Operation, &openapiv3.Operation{
		Summary:     "更新账号",
		Description: "根据 ID 更新账号信息",
	})

	emptyMethodOpts := &descriptorpb.MethodOptions{}
	proto.SetExtension(emptyMethodOpts, annotationsv1.E_Tool, &annotationsv1.ToolOptions{
		ReadOnly: true,
	})
	proto.SetExtension(emptyMethodOpts, annotations.E_Http, &annotations.HttpRule{
		Pattern: &annotations.HttpRule_Custom{
			Custom: &annotations.CustomHttpPattern{Kind: "HEAD", Path: "/demo/v1/health"},
		},
	})

	file := &descriptorpb.FileDescriptorProto{
		Name:       strPtr("demo/v1/account.proto"),
		Package:    strPtr("demo.v1"),
		Syntax:     strPtr("proto3"),
		Dependency: []string{"google/protobuf/timestamp.proto", "google/protobuf/empty.proto"},
		Options:    &descriptorpb.FileOptions{GoPackage: strPtr("example.com/demo/v1;v1")},
		EnumType: []*descriptorpb.EnumDescriptorProto{
			{
				Name: strPtr("AccountStatus"),
				Value: []*descriptorpb.EnumValueDescriptorProto{
					{Name: strPtr("ACCOUNT_STATUS_UNSPECIFIED"), Number: int32Ptr(0)},
					{Name: strPtr("ACCOUNT_STATUS_ACTIVE"), Number: int32Ptr(1)},
				},
			},
		},
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: strPtr("Node"),
				Field: []*descriptorpb.FieldDescriptorProto{
					makeField("label", 1, descriptorpb.FieldDescriptorProto_TYPE_STRING, "label"),
					func() *descriptorpb.FieldDescriptorProto {
						f := makeField("next", 2, descriptorpb.FieldDescriptorProto_TYPE_MESSAGE, "next")
						f.TypeName = strPtr(".demo.v1.Node")
						return f
					}(),
				},
			},
			{
				Name: strPtr("UpdateAccountRequest"),
				OneofDecl: []*descriptorpb.OneofDescriptorProto{
					{Name: strPtr("target")},
					{Name: strPtr("_enabled")},
				},
				NestedType: []*descriptorpb.DescriptorProto{
					{
						Name:    strPtr("LabelsEntry"),
						Options: &descriptorpb.MessageOptions{MapEntry: boolPtr(true)},
						Field: []*descriptorpb.FieldDescriptorProto{
							makeField("key", 1, descriptorpb.FieldDescriptorProto_TYPE_STRING, "key"),
							makeField("value", 2, descriptorpb.FieldDescriptorProto_TYPE_INT64, "value"),
						},
					},
				},
				Field: []*descriptorpb.FieldDescriptorProto{
					func() *descriptorpb.FieldDescriptorProto {
						f := makeField("account_id", 1, descriptorpb.FieldDescriptorProto_TYPE_INT64, "accountId")
						f.Options = reqIDOpts
						return f
					}(),
					func() *descriptorpb.FieldDescriptorProto {
						f := makeField("status", 2, descriptorpb.FieldDescriptorProto_TYPE_ENUM, "status")
						f.TypeName = strPtr(".demo.v1.AccountStatus")
						return f
					}(),
					func() *descriptorpb.FieldDescriptorProto {
						f := makeField("enabled", 3, descriptorpb.FieldDescriptorProto_TYPE_BOOL, "enabled")
						f.OneofIndex = int32Ptr(1)
						f.Proto3Optional = boolPtr(true)
						return f
					}(),
					func() *descriptorpb.FieldDescriptorProto {
						f := makeField("email", 4, descriptorpb.FieldDescriptorProto_TYPE_STRING, "email")
						f.OneofIndex = int32Ptr(0)
						return f
					}(),
					func() *descriptorpb.FieldDescriptorProto {
						f := makeField("phone", 5, descriptorpb.FieldDescriptorProto_TYPE_STRING, "phone")
						f.OneofIndex = int32Ptr(0)
						return f
					}(),
					makeField("avatar", 6, descriptorpb.FieldDescriptorProto_TYPE_BYTES, "avatar"),
					func() *descriptorpb.FieldDescriptorProto {
						f := makeField("updated_at", 7, descriptorpb.FieldDescriptorProto_TYPE_MESSAGE, "updatedAt")
						f.TypeName = strPtr(".google.protobuf.Timestamp")
						return f
					}(),
					func() *descriptorpb.FieldDescriptorProto {
						f := makeField("labels", 8, descriptorpb.FieldDescriptorProto_TYPE_MESSAGE, "labels")
						f.Label = descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum()
						f.TypeName = strPtr(".demo.v1.UpdateAccountRequest.LabelsEntry")
						return f
					}(),
					func() *descriptorpb.FieldDescriptorProto {
						f := makeField("node", 9, descriptorpb.FieldDescriptorProto_TYPE_MESSAGE, "node")
						f.TypeName = strPtr(".demo.v1.Node")
						return f
					}(),
					makeField("filter", 10, descriptorpb.FieldDescriptorProto_TYPE_STRING, "filter"),
				},
			},
			{Name: strPtr("UpdateAccountReply")},
		},
		SourceCodeInfo: &descriptorpb.SourceCodeInfo{
			Location: []*descriptorpb.SourceCodeInfo_Location{
				{
					// Message 1 (UpdateAccountRequest), field 9 (filter, 0-based index 9)
					Path:            []int32{4, 1, 2, 9},
					Span:            []int32{10, 2, 20},
					LeadingComments: strPtr(" AIP-160 filter expression\n"),
				},
				{
					// Service 0, method 1 (HealthCheck)
					Path:            []int32{6, 0, 2, 1},
					Span:            []int32{25, 2, 30},
					LeadingComments: strPtr(" Check service health\n"),
				},
			},
		},
		Service: []*descriptorpb.ServiceDescriptorProto{
			{
				Name: strPtr("AccountService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:       strPtr("UpdateAccount"),
						InputType:  strPtr(".demo.v1.UpdateAccountRequest"),
						OutputType: strPtr(".demo.v1.UpdateAccountReply"),
						Options:    methodOpts,
					},
					{
						Name:       strPtr("HealthCheck"),
						InputType:  strPtr(".google.protobuf.Empty"),
						OutputType: strPtr(".google.protobuf.Empty"),
						Options:    emptyMethodOpts,
					},
				},
			},
		},
	}

	files := append(wktDescriptorFiles(), file)

	for _, tc := range []struct {
		name           string
		cfg            Config
		wantIDField    string
		wantEnumType   string
		wantProtoNames bool
		wantEnumNums   bool
	}{
		{
			name:           "json_string_defaults",
			cfg:            Config{Naming: NamingJSON, EnumType: EnumTypeString, ToolPrefix: "platform_"},
			wantIDField:    "accountId",
			wantEnumType:   "string",
			wantProtoNames: false,
			wantEnumNums:   false,
		},
		{
			name:           "proto_integer_mode",
			cfg:            Config{Naming: NamingProto, EnumType: EnumTypeInteger},
			wantIDField:    "account_id",
			wantEnumType:   "integer",
			wantProtoNames: true,
			wantEnumNums:   true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := runGenerator(t, files, "demo/v1/account.proto", tc.cfg)
			if err != nil {
				t.Fatalf("runGenerator failed: %v", err)
			}
			if len(resp.File) != 1 {
				t.Fatalf("expected 1 generated file, got %d", len(resp.File))
			}

			content := resp.File[0].GetContent()
			// Verify generated Go file parses cleanly.
			if _, err := parser.ParseFile(token.NewFileSet(), resp.File[0].GetName(), content, parser.AllErrors); err != nil {
				t.Fatalf("generated Go code has syntax error: %v\n%s", err, content)
			}

			// Verify MarshalOptions linkage (normalize whitespace because protogen runs gofmt).
			normalized := strings.Join(strings.Fields(content), " ")
			if tc.wantProtoNames && !strings.Contains(normalized, "UseProtoNames: true,") {
				t.Fatalf("expected UseProtoNames: true in generated code:\n%s", content)
			}
			if tc.wantEnumNums && !strings.Contains(normalized, "UseEnumNumbers: true,") {
				t.Fatalf("expected UseEnumNumbers: true in generated code:\n%s", content)
			}
			if !strings.Contains(normalized, `DestructiveHint: runtime.BoolPtr(false),`) {
				t.Fatalf("expected explicit DestructiveHint=false:\n%s", content)
			}
			if !strings.Contains(normalized, `OpenWorldHint: runtime.BoolPtr(false),`) {
				t.Fatalf("expected explicit OpenWorldHint=false:\n%s", content)
			}
			if !strings.Contains(normalized, `Description: "Check service health"`) {
				t.Fatalf("expected RPC leading comment fallback:\n%s", content)
			}
			if !strings.Contains(normalized, `func AccountServiceMCPTools() []runtime.ToolMeta`) {
				t.Fatalf("expected AccountServiceMCPTools function:\n%s", content)
			}
			if !strings.Contains(normalized, `HTTPMethod: "PUT", HTTPPath: "/demo/v1/accounts/{account_id}",`) {
				t.Fatalf("expected PUT HTTP binding in ToolMeta:\n%s", content)
			}
			if strings.Contains(normalized, `"HEAD"`) || strings.Contains(normalized, `"/demo/v1/health"`) {
				t.Fatalf("expected custom HTTP pattern to be ignored:\n%s", content)
			}
			if !strings.Contains(normalized, `func RegisterAccountServiceMCPServer(s runtime.ToolRegistrar, srv AccountServiceMCPServer, opts ...runtime.RegisterOption)`) {
				t.Fatalf("expected ToolRegistrar signature in RegisterAccountServiceMCPServer:\n%s", content)
			}
			if !strings.Contains(normalized, `runtime.ApplyRegisterOptionsFor(s, runtime.RegisterOptions{`) {
				t.Fatalf("expected ApplyRegisterOptionsFor call in RegisterAccountServiceMCPServer:\n%s", content)
			}
			if !strings.Contains(normalized, `runtime.RegisterTool(s, &mcp.Tool{`) {
				t.Fatalf("expected runtime.RegisterTool call in RegisterAccountServiceMCPServer:\n%s", content)
			}

			// Inspect UpdateAccount InputSchema directly.
			req := &pluginpb.CodeGeneratorRequest{
				FileToGenerate: []string{"demo/v1/account.proto"},
				ProtoFile:      files,
			}
			plugin, err := protogen.Options{}.New(req)
			if err != nil {
				t.Fatalf("protogen.New: %v", err)
			}
			var targetFile *protogen.File
			for _, f := range plugin.Files {
				if f.Generate {
					targetFile = f
				}
			}
			schemaJSON, err := buildInputSchemaJSON(targetFile.Services[0].Methods[0].Input, tc.cfg)
			if err != nil {
				t.Fatalf("buildInputSchemaJSON: %v", err)
			}

			var schema map[string]any
			if err := json.Unmarshal([]byte(schemaJSON), &schema); err != nil {
				t.Fatalf("invalid schema JSON: %v", err)
			}
			props := schema["properties"].(map[string]any)

			// int64 -> string with hint + openapi description
			idSchema := props[tc.wantIDField].(map[string]any)
			if idSchema["type"] != "string" || !strings.Contains(idSchema["description"].(string), "账号 ID") {
				t.Fatalf("unexpected id schema: %+v", idSchema)
			}
			// required array
			reqFields := schema["required"].([]any)
			if len(reqFields) != 1 || reqFields[0] != tc.wantIDField {
				t.Fatalf("unexpected required fields: %+v", reqFields)
			}
			// enum schema
			statusSchema := props["status"].(map[string]any)
			if statusSchema["type"] != tc.wantEnumType {
				t.Fatalf("status type = %v, want %v", statusSchema["type"], tc.wantEnumType)
			}
			// proto3 optional bool should remain simple boolean, not in oneOf
			enabledSchema := props["enabled"].(map[string]any)
			if enabledSchema["type"] != "boolean" {
				t.Fatalf("unexpected enabled schema: %+v", enabledSchema)
			}
			// real oneof produces oneOf constraint with 3 branches (email, phone, neither)
			oneOfBranches := schema["oneOf"].([]any)
			if len(oneOfBranches) != 3 {
				t.Fatalf("expected 3 oneOf branches, got %d: %+v", len(oneOfBranches), oneOfBranches)
			}
			// bytes -> base64 string
			avatarSchema := props["avatar"].(map[string]any)
			if avatarSchema["contentEncoding"] != "base64" {
				t.Fatalf("unexpected avatar schema: %+v", avatarSchema)
			}
			// WKT Timestamp -> date-time
			tsKey := "updatedAt"
			if tc.cfg.Naming == NamingProto {
				tsKey = "updated_at"
			}
			tsSchema := props[tsKey].(map[string]any)
			if tsSchema["format"] != "date-time" {
				t.Fatalf("unexpected timestamp schema: %+v", tsSchema)
			}
			// map<string, int64>
			labelsSchema := props["labels"].(map[string]any)
			addProps := labelsSchema["additionalProperties"].(map[string]any)
			if addProps["type"] != "string" {
				t.Fatalf("unexpected map value schema: %+v", addProps)
			}
			// recursive Node cycle broken cleanly
			nodeSchema := props["node"].(map[string]any)
			nodeProps := nodeSchema["properties"].(map[string]any)
			nextSchema := nodeProps["next"].(map[string]any)
			if nextSchema["type"] != "object" || nextSchema["properties"] != nil {
				t.Fatalf("expected cycle to degrade to plain object, got: %+v", nextSchema)
			}
			// leading comment fallback on filter field
			filterSchema := props["filter"].(map[string]any)
			if filterSchema["description"] != "AIP-160 filter expression" {
				t.Fatalf("expected comment fallback on filter, got: %+v", filterSchema)
			}

			// Empty request schema
			emptyJSON, err := buildInputSchemaJSON(targetFile.Services[0].Methods[1].Input, tc.cfg)
			if err != nil {
				t.Fatalf("empty schema error: %v", err)
			}
			if emptyJSON != `{"properties":{},"type":"object"}` {
				t.Fatalf("unexpected empty schema JSON: %s", emptyJSON)
			}
		})
	}
}

func TestGenerateFileFieldOptions(t *testing.T) {
	// Field 1: mcp.field.description overrides openapi.property, required=false overrides field_behavior=REQUIRED.
	emailOpts := &descriptorpb.FieldOptions{}
	proto.SetExtension(emailOpts, annotations.E_FieldBehavior, []annotations.FieldBehavior{annotations.FieldBehavior_REQUIRED})
	proto.SetExtension(emailOpts, openapiv3.E_Property, &openapiv3.Schema{Description: "OpenAPI 邮箱"})
	proto.SetExtension(emailOpts, annotationsv1.E_Field, &annotationsv1.FieldOptions{
		Description:  "LLM 专用邮箱说明",
		Required:     boolPtr(false),
		Format:       "email",
		DefaultValue: "user@example.com",
	})

	// Field 2: ignored in MCP schema.
	internalOpts := &descriptorpb.FieldOptions{}
	proto.SetExtension(internalOpts, annotations.E_FieldBehavior, []annotations.FieldBehavior{annotations.FieldBehavior_REQUIRED})
	proto.SetExtension(internalOpts, annotationsv1.E_Field, &annotationsv1.FieldOptions{
		Ignore: true,
	})

	// Field 3: required=true via mcp.field, integer default value.
	pageSizeOpts := &descriptorpb.FieldOptions{}
	proto.SetExtension(pageSizeOpts, annotationsv1.E_Field, &annotationsv1.FieldOptions{
		Required:     boolPtr(true),
		DefaultValue: "20",
	})

	// Field 4: bool default value.
	activeOpts := &descriptorpb.FieldOptions{}
	proto.SetExtension(activeOpts, annotationsv1.E_Field, &annotationsv1.FieldOptions{
		DefaultValue: "true",
	})

	methodOpts := &descriptorpb.MethodOptions{}
	proto.SetExtension(methodOpts, annotationsv1.E_Tool, &annotationsv1.ToolOptions{ReadOnly: true})

	file := &descriptorpb.FileDescriptorProto{
		Name:    strPtr("demo/v1/field_opts.proto"),
		Package: strPtr("demo.v1"),
		Syntax:  strPtr("proto3"),
		Options: &descriptorpb.FileOptions{GoPackage: strPtr("example.com/demo/v1;v1")},
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: strPtr("SearchRequest"),
				Field: []*descriptorpb.FieldDescriptorProto{
					func() *descriptorpb.FieldDescriptorProto {
						f := makeField("email", 1, descriptorpb.FieldDescriptorProto_TYPE_STRING, "email")
						f.Options = emailOpts
						return f
					}(),
					func() *descriptorpb.FieldDescriptorProto {
						f := makeField("internal_token", 2, descriptorpb.FieldDescriptorProto_TYPE_STRING, "internalToken")
						f.Options = internalOpts
						return f
					}(),
					func() *descriptorpb.FieldDescriptorProto {
						f := makeField("page_size", 3, descriptorpb.FieldDescriptorProto_TYPE_INT32, "pageSize")
						f.Options = pageSizeOpts
						return f
					}(),
					func() *descriptorpb.FieldDescriptorProto {
						f := makeField("active_only", 4, descriptorpb.FieldDescriptorProto_TYPE_BOOL, "activeOnly")
						f.Options = activeOpts
						return f
					}(),
				},
			},
			{Name: strPtr("SearchReply")},
		},
		Service: []*descriptorpb.ServiceDescriptorProto{
			{
				Name: strPtr("SearchService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:       strPtr("Search"),
						InputType:  strPtr(".demo.v1.SearchRequest"),
						OutputType: strPtr(".demo.v1.SearchReply"),
						Options:    methodOpts,
					},
				},
			},
		},
	}

	req := &pluginpb.CodeGeneratorRequest{
		FileToGenerate: []string{"demo/v1/field_opts.proto"},
		ProtoFile:      []*descriptorpb.FileDescriptorProto{file},
	}
	plugin, err := protogen.Options{}.New(req)
	if err != nil {
		t.Fatalf("protogen.New: %v", err)
	}
	schemaJSON, err := buildInputSchemaJSON(plugin.Files[0].Services[0].Methods[0].Input, Config{
		Naming:   NamingJSON,
		EnumType: EnumTypeString,
	})
	if err != nil {
		t.Fatalf("buildInputSchemaJSON: %v", err)
	}

	var schema map[string]any
	if err := json.Unmarshal([]byte(schemaJSON), &schema); err != nil {
		t.Fatalf("invalid schema JSON: %v", err)
	}
	props := schema["properties"].(map[string]any)

	if _, exists := props["internalToken"]; exists {
		t.Fatal("expected internalToken to be ignored from InputSchema")
	}

	emailSchema := props["email"].(map[string]any)
	if emailSchema["description"] != "LLM 专用邮箱说明" {
		t.Fatalf("expected mcp field description override, got %v", emailSchema["description"])
	}
	if emailSchema["format"] != "email" {
		t.Fatalf("expected format=email, got %v", emailSchema["format"])
	}
	if emailSchema["default"] != "user@example.com" {
		t.Fatalf("expected default=user@example.com, got %v", emailSchema["default"])
	}

	pageSizeSchema := props["pageSize"].(map[string]any)
	if pageSizeSchema["default"] != float64(20) {
		t.Fatalf("expected numeric default 20, got %#v", pageSizeSchema["default"])
	}

	activeSchema := props["activeOnly"].(map[string]any)
	if activeSchema["default"] != true {
		t.Fatalf("expected boolean default true, got %#v", activeSchema["default"])
	}

	reqFields := schema["required"].([]any)
	if len(reqFields) != 1 || reqFields[0] != "pageSize" {
		t.Fatalf("expected required=[pageSize], got %+v", reqFields)
	}
}

func TestResolveHTTPBinding(t *testing.T) {
	makeMethod := func(name string, rule *annotations.HttpRule) *descriptorpb.MethodDescriptorProto {
		opts := &descriptorpb.MethodOptions{}
		if rule != nil {
			proto.SetExtension(opts, annotations.E_Http, rule)
		}
		return &descriptorpb.MethodDescriptorProto{
			Name:       strPtr(name),
			InputType:  strPtr(".demo.v1.Req"),
			OutputType: strPtr(".demo.v1.Req"),
			Options:    opts,
		}
	}

	file := &descriptorpb.FileDescriptorProto{
		Name:        strPtr("demo/v1/http.proto"),
		Package:     strPtr("demo.v1"),
		Syntax:      strPtr("proto3"),
		Options:     &descriptorpb.FileOptions{GoPackage: strPtr("example.com/demo/v1;v1")},
		MessageType: []*descriptorpb.DescriptorProto{{Name: strPtr("Req")}},
		Service: []*descriptorpb.ServiceDescriptorProto{
			{
				Name: strPtr("HTTPService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					makeMethod("GetItem", &annotations.HttpRule{Pattern: &annotations.HttpRule_Get{Get: "/v1/items/{id}"}}),
					makeMethod("PutItem", &annotations.HttpRule{Pattern: &annotations.HttpRule_Put{Put: "/v1/items/{id}"}}),
					makeMethod("PostItem", &annotations.HttpRule{Pattern: &annotations.HttpRule_Post{Post: "/v1/items"}}),
					makeMethod("DeleteItem", &annotations.HttpRule{Pattern: &annotations.HttpRule_Delete{Delete: "/v1/items/{id}"}}),
					makeMethod("PatchItem", &annotations.HttpRule{Pattern: &annotations.HttpRule_Patch{Patch: "/v1/items/{id}"}}),
					makeMethod("CustomItem", &annotations.HttpRule{Pattern: &annotations.HttpRule_Custom{Custom: &annotations.CustomHttpPattern{Kind: "OPTIONS", Path: "/v1/items"}}}),
					makeMethod("NoHTTP", nil),
				},
			},
		},
	}

	plugin, err := protogen.Options{}.New(&pluginpb.CodeGeneratorRequest{
		FileToGenerate: []string{"demo/v1/http.proto"},
		ProtoFile:      []*descriptorpb.FileDescriptorProto{file},
	})
	if err != nil {
		t.Fatalf("protogen.New: %v", err)
	}

	want := []struct {
		method string
		path   string
	}{
		{"GET", "/v1/items/{id}"},
		{"PUT", "/v1/items/{id}"},
		{"POST", "/v1/items"},
		{"DELETE", "/v1/items/{id}"},
		{"PATCH", "/v1/items/{id}"},
		{"", ""},
		{"", ""},
	}
	for i, m := range plugin.Files[0].Services[0].Methods {
		gotMethod, gotPath := resolveHTTPBinding(m)
		if gotMethod != want[i].method || gotPath != want[i].path {
			t.Errorf("%s: resolveHTTPBinding() = (%q, %q), want (%q, %q)",
				m.GoName, gotMethod, gotPath, want[i].method, want[i].path)
		}
	}
}
