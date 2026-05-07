package parser

import (
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/mark3labs/mcp-go/mcp"
)

// createArrayOption builds an mcp.WithArray option, attaching the items
// schema if the OpenAPI schema declares one.
func createArrayOption(schema *openapi3.SchemaRef, name string, baseOpts []mcp.PropertyOption) mcp.ToolOption {
	arrayOpts := baseOpts
	if schema.Value.Items != nil {
		itemSchema := schema.Value.Items
		arrayOpts = append(arrayOpts, mcp.Items(itemSchema))
	}
	return mcp.WithArray(name, arrayOpts...)
}

// createObjectOption builds an mcp.WithObject option that mirrors the OpenAPI
// schema's properties, container-level constraints (min/max/additionalProps)
// and the required-fields list.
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

// applyStringConstraints copies the string-only validators (length, pattern,
// enum) from v into the JSON-Schema map.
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

// applyNumberConstraints copies numeric validators (min/max/multipleOf) from
// v into the JSON-Schema map. Used for both Number and Integer types.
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

// createStringOption builds an mcp.WithString option with the OpenAPI string
// validators (enum, max/min length, pattern) lifted onto the MCP option.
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

// createNumberOption builds an mcp.WithNumber option with the OpenAPI numeric
// validators (min/max/multipleOf) lifted onto the MCP option. Used for both
// Number and Integer types — MCP collapses them.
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
