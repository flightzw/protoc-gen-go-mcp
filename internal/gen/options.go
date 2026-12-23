package gen

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	openapiv3 "github.com/google/gnostic/openapiv3"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/proto"

	annotationsv1 "github.com/flightzw/protoc-gen-go-mcp/annotations/v1"
)

const (
	NamingJSON  = "json"
	NamingProto = "proto"

	EnumTypeString  = "string"
	EnumTypeInteger = "integer"
)

var validToolNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// Config holds plugin code generation options parsed from protoc parameters.
type Config struct {
	Naming     string
	EnumType   string
	ToolPrefix string
}

// Validate checks that all plugin options have supported values.
func (c Config) Validate() error {
	switch c.Naming {
	case NamingJSON, NamingProto:
	default:
		return fmt.Errorf("invalid naming %q: must be %q or %q", c.Naming, NamingJSON, NamingProto)
	}
	switch c.EnumType {
	case EnumTypeString, EnumTypeInteger:
	default:
		return fmt.Errorf("invalid enum_type %q: must be %q or %q", c.EnumType, EnumTypeString, EnumTypeInteger)
	}
	return nil
}

func parseToolOptions(method *protogen.Method) (*annotationsv1.ToolOptions, bool) {
	opts := method.Desc.Options()
	if opts == nil || !proto.HasExtension(opts, annotationsv1.E_Tool) {
		return nil, false
	}
	ext, ok := proto.GetExtension(opts, annotationsv1.E_Tool).(*annotationsv1.ToolOptions)
	if !ok || ext == nil {
		return nil, false
	}
	return ext, true
}

// resolveHTTPBinding extracts the primary google.api.http binding for standard HTTP methods
// (GET, PUT, POST, DELETE, PATCH). Other patterns (e.g. custom) and missing annotations
// return empty strings.
func resolveHTTPBinding(method *protogen.Method) (httpMethod, httpPath string) {
	opts := method.Desc.Options()
	if opts == nil || !proto.HasExtension(opts, annotations.E_Http) {
		return "", ""
	}
	rule, ok := proto.GetExtension(opts, annotations.E_Http).(*annotations.HttpRule)
	if !ok || rule == nil {
		return "", ""
	}
	switch p := rule.GetPattern().(type) {
	case *annotations.HttpRule_Get:
		return "GET", p.Get
	case *annotations.HttpRule_Put:
		return "PUT", p.Put
	case *annotations.HttpRule_Post:
		return "POST", p.Post
	case *annotations.HttpRule_Delete:
		return "DELETE", p.Delete
	case *annotations.HttpRule_Patch:
		return "PATCH", p.Patch
	default:
		return "", ""
	}
}

func resolveToolName(method *protogen.Method, toolOpts *annotationsv1.ToolOptions, prefix string) (string, error) {
	base := strings.TrimSpace(toolOpts.GetName())
	if base == "" {
		base = toSnakeCase(string(method.Desc.Name()))
	}
	name := prefix + base
	if !validToolNamePattern.MatchString(name) {
		return "", fmt.Errorf(
			"rpc %s: resolved MCP tool name %q does not match %s",
			method.Desc.FullName(),
			name,
			validToolNamePattern.String(),
		)
	}
	return name, nil
}

func resolveToolDescription(method *protogen.Method, toolOpts *annotationsv1.ToolOptions) string {
	if desc := strings.TrimSpace(toolOpts.GetDescription()); desc != "" {
		return desc
	}
	if opts := method.Desc.Options(); opts != nil && proto.HasExtension(opts, openapiv3.E_Operation) {
		if op, ok := proto.GetExtension(opts, openapiv3.E_Operation).(*openapiv3.Operation); ok && op != nil {
			if desc := strings.TrimSpace(op.GetDescription()); desc != "" {
				return desc
			}
			if summary := strings.TrimSpace(op.GetSummary()); summary != "" {
				return summary
			}
		}
	}
	return cleanComment(method.Comments.Leading)
}

func parseFieldOptions(field *protogen.Field) (*annotationsv1.FieldOptions, bool) {
	opts := field.Desc.Options()
	if opts == nil || !proto.HasExtension(opts, annotationsv1.E_Field) {
		return nil, false
	}
	ext, ok := proto.GetExtension(opts, annotationsv1.E_Field).(*annotationsv1.FieldOptions)
	if !ok || ext == nil {
		return nil, false
	}
	return ext, true
}

func isFieldIgnored(field *protogen.Field) bool {
	if fieldOpts, ok := parseFieldOptions(field); ok {
		return fieldOpts.GetIgnore()
	}
	return false
}

func resolveFieldDescription(field *protogen.Field) string {
	if fieldOpts, ok := parseFieldOptions(field); ok {
		if desc := strings.TrimSpace(fieldOpts.GetDescription()); desc != "" {
			return desc
		}
	}
	if opts := field.Desc.Options(); opts != nil && proto.HasExtension(opts, openapiv3.E_Property) {
		if prop, ok := proto.GetExtension(opts, openapiv3.E_Property).(*openapiv3.Schema); ok && prop != nil {
			if desc := strings.TrimSpace(prop.GetDescription()); desc != "" {
				return desc
			}
		}
	}
	return cleanComment(field.Comments.Leading)
}

func isFieldRequired(field *protogen.Field) bool {
	if fieldOpts, ok := parseFieldOptions(field); ok && fieldOpts.Required != nil {
		return *fieldOpts.Required
	}
	opts := field.Desc.Options()
	if opts == nil || !proto.HasExtension(opts, annotations.E_FieldBehavior) {
		return false
	}
	behaviors, ok := proto.GetExtension(opts, annotations.E_FieldBehavior).([]annotations.FieldBehavior)
	if !ok {
		return false
	}
	for _, b := range behaviors {
		if b == annotations.FieldBehavior_REQUIRED {
			return true
		}
	}
	return false
}

func cleanComment(c protogen.Comments) string {
	raw := strings.TrimSpace(string(c))
	if raw == "" {
		return ""
	}
	lines := strings.Split(raw, "\n")
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	return strings.Join(cleaned, "\n")
}

func toSnakeCase(s string) string {
	runes := []rune(s)
	if len(runes) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(runes) + 4)
	for i, r := range runes {
		if unicode.IsUpper(r) {
			if i > 0 {
				prev := runes[i-1]
				nextIsLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
				if prev != '_' && (unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextIsLower)) {
					b.WriteByte('_')
				}
			}
			b.WriteRune(unicode.ToLower(r))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}
