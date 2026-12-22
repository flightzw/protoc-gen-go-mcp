package gen

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const int64StringHint = "64-bit integer encoded as a base-10 string"

func buildInputSchemaJSON(msg *protogen.Message, cfg Config) (string, error) {
	visited := make(map[protoreflect.FullName]bool)
	schema := buildMessageSchema(msg, cfg, visited)
	if schema["type"] != "object" {
		schema = map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		}
	}
	if _, ok := schema["properties"]; !ok {
		schema["properties"] = map[string]any{}
	}
	data, err := json.Marshal(schema)
	if err != nil {
		return "", fmt.Errorf("marshal input schema for %s: %w", msg.Desc.FullName(), err)
	}
	return string(data), nil
}

func buildMessageSchema(
	msg *protogen.Message,
	cfg Config,
	visited map[protoreflect.FullName]bool,
) map[string]any {
	if wkt, ok := buildWellKnownTypeSchema(msg.Desc.FullName()); ok {
		return wkt
	}

	fullName := msg.Desc.FullName()
	if visited[fullName] {
		return map[string]any{"type": "object"}
	}
	visited[fullName] = true
	defer delete(visited, fullName)

	properties := make(map[string]any, len(msg.Fields))
	var required []string

	type oneofGroup struct {
		name     string
		fields   []string
		required bool
	}
	oneofGroups := make(map[string]*oneofGroup)
	var oneofOrder []string

	for _, field := range msg.Fields {
		if isFieldIgnored(field) {
			continue
		}
		propName := fieldPropertyName(field, cfg)
		propSchema := buildFieldSchema(field, cfg, visited)

		isRealOneof := field.Oneof != nil && !field.Desc.HasOptionalKeyword()
		if isRealOneof {
			groupName := string(field.Oneof.Desc.Name())
			grp, exists := oneofGroups[groupName]
			if !exists {
				grp = &oneofGroup{name: groupName}
				oneofGroups[groupName] = grp
				oneofOrder = append(oneofOrder, groupName)
			}
			grp.fields = append(grp.fields, propName)
			if isFieldRequired(field) {
				grp.required = true
			}
			appendDescription(propSchema, fmt.Sprintf("oneof %s", groupName))
		} else if isFieldRequired(field) {
			required = append(required, propName)
		}

		properties[propName] = propSchema
	}

	schema := map[string]any{
		"type":       "object",
		"properties": properties,
	}
	if len(required) > 0 {
		schema["required"] = required
	}

	if len(oneofOrder) > 0 {
		constraints := make([]map[string]any, 0, len(oneofOrder))
		for _, groupName := range oneofOrder {
			grp := oneofGroups[groupName]
			branches := make([]map[string]any, 0, len(grp.fields)+1)
			anySet := make([]map[string]any, 0, len(grp.fields))
			for _, f := range grp.fields {
				reqBranch := map[string]any{"required": []string{f}}
				branches = append(branches, reqBranch)
				anySet = append(anySet, reqBranch)
			}
			if !grp.required {
				branches = append(branches, map[string]any{
					"not": map[string]any{"anyOf": anySet},
				})
			}
			constraints = append(constraints, map[string]any{"oneOf": branches})
		}
		if len(constraints) == 1 {
			schema["oneOf"] = constraints[0]["oneOf"]
		} else {
			schema["allOf"] = constraints
		}
	}

	return schema
}

func buildFieldSchema(
	field *protogen.Field,
	cfg Config,
	visited map[protoreflect.FullName]bool,
) map[string]any {
	desc := resolveFieldDescription(field)

	if field.Desc.IsMap() {
		valField := field.Message.Fields[1]
		valSchema := buildSingularSchema(valField, cfg, visited)
		schema := map[string]any{
			"type":                 "object",
			"additionalProperties": valSchema,
		}
		if desc != "" {
			schema["description"] = desc
		}
		return schema
	}

	if field.Desc.IsList() {
		itemSchema := buildSingularSchema(field, cfg, visited)
		schema := map[string]any{
			"type":  "array",
			"items": itemSchema,
		}
		if desc != "" {
			schema["description"] = desc
		}
		return schema
	}

	schema := buildSingularSchema(field, cfg, visited)
	if desc != "" {
		prependDescription(schema, desc)
	}
	applyFieldOptionHints(schema, field, cfg)
	return schema
}

func applyFieldOptionHints(schema map[string]any, field *protogen.Field, cfg Config) {
	fieldOpts, ok := parseFieldOptions(field)
	if !ok {
		return
	}
	if format := strings.TrimSpace(fieldOpts.GetFormat()); format != "" {
		schema["format"] = format
	}
	if def := strings.TrimSpace(fieldOpts.GetDefaultValue()); def != "" {
		schema["default"] = parseDefaultValue(def, field, cfg)
	}
}

func parseDefaultValue(raw string, field *protogen.Field, cfg Config) any {
	switch field.Desc.Kind() {
	case protoreflect.BoolKind:
		if v, err := strconv.ParseBool(raw); err == nil {
			return v
		}
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return v
		}
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		if v, err := strconv.ParseFloat(raw, 64); err == nil {
			return v
		}
	case protoreflect.EnumKind:
		if cfg.EnumType == EnumTypeInteger {
			if v, err := strconv.ParseInt(raw, 10, 32); err == nil {
				return v
			}
		}
	}
	return raw
}

func buildSingularSchema(
	field *protogen.Field,
	cfg Config,
	visited map[protoreflect.FullName]bool,
) map[string]any {
	switch field.Desc.Kind() {
	case protoreflect.StringKind:
		return map[string]any{"type": "string"}
	case protoreflect.BytesKind:
		return map[string]any{
			"type":            "string",
			"contentEncoding": "base64",
		}
	case protoreflect.BoolKind:
		return map[string]any{"type": "boolean"}
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		return map[string]any{"type": "integer"}
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind,
		protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return map[string]any{
			"type":        "string",
			"description": int64StringHint,
		}
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return map[string]any{"type": "number"}
	case protoreflect.EnumKind:
		return buildEnumSchema(field.Enum, cfg)
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return buildMessageSchema(field.Message, cfg, visited)
	default:
		return map[string]any{"type": "object"}
	}
}

func buildEnumSchema(enum *protogen.Enum, cfg Config) map[string]any {
	if enum == nil {
		if cfg.EnumType == EnumTypeInteger {
			return map[string]any{"type": "integer"}
		}
		return map[string]any{"type": "string"}
	}

	values := make([]any, 0, len(enum.Values))
	hints := make([]string, 0, len(enum.Values))
	for _, v := range enum.Values {
		num := int32(v.Desc.Number())
		name := string(v.Desc.Name())
		comment := cleanComment(v.Comments.Leading)
		if comment == "" {
			comment = cleanComment(v.Comments.Trailing)
		}
		if cfg.EnumType == EnumTypeInteger {
			values = append(values, num)
			if comment != "" {
				hints = append(hints, fmt.Sprintf("%d=%s (%s)", num, name, comment))
			} else {
				hints = append(hints, fmt.Sprintf("%d=%s", num, name))
			}
		} else {
			values = append(values, name)
			if comment != "" {
				hints = append(hints, fmt.Sprintf("%s (%s)", name, comment))
			} else {
				hints = append(hints, name)
			}
		}
	}

	schemaType := "string"
	if cfg.EnumType == EnumTypeInteger {
		schemaType = "integer"
	}
	schema := map[string]any{
		"type": schemaType,
		"enum": values,
	}
	if len(hints) > 0 {
		schema["description"] = "Allowed values: " + strings.Join(hints, ", ")
	}
	return schema
}

func buildWellKnownTypeSchema(fullName protoreflect.FullName) (map[string]any, bool) {
	switch fullName {
	case "google.protobuf.Timestamp":
		return map[string]any{
			"type":   "string",
			"format": "date-time",
		}, true
	case "google.protobuf.Duration":
		return map[string]any{
			"type":        "string",
			"description": `Duration string in protobuf JSON format (e.g. "3.5s")`,
		}, true
	case "google.protobuf.Empty":
		return map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		}, true
	case "google.protobuf.Struct":
		return map[string]any{"type": "object"}, true
	case "google.protobuf.Value":
		return map[string]any{}, true
	case "google.protobuf.ListValue":
		return map[string]any{
			"type":  "array",
			"items": map[string]any{},
		}, true
	case "google.protobuf.FieldMask":
		return map[string]any{
			"type":        "string",
			"description": "Comma-separated field paths (e.g. \"field1,field2.sub\")",
		}, true
	case "google.protobuf.StringValue":
		return map[string]any{"type": "string"}, true
	case "google.protobuf.BytesValue":
		return map[string]any{
			"type":            "string",
			"contentEncoding": "base64",
		}, true
	case "google.protobuf.BoolValue":
		return map[string]any{"type": "boolean"}, true
	case "google.protobuf.Int32Value", "google.protobuf.UInt32Value":
		return map[string]any{"type": "integer"}, true
	case "google.protobuf.Int64Value", "google.protobuf.UInt64Value":
		return map[string]any{
			"type":        "string",
			"description": int64StringHint,
		}, true
	case "google.protobuf.FloatValue", "google.protobuf.DoubleValue":
		return map[string]any{"type": "number"}, true
	default:
		return nil, false
	}
}

func fieldPropertyName(field *protogen.Field, cfg Config) string {
	if cfg.Naming == NamingProto {
		return string(field.Desc.Name())
	}
	return field.Desc.JSONName()
}

func prependDescription(schema map[string]any, prefix string) {
	if prefix == "" {
		return
	}
	existing, _ := schema["description"].(string)
	if existing == "" {
		schema["description"] = prefix
		return
	}
	schema["description"] = prefix + " (" + existing + ")"
}

func appendDescription(schema map[string]any, suffix string) {
	if suffix == "" {
		return
	}
	existing, _ := schema["description"].(string)
	if existing == "" {
		schema["description"] = suffix
		return
	}
	schema["description"] = existing + " (" + suffix + ")"
}
