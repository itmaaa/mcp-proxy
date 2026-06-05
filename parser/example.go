package parser

import (
	"strings"

	"github.com/getkin/kin-openapi/openapi3"

	"mcp-proxy/requester"
)

// ---------------------------------------------------------------------------
// Example value generation: schema -> JSON value usable as a tool-call template
//
// Dashboard clients can copy the generated value directly as tools/call
// arguments. Body payloads keep their top-level "body" wrapper so the example
// matches the real call contract instead of the flattened BodyFields view.
//
// Value priority:
//   1. schema.Example
//   2. schema.Default
//   3. schema.Enum[0]
//   4. type-based placeholder:
//      string  -> "string"
//      integer -> 0
//      number  -> 0
//      boolean -> true
//      array   -> [<items example>]
//      object  -> recursively filled properties
//      other   -> nil
//
// The depth guard truncates circular refs before they can recurse forever.
// ---------------------------------------------------------------------------

const exampleMaxDepth = 8

// generateExampleFromSchema builds the dashboard example value for one schema.
func generateExampleFromSchema(schema *openapi3.SchemaRef) interface{} {
	return generateExample(schema, 0)
}

// generateExample recursively materializes a schema into a JSON-like value.
func generateExample(schema *openapi3.SchemaRef, depth int) interface{} {
	if schema == nil || schema.Value == nil {
		return nil
	}
	if depth > exampleMaxDepth {
		// Show the UI where a recursive schema was truncated.
		return "<...>"
	}

	s := schema.Value

	// Priority 1: explicit example.
	if s.Example != nil {
		return s.Example
	}
	// Priority 2: default value.
	if s.Default != nil {
		return s.Default
	}
	// Priority 3: first enum value.
	if len(s.Enum) > 0 && s.Enum[0] != nil {
		return s.Enum[0]
	}

	// Priority 4: composition. These schemas often omit Type, so handle them
	// before the typeless object fallback.
	if len(s.AllOf) > 0 {
		return mergeAllOfExample(s, depth)
	}
	if len(s.OneOf) > 0 {
		if v, ok := firstNonNilExample(s.OneOf, depth); ok {
			return v
		}
	}
	if len(s.AnyOf) > 0 {
		if v, ok := firstNonNilExample(s.AnyOf, depth); ok {
			return v
		}
	}

	// Priority 5: type-based placeholder.
	if s.Type == nil || len(s.Type.Slice()) == 0 {
		// A typeless schema with properties is still an object.
		if len(s.Properties) > 0 {
			out := make(map[string]interface{}, len(s.Properties))
			for name, propRef := range s.Properties {
				out[name] = generateExample(propRef, depth+1)
			}
			return out
		}
		return map[string]interface{}{}
	}

	switch {
	case s.Type.Includes(openapi3.TypeArray):
		var item interface{}
		if s.Items != nil {
			item = generateExample(s.Items, depth+1)
		} else {
			item = "string"
		}
		return []interface{}{item}

	case s.Type.Includes(openapi3.TypeObject):
		out := make(map[string]interface{}, len(s.Properties))
		for name, propRef := range s.Properties {
			out[name] = generateExample(propRef, depth+1)
		}
		return out

	case s.Type.Includes(openapi3.TypeString):
		// Format-specific placeholders are more useful than plain "string".
		switch strings.ToLower(s.Format) {
		case "date-time":
			return "2024-01-01T00:00:00Z"
		case "date":
			return "2024-01-01"
		case "uuid":
			return "00000000-0000-0000-0000-000000000000"
		case "email":
			return "user@example.com"
		case "uri", "url":
			return "https://example.com"
		case "binary", "byte":
			return "<binary>"
		}
		return "string"

	case s.Type.Includes(openapi3.TypeInteger), s.Type.Includes(openapi3.TypeNumber):
		return 0

	case s.Type.Includes(openapi3.TypeBoolean):
		return true

	default:
		return nil
	}
}

// mergeAllOfExample merges object examples from an allOf schema. Top-level
// Properties are included too, which supports specs that put allOf and
// properties side by side.
func mergeAllOfExample(s *openapi3.Schema, depth int) interface{} {
	merged := make(map[string]interface{})
	for name, propRef := range s.Properties {
		merged[name] = generateExample(propRef, depth+1)
	}
	for _, sub := range s.AllOf {
		if sub == nil || sub.Value == nil {
			continue
		}
		ex := generateExample(sub, depth+1)
		m, ok := ex.(map[string]interface{})
		if !ok {
			continue
		}
		for k, v := range m {
			merged[k] = v
		}
	}
	return merged
}

// firstNonNilExample returns the first renderable example from oneOf / anyOf.
// Examples can only show one valid shape, so the first non-nil schema wins.
func firstNonNilExample(refs openapi3.SchemaRefs, depth int) (interface{}, bool) {
	for _, sub := range refs {
		if sub == nil || sub.Value == nil {
			continue
		}
		ex := generateExample(sub, depth+1)
		if ex != nil {
			return ex, true
		}
	}
	return nil, false
}

// ---------------------------------------------------------------------------
// Request / Response example assembly
// ---------------------------------------------------------------------------

// buildRequestExample assembles a tools/call arguments template:
//   - path / query / header parameters stay flat at top level
//   - JSON bodies are wrapped in "body"
//   - multipart fields and files stay flat
//
// This keeps the callable contract separate from the flattened BodyFields
// detail table.
func buildRequestExample(
	pathParams []requester.PathParamInfo,
	queryParams []requester.QueryParamInfo,
	headerParams []requester.HeaderParamInfo,
	bodySchema *openapi3.SchemaRef,
	formFields []requester.BodyFieldInfo,
	fileUpload *requester.FileUploadConfig,
) interface{} {
	out := make(map[string]interface{})

	for _, p := range pathParams {
		out[p.Name] = placeholderForType(p.Type, "")
	}
	for _, q := range queryParams {
		out[q.Name] = placeholderForType(q.Type, q.ItemsType)
	}
	for _, h := range headerParams {
		out[h.Name] = placeholderForType(h.Type, "")
	}

	// Multipart fields stay flat and are not wrapped in body.
	if fileUpload != nil || len(formFields) > 0 {
		for _, field := range formFields {
			out[field.Name] = placeholderForType(field.Type, "")
		}
		if fileUpload != nil {
			fieldName := fileUpload.FieldName
			if fieldName == "" {
				fieldName = "file"
			}
			out[fieldName] = "<binary>"
		}
		return out
	}

	// JSON bodies use the top-level body wrapper.
	if bodySchema != nil {
		out["body"] = generateExampleFromSchema(bodySchema)
	}
	return out
}

// placeholderForType creates lightweight placeholders for path/query/header
// fields, which are usually flat and rarely carry examples.
func placeholderForType(typ, itemsType string) interface{} {
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "integer", "number":
		return 0
	case "boolean":
		return true
	case "array":
		return []interface{}{placeholderForType(itemsType, "")}
	case "":
		// OpenAPI defaults unspecified simple parameters to string.
		return "string"
	default:
		return "string"
	}
}

// buildResponseExamples renders response examples keyed by the spec's raw
// status code string, such as "200", "default", or "4XX".
//
// Only the first content type per response is used; most specs expose JSON
// only, and the dashboard does not need a content-type matrix yet.
//
// Responses without content are kept as short description placeholders so
// non-200 status codes remain visible in the dashboard.
func buildResponseExamples(op *openapi3.Operation) map[string]interface{} {
	if op == nil || op.Responses == nil {
		return nil
	}
	out := make(map[string]interface{})
	for code, ref := range op.Responses.Map() {
		if ref == nil || ref.Value == nil {
			continue
		}
		if ex, ok := exampleFromResponseContent(ref.Value); ok {
			out[code] = ex
			continue
		}
		desc := ""
		if ref.Value.Description != nil {
			desc = strings.TrimSpace(*ref.Value.Description)
		}
		if desc == "" {
			desc = "no schema"
		}
		// Angle brackets distinguish description placeholders from JSON values.
		out[code] = "<" + desc + ">"
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// exampleFromResponseContent extracts a concrete response example. The boolean
// separates "content exists but rendered empty" from "no content declared".
func exampleFromResponseContent(rv *openapi3.Response) (interface{}, bool) {
	if rv == nil {
		return nil, false
	}
	for _, mt := range rv.Content {
		if mt == nil {
			continue
		}
		// Priority: mt.Example > first mt.Examples entry > schema-derived value.
		if mt.Example != nil {
			return mt.Example, true
		}
		if len(mt.Examples) > 0 {
			for _, ex := range mt.Examples {
				if ex == nil || ex.Value == nil {
					continue
				}
				return ex.Value.Value, true
			}
		}
		if mt.Schema != nil {
			return generateExampleFromSchema(mt.Schema), true
		}
	}
	return nil, false
}
