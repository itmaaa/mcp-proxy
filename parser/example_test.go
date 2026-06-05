package parser

import (
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"mcp-proxy/requester"
)

// ---------------------------------------------------------------------------
// generateExampleFromSchema
// ---------------------------------------------------------------------------

func TestGenerateExampleFromSchema_NilOrEmpty(t *testing.T) {
	assert.Nil(t, generateExampleFromSchema(nil))
	assert.Nil(t, generateExampleFromSchema(&openapi3.SchemaRef{}))

	// Typeless schemas fall back to an empty object placeholder.
	got := generateExampleFromSchema(&openapi3.SchemaRef{Value: &openapi3.Schema{}})
	assert.Equal(t, map[string]interface{}{}, got)
}

func TestGenerateExampleFromSchema_PriorityExampleDefaultEnum(t *testing.T) {
	t.Run("explicit example wins", func(t *testing.T) {
		s := &openapi3.SchemaRef{Value: &openapi3.Schema{
			Type:    &openapi3.Types{openapi3.TypeString},
			Example: "hello",
			Default: "fallback",
			Enum:    []interface{}{"a", "b"},
		}}
		assert.Equal(t, "hello", generateExampleFromSchema(s))
	})

	t.Run("default beats enum and type placeholder", func(t *testing.T) {
		s := &openapi3.SchemaRef{Value: &openapi3.Schema{
			Type:    &openapi3.Types{openapi3.TypeString},
			Default: "fallback",
			Enum:    []interface{}{"a", "b"},
		}}
		assert.Equal(t, "fallback", generateExampleFromSchema(s))
	})

	t.Run("enum first item beats type placeholder", func(t *testing.T) {
		s := &openapi3.SchemaRef{Value: &openapi3.Schema{
			Type: &openapi3.Types{openapi3.TypeString},
			Enum: []interface{}{"a", "b"},
		}}
		assert.Equal(t, "a", generateExampleFromSchema(s))
	})
}

func TestGenerateExampleFromSchema_StringFormats(t *testing.T) {
	cases := map[string]interface{}{
		"":          "string",
		"date-time": "2024-01-01T00:00:00Z",
		"date":      "2024-01-01",
		"uuid":      "00000000-0000-0000-0000-000000000000",
		"email":     "user@example.com",
		"uri":       "https://example.com",
		"url":       "https://example.com",
		"binary":    "<binary>",
	}
	for format, want := range cases {
		s := &openapi3.SchemaRef{Value: &openapi3.Schema{
			Type:   &openapi3.Types{openapi3.TypeString},
			Format: format,
		}}
		assert.Equal(t, want, generateExampleFromSchema(s), "format=%q", format)
	}
}

func TestGenerateExampleFromSchema_PrimitivePlaceholders(t *testing.T) {
	intS := &openapi3.SchemaRef{Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeInteger}}}
	numS := &openapi3.SchemaRef{Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeNumber}}}
	boolS := &openapi3.SchemaRef{Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeBoolean}}}

	assert.Equal(t, 0, generateExampleFromSchema(intS))
	assert.Equal(t, 0, generateExampleFromSchema(numS))
	assert.Equal(t, true, generateExampleFromSchema(boolS))
}

func TestGenerateExampleFromSchema_Array(t *testing.T) {
	arr := &openapi3.SchemaRef{Value: &openapi3.Schema{
		Type: &openapi3.Types{openapi3.TypeArray},
		Items: &openapi3.SchemaRef{Value: &openapi3.Schema{
			Type: &openapi3.Types{openapi3.TypeString},
		}},
	}}
	assert.Equal(t, []interface{}{"string"}, generateExampleFromSchema(arr))

	// Arrays without items still show an element placeholder.
	arrNoItems := &openapi3.SchemaRef{Value: &openapi3.Schema{
		Type: &openapi3.Types{openapi3.TypeArray},
	}}
	assert.Equal(t, []interface{}{"string"}, generateExampleFromSchema(arrNoItems))
}

func TestGenerateExampleFromSchema_NestedObject(t *testing.T) {
	schema := &openapi3.SchemaRef{Value: &openapi3.Schema{
		Type: &openapi3.Types{openapi3.TypeObject},
		Properties: map[string]*openapi3.SchemaRef{
			"name": {Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeString}}},
			"age":  {Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeInteger}}},
			"tags": {Value: &openapi3.Schema{
				Type:  &openapi3.Types{openapi3.TypeArray},
				Items: &openapi3.SchemaRef{Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeString}}},
			}},
			"address": {Value: &openapi3.Schema{
				Type: &openapi3.Types{openapi3.TypeObject},
				Properties: map[string]*openapi3.SchemaRef{
					"city": {Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeString}}},
				},
			}},
		},
	}}

	got := generateExampleFromSchema(schema)
	gotMap, ok := got.(map[string]interface{})
	require.True(t, ok, "expected object map, got %T", got)
	assert.Equal(t, "string", gotMap["name"])
	assert.Equal(t, 0, gotMap["age"])
	assert.Equal(t, []interface{}{"string"}, gotMap["tags"])
	assert.Equal(t, map[string]interface{}{"city": "string"}, gotMap["address"])
}

func TestGenerateExampleFromSchema_AllOfMergesProperties(t *testing.T) {
	// Common gin-swagger shape: base response object plus extension fields.
	base := &openapi3.SchemaRef{Value: &openapi3.Schema{
		Type: &openapi3.Types{openapi3.TypeObject},
		Properties: map[string]*openapi3.SchemaRef{
			"code":    {Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeInteger}}},
			"message": {Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeString}}},
		},
	}}
	ext := &openapi3.SchemaRef{Value: &openapi3.Schema{
		Type: &openapi3.Types{openapi3.TypeObject},
		Properties: map[string]*openapi3.SchemaRef{
			"data": {Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeBoolean}}},
		},
	}}
	composed := &openapi3.SchemaRef{Value: &openapi3.Schema{
		AllOf: openapi3.SchemaRefs{base, ext},
	}}

	got := generateExampleFromSchema(composed)
	m, ok := got.(map[string]interface{})
	require.True(t, ok, "allOf should merge into an object map, got %T", got)
	assert.Equal(t, 0, m["code"], "base.code should be present")
	assert.Equal(t, "string", m["message"], "base.message should be present")
	assert.Equal(t, true, m["data"], "ext.data should be present")
}

func TestGenerateExampleFromSchema_AllOfWithSiblingProperties(t *testing.T) {
	// allOf with sibling properties is uncommon but valid.
	composed := &openapi3.SchemaRef{Value: &openapi3.Schema{
		Properties: map[string]*openapi3.SchemaRef{
			"sibling": {Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeString}}},
		},
		AllOf: openapi3.SchemaRefs{
			{Value: &openapi3.Schema{
				Type: &openapi3.Types{openapi3.TypeObject},
				Properties: map[string]*openapi3.SchemaRef{
					"inside": {Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeInteger}}},
				},
			}},
		},
	}}

	got := generateExampleFromSchema(composed)
	m, ok := got.(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "string", m["sibling"])
	assert.Equal(t, 0, m["inside"])
}

func TestGenerateExampleFromSchema_OneOfPicksFirst(t *testing.T) {
	composed := &openapi3.SchemaRef{Value: &openapi3.Schema{
		OneOf: openapi3.SchemaRefs{
			{Value: &openapi3.Schema{
				Type: &openapi3.Types{openapi3.TypeObject},
				Properties: map[string]*openapi3.SchemaRef{
					"name": {Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeString}}},
				},
			}},
			{Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeInteger}}},
		},
	}}
	got := generateExampleFromSchema(composed)
	assert.Equal(t, map[string]interface{}{"name": "string"}, got)
}

func TestGenerateExampleFromSchema_AnyOfPicksFirst(t *testing.T) {
	composed := &openapi3.SchemaRef{Value: &openapi3.Schema{
		AnyOf: openapi3.SchemaRefs{
			{Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeString}}},
			{Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeInteger}}},
		},
	}}
	assert.Equal(t, "string", generateExampleFromSchema(composed))
}

func TestGenerateExampleFromSchema_NoTypeButHasProperties(t *testing.T) {
	// Properties imply object even when Type is omitted.
	s := &openapi3.SchemaRef{Value: &openapi3.Schema{
		Properties: map[string]*openapi3.SchemaRef{
			"flag": {Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeBoolean}}},
		},
	}}
	got := generateExampleFromSchema(s)
	assert.Equal(t, map[string]interface{}{"flag": true}, got)
}

func TestGenerateExampleFromSchema_DepthGuard(t *testing.T) {
	// Build a deep linked schema to verify the depth guard.
	deep := &openapi3.SchemaRef{Value: &openapi3.Schema{
		Type:       &openapi3.Types{openapi3.TypeObject},
		Properties: map[string]*openapi3.SchemaRef{},
	}}
	cur := deep.Value
	for i := 0; i < exampleMaxDepth+5; i++ {
		next := &openapi3.SchemaRef{Value: &openapi3.Schema{
			Type:       &openapi3.Types{openapi3.TypeObject},
			Properties: map[string]*openapi3.SchemaRef{},
		}}
		cur.Properties["next"] = next
		cur = next.Value
	}

	// Should not panic or overflow the stack.
	got := generateExampleFromSchema(deep)
	assert.NotNil(t, got)

	// The chain should eventually show the truncation placeholder.
	require.Equal(t, exampleMaxDepth, exampleMaxDepth) // Keep the constant referenced.
	curMap, ok := got.(map[string]interface{})
	require.True(t, ok)
	for i := 0; i < exampleMaxDepth; i++ {
		next, ok := curMap["next"].(map[string]interface{})
		if !ok {
			// Already truncated to the string placeholder.
			assert.Equal(t, "<...>", curMap["next"])
			return
		}
		curMap = next
	}
	// The deepest visible level should be truncated.
	assert.Equal(t, "<...>", curMap["next"])
}

// ---------------------------------------------------------------------------
// buildRequestExample
// ---------------------------------------------------------------------------

func TestBuildRequestExample_PathQueryHeaderOnly(t *testing.T) {
	got := buildRequestExample(
		[]requester.PathParamInfo{
			{Name: "uid", Required: true, Type: "string"},
			{Name: "kind", Required: true, Type: "integer"},
		},
		[]requester.QueryParamInfo{
			{Name: "confirm", Required: true, Type: "boolean"},
			{Name: "tags", Required: false, Type: "array", ItemsType: "string"},
		},
		[]requester.HeaderParamInfo{
			{Name: "X-Trace-Id", Required: true, Type: "string"},
		},
		nil, nil, nil,
	)

	m, ok := got.(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "string", m["uid"])
	assert.Equal(t, 0, m["kind"])
	assert.Equal(t, true, m["confirm"])
	assert.Equal(t, []interface{}{"string"}, m["tags"])
	assert.Equal(t, "string", m["X-Trace-Id"])
	_, hasBody := m["body"]
	assert.False(t, hasBody, "no body schema -> no body key")
}

func TestBuildRequestExample_JSONBodyWrapped(t *testing.T) {
	bodySchema := &openapi3.SchemaRef{Value: &openapi3.Schema{
		Type: &openapi3.Types{openapi3.TypeObject},
		Properties: map[string]*openapi3.SchemaRef{
			"note":  {Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeString}}},
			"count": {Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeInteger}}},
		},
	}}
	got := buildRequestExample(
		[]requester.PathParamInfo{{Name: "uid", Type: "string"}},
		nil, nil,
		bodySchema, nil, nil,
	)
	m, ok := got.(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "string", m["uid"], "path param should be top-level")

	body, ok := m["body"].(map[string]interface{})
	require.True(t, ok, "body should be wrapped under 'body' key")
	assert.Equal(t, "string", body["note"])
	assert.Equal(t, 0, body["count"])
}

func TestBuildRequestExample_MultipartFlat(t *testing.T) {
	got := buildRequestExample(
		nil, nil, nil,
		nil,
		[]requester.BodyFieldInfo{
			{Name: "image_data", Type: "string"},
			{Name: "image_url", Type: "string"},
		},
		&requester.FileUploadConfig{FieldName: "image_file"},
	)
	m, ok := got.(map[string]interface{})
	require.True(t, ok)

	// Multipart fields stay flat and are not wrapped in body.
	assert.Equal(t, "string", m["image_data"])
	assert.Equal(t, "string", m["image_url"])
	assert.Equal(t, "<binary>", m["image_file"])
	_, hasBody := m["body"]
	assert.False(t, hasBody, "multipart should not wrap body")
}

func TestBuildRequestExample_MultipartFallbackFieldName(t *testing.T) {
	got := buildRequestExample(
		nil, nil, nil, nil, nil,
		&requester.FileUploadConfig{FieldName: ""},
	)
	m, ok := got.(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "<binary>", m["file"], "empty FieldName should fallback to 'file'")
}

// ---------------------------------------------------------------------------
// buildResponseExamples
// ---------------------------------------------------------------------------

// TestSwagger2AllOfRefResolved covers gin-swagger's swagger 2.0 allOf+ref
// response shape. The converted OpenAPI 3 schema must resolve refs so base
// fields are kept in dashboard response examples.
func TestSwagger2AllOfRefResolved(t *testing.T) {
	const spec = `{
		"swagger": "2.0",
		"info": {"title": "t", "version": "1"},
		"paths": {
			"/x": {
				"get": {
					"responses": {
						"200": {
							"description": "ok",
							"schema": {
								"allOf": [
									{"$ref": "#/definitions/Result"},
									{"type": "object", "properties": {"data": {"type": "boolean"}}}
								]
							}
						}
					}
				}
			}
		},
		"definitions": {
			"Result": {
				"type": "object",
				"properties": {
					"code": {"type": "integer"},
					"message": {"type": "string"}
				}
			}
		}
	}`

	doc, err := parseOpenAPISpec([]byte(spec))
	require.NoError(t, err)
	require.NotNil(t, doc)

	op := doc.Paths.Find("/x").Get
	require.NotNil(t, op)

	// Confirm the converted response schema still uses allOf.
	respRef := op.Responses.Map()["200"]
	require.NotNil(t, respRef)
	mt := respRef.Value.Content.Get("application/json")
	require.NotNil(t, mt)
	require.NotNil(t, mt.Schema)
	require.NotNil(t, mt.Schema.Value)
	require.NotEmpty(t, mt.Schema.Value.AllOf, "expected allOf to be preserved through 2->3 conversion")

	// The first allOf item came from a ref and must have Value populated.
	firstSub := mt.Schema.Value.AllOf[0]
	require.NotNil(t, firstSub, "allOf[0] should not be nil")
	if firstSub.Value == nil {
		t.Fatalf("allOf[0].Value is nil after 2->3 conversion (ref not resolved). "+
			"Ref: %q. Need to add ref resolution in parseOpenAPISpec.", firstSub.Ref)
	}

	// Verify the full example path keeps base and extension fields.
	got := buildResponseExamples(op)
	require.NotNil(t, got)
	body, ok := got["200"].(map[string]interface{})
	require.True(t, ok, "expected response example to be an object map, got %T", got["200"])
	assert.Equal(t, 0, body["code"], "Result.code should be merged in")
	assert.Equal(t, "string", body["message"], "Result.message should be merged in")
	assert.Equal(t, true, body["data"], "extension data should be merged in")
}

func TestBuildResponseExamples_NilOperation(t *testing.T) {
	assert.Nil(t, buildResponseExamples(nil))
	assert.Nil(t, buildResponseExamples(&openapi3.Operation{}))
}

func TestBuildResponseExamples_ExplicitExampleWins(t *testing.T) {
	op := &openapi3.Operation{Responses: openapi3.NewResponses()}
	desc := "ok"
	op.Responses.Set("200", &openapi3.ResponseRef{Value: &openapi3.Response{
		Description: &desc,
		Content: openapi3.Content{
			"application/json": &openapi3.MediaType{
				Example: map[string]interface{}{"hello": "world"},
				Schema: &openapi3.SchemaRef{Value: &openapi3.Schema{
					Type: &openapi3.Types{openapi3.TypeObject},
					Properties: map[string]*openapi3.SchemaRef{
						"unused": {Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeString}}},
					},
				}},
			},
		},
	}})

	got := buildResponseExamples(op)
	require.NotNil(t, got)
	assert.Equal(t, map[string]interface{}{"hello": "world"}, got["200"])
}

func TestBuildResponseExamples_SchemaFallback(t *testing.T) {
	op := &openapi3.Operation{Responses: openapi3.NewResponses()}
	desc200 := "ok"
	desc4xx := "bad"
	op.Responses.Set("200", &openapi3.ResponseRef{Value: &openapi3.Response{
		Description: &desc200,
		Content: openapi3.Content{
			"application/json": &openapi3.MediaType{
				Schema: &openapi3.SchemaRef{Value: &openapi3.Schema{
					Type: &openapi3.Types{openapi3.TypeObject},
					Properties: map[string]*openapi3.SchemaRef{
						"id": {Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeInteger}}},
					},
				}},
			},
		},
	}})
	op.Responses.Set("4XX", &openapi3.ResponseRef{Value: &openapi3.Response{
		Description: &desc4xx,
		Content: openapi3.Content{
			"application/json": &openapi3.MediaType{
				Schema: &openapi3.SchemaRef{Value: &openapi3.Schema{
					Type: &openapi3.Types{openapi3.TypeObject},
					Properties: map[string]*openapi3.SchemaRef{
						"error": {Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeString}}},
					},
				}},
			},
		},
	}})

	got := buildResponseExamples(op)
	require.NotNil(t, got)
	assert.Equal(t, map[string]interface{}{"id": 0}, got["200"])
	assert.Equal(t, map[string]interface{}{"error": "string"}, got["4XX"])
}

// TestBuildResponseExamples_DescriptionFallbackForEmptyContent keeps response
// status codes visible even when they only declare a description.
func TestBuildResponseExamples_DescriptionFallbackForEmptyContent(t *testing.T) {
	op := &openapi3.Operation{Responses: openapi3.NewResponses()}
	desc200 := "ok"
	desc400 := "bad request"
	desc500 := "" // Empty description exercises the fallback text.
	op.Responses.Set("200", &openapi3.ResponseRef{Value: &openapi3.Response{
		Description: &desc200,
		Content: openapi3.Content{
			"application/json": &openapi3.MediaType{
				Schema: &openapi3.SchemaRef{Value: &openapi3.Schema{
					Type: &openapi3.Types{openapi3.TypeObject},
				}},
			},
		},
	}})
	op.Responses.Set("400", &openapi3.ResponseRef{Value: &openapi3.Response{
		Description: &desc400,
		// No content.
	}})
	op.Responses.Set("500", &openapi3.ResponseRef{Value: &openapi3.Response{
		Description: &desc500,
	}})

	got := buildResponseExamples(op)
	require.NotNil(t, got)

	// 200 still renders from schema; no properties means an empty object.
	assert.Equal(t, map[string]interface{}{}, got["200"])

	// 400 / 500 must remain present as description placeholders.
	assert.Equal(t, "<bad request>", got["400"])
	assert.Equal(t, "<no schema>", got["500"])
}
