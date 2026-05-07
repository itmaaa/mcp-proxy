package parser

import (
	"fmt"
	"strings"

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

// schemaTypeLabel renders a schema's type into a short, human-readable string
// used by the body-fields description (e.g. "array<string>", "object",
// "integer").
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

// schemaDescription returns the schema's description, defensively handling
// nil refs / values so callers don't have to.
func schemaDescription(schema *openapi3.SchemaRef) string {
	if schema == nil || schema.Value == nil {
		return ""
	}
	return schema.Value.Description
}

// isObjectSchema reports whether the schema's declared type list contains
// "object".
func isObjectSchema(schema *openapi3.SchemaRef) bool {
	return schema != nil && schema.Value != nil && schema.Value.Type != nil && schema.Value.Type.Includes(openapi3.TypeObject)
}

// isArraySchema reports whether the schema's declared type list contains
// "array".
func isArraySchema(schema *openapi3.SchemaRef) bool {
	return schema != nil && schema.Value != nil && schema.Value.Type != nil && schema.Value.Type.Includes(openapi3.TypeArray)
}
