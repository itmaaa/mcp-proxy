package requester

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"mcp-proxy/config"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// MockAuthManager implements the AuthManager interface for testing
type MockAuthManager struct{}

func (m *MockAuthManager) ApplyAuth(req *http.Request) error {
	return nil
}

func TestHTTPRequester(t *testing.T) {
	tests := []struct {
		name           string
		routeConfig    *RouteConfig
		instanceConfig *config.InstanceConfig
		params         map[string]interface{}
		timeout        time.Duration
		serverResponse func(w http.ResponseWriter, r *http.Request)
		checkResponse  func(t *testing.T, response *Response, err error)
	}{
		{
			name: "Simple GET Request",
			routeConfig: &RouteConfig{
				Path:   "/test",
				Method: "GET",
			},
			instanceConfig: &config.InstanceConfig{
				Endpoint: config.EndpointConfig{
					AuthType:   config.AuthTypeNone,
					AuthConfig: nil,
					Headers:    nil,
				},
			},
			timeout: 30 * time.Second,
			params: map[string]interface{}{
				"param1": "value1",
				"param2": "value2",
			},
			serverResponse: func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "GET", r.Method)
				assert.Equal(t, "/test", r.URL.Path)
				assert.Equal(t, "value1", r.URL.Query().Get("param1"))
				assert.Equal(t, "value2", r.URL.Query().Get("param2"))
				w.WriteHeader(http.StatusOK)
				if err := json.NewEncoder(w).Encode(map[string]string{"status": "success"}); err != nil {
					t.Errorf("Failed to encode response: %v", err)
				}
			},
			checkResponse: func(t *testing.T, response *Response, err error) {
				require.NoError(t, err)
				assert.Equal(t, http.StatusOK, response.StatusCode)

				var body map[string]string
				err = json.Unmarshal(response.Body, &body)
				require.NoError(t, err)
				assert.Equal(t, "success", body["status"])
			},
		},
		{
			name: "POST Request with Body",
			routeConfig: &RouteConfig{
				Path:   "/test",
				Method: "POST",
			},
			instanceConfig: &config.InstanceConfig{
				Endpoint: config.EndpointConfig{
					AuthType:   config.AuthTypeNone,
					AuthConfig: nil,
					Headers:    nil,
				},
			},
			timeout: 30 * time.Second,
			params: map[string]interface{}{
				"body": map[string]interface{}{
					"key1": "value1",
					"key2": "value2",
				},
			},
			serverResponse: func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "POST", r.Method)
				assert.Equal(t, "/test", r.URL.Path)
				assert.Equal(t, "application/json", r.Header.Get("Content-Type"))

				var body map[string]interface{}
				err := json.NewDecoder(r.Body).Decode(&body)
				require.NoError(t, err)
				assert.Equal(t, "value1", body["key1"])
				assert.Equal(t, "value2", body["key2"])

				w.WriteHeader(http.StatusCreated)
				if err := json.NewEncoder(w).Encode(map[string]string{"status": "created"}); err != nil {
					t.Errorf("Failed to encode response: %v", err)
				}
			},
			checkResponse: func(t *testing.T, response *Response, err error) {
				require.NoError(t, err)
				assert.Equal(t, http.StatusCreated, response.StatusCode)

				var body map[string]string
				err = json.Unmarshal(response.Body, &body)
				require.NoError(t, err)
				assert.Equal(t, "created", body["status"])
			},
		},
		{
			name: "Request Timeout",
			routeConfig: &RouteConfig{
				Path:   "/timeout",
				Method: "GET",
			},
			instanceConfig: &config.InstanceConfig{
				Endpoint: config.EndpointConfig{
					AuthType:   config.AuthTypeNone,
					AuthConfig: nil,
					Headers:    nil,
				},
			},
			timeout: 100 * time.Millisecond,
			params:  map[string]interface{}{},
			serverResponse: func(w http.ResponseWriter, r *http.Request) {
				time.Sleep(200 * time.Millisecond)
				w.WriteHeader(http.StatusOK)
			},
			checkResponse: func(t *testing.T, response *Response, err error) {
				assert.Error(t, err)
				assert.Nil(t, response)
			},
		},
		{
			name: "Request with Headers",
			routeConfig: &RouteConfig{
				Path:   "/headers",
				Method: "GET",
			},
			instanceConfig: &config.InstanceConfig{
				Endpoint: config.EndpointConfig{
					AuthType:   config.AuthTypeNone,
					AuthConfig: nil,
					Headers:    map[string]string{"X-Test-Header": "test-value"},
				},
			},
			timeout: 30 * time.Second,
			params:  map[string]interface{}{},
			serverResponse: func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "test-value", r.Header.Get("X-Test-Header"))
				w.WriteHeader(http.StatusOK)
				if err := json.NewEncoder(w).Encode(map[string]string{"status": "success"}); err != nil {
					t.Errorf("Failed to encode response: %v", err)
				}
			},
			checkResponse: func(t *testing.T, response *Response, err error) {
				require.NoError(t, err)
				assert.Equal(t, http.StatusOK, response.StatusCode)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create test server
			server := httptest.NewServer(http.HandlerFunc(tt.serverResponse))
			defer server.Close()

			// Set the base URL in the service config
			tt.instanceConfig.Endpoint.BaseURL = server.URL

			// Create the requester
			requester := NewHTTPRequester(HTTPRequesterParams{
				InstanceConfig: tt.instanceConfig,
				AuthManager:    &MockAuthManager{},
			})

			// Set timeout
			requester.SetTimeout(tt.timeout)

			// Build the route executor
			executor, err := requester.BuildRouteExecutor(tt.routeConfig)
			require.NoError(t, err)

			// Execute the request
			resp, err := executor(context.Background(), tt.params)

			// Check the response
			tt.checkResponse(t, resp, err)
		})
	}
}

// Required parameter validation must fail before the executor touches upstream.
func TestHTTPRequester_RequiredParamFailureDoesNotHitUpstream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("upstream should not be called when required params are missing")
	}))
	defer server.Close()

	req := NewHTTPRequester(HTTPRequesterParams{
		InstanceConfig: &config.InstanceConfig{
			Endpoint: config.EndpointConfig{
				BaseURL:  server.URL,
				AuthType: config.AuthTypeNone,
			},
		},
		AuthManager: &MockAuthManager{},
	})

	exec, err := req.BuildRouteExecutor(&RouteConfig{
		Path:   "/items/{id}",
		Method: "POST",
		Parameters: Params{
			PathParams: []PathParamInfo{{Name: "id", Required: true}},
			BodyFields: []BodyFieldInfo{
				{Name: "name", Required: true},
			},
			FormFields: []BodyFieldInfo{
				{Name: "caption", Required: true},
			},
		},
	})
	require.NoError(t, err)

	resp, err := exec(context.Background(), map[string]interface{}{
		"body": map[string]interface{}{},
	})
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "path.id")
	assert.Contains(t, err.Error(), "body.name")
	assert.Contains(t, err.Error(), "form.caption")
}

// TestHTTPRequester_UpstreamFailureModes covers representative upstream
// transport and response failures.
func TestHTTPRequester_UpstreamFailureModes(t *testing.T) {
	t.Run("connection refused returns error not panic", func(t *testing.T) {
		// 拿一个端口，立即 close，得到一个保证拒绝连接的地址。这是测试
		// "dial 阶段就失败" 的最稳定方式，比写死 IP 端口更可靠。
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		closedURL := "http://" + ln.Addr().String()
		require.NoError(t, ln.Close())

		req := NewHTTPRequester(HTTPRequesterParams{
			InstanceConfig: &config.InstanceConfig{
				Endpoint: config.EndpointConfig{
					BaseURL:  closedURL,
					AuthType: config.AuthTypeNone,
				},
			},
			AuthManager: &MockAuthManager{},
		})
		req.SetTimeout(2 * time.Second)

		exec, err := req.BuildRouteExecutor(&RouteConfig{Path: "/x", Method: "GET"})
		require.NoError(t, err)

		resp, err := exec(context.Background(), map[string]interface{}{})
		assert.Error(t, err, "connection refused must surface as an error, not nil")
		assert.Nil(t, resp)
		assert.Contains(t, err.Error(), "request failed")
	})

	t.Run("upstream 5xx is passed through with body and headers", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Upstream-Hint", "bad-day")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
		}))
		defer server.Close()

		req := NewHTTPRequester(HTTPRequesterParams{
			InstanceConfig: &config.InstanceConfig{
				Endpoint: config.EndpointConfig{
					BaseURL:  server.URL,
					AuthType: config.AuthTypeNone,
				},
			},
			AuthManager: &MockAuthManager{},
		})

		exec, err := req.BuildRouteExecutor(&RouteConfig{Path: "/x", Method: "GET"})
		require.NoError(t, err)
		resp, err := exec(context.Background(), map[string]interface{}{})
		require.NoError(t, err, "5xx is not a transport error; client.Do returns nil err")
		assert.Equal(t, http.StatusInternalServerError, resp.StatusCode)
		assert.Equal(t, "bad-day", resp.Headers.Get("X-Upstream-Hint"))
		assert.JSONEq(t, `{"error":"boom"}`, string(resp.Body))
	})

	t.Run("non-json response body is preserved verbatim", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("not json at all <html><body>oops</body></html>"))
		}))
		defer server.Close()

		req := NewHTTPRequester(HTTPRequesterParams{
			InstanceConfig: &config.InstanceConfig{
				Endpoint: config.EndpointConfig{
					BaseURL:  server.URL,
					AuthType: config.AuthTypeNone,
				},
			},
			AuthManager: &MockAuthManager{},
		})
		exec, err := req.BuildRouteExecutor(&RouteConfig{Path: "/x", Method: "GET"})
		require.NoError(t, err)
		resp, err := exec(context.Background(), map[string]interface{}{})
		require.NoError(t, err, "proxy must NOT try to parse upstream body as JSON")
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, "text/plain; charset=utf-8", resp.Headers.Get("Content-Type"))
		assert.Equal(t, "not json at all <html><body>oops</body></html>", string(resp.Body))
	})

	t.Run("slow upstream is interrupted by client total timeout", func(t *testing.T) {
		// 上游整段卡 500ms，客户端 timeout 100ms：应当在 client.Timeout 触发，
		// 不应当真的等到上游写完。区别于 builder 阶段的 ctx 超时——这里测的
		// 是 *http.Client.Timeout 这个保险丝。
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(500 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		req := NewHTTPRequester(HTTPRequesterParams{
			InstanceConfig: &config.InstanceConfig{
				Endpoint: config.EndpointConfig{
					BaseURL:  server.URL,
					AuthType: config.AuthTypeNone,
				},
			},
			AuthManager: &MockAuthManager{},
		})
		req.SetTimeout(100 * time.Millisecond)

		exec, err := req.BuildRouteExecutor(&RouteConfig{Path: "/x", Method: "GET"})
		require.NoError(t, err)
		start := time.Now()
		resp, err := exec(context.Background(), map[string]interface{}{})
		elapsed := time.Since(start)
		assert.Error(t, err)
		assert.Nil(t, resp)
		assert.Less(t, elapsed, 400*time.Millisecond, "must fail fast via client timeout, not wait for upstream")
	})

	t.Run("large response body is truncated in log summary", func(t *testing.T) {
		// 发送一个 8KB body（超过 4KB 阈值）。executor 路径应当成功，但日志
		// summary 必须只保留前缀；通过直接调 summarizeBodyForLog 做断言，
		// 因为 zap field 内容不容易拦截。
		body := make([]byte, defaultLogBodyByteThreshold*2)
		for i := range body {
			body[i] = 'x'
		}
		size, summary := summarizeBodyForLog(body)
		assert.Equal(t, len(body), size)
		assert.Less(t, len(summary), len(body), "large body must be summarized, not full-quoted")
		assert.Contains(t, summary, "<truncated>")
	})

	t.Run("small response body is fully logged", func(t *testing.T) {
		body := []byte(`{"k":"v"}`)
		size, summary := summarizeBodyForLog(body)
		assert.Equal(t, len(body), size)
		assert.Equal(t, string(body), summary)
		assert.NotContains(t, summary, "truncated")
	})

	t.Run("body field skips empty body", func(t *testing.T) {
		f := bodyLogField("body", nil, "")
		assert.Equal(t, zapcore.SkipType, f.Type, "empty body must produce zap.Skip so 'body' key disappears from log line")
	})

	t.Run("body field marks multipart binary as placeholder", func(t *testing.T) {
		body := []byte("--boundary\x00\x01\x02binary content")
		f := bodyLogField("body", body, "multipart/form-data; boundary=boundary")
		assert.Equal(t, zapcore.StringType, f.Type)
		assert.Equal(t, "<multipart binary skipped>", f.String)
	})

	t.Run("body field uses zap.Any for json so encoder skips escape noise", func(t *testing.T) {
		body := []byte(`{"note":"abc","user":{"age":30,"name":"李超"}}`)
		f := bodyLogField("body", body, "application/json")
		// zap.Any 对 map[string]interface{} 走 ReflectType；JSON encoder 渲染时
		// 不再额外转义，正好解决"日志里全是 \\\""的问题。
		assert.Equal(t, zapcore.ReflectType, f.Type)
		require.NotNil(t, f.Interface)

		// 用 observer 端到端验证 encode 出来确实不带 \" 转义。
		core, logs := observer.New(zap.InfoLevel)
		log := zap.New(core)
		log.Info("x", f)
		entry := logs.All()[0]
		require.Len(t, entry.Context, 1)
		// reflect 类型在 observer 侧拿到的是原始 interface{}，断言结构化语义。
		got, ok := entry.Context[0].Interface.(map[string]interface{})
		require.True(t, ok, "expected map[string]interface{}, got %T", entry.Context[0].Interface)
		assert.Equal(t, "abc", got["note"])
	})

	t.Run("body field falls back to string for non-json", func(t *testing.T) {
		body := []byte("plain text not json")
		f := bodyLogField("body", body, "text/plain")
		assert.Equal(t, zapcore.StringType, f.Type)
		assert.Equal(t, string(body), f.String)
	})

	t.Run("body field truncates oversize body", func(t *testing.T) {
		body := make([]byte, defaultLogBodyByteThreshold*2)
		for i := range body {
			body[i] = 'x'
		}
		f := bodyLogField("body", body, "application/json")
		assert.Equal(t, zapcore.StringType, f.Type)
		assert.Less(t, len(f.String), len(body))
		assert.Contains(t, f.String, "<truncated>")
	})
}

// TestResolveClientTimeout covers the "endpoint timeout string -> Duration"
// fallback path that powers NewHTTPRequester. Misconfigured durations must
// not crash the requester at startup; they fall back to the default.
func TestResolveClientTimeout(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want time.Duration
	}{
		{"empty falls back", "", defaultRequestTimeout},
		{"valid duration is parsed", "5s", 5 * time.Second},
		{"valid sub-second", "750ms", 750 * time.Millisecond},
		{"garbage falls back", "definitely-not-a-duration", defaultRequestTimeout},
		{"negative falls back", "-1s", defaultRequestTimeout},
		{"zero falls back", "0s", defaultRequestTimeout},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := resolveClientTimeout(&config.InstanceConfig{
				Server: config.ServerConfig{Timeout: c.raw},
			})
			assert.Equal(t, c.want, got)
		})
	}

	t.Run("nil config returns default", func(t *testing.T) {
		assert.Equal(t, defaultRequestTimeout, resolveClientTimeout(nil))
	})
}
