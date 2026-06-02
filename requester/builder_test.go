package requester

import (
	"context"
	"net/http"
	"testing"

	"mcp-proxy/config"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockAuthManager struct {
	applyAuthFunc func(*http.Request) error
}

func (m *mockAuthManager) ApplyAuth(req *http.Request) error {
	return m.applyAuthFunc(req)
}

func TestHTTPRequestBuilder_BuildRequest(t *testing.T) {
	tests := []struct {
		name         string
		params       map[string]interface{}
		config       *config.EndpointConfig
		authManager  AuthManager
		routeConfig  *RouteConfig
		wantErr      bool
		checkRequest func(t *testing.T, req *Request)
	}{
		{
			name: "Simple GET Request",
			params: map[string]interface{}{
				"query": "test",
			},
			config: &config.EndpointConfig{
				BaseURL: "http://api.example.com",
				Headers: map[string]string{
					"Content-Type": "application/json",
				},
			},
			routeConfig: &RouteConfig{
				Method: "GET",
				Path:   "/test-route",
			},
			authManager: &mockAuthManager{
				applyAuthFunc: func(req *http.Request) error {
					req.Header.Set("Authorization", "Bearer test-token")
					return nil
				},
			},
			wantErr: false,
			checkRequest: func(t *testing.T, req *Request) {
				assert.Equal(t, "http://api.example.com/test-route?query=test", req.HttpRequest.URL.String())
				assert.Equal(t, "GET", req.HttpRequest.Method)
				assert.Equal(t, "application/json", req.HttpRequest.Header.Get("Content-Type"))
				assert.Equal(t, "Bearer test-token", req.HttpRequest.Header.Get("Authorization"))
			},
		},
		{
			name: "POST Request with Body",
			params: map[string]interface{}{
				"body": map[string]interface{}{
					"name": "test",
				},
			},
			config: &config.EndpointConfig{
				BaseURL: "http://api.example.com",
				Headers: map[string]string{
					"Content-Type": "application/json",
				},
			},
			routeConfig: &RouteConfig{
				Method: "POST",
				Path:   "/create-resource",
			},
			authManager: &mockAuthManager{
				applyAuthFunc: func(req *http.Request) error {
					return nil
				},
			},
			wantErr: false,
			checkRequest: func(t *testing.T, req *Request) {
				assert.Equal(t, "http://api.example.com/create-resource", req.HttpRequest.URL.String())
				assert.Equal(t, "POST", req.HttpRequest.Method)
				assert.Equal(t, "application/json", req.HttpRequest.Header.Get("Content-Type"))
			},
		},
		{
			name:   "Invalid Route",
			params: map[string]interface{}{},
			config: &config.EndpointConfig{
				BaseURL: "http://api.example.com",
			},
			routeConfig: nil,
			authManager: &mockAuthManager{
				applyAuthFunc: func(req *http.Request) error {
					return nil
				},
			},
			wantErr:      true,
			checkRequest: func(t *testing.T, req *Request) {},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			builder := &HTTPRequestBuilder{
				endpointCfg: tt.config,
				authMgr:     tt.authManager,
				routeConfig: tt.routeConfig,
			}
			req, err := builder.BuildRequest(context.Background(), tt.params)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			tt.checkRequest(t, req)
		})
	}
}

func TestValidateRequiredParams(t *testing.T) {
	rc := &RouteConfig{
		Parameters: Params{
			PathParams:   []PathParamInfo{{Name: "id", Required: true}},
			QueryParams:  []QueryParamInfo{{Name: "q", Required: true}, {Name: "tag"}},
			HeaderParams: []HeaderParamInfo{{Name: "X-Trace-Id", Required: true}},
			BodyRequired: true,
		},
	}

	t.Run("all provided", func(t *testing.T) {
		err := validateRequiredParams(rc, map[string]interface{}{
			"id": "42", "q": "hello", "X-Trace-Id": "t-1",
			"body": map[string]any{"k": "v"},
		})
		assert.NoError(t, err)
	})

	t.Run("missing single field reports its location prefix", func(t *testing.T) {
		err := validateRequiredParams(rc, map[string]interface{}{
			"id": "42", "X-Trace-Id": "t", "body": "x",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "query.q")
	})

	t.Run("missing multiple fields lists all", func(t *testing.T) {
		err := validateRequiredParams(rc, map[string]interface{}{})
		require.Error(t, err)
		msg := err.Error()
		assert.Contains(t, msg, "path.id")
		assert.Contains(t, msg, "query.q")
		assert.Contains(t, msg, "header.X-Trace-Id")
		assert.Contains(t, msg, "body")
	})

	t.Run("nil and empty string count as missing", func(t *testing.T) {
		err := validateRequiredParams(rc, map[string]interface{}{
			"id": "42", "q": "", "X-Trace-Id": nil, "body": map[string]any{},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "query.q")
		assert.Contains(t, err.Error(), "header.X-Trace-Id")
	})

	t.Run("optional missing is fine", func(t *testing.T) {
		err := validateRequiredParams(rc, map[string]interface{}{
			"id": "42", "q": "hi", "X-Trace-Id": "t", "body": "x",
			// tag not provided — that's OK
		})
		assert.NoError(t, err)
	})
	t.Run("missing required form and file fields", func(t *testing.T) {
		rc := &RouteConfig{
			Parameters: Params{
				FormFields: []BodyFieldInfo{
					{Name: "caption", Required: true},
					{Name: "optional_note"},
				},
				FileUpload: &FileUploadConfig{FieldName: "image_file", Required: true},
			},
		}
		err := validateRequiredParams(rc, map[string]interface{}{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "form.caption")
		assert.Contains(t, err.Error(), "form.image_file")
	})

	t.Run("missing required JSON body fields", func(t *testing.T) {
		rc := &RouteConfig{
			Parameters: Params{
				BodyRequired: true,
				BodyFields: []BodyFieldInfo{
					{Name: "name", Required: true},
					{Name: "profile", Required: false},
					{Name: "profile.email", Required: true},
				},
			},
		}
		err := validateRequiredParams(rc, map[string]interface{}{
			"body": map[string]interface{}{"profile": map[string]interface{}{}},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "body.name")
		assert.Contains(t, err.Error(), "body.profile.email")
	})

	t.Run("non-object JSON body cannot satisfy required fields", func(t *testing.T) {
		rc := &RouteConfig{
			Parameters: Params{
				BodyFields: []BodyFieldInfo{{Name: "name", Required: true}},
			},
		}
		err := validateRequiredParams(rc, map[string]interface{}{"body": "not-object"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "body.name")
	})

	t.Run("required child under absent optional object is ignored", func(t *testing.T) {
		rc := &RouteConfig{
			Parameters: Params{
				BodyFields: []BodyFieldInfo{
					{Name: "profile", Required: false},
					{Name: "profile.email", Required: true},
				},
			},
		}
		err := validateRequiredParams(rc, map[string]interface{}{
			"body": map[string]interface{}{},
		})
		assert.NoError(t, err)
	})
}

func TestAutoWrapBodyFields(t *testing.T) {
	// 一个典型的 POST 工具：body schema = {msg, count}，没有任何 path/query/header
	// 字段，此场景下顶层平铺的 msg/count 都应该被自动收进 body。
	simple := &RouteConfig{
		Method: "POST",
		Path:   "/echo",
		Parameters: Params{
			BodyFields: []BodyFieldInfo{
				{Name: "msg"},
				{Name: "count"},
			},
		},
	}

	t.Run("flat top-level body fields are auto-wrapped", func(t *testing.T) {
		params := map[string]interface{}{
			"msg":   "hello",
			"count": 7,
		}
		out := autoWrapBodyFields(simple, params)
		body, ok := out["body"].(map[string]interface{})
		require.True(t, ok, "expected body to be wrapped into a map")
		assert.Equal(t, "hello", body["msg"])
		assert.Equal(t, 7, body["count"])
		_, msgAtTop := out["msg"]
		_, countAtTop := out["count"]
		assert.False(t, msgAtTop, "msg should be moved out of the top level")
		assert.False(t, countAtTop, "count should be moved out of the top level")
	})

	t.Run("explicit body object is preserved as-is", func(t *testing.T) {
		params := map[string]interface{}{
			"body": map[string]interface{}{"msg": "explicit", "count": 1},
		}
		out := autoWrapBodyFields(simple, params)
		body, ok := out["body"].(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, "explicit", body["msg"])
		assert.Equal(t, 1, body["count"])
	})

	t.Run("missing body fields skip wrapping silently", func(t *testing.T) {
		params := map[string]interface{}{}
		out := autoWrapBodyFields(simple, params)
		_, hasBody := out["body"]
		assert.False(t, hasBody, "no fields to move → no body should be created")
	})

	// 字段名冲突场景：path 和 body 都叫 id，不应当把 id 搬走（按 path 路由）。
	conflict := &RouteConfig{
		Method: "POST",
		Path:   "/users/{id}",
		Parameters: Params{
			PathParams: []PathParamInfo{{Name: "id", Required: true}},
			BodyFields: []BodyFieldInfo{
				{Name: "id"},
				{Name: "name"},
			},
		},
	}

	t.Run("conflicting field names are routed by location precedence", func(t *testing.T) {
		params := map[string]interface{}{
			"id":   "u-42",
			"name": "alice",
		}
		out := autoWrapBodyFields(conflict, params)
		assert.Equal(t, "u-42", out["id"], "id should remain at top level for path replacement")
		body, ok := out["body"].(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, "alice", body["name"])
		_, nameAtTop := out["name"]
		assert.False(t, nameAtTop)
	})

	// 嵌套 body：BodyFields 里同时有 "user"（顶层）/ "user.name" / "user.age"，
	// fallback 只看顶层名，不应当试图处理 user.name 这种 dot-notation 条目。
	nested := &RouteConfig{
		Method: "POST",
		Path:   "/body-nested",
		Parameters: Params{
			BodyFields: []BodyFieldInfo{
				{Name: "user"},
				{Name: "user.name"},
				{Name: "user.tags[]"},
				{Name: "note"},
			},
		},
	}

	t.Run("nested body structures are wrapped at top level", func(t *testing.T) {
		params := map[string]interface{}{
			"user": map[string]interface{}{"name": "alice", "tags": []string{"a", "b"}},
			"note": "hi",
		}
		out := autoWrapBodyFields(nested, params)
		body, ok := out["body"].(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, "hi", body["note"])
		assert.IsType(t, map[string]interface{}{}, body["user"])
	})

	// multipart 工具走平铺语义，不能触发 fallback。
	multipart := &RouteConfig{
		Method: "POST",
		Path:   "/upload",
		Parameters: Params{
			FileUpload: &FileUploadConfig{FieldName: "file"},
			FormFields: []BodyFieldInfo{{Name: "caption"}},
			BodyFields: []BodyFieldInfo{{Name: "caption"}},
		},
	}

	t.Run("multipart uploads bypass fallback", func(t *testing.T) {
		params := map[string]interface{}{
			"caption": "hello",
			"file":    "<binary>",
		}
		out := autoWrapBodyFields(multipart, params)
		_, hasBody := out["body"]
		assert.False(t, hasBody, "multipart should never auto-wrap")
		assert.Equal(t, "hello", out["caption"])
	})
}

// 注：autoWrapBodyFields 在 BuildRequest 入口默认是注释状态（即不启用），所以
// 这里只直接对函数本身做单测。如果未来取消注释启用 fallback，再加端到端的
// BuildRequest 测试覆盖即可。
