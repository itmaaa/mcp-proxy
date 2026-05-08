// 用于功能测试的本地 mock 上游服务，模拟一个带 OpenAPI 3.0 的 REST 服务。
// 端口：18900 (HTTP 模式上游)
// 端口：18901 (用于 GatewayURL 测试的别名上游)
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
)

const openapiSpec = `{
  "openapi": "3.0.0",
  "info": {"title": "Mock Upstream", "version": "1.0.0"},
  "paths": {
    "/ping": {
      "get": {
        "summary": "Ping",
        "description": "Simple healthcheck",
        "responses": {"200": {"description": "OK", "content": {"application/json": {"schema": {"type":"object"}}}}}
      }
    },
    "/users/{id}": {
      "get": {
        "summary": "Get user by id",
        "description": "fetch single user",
        "parameters": [
          {"name":"id","in":"path","required":true,"schema":{"type":"string"}},
          {"name":"detail","in":"query","required":false,"schema":{"type":"string"}}
        ],
        "responses": {"200": {"description":"OK","content":{"application/json":{"schema":{"type":"object"}}}}}
      }
    },
    "/echo": {
      "post": {
        "summary": "Echo body",
        "description": "echoes the request body",
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "properties": {
                  "msg": {"type":"string","description":"message"},
                  "count": {"type":"integer","description":"count"}
                },
                "required": ["msg"]
              }
            }
          }
        },
        "responses": {"200":{"description":"OK","content":{"application/json":{"schema":{"type":"object"}}}}}
      }
    },
    "/secret": {
      "get": {
        "summary": "Requires upstream auth header",
        "description": "returns 200 only when X-API-Key=secret123",
        "responses": {"200":{"description":"OK","content":{"application/json":{"schema":{"type":"object"}}}}}
      }
    },
    "/actuator/health": {
      "get": {
        "summary": "should be skipped",
        "responses": {"200":{"description":"OK"}}
      }
    }
  }
}`

func main() {
	mux := http.NewServeMux()

	mux.HandleFunc("/openapi.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(openapiSpec))
	})

	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"pong": true, "method": r.Method})
	})

	mux.HandleFunc("/users/", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/users/")
		writeJSON(w, map[string]any{
			"id":     id,
			"detail": r.URL.Query().Get("detail"),
			"method": r.Method,
		})
	})

	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		writeJSON(w, map[string]any{
			"received_method":       r.Method,
			"received_content_type": r.Header.Get("Content-Type"),
			"received_body_raw":     string(bodyBytes),
			"received_x_api_key":    r.Header.Get("X-API-Key"),
			"received_auth":         r.Header.Get("Authorization"),
		})
	})

	mux.HandleFunc("/secret", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "secret123" {
			http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
			return
		}
		writeJSON(w, map[string]any{"secret": "ok"})
	})

	addr := ":18900"
	log.Printf("mock upstream listen %s", addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatal(err)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	b, _ := json.Marshal(v)
	fmt.Fprint(w, string(b))
}
