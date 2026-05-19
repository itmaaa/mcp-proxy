// 用于功能测试的本地 mock 上游服务，覆盖 OpenAPI 3.0 各种参数维度
// 端口：18900
// 设计：除少数特化端点（/ping /secret /errors）外，统一 dumpRequest 把收到的
// method/path/raw_query/headers/body 全部 echo 回来，便于断言"上游收到了什么"。
//
// Spec 覆盖矩阵（用于 dashboard / mcp-proxy 的端到端验证）：
//   - 5 种 HTTP method：GET / POST / PUT / DELETE / PATCH
//   - path 参数：单 / 多 / 特殊字符
//   - query：string / int / bool / array / enum / required vs optional
//   - header：required / optional / 多个 in:header 字段
//   - body：JSON 平铺 / nested $ref / array of object / multipart file upload
//   - response：单状态码 / 多状态码（200+4xx+5xx）/ allOf 复合
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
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
      },
      "Result": {
        "type": "object",
        "description": "envelope used by allOf composition",
        "properties": {
          "code": {"type": "integer", "description": "business code, 0=ok"},
          "message": {"type": "string", "description": "human readable message"}
        }
      },
      "ErrorBody": {
        "type": "object",
        "description": "standard error body",
        "properties": {
          "error":   {"type": "string", "description": "error class"},
          "code":    {"type": "string", "description": "error code"},
          "trace_id":{"type": "string", "description": "request trace id"}
        }
      }
    }
  },
  "paths": {
    "/ping": {
      "get": {
        "summary": "Ping",
        "description": "Simple healthcheck",
        "responses": {"200": {"description": "OK", "content": {"application/json": {"schema": {"type":"object","properties":{"pong":{"type":"boolean"}}}}}}}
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
        "responses": {"200": {"description":"OK","content":{"application/json":{"schema":{"$ref":"#/components/schemas/User"}}}}}
      },
      "put": {
        "summary": "Update user (full replace)",
        "description": "replace user fields with the provided body",
        "parameters": [
          {"name":"id","in":"path","required":true,"schema":{"type":"string"},"description":"user id"},
          {"name":"X-Request-Id","in":"header","required":false,"schema":{"type":"string"},"description":"caller request id"}
        ],
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {"$ref":"#/components/schemas/User"}
            }
          }
        },
        "responses": {
          "200": {"description":"updated","content":{"application/json":{"schema":{"$ref":"#/components/schemas/User"}}}},
          "404": {"description":"not found","content":{"application/json":{"schema":{"$ref":"#/components/schemas/ErrorBody"}}}}
        }
      },
      "delete": {
        "summary": "Delete user",
        "description": "remove user by id; idempotent",
        "parameters": [
          {"name":"id","in":"path","required":true,"schema":{"type":"string"},"description":"user id"}
        ],
        "responses": {
          "204": {"description":"deleted"},
          "404": {"description":"not found","content":{"application/json":{"schema":{"$ref":"#/components/schemas/ErrorBody"}}}}
        }
      },
      "patch": {
        "summary": "Partial update user",
        "description": "patch a subset of user fields",
        "parameters": [
          {"name":"id","in":"path","required":true,"schema":{"type":"string"},"description":"user id"}
        ],
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type":"object",
                "description":"partial user fields, all optional",
                "properties": {
                  "name": {"type":"string","description":"user name"},
                  "age":  {"type":"integer","description":"user age"}
                }
              }
            }
          }
        },
        "responses": {
          "200": {"description":"patched","content":{"application/json":{"schema":{"$ref":"#/components/schemas/User"}}}},
          "404": {"description":"not found","content":{"application/json":{"schema":{"$ref":"#/components/schemas/ErrorBody"}}}}
        }
      }
    },
    "/users": {
      "post": {
        "summary": "Create user",
        "description": "create user, returns allOf-composed envelope",
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {"$ref":"#/components/schemas/User"}
            }
          }
        },
        "responses": {
          "201": {
            "description":"created",
            "content": {
              "application/json": {
                "schema": {
                  "allOf": [
                    {"$ref":"#/components/schemas/Result"},
                    {"type":"object","properties":{"data":{"$ref":"#/components/schemas/User"}}}
                  ]
                }
              }
            }
          },
          "400": {"description":"bad request","content":{"application/json":{"schema":{"$ref":"#/components/schemas/ErrorBody"}}}}
        }
      }
    },
    "/resources/{id}": {
      "put": {
        "summary": "All-in-one PUT: path + query + header + body",
        "description": "single endpoint exercising every parameter location",
        "parameters": [
          {"name":"id","in":"path","required":true,"schema":{"type":"string"},"description":"resource id"},
          {"name":"force","in":"query","required":false,"schema":{"type":"boolean","default":false},"description":"override conflicts"},
          {"name":"X-Idempotency-Key","in":"header","required":true,"schema":{"type":"string"},"description":"idempotency token"},
          {"name":"X-Tenant","in":"header","required":false,"schema":{"type":"string"},"description":"tenant override"}
        ],
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type":"object",
                "required":["name"],
                "properties": {
                  "name":  {"type":"string","description":"resource name"},
                  "value": {
                    "type":"object",
                    "description":"opaque payload",
                    "properties": {
                      "kind":   {"type":"string","description":"value kind"},
                      "weight": {"type":"number","description":"weight factor"}
                    }
                  }
                }
              }
            }
          }
        },
        "responses": {
          "200": {"description":"updated","content":{"application/json":{"schema":{"type":"object"}}}},
          "409": {"description":"conflict","content":{"application/json":{"schema":{"$ref":"#/components/schemas/ErrorBody"}}}},
          "422": {"description":"unprocessable","content":{"application/json":{"schema":{"$ref":"#/components/schemas/ErrorBody"}}}}
        }
      }
    },
    "/batch": {
      "delete": {
        "summary": "Batch delete",
        "description": "delete multiple records by id list",
        "parameters": [
          {"name":"ids","in":"query","required":true,"style":"form","explode":true,"schema":{"type":"array","items":{"type":"integer"}},"description":"id list (repeated query)"},
          {"name":"dry_run","in":"query","required":false,"schema":{"type":"boolean","default":false},"description":"if true, only count, do not delete"}
        ],
        "responses": {
          "200": {"description":"deleted","content":{"application/json":{"schema":{"type":"object","properties":{"deleted":{"type":"integer"}}}}}},
          "400": {"description":"bad request","content":{"application/json":{"schema":{"$ref":"#/components/schemas/ErrorBody"}}}}
        }
      }
    },
    "/upload": {
      "post": {
        "summary": "Multipart file upload",
        "description": "upload a single binary file plus metadata",
        "requestBody": {
          "required": true,
          "content": {
            "multipart/form-data": {
              "schema": {
                "type":"object",
                "required":["file"],
                "properties": {
                  "file":        {"type":"string","format":"binary","description":"file content"},
                  "description": {"type":"string","description":"display description"},
                  "tags":        {"type":"string","description":"comma-separated tags"}
                }
              }
            }
          }
        },
        "responses": {
          "200": {"description":"OK","content":{"application/json":{"schema":{"type":"object","properties":{"size":{"type":"integer"},"filename":{"type":"string"}}}}}},
          "413": {"description":"too large","content":{"application/json":{"schema":{"$ref":"#/components/schemas/ErrorBody"}}}}
        }
      }
    },
    "/complex/{type}": {
      "post": {
        "summary": "Path enum + query array + header + nested body",
        "description": "stress test: every parameter location and a body containing array-of-object",
        "parameters": [
          {"name":"type","in":"path","required":true,"schema":{"type":"string","enum":["alpha","beta","gamma"]},"description":"resource type"},
          {"name":"filters","in":"query","required":false,"style":"form","explode":true,"schema":{"type":"array","items":{"type":"string"}},"description":"filter expressions"},
          {"name":"X-Trace-Id","in":"header","required":false,"schema":{"type":"string"},"description":"trace id"}
        ],
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type":"object",
                "required":["items"],
                "properties": {
                  "meta": {
                    "type":"object",
                    "description":"top-level metadata",
                    "properties": {
                      "origin": {"type":"string","description":"origin system"},
                      "weight": {"type":"number","description":"global weight"}
                    }
                  },
                  "items": {
                    "type":"array",
                    "description":"items to ingest",
                    "items": {
                      "type":"object",
                      "required":["id","name"],
                      "properties": {
                        "id":      {"type":"integer","description":"item id"},
                        "name":    {"type":"string","description":"item name"},
                        "enabled": {"type":"boolean","default":true,"description":"is enabled"}
                      }
                    }
                  }
                }
              }
            }
          }
        },
        "responses": {
          "200": {"description":"OK","content":{"application/json":{"schema":{"type":"object"}}}},
          "400": {"description":"bad request","content":{"application/json":{"schema":{"$ref":"#/components/schemas/ErrorBody"}}}},
          "422": {"description":"validation error","content":{"application/json":{"schema":{"$ref":"#/components/schemas/ErrorBody"}}}}
        }
      }
    },
    "/errors/{code}": {
      "get": {
        "summary": "Force a specific status code",
        "description": "echoes back at the requested HTTP status, useful for verifying multi-status response examples in dashboard UI",
        "parameters": [
          {"name":"code","in":"path","required":true,"schema":{"type":"string","enum":["200","400","500"]},"description":"target status code"}
        ],
        "responses": {
          "200": {"description":"OK","content":{"application/json":{"schema":{"type":"object","properties":{"ok":{"type":"boolean"}}}}}},
          "400": {"description":"bad request","content":{"application/json":{"schema":{"$ref":"#/components/schemas/ErrorBody"}}}},
          "500": {"description":"server error","content":{"application/json":{"schema":{"$ref":"#/components/schemas/ErrorBody"}}}}
        }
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
		"X-Request-Id", "X-Idempotency-Key",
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

// usersHandler 处理 /users/{id} 的 GET / PUT / PATCH / DELETE，
// 以及 /users（不带 id）的 POST。net/http 的 ServeMux "/users/" 前缀
// 匹配会带斜杠，"/users" 不带，所以分两个注册。
func usersByIDHandler(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/users/")
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]any{
			"name":   "user-" + id,
			"age":    20,
			"tags":   []string{"demo"},
			"detail": r.URL.Query().Get("detail"),
		})
	case http.MethodPut, http.MethodPatch:
		// echo 全身 + path 上的 id，方便测试断言
		dumpRequest(w, r)
	case http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// usersCreateHandler 处理 POST /users，返回 allOf 形态的 envelope，
// 让前端的 Response 多状态码 + allOf 渲染都能命中。
func usersCreateHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	body, _ := io.ReadAll(r.Body)
	resp := map[string]any{
		"code":    0,
		"message": "ok",
		"data": map[string]any{
			"name": "newly-created",
			"age":  18,
			"tags": []string{"demo"},
		},
		"echo_body_raw": string(body),
	}
	b, _ := json.Marshal(resp)
	fmt.Fprint(w, string(b))
}

// errorsHandler 按路径上的 status code 强制返回对应状态，便于 dashboard
// 上验证多状态码 Response example 渲染、tab 切换、PromQL status_class 分类。
func errorsHandler(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimPrefix(r.URL.Path, "/errors/")
	w.Header().Set("Content-Type", "application/json")
	switch code {
	case "200":
		writeJSON(w, map[string]any{"ok": true})
	case "400":
		w.WriteHeader(http.StatusBadRequest)
		writeJSON(w, map[string]any{"error": "bad_request", "code": "BAD_INPUT", "trace_id": "trace-bad-001"})
	case "500":
		w.WriteHeader(http.StatusInternalServerError)
		writeJSON(w, map[string]any{"error": "internal", "code": "INTERNAL", "trace_id": "trace-fatal-002"})
	default:
		// 没有声明的 code，用 501 提示——dashboard 这边能看到 5xx 类目
		w.WriteHeader(http.StatusNotImplemented)
		writeJSON(w, map[string]any{"error": "unsupported_code", "code": "NOT_IMPLEMENTED"})
	}
}

// uploadHandler 处理 multipart 上传，记录到的 file 大小 + filename + content-type，
// 配合 dashboard 上 "Field details > File Upload" 区块验证。
func uploadHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	// 32MB 上限，跟 dashboard 上 spec 显示的 max_size 配合
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		writeJSON(w, map[string]any{"error": "parse_multipart_failed", "code": "BAD_INPUT", "trace_id": err.Error()})
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		writeJSON(w, map[string]any{"error": "missing_file", "code": "BAD_INPUT"})
		return
	}
	defer file.Close()

	body, _ := io.ReadAll(file)
	writeJSON(w, map[string]any{
		"size":         len(body),
		"filename":     hdr.Filename,
		"content_type": hdr.Header.Get("Content-Type"),
		"description":  r.FormValue("description"),
		"tags":         r.FormValue("tags"),
	})
}

// batchDeleteHandler /batch DELETE，统计 ids 数量返回，方便测试 query array
// 是否被 proxy 正确按 form+explode 编码（ids=1&ids=2&ids=3）。
func batchDeleteHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ids := r.URL.Query()["ids"]
	dryRun := r.URL.Query().Get("dry_run") == "true"
	deleted := 0
	if !dryRun {
		// 模拟解析：能转成 int 的才计入
		for _, raw := range ids {
			if _, err := strconv.Atoi(raw); err == nil {
				deleted++
			}
		}
	}
	writeJSON(w, map[string]any{
		"deleted": deleted,
		"ids":     ids,
		"dry_run": dryRun,
	})
}

func main() {
	mux := http.NewServeMux()

	mux.HandleFunc("/openapi.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(openapiSpec))
	})

	// 健康检查 & 鉴权样本
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"pong": true, "method": r.Method})
	})
	mux.HandleFunc("/secret", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "secret123" {
			http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
			return
		}
		writeJSON(w, map[string]any{"secret": "ok"})
	})

	// Users 集合：精确路径走 usersCreateHandler；带 id 的走 usersByIDHandler
	mux.HandleFunc("/users", usersCreateHandler)
	mux.HandleFunc("/users/", usersByIDHandler)

	// 主要测试矩阵
	mux.HandleFunc("/echo", dumpRequest)
	mux.HandleFunc("/params/", dumpRequest)
	mux.HandleFunc("/search", dumpRequest)
	mux.HandleFunc("/header-test", dumpRequest)
	mux.HandleFunc("/body-nested", dumpRequest)
	mux.HandleFunc("/full/", dumpRequest)
	mux.HandleFunc("/optional", dumpRequest)
	mux.HandleFunc("/enum-default", dumpRequest)

	// 扩展矩阵：PUT / DELETE / PATCH / multipart / 多状态码
	mux.HandleFunc("/resources/", dumpRequest)
	mux.HandleFunc("/batch", batchDeleteHandler)
	mux.HandleFunc("/upload", uploadHandler)
	mux.HandleFunc("/complex/", dumpRequest)
	mux.HandleFunc("/errors/", errorsHandler)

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
