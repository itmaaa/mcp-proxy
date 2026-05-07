package parser

import (
	"fmt"
	"sort"
	"strings"

	"mcp-proxy/internal/requester"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/mark3labs/mcp-go/mcp"
)

// schemaToMCPOptions converts an OpenAPI schema to MCP tool option
//
// Unknown / missing types fall back to a generic object so the LLM still sees
// a parameter slot rather than nothing.
func schemaToMCPOptions(schema *openapi3.SchemaRef, name string, required bool, doc *openapi3.T) mcp.ToolOption {
	if schema == nil || schema.Value == nil || schema.Value.Type == nil {
		return requestBodyFallback(name, required)
	}

	baseOpts := []mcp.PropertyOption{
		mcp.Description(schema.Value.Description),
	}
	if required {
		baseOpts = append(baseOpts, mcp.Required())
	}

	t := schema.Value.Type
	switch {
	case t.Includes(openapi3.TypeArray):
		return createArrayOption(schema, name, baseOpts)
	case t.Includes(openapi3.TypeObject):
		return createObjectOption(schema, name, baseOpts, doc)
	case t.Includes(openapi3.TypeString):
		return createStringOption(schema, name, baseOpts)
	case t.Includes(openapi3.TypeNumber) || t.Includes(openapi3.TypeInteger):
		return createNumberOption(schema, name, baseOpts)
	case t.Includes(openapi3.TypeBoolean):
		return mcp.WithBoolean(name, baseOpts...)
	default:
		return unknownTypeFallback(schema, name, baseOpts)
	}
}

// requestBodyFallback builds a generic "Request body" object option used when
// the schema is nil or has no declared type — typical for free-form payloads.
func requestBodyFallback(name string, required bool) mcp.ToolOption {
	opts := []mcp.PropertyOption{mcp.Description("Request body")}
	if required {
		opts = append(opts, mcp.Required())
	}
	return mcp.WithObject(name, opts...)
}

// unknownTypeFallback builds a generic object option whose description warns
// about the unknown type list, so the failure mode is observable in the tool
// description rather than silent.
//
// Fallback to string with a warning in the description
func unknownTypeFallback(schema *openapi3.SchemaRef, name string, baseOpts []mcp.PropertyOption) mcp.ToolOption {
	opts := append(baseOpts,
		mcp.Description(fmt.Sprintf(
			"%s (unknown type: %v)",
			schema.Value.Description,
			schema.Value.Type.Slice(), // show all allowed types
		)),
	)
	return mcp.WithObject(name, opts...)
}

func createArrayOption(schema *openapi3.SchemaRef, name string, baseOpts []mcp.PropertyOption) mcp.ToolOption {
	arrayOpts := baseOpts
	if schema.Value.Items != nil {
		itemSchema := schema.Value.Items
		arrayOpts = append(arrayOpts, mcp.Items(itemSchema))
	}
	return mcp.WithArray(name, arrayOpts...)
}

func createObjectOption(schema *openapi3.SchemaRef, name string, baseOpts []mcp.PropertyOption, doc *openapi3.T) mcp.ToolOption {
	objOpts := baseOpts
	if len(schema.Value.Properties) > 0 {
		props := make(map[string]interface{}, len(schema.Value.Properties))
		for propName, propSchema := range schema.Value.Properties {
			// Convert each property schema to JSON schema format
			props[propName] = propertyToJSONSchema(propSchema)
		}
		objOpts = append(objOpts, mcp.Properties(props))
	}

	// Add constraints for the object itself
	if schema.Value.MaxProps != nil {
		objOpts = append(objOpts, mcp.MaxProperties(int(*schema.Value.MaxProps)))
	}
	if schema.Value.MinProps != 0 {
		objOpts = append(objOpts, mcp.MinProperties(int(schema.Value.MinProps)))
	}
	if schema.Value.AdditionalProperties.Has != nil && *schema.Value.AdditionalProperties.Has {
		if schema.Value.AdditionalProperties.Schema != nil {
			objOpts = append(objOpts, mcp.AdditionalProperties(schema.Value.AdditionalProperties.Schema))
		} else {
			objOpts = append(objOpts, mcp.AdditionalProperties(true))
		}
	}

	// Add required fields list at the object level if there are any
	if len(schema.Value.Required) > 0 {
		objOpts = append(objOpts, func(m map[string]any) {
			m["required"] = schema.Value.Required
		})
	}

	return mcp.WithObject(name, objOpts...)
}

// propertyToJSONSchema converts a single OpenAPI property schema into a flat
// JSON-Schema-shaped map suitable for embedding inside an mcp.Properties call.
func propertyToJSONSchema(propSchema *openapi3.SchemaRef) map[string]interface{} {
	out := make(map[string]interface{})
	if propSchema == nil || propSchema.Value == nil {
		return out
	}
	v := propSchema.Value
	if v.Type != nil {
		out["type"] = v.Type.Slice()[0]
	}
	if v.Description != "" {
		out["description"] = v.Description
	}
	// Add other constraints based on type
	switch {
	case v.Type.Includes(openapi3.TypeString):
		applyStringConstraints(out, v)
	case v.Type.Includes(openapi3.TypeNumber) || v.Type.Includes(openapi3.TypeInteger):
		applyNumberConstraints(out, v)
	}
	return out
}

func applyStringConstraints(out map[string]interface{}, v *openapi3.Schema) {
	if v.MaxLength != nil {
		out["maxLength"] = *v.MaxLength
	}
	if v.MinLength != 0 {
		out["minLength"] = v.MinLength
	}
	if v.Pattern != "" {
		out["pattern"] = v.Pattern
	}
	if len(v.Enum) > 0 {
		out["enum"] = v.Enum
	}
}

func applyNumberConstraints(out map[string]interface{}, v *openapi3.Schema) {
	if v.Max != nil {
		out["maximum"] = *v.Max
	}
	if v.Min != nil {
		out["minimum"] = *v.Min
	}
	if v.MultipleOf != nil {
		out["multipleOf"] = *v.MultipleOf
	}
}

func createStringOption(schema *openapi3.SchemaRef, name string, baseOpts []mcp.PropertyOption) mcp.ToolOption {
	stringOpts := baseOpts
	if len(schema.Value.Enum) > 0 {
		enumValues := make([]string, 0, len(schema.Value.Enum))
		for _, val := range schema.Value.Enum {
			if strVal, ok := val.(string); ok {
				enumValues = append(enumValues, strVal)
			}
		}
		if len(enumValues) > 0 {
			stringOpts = append(stringOpts, mcp.Enum(enumValues...))
		}
	}
	if schema.Value.MaxLength != nil {
		stringOpts = append(stringOpts, mcp.MaxLength(int(*schema.Value.MaxLength)))
	}
	if schema.Value.MinLength != 0 {
		stringOpts = append(stringOpts, mcp.MinLength(int(schema.Value.MinLength)))
	}
	if schema.Value.Pattern != "" {
		stringOpts = append(stringOpts, mcp.Pattern(schema.Value.Pattern))
	}
	return mcp.WithString(name, stringOpts...)
}

func createNumberOption(schema *openapi3.SchemaRef, name string, baseOpts []mcp.PropertyOption) mcp.ToolOption {
	numberOpts := baseOpts
	if schema.Value.Max != nil {
		numberOpts = append(numberOpts, mcp.Max(*schema.Value.Max))
	}
	if schema.Value.Min != nil {
		numberOpts = append(numberOpts, mcp.Min(*schema.Value.Min))
	}
	if schema.Value.MultipleOf != nil {
		numberOpts = append(numberOpts, mcp.MultipleOf(*schema.Value.MultipleOf))
	}
	return mcp.WithNumber(name, numberOpts...)
}

func extractBodyFields(schema *openapi3.SchemaRef, doc *openapi3.T) []requester.BodyFieldInfo {
	if schema == nil || schema.Value == nil {
		return nil
	}
	_ = doc

	fields := make([]requester.BodyFieldInfo, 0)
	appendBodyFields(&fields, schema, "", false)
	return fields
}

func appendBodyFields(fields *[]requester.BodyFieldInfo, schema *openapi3.SchemaRef, prefix string, required bool) {
	if schema == nil || schema.Value == nil {
		return
	}

	s := schema.Value
	if isObjectSchema(schema) {
		names := make([]string, 0, len(s.Properties))
		for name := range s.Properties {
			names = append(names, name)
		}
		sort.Strings(names)

		requiredSet := make(map[string]struct{}, len(s.Required))
		for _, name := range s.Required {
			requiredSet[name] = struct{}{}
		}

		for _, name := range names {
			propSchema := s.Properties[name]
			fieldName := joinFieldPath(prefix, name)
			_, isRequired := requiredSet[name]
			*fields = append(*fields, requester.BodyFieldInfo{
				Name:        fieldName,
				Type:        schemaTypeLabel(propSchema),
				Required:    isRequired,
				Description: strings.TrimSpace(schemaDescription(propSchema)),
			})
			appendNestedBodyFields(fields, propSchema, fieldName, isRequired)
		}
		return
	}

	if prefix == "" {
		*fields = append(*fields, requester.BodyFieldInfo{
			Name:        "body",
			Type:        schemaTypeLabel(schema),
			Required:    required,
			Description: strings.TrimSpace(schemaDescription(schema)),
		})
		appendNestedBodyFields(fields, schema, "body", required)
	}
}

func appendNestedBodyFields(fields *[]requester.BodyFieldInfo, schema *openapi3.SchemaRef, prefix string, required bool) {
	if schema == nil || schema.Value == nil {
		return
	}

	switch {
	case isObjectSchema(schema):
		appendBodyFields(fields, schema, prefix, required)
	case isArraySchema(schema) && schema.Value.Items != nil && schema.Value.Items.Value != nil:
		itemPrefix := prefix + "[]"
		itemSchema := schema.Value.Items
		if isObjectSchema(itemSchema) {
			appendBodyFields(fields, itemSchema, itemPrefix, required)
			return
		}
		if isArraySchema(itemSchema) {
			*fields = append(*fields, requester.BodyFieldInfo{
				Name:        itemPrefix,
				Type:        schemaTypeLabel(itemSchema),
				Required:    required,
				Description: strings.TrimSpace(schemaDescription(itemSchema)),
			})
			appendNestedBodyFields(fields, itemSchema, itemPrefix, required)
		}
	}
}

func joinFieldPath(prefix, name string) string {
	if prefix == "" {
		return name
	}
	if strings.HasSuffix(prefix, "[]") {
		return prefix + "." + name
	}
	return prefix + "." + name
}

func schemaTypeLabel(schema *openapi3.SchemaRef) string {
	if schema == nil || schema.Value == nil || schema.Value.Type == nil || len(schema.Value.Type.Slice()) == 0 {
		return "object"
	}

	s := schema.Value
	switch {
	case s.Type.Includes(openapi3.TypeArray):
		itemType := "any"
		if s.Items != nil {
			itemType = schemaTypeLabel(s.Items)
		}
		return "array<" + itemType + ">"
	case s.Type.Includes(openapi3.TypeObject):
		return "object"
	default:
		return strings.Join(s.Type.Slice(), "|")
	}
}

func schemaDescription(schema *openapi3.SchemaRef) string {
	if schema == nil || schema.Value == nil {
		return ""
	}
	return schema.Value.Description
}

func isObjectSchema(schema *openapi3.SchemaRef) bool {
	return schema != nil && schema.Value != nil && schema.Value.Type != nil && schema.Value.Type.Includes(openapi3.TypeObject)
}

func isArraySchema(schema *openapi3.SchemaRef) bool {
	return schema != nil && schema.Value != nil && schema.Value.Type != nil && schema.Value.Type.Includes(openapi3.TypeArray)
}
