// 用于功能测试的本地 mock 上游服务，覆盖 OpenAPI 3.0 各种参数维度
// 端口：18900
// 设计：除少数特化端点（/ping /secret）外，统一 dumpRequest 把收到的
// method/path/raw_query/headers/body 全部 echo 回来，便于断言"上游收到了什么"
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
  "components": {
    "schemas": {
      "User": {
        "type": "object",
        "description": "user object (via $ref)",
        "required": ["name"],
        "properties": {
          "name": {"type": "string", "description": "user name"},
          "age": {"type": "integer", "description": "user age"},
          "tags": {
            "type": "array",
            "items": {"type": "string"},
            "description": "tag list"
          }
        }
      }
    }
  },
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
          {"name":"id","in":"path","required":true,"schema":{"type":"string"},"description":"user id"},
          {"name":"detail","in":"query","required":false,"schema":{"type":"string"},"description":"detail level"}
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
    },
    "/params/{simple}/{compound}": {
      "get": {
        "summary": "Two path params, test URL encoding",
        "description": "echo two path params",
        "parameters": [
          {"name":"simple","in":"path","required":true,"schema":{"type":"string"},"description":"simple id"},
          {"name":"compound","in":"path","required":true,"schema":{"type":"string"},"description":"compound id with special chars"}
        ],
        "responses": {"200":{"description":"OK"}}
      }
    },
    "/search": {
      "get": {
        "summary": "Search with multi-typed query",
        "description": "multiple query params of mixed types",
        "parameters": [
          {"name":"q","in":"query","required":true,"schema":{"type":"string"},"description":"query string"},
          {"name":"limit","in":"query","required":false,"schema":{"type":"integer","default":10},"description":"max results"},
          {"name":"enabled","in":"query","required":false,"schema":{"type":"boolean"},"description":"enabled filter"},
          {"name":"ids","in":"query","required":false,"schema":{"type":"array","items":{"type":"integer"}},"description":"id list, default form+explode"},
          {"name":"tag","in":"query","required":false,"schema":{"type":"string"},"description":"tag with utf-8 or special chars"}
        ],
        "responses": {"200":{"description":"OK"}}
      }
    },
    "/header-test": {
      "get": {
        "summary": "Read header parameters",
        "description": "header in:header parameters",
        "parameters": [
          {"name":"X-Trace-Id","in":"header","required":true,"schema":{"type":"string"},"description":"trace id"},
          {"name":"X-Tenant","in":"header","required":false,"schema":{"type":"string"},"description":"tenant"}
        ],
        "responses": {"200":{"description":"OK"}}
      }
    },
    "/body-nested": {
      "post": {
        "summary": "Body uses nested object via $ref",
        "description": "tests $ref expansion and nested object transmission",
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type":"object",
                "properties": {
                  "user": {"$ref":"#/components/schemas/User"},
                  "note": {"type":"string","description":"note text"}
                },
                "required":["user"]
              }
            }
          }
        },
        "responses": {"200":{"description":"OK"}}
      }
    },
    "/full/{uid}/items/{kind}": {
      "post": {
        "summary": "All-in-one: path + query + header + body",
        "description": "combines all parameter locations",
        "parameters": [
          {"name":"uid","in":"path","required":true,"schema":{"type":"string"},"description":"user id"},
          {"name":"kind","in":"path","required":true,"schema":{"type":"string"},"description":"item kind"},
          {"name":"confirm","in":"query","required":true,"schema":{"type":"boolean"},"description":"confirm flag"},
          {"name":"X-Trace-Id","in":"header","required":false,"schema":{"type":"string"},"description":"trace id"}
        ],
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type":"object",
                "properties":{"note":{"type":"string","description":"note"}}
              }
            }
          }
        },
        "responses": {"200":{"description":"OK"}}
      }
    },
    "/optional": {
      "get": {
        "summary": "required vs optional query",
        "description": "verify optional fields are NOT sent when absent",
        "parameters": [
          {"name":"q","in":"query","required":true,"schema":{"type":"string"},"description":"required query"},
          {"name":"tag","in":"query","required":false,"schema":{"type":"string"},"description":"optional query"}
        ],
        "responses": {"200":{"description":"OK"}}
      }
    },
    "/enum-default": {
      "post": {
        "summary": "Enum + default values",
        "description": "verify enum and default propagate",
        "requestBody": {
          "required": false,
          "content": {
            "application/json": {
              "schema": {
                "type":"object",
                "properties": {
                  "status": {"type":"string","enum":["draft","published","archived"],"default":"draft","description":"status enum"},
                  "priority": {"type":"integer","default":5,"description":"priority"}
                }
              }
            }
          }
        },
        "responses": {"200":{"description":"OK"}}
      }
    }
  }
}`

// dumpRequest 把收到的 method / 完整 path / raw_query / 关键 headers / body
// 序列化回去，方便测试断言"上游真实收到了什么"。
func dumpRequest(w http.ResponseWriter, r *http.Request) {
	bodyBytes, _ := io.ReadAll(r.Body)
	q := r.URL.Query()
	qmap := map[string][]string{}
	for k, v := range q {
		qmap[k] = v
	}
	// 列出测试关心的 header（不全部 dump 以防泄漏 PowerShell 加的杂项 header）
	headers := map[string]string{}
	for _, h := range []string{
		"Authorization", "X-Api-Key", "X-API-Key",
		"X-Trace-Id", "X-Tenant",
		"Content-Type", "Accept",
	} {
		if v := r.Header.Get(h); v != "" {
			headers[h] = v
		}
	}
	rawPath := r.URL.RawPath
	if rawPath == "" {
		rawPath = r.URL.Path
	}
	writeJSON(w, map[string]any{
		"method":    r.Method,
		"path":      r.URL.Path,
		"raw_path":  rawPath,
		"raw_query": r.URL.RawQuery,
		"query":     qmap,
		"headers":   headers,
		"body_raw":  string(bodyBytes),
	})
}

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

	mux.HandleFunc("/echo", dumpRequest)

	mux.HandleFunc("/secret", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "secret123" {
			http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
			return
		}
		writeJSON(w, map[string]any{"secret": "ok"})
	})

	// 矩阵测试专用 echo 端点（前缀匹配处理 path 参数）
	mux.HandleFunc("/params/", dumpRequest)
	mux.HandleFunc("/search", dumpRequest)
	mux.HandleFunc("/header-test", dumpRequest)
	mux.HandleFunc("/body-nested", dumpRequest)
	mux.HandleFunc("/full/", dumpRequest)
	mux.HandleFunc("/optional", dumpRequest)
	mux.HandleFunc("/enum-default", dumpRequest)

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
