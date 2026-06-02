package parser

import (
	"fmt"
	"mcp-proxy/requester"
	"sort"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/mark3labs/mcp-go/mcp"
)

// ---------------------------------------------------------------------------
// Schema → MCP option conversion
// ---------------------------------------------------------------------------

// schemaToMCPOptions converts an OpenAPI schema to MCP tool option
//
// Unknown / missing types fall back to a generic object so the LLM still sees
// a parameter slot rather than nothing.
func schemaToMCPOptions(schema *openapi3.SchemaRef, name string, required bool) mcp.ToolOption {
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
		return createObjectOption(schema, name, baseOpts)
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
func unknownTypeFallback(schema *openapi3.SchemaRef, name string, baseOpts []mcp.PropertyOption) mcp.ToolOption {
	opts := append(baseOpts,
		mcp.Description(fmt.Sprintf(
			"%s (unknown type: %v)",
			schema.Value.Description,
			schema.Value.Type.Slice(),
		)),
	)
	return mcp.WithObject(name, opts...)
}

// ---------------------------------------------------------------------------
// MCP option builders per OpenAPI type
// ---------------------------------------------------------------------------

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
func createObjectOption(schema *openapi3.SchemaRef, name string, baseOpts []mcp.PropertyOption) mcp.ToolOption {
	objOpts := baseOpts
	if len(schema.Value.Properties) > 0 {
		props := make(map[string]interface{}, len(schema.Value.Properties))
		for propName, propSchema := range schema.Value.Properties {
			props[propName] = propertyToJSONSchema(propSchema)
		}
		objOpts = append(objOpts, mcp.Properties(props))
	}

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

// ---------------------------------------------------------------------------
// Schema helpers
// ---------------------------------------------------------------------------

// schemaTypeLabel renders a schema's type into a short, human-readable string
// used by the body-fields description (e.g. "array<string>", "object", "integer").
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

// isObjectSchema reports whether the schema's declared type list contains "object".
func isObjectSchema(schema *openapi3.SchemaRef) bool {
	return schema != nil && schema.Value != nil && schema.Value.Type != nil && schema.Value.Type.Includes(openapi3.TypeObject)
}

// isArraySchema reports whether the schema's declared type list contains "array".
func isArraySchema(schema *openapi3.SchemaRef) bool {
	return schema != nil && schema.Value != nil && schema.Value.Type != nil && schema.Value.Type.Includes(openapi3.TypeArray)
}

// ---------------------------------------------------------------------------
// Body field extraction (schema → flat field list)
// ---------------------------------------------------------------------------

// extractBodyFields flattens a request-body schema into a list of "dotted"
// body fields that we expose to the LLM.
// Object properties become "field" / "field.subfield"; arrays become "field[]".
func extractBodyFields(schema *openapi3.SchemaRef) []requester.BodyFieldInfo {
	if schema == nil || schema.Value == nil {
		return nil
	}
	fields := make([]requester.BodyFieldInfo, 0)
	flattenBodyFields(&fields, schema, "", false)
	return fields
}

// flattenBodyFields recursively flattens a schema into dot-notation field entries.
// prefix is the parent field path (e.g. "user.address"); required marks whether
// this field is required in its parent object (used for the root placeholder only).
func flattenBodyFields(fields *[]requester.BodyFieldInfo, schema *openapi3.SchemaRef, prefix string, required bool) {
	if schema == nil || schema.Value == nil {
		return
	}

	s := schema.Value

	// Object: iterate sorted properties, add each one, then recurse into children.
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
			flattenBodyFields(fields, propSchema, fieldName, isRequired)
		}
		return
	}

	// Non-object root: add a single "body" placeholder entry.
	if prefix == "" {
		*fields = append(*fields, requester.BodyFieldInfo{
			Name:        "body",
			Type:        schemaTypeLabel(schema),
			Required:    required,
			Description: strings.TrimSpace(schemaDescription(schema)),
		})
	}

	// Array: add "[]" suffix and recurse into items. For nested arrays,
	// also add an entry for the intermediate array level.
	if isArraySchema(schema) && s.Items != nil && s.Items.Value != nil {
		itemPrefix := prefix + "[]"
		itemSchema := s.Items
		if isArraySchema(itemSchema) {
			*fields = append(*fields, requester.BodyFieldInfo{
				Name:        itemPrefix,
				Type:        schemaTypeLabel(itemSchema),
				Required:    required,
				Description: strings.TrimSpace(schemaDescription(itemSchema)),
			})
		}
		flattenBodyFields(fields, itemSchema, itemPrefix, required)
	}
}

// extractMultipartConfig splits a multipart schema's properties into form
// fields and an optional file upload config. Properties with format: "binary"
// are treated as file uploads; all others become form fields.
func extractMultipartConfig(schema *openapi3.SchemaRef) ([]requester.BodyFieldInfo, *requester.FileUploadConfig) {
	if schema == nil || schema.Value == nil || len(schema.Value.Properties) == 0 {
		return nil, nil
	}

	names := make([]string, 0, len(schema.Value.Properties))
	for name := range schema.Value.Properties {
		names = append(names, name)
	}
	sort.Strings(names)

	requiredSet := make(map[string]bool, len(schema.Value.Required))
	for _, name := range schema.Value.Required {
		requiredSet[name] = true
	}

	var formFields []requester.BodyFieldInfo
	var fileUpload *requester.FileUploadConfig

	for _, name := range names {
		prop := schema.Value.Properties[name]
		if prop != nil && prop.Value != nil && prop.Value.Format == "binary" {
			if fileUpload == nil {
				fileUpload = &requester.FileUploadConfig{
					FieldName: name,
					Required:  requiredSet[name],
				}
				continue
			}
		}
		formFields = append(formFields, requester.BodyFieldInfo{
			Name:        name,
			Type:        schemaTypeLabel(prop),
			Required:    requiredSet[name],
			Description: strings.TrimSpace(schemaDescription(prop)),
		})
	}

	return formFields, fileUpload
}

// joinFieldPath joins a field-path prefix with a child name using a "."
// separator (or returns name alone when there is no prefix).
func joinFieldPath(prefix, name string) string {
	if prefix == "" {
		return name
	}
	if strings.HasSuffix(prefix, "[]") {
		return prefix + "." + name
	}
	return prefix + "." + name
}
