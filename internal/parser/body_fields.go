package parser

import (
	"sort"
	"strings"

	"mcp-proxy/internal/requester"
	"github.com/getkin/kin-openapi/openapi3"
)

// extractBodyFields flattens an OpenAPI request-body schema into a list of
// "dotted" body fields that we expose to the LLM. Object properties become
// "field" / "field.subfield"; arrays become "field[]".
//
// The doc parameter is currently unused; it is retained on the signature
// because the eventual ref-resolution implementation will need it.
func extractBodyFields(schema *openapi3.SchemaRef, doc *openapi3.T) []requester.BodyFieldInfo {
	if schema == nil || schema.Value == nil {
		return nil
	}
	_ = doc

	fields := make([]requester.BodyFieldInfo, 0)
	appendBodyFields(&fields, schema, "", false)
	return fields
}

// appendBodyFields walks an object schema's properties (sorted for stable
// output) and appends a BodyFieldInfo for each, recursing into nested
// objects/arrays via appendNestedBodyFields. For non-object root schemas the
// whole body is described as a single "body" entry.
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

// appendNestedBodyFields handles the recursion step: nested objects are
// flattened into "prefix.field" entries; arrays get the "[]" suffix on their
// prefix and then are flattened the same way. Scalars terminate the recursion.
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
