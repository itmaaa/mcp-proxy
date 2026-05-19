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

	// 没有 type 信息时退化成空 object，让前端能看到一个 {} 占位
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

	// 没声明 items 时给个字符串占位，避免空数组让前端不知道元素类型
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

func TestGenerateExampleFromSchema_DepthGuard(t *testing.T) {
	// 手工构造一条很深的链 schema：root -> next -> next -> ...
	// 只是为了验证 depth 超过 exampleMaxDepth 时不会无限展开 / stack overflow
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

	// 不应该 panic / stack overflow
	got := generateExampleFromSchema(deep)
	assert.NotNil(t, got)

	// 走到底应该看到 "<...>" 占位字符串（被 depth guard 截断）
	require.Equal(t, exampleMaxDepth, exampleMaxDepth) // 防止 lint 抱怨未使用
	curMap, ok := got.(map[string]interface{})
	require.True(t, ok)
	for i := 0; i < exampleMaxDepth; i++ {
		next, ok := curMap["next"].(map[string]interface{})
		if !ok {
			// 已经被截断成字符串占位
			assert.Equal(t, "<...>", curMap["next"])
			return
		}
		curMap = next
	}
	// 最深一层应该是 "<...>"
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
		[]string{"image_data", "image_url"},
		&requester.FileUploadConfig{FieldName: "image_file"},
	)
	m, ok := got.(map[string]interface{})
	require.True(t, ok)

	// multipart 字段全部顶层平铺，不裹 body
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
