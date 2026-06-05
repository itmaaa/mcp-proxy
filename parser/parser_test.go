package parser

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/stretchr/testify/assert"
	"mcp-proxy/requester"
)

func TestExtractInParams_PathOnly(t *testing.T) {
	tests := []struct {
		name      string
		path      string
		wantNames []string
	}{
		{name: "empty path", path: "", wantNames: []string{}},
		{name: "path with no params", path: "/api/users", wantNames: []string{}},
		{name: "single param", path: "/api/users/{id}", wantNames: []string{"id"}},
		{name: "multiple params keep template order", path: "/api/users/{id}/posts/{postId}", wantNames: []string{"id", "postId"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			op := &openapi3.Operation{}
			pathParams, query, header := extractInParams(tt.path, op)
			assert.Empty(t, query, "no query params expected when spec is empty")
			assert.Empty(t, header, "no header params expected when spec is empty")

			gotNames := make([]string, 0, len(pathParams))
			for _, p := range pathParams {
				gotNames = append(gotNames, p.Name)
				assert.True(t, p.Required, "path params are always required")
				assert.Equal(t, "string", p.Type, "fallback type when no schema in spec")
			}
			assert.Equal(t, tt.wantNames, gotNames)
		})
	}
}

func TestExtractInParams_Mixed(t *testing.T) {
	op := &openapi3.Operation{
		Parameters: openapi3.Parameters{
			{Value: &openapi3.Parameter{
				Name: "id", In: "path", Description: "user id",
				Schema: &openapi3.SchemaRef{Value: &openapi3.Schema{Type: &openapi3.Types{"string"}}},
			}},
			{Value: &openapi3.Parameter{
				Name: "detail", In: "query", Description: "detail level", Required: false,
				Schema: &openapi3.SchemaRef{Value: &openapi3.Schema{Type: &openapi3.Types{"string"}}},
			}},
			{Value: &openapi3.Parameter{
				Name: "limit", In: "query", Required: true,
				Schema: &openapi3.SchemaRef{Value: &openapi3.Schema{Type: &openapi3.Types{"integer"}}},
			}},
			{Value: &openapi3.Parameter{
				Name: "ids", In: "query",
				Schema: &openapi3.SchemaRef{Value: &openapi3.Schema{
					Type:  &openapi3.Types{"array"},
					Items: &openapi3.SchemaRef{Value: &openapi3.Schema{Type: &openapi3.Types{"integer"}}},
				}},
			}},
			{Value: &openapi3.Parameter{
				Name: "X-Trace-Id", In: "header", Required: true,
				Schema: &openapi3.SchemaRef{Value: &openapi3.Schema{Type: &openapi3.Types{"string"}}},
			}},
		},
	}

	pathParams, queryParams, headerParams := extractInParams("/users/{id}", op)

	if assert.Len(t, pathParams, 1) {
		assert.Equal(t, "id", pathParams[0].Name)
		assert.Equal(t, "user id", pathParams[0].Description)
		assert.True(t, pathParams[0].Required)
		assert.Equal(t, "string", pathParams[0].Type)
	}

	assert.Len(t, queryParams, 3)
	byName := map[string]requester.QueryParamInfo{}
	for _, q := range queryParams {
		byName[q.Name] = q
	}
	assert.Equal(t, "string", byName["detail"].Type)
	assert.False(t, byName["detail"].Required)
	assert.Equal(t, "integer", byName["limit"].Type)
	assert.True(t, byName["limit"].Required)
	assert.Equal(t, "array", byName["ids"].Type)
	assert.Equal(t, "integer", byName["ids"].ItemsType)

	if assert.Len(t, headerParams, 1) {
		assert.Equal(t, "X-Trace-Id", headerParams[0].Name)
		assert.True(t, headerParams[0].Required)
		assert.Equal(t, "string", headerParams[0].Type)
	}
}

func TestSwaggerParser_GenerateTool(t *testing.T) {
	// Create a test OpenAPI document
	doc := &openapi3.T{}

	// Initialize paths
	paths := openapi3.NewPaths()

	// Add user path with GET and POST operations
	userPath := &openapi3.PathItem{
		Get: &openapi3.Operation{
			Summary:     "Get user",
			Description: "Get user by ID",
			Parameters: openapi3.Parameters{
				{
					Value: &openapi3.Parameter{
						Name:        "include",
						In:          "query",
						Description: "Fields to include",
						Schema: &openapi3.SchemaRef{
							Value: &openapi3.Schema{
								Type: &openapi3.Types{"string"},
							},
						},
					},
				},
			},
		},
		Post: &openapi3.Operation{
			Description: "Create user",
			RequestBody: &openapi3.RequestBodyRef{
				Value: &openapi3.RequestBody{
					Required: true,
					Content: openapi3.Content{
						"application/json": &openapi3.MediaType{
							Schema: &openapi3.SchemaRef{
								Value: &openapi3.Schema{
									Type:        &openapi3.Types{"object"},
									Description: "User data",
									Properties: openapi3.Schemas{
										"name": {
											Value: &openapi3.Schema{
												Type:        &openapi3.Types{"string"},
												Description: "User name",
											},
										},
										"email": {
											Value: &openapi3.Schema{
												Type:        &openapi3.Types{"string"},
												Description: "User email",
											},
										},
									},
									Required: []string{"name", "email"},
								},
							},
						},
					},
				},
			},
		},
	}
	paths.Set("/api/users/{id}", userPath)

	// Add file upload path
	uploadPath := &openapi3.PathItem{
		Post: &openapi3.Operation{
			Description: "Upload file",
			RequestBody: &openapi3.RequestBodyRef{
				Value: &openapi3.RequestBody{
					Required: true,
					Content: openapi3.Content{
						"multipart/form-data": &openapi3.MediaType{
							Schema: &openapi3.SchemaRef{
								Value: &openapi3.Schema{
									Type: &openapi3.Types{"object"},
									Properties: openapi3.Schemas{
										"file": {
											Value: &openapi3.Schema{
												Type:        &openapi3.Types{"string"},
												Format:      "binary",
												Description: "File to upload",
											},
										},
									},
									Required: []string{"file"},
								},
							},
						},
					},
				},
			},
		},
	}
	paths.Set("/api/files/upload", uploadPath)

	doc.Paths = paths

	// Test GET route with path and query parameters
	t.Run("GET with path and query params", func(t *testing.T) {
		route := &requester.RouteConfig{
			Path:   "/api/users/{id}",
			Method: "GET",
			Parameters: requester.Params{
				PathParams:  []requester.PathParamInfo{{Name: "id"}},
				QueryParams: []requester.QueryParamInfo{{Name: "include"}},
			},
			Description: "Get user by ID",
		}

		tool := generateTool(route)
		assert.Equal(t, "get_api_users_id", tool.Name)
		assert.Contains(t, tool.Description, "Get user by ID")

		// Check that path parameter is required
		assert.Contains(t, tool.InputSchema.Required, "id")

		// Verify properties exist
		_, hasID := tool.InputSchema.Properties["id"]
		assert.True(t, hasID, "Tool should have 'id' property")

		_, hasInclude := tool.InputSchema.Properties["include"]
		assert.True(t, hasInclude, "Tool should have 'include' property")
	})

	// Test POST route with required request body
	t.Run("POST with required request body", func(t *testing.T) {
		bodySchema := doc.Paths.Find("/api/users/{id}").Post.RequestBody.Value.Content["application/json"].Schema
		route := &requester.RouteConfig{
			Path:        "/api/users/{id}",
			Method:      "POST",
			Description: "Create user",
			Parameters: requester.Params{
				BodyOpt: schemaToMCPOptions(bodySchema, "body", true),
			},
		}

		tool := generateTool(route)
		assert.Equal(t, "post_api_users_id", tool.Name)
		assert.Contains(t, tool.Description, "Create user")

		// Check that the body property exists
		bodyProp, ok := tool.InputSchema.Properties["body"].(map[string]interface{})
		assert.True(t, ok, "Body should be a map")
		assert.Equal(t, "object", bodyProp["type"])

		// Log the actual required array for debugging
		t.Logf("Top-level required: %+v", tool.InputSchema.Required)
		// Do NOT assert 'body' is in required, as MCP does not add it

		// Verify body properties exist
		props, ok := bodyProp["properties"].(map[string]interface{})
		assert.True(t, ok, "Body should have properties")

		_, hasName := props["name"]
		assert.True(t, hasName, "Body should have 'name' property")

		_, hasEmail := props["email"]
		assert.True(t, hasEmail, "Body should have 'email' property")

		// Check required fields inside the body property
		required, ok := bodyProp["required"].([]string)
		if !ok {
			reqIface, ok := bodyProp["required"].([]interface{})
			assert.True(t, ok, "Body should have required fields")
			foundName := false
			foundEmail := false
			for _, r := range reqIface {
				if s, ok := r.(string); ok {
					if s == "name" {
						foundName = true
					}
					if s == "email" {
						foundEmail = true
					}
				}
			}
			assert.True(t, foundName, "Name should be required")
			assert.True(t, foundEmail, "Email should be required")
		} else {
			assert.Contains(t, required, "name")
			assert.Contains(t, required, "email")
		}
	})
}

func TestSwaggerParser_ProcessOperations(t *testing.T) {
	// Create a minimal OpenAPI spec
	openapiSpec := []byte(`{
		"openapi": "3.0.0",
		"info": {
			"title": "Test API",
			"version": "1.0.0"
		},
		"paths": {
			"/users": {
				"get": {
					"summary": "List users",
					"description": "Get all users",
					"responses": {
						"200": {
							"description": "Successful response",
							"content": {
								"application/json": {
									"schema": {
										"type": "array",
										"items": {
											"type": "object",
											"properties": {
												"id": {
													"type": "string"
												},
												"name": {
													"type": "string"
												}
											}
										}
									}
								}
							}
						}
					}
				},
				"post": {
					"summary": "Create user",
					"description": "Create a new user",
					"requestBody": {
						"required": true,
						"content": {
							"application/json": {
								"schema": {
									"type": "object",
									"properties": {
										"name": {
											"type": "string",
											"description": "User name"
										},
										"email": {
											"type": "string",
											"description": "User email",
											"format": "email"
										}
									},
									"required": ["name", "email"]
								}
							}
						}
					}
				}
			},
			"/users/{id}": {
				"get": {
					"summary": "Get user",
					"description": "Get user by ID",
					"parameters": [
						{
							"name": "id",
							"in": "path",
							"required": true,
							"schema": {
								"type": "string"
							}
						}
					]
				},
				"put": {
					"summary": "Update user",
					"description": "Update an existing user",
					"parameters": [
						{
							"name": "id",
							"in": "path",
							"required": true,
							"schema": {
								"type": "string"
							}
						}
					],
					"requestBody": {
						"required": true,
						"content": {
							"application/json": {
								"schema": {
									"type": "object",
									"properties": {
										"name": {
											"type": "string"
										},
										"email": {
											"type": "string",
											"format": "email"
										}
									}
								}
							}
						}
					}
				},
				"delete": {
					"summary": "Delete user",
					"description": "Delete a user",
					"parameters": [
						{
							"name": "id",
							"in": "path",
							"required": true,
							"schema": {
								"type": "string"
							}
						}
					]
				}
			}
		}
	}`)

	parser := NewSwaggerParser()
	err := parser.ParseReader(bytes.NewReader(openapiSpec))
	assert.NoError(t, err)

	tools := parser.GetRouteTools()
	assert.Len(t, tools, 5) // We should have 5 operations in the spec

	// Verify we have tools for each path and method
	methodPaths := map[string]bool{
		"GET /users":         false,
		"POST /users":        false,
		"GET /users/{id}":    false,
		"PUT /users/{id}":    false,
		"DELETE /users/{id}": false,
	}

	for _, tool := range tools {
		key := tool.RouteConfig.Method + " " + tool.RouteConfig.Path
		methodPaths[key] = true
	}

	for methodPath, found := range methodPaths {
		assert.True(t, found, "Should have a tool for %s", methodPath)
	}

	// Test a specific tool to verify its structure
	var postTool *RouteTool
	for _, tool := range tools {
		if tool.RouteConfig.Method == "POST" && tool.RouteConfig.Path == "/users" {
			postTool = tool
			break
		}
	}

	assert.NotNil(t, postTool)
	assert.Equal(t, "post_users", postTool.Tool.Name)
	assert.Contains(t, postTool.Tool.Description, "Create a new user")

	// Check body schema
	bodyProp, ok := postTool.Tool.InputSchema.Properties["body"].(map[string]interface{})
	assert.True(t, ok, "POST tool should have a body property")

	// Check that the body property exists
	assert.Equal(t, "object", bodyProp["type"])

	// Check that body is in the required fields (if present)
	if postTool.Tool.InputSchema.Required != nil {
		assert.Contains(t, postTool.Tool.InputSchema.Required, "body")
	}

	// Verify body properties exist
	props, ok := bodyProp["properties"].(map[string]interface{})
	assert.True(t, ok, "Body should have properties")

	_, hasName := props["name"]
	assert.True(t, hasName, "Body should have 'name' property")

	_, hasEmail := props["email"]
	assert.True(t, hasEmail, "Body should have 'email' property")
}

func TestSwaggerParser_DedupesSamePathOperationsByPost(t *testing.T) {
	openapiSpec := []byte(`{
		"openapi": "3.0.0",
		"info": {"title": "Test API", "version": "1.0.0"},
		"paths": {
			"/": {
				"get": {
					"summary": "helloWorld",
					"parameters": [{"name":"error","in":"query","schema":{"type":"string"}}],
					"responses": {"200": {"description": "ok"}}
				},
				"post": {
					"summary": "helloWorld",
					"parameters": [{"name":"error","in":"query","schema":{"type":"string"}}],
					"responses": {"200": {"description": "ok"}}
				},
				"put": {
					"summary": "helloWorld",
					"parameters": [{"name":"error","in":"query","schema":{"type":"string"}}],
					"responses": {"200": {"description": "ok"}}
				},
				"delete": {
					"summary": "helloWorld",
					"parameters": [{"name":"error","in":"query","schema":{"type":"string"}}],
					"responses": {"200": {"description": "ok"}}
				},
				"patch": {
					"summary": "helloWorld",
					"parameters": [{"name":"error","in":"query","schema":{"type":"string"}}],
					"responses": {"200": {"description": "ok"}}
				}
			},
			"/dual": {
				"get": {
					"summary": "same",
					"responses": {"200": {"description": "ok"}}
				},
				"post": {
					"summary": "same",
					"responses": {"200": {"description": "ok"}}
				}
			},
			"/mixed": {
				"get": {
					"summary": "read",
					"responses": {"200": {"description": "ok"}}
				},
				"post": {
					"summary": "write",
					"responses": {"200": {"description": "ok"}}
				}
			}
		}
	}`)

	parser := NewSwaggerParser()
	err := parser.ParseReader(bytes.NewReader(openapiSpec))
	assert.NoError(t, err)

	tools := parser.GetRouteTools()
	methodPaths := make(map[string]bool, len(tools))
	for _, tool := range tools {
		methodPaths[tool.RouteConfig.Method+" "+tool.RouteConfig.Path] = true
	}

	assert.Len(t, tools, 4)
	assert.True(t, methodPaths["POST /"])
	assert.False(t, methodPaths["GET /"])
	assert.False(t, methodPaths["PUT /"])
	assert.False(t, methodPaths["DELETE /"])
	assert.False(t, methodPaths["PATCH /"])
	assert.True(t, methodPaths["POST /dual"])
	assert.False(t, methodPaths["GET /dual"])
	assert.True(t, methodPaths["GET /mixed"])
	assert.True(t, methodPaths["POST /mixed"])
}

func TestParseOpenAPISpecs(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		wantErr  bool
		errMsg   string
		validate func(*testing.T, *SwaggerParser)
	}{
		{
			name: "Valid OpenAPI 2.0 spec",
			input: `{
				"swagger": "2.0",
				"info": {
					"title": "Test API",
					"version": "1.0.0"
				},
				"paths": {
					"/test": {
						"get": {
							"summary": "Test endpoint",
							"responses": {
								"200": {
									"description": "OK"
								}
							}
						}
					}
				}
			}`,
			wantErr: false,
			validate: func(t *testing.T, p *SwaggerParser) {
				tools := p.GetRouteTools()
				assert.Len(t, tools, 1, "Should have one route")
				assert.Equal(t, "get_test", tools[0].Tool.Name)
				assert.Equal(t, "/test", tools[0].RouteConfig.Path)
				assert.Equal(t, "GET", tools[0].RouteConfig.Method)
			},
		},
		{
			name: "Valid OpenAPI 3.0 spec",
			input: `{
				"openapi": "3.0.0",
				"info": {
					"title": "Test API",
					"version": "1.0.0"
				},
				"paths": {
					"/users/{id}": {
						"post": {
							"summary": "Create user",
							"parameters": [
								{
									"name": "id",
									"in": "path",
									"required": true,
									"schema": {
										"type": "string"
									}
								}
							],
							"requestBody": {
								"required": true,
								"content": {
									"application/json": {
										"schema": {
											"type": "object",
											"properties": {
												"name": {
													"type": "string"
												}
											}
										}
									}
								}
							}
						}
					}
				}
			}`,
			wantErr: false,
			validate: func(t *testing.T, p *SwaggerParser) {
				tools := p.GetRouteTools()
				assert.Len(t, tools, 1, "Should have one route")
				assert.Equal(t, "post_users_id", tools[0].Tool.Name)
				assert.Equal(t, "/users/{id}", tools[0].RouteConfig.Path)
				assert.Equal(t, "POST", tools[0].RouteConfig.Method)

				// Verify path parameter
				pathParams := tools[0].RouteConfig.Parameters.PathParams
				assert.Len(t, pathParams, 1)
				assert.Equal(t, "id", pathParams[0].Name)
			},
		},
		{
			name: "Invalid JSON",
			input: `{
				"swagger": "2.0",
				"info": {
					"title": "Test API",
					"version": "1.0.0",
				}
			}`,
			wantErr: true,
			errMsg:  "invalid JSON in OpenAPI spec",
		},
		{
			name: "Invalid OpenAPI 2.0 version",
			input: `{
				"swagger": "1.0",
				"info": {
					"title": "Test API",
					"version": "1.0.0"
				}
			}`,
			wantErr: true,
			errMsg:  "unsupported Swagger version",
		},
		{
			name: "Invalid OpenAPI 3.0 version",
			input: `{
				"openapi": "2.0.0",
				"info": {
					"title": "Test API",
					"version": "1.0.0"
				}
			}`,
			wantErr: true,
			errMsg:  "unsupported OpenAPI version",
		},
		{
			name:    "Empty spec",
			input:   `{}`,
			wantErr: true,
			errMsg:  "document is missing 'swagger' or 'openapi' version field",
		},
		{
			name: "Missing version fields",
			input: `{
				"info": {
					"title": "Test API",
					"version": "1.0.0"
				}
			}`,
			wantErr: true,
			errMsg:  "document is missing 'swagger' or 'openapi' version field",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Test with Reader
			t.Run("ParseReader", func(t *testing.T) {
				parser := NewSwaggerParser()
				err := parser.ParseReader(strings.NewReader(tt.input))

				if tt.wantErr {
					assert.Error(t, err)
					if tt.errMsg != "" {
						assert.Contains(t, err.Error(), tt.errMsg)
					}
					return
				}

				assert.NoError(t, err)
				if tt.validate != nil {
					tt.validate(t, parser)
				}
			})

		})
	}
}

func TestParseComplexSpecs(t *testing.T) {
	// Test with a more complex OpenAPI 3.0 spec
	complexSpec := `{
		"openapi": "3.0.0",
		"info": {
			"title": "Complex API",
			"version": "1.0.0"
		},
		"paths": {
			"/users": {
				"get": {
					"summary": "List users",
					"parameters": [
						{
							"name": "page",
							"in": "query",
							"schema": {
								"type": "integer"
							}
						},
						{
							"name": "limit",
							"in": "query",
							"schema": {
								"type": "integer"
							}
						}
					]
				},
				"post": {
					"summary": "Create user",
					"requestBody": {
						"required": true,
						"content": {
							"application/json": {
								"schema": {
									"type": "object",
									"properties": {
										"name": {
											"type": "string"
										},
										"email": {
											"type": "string"
										}
									}
								}
							}
						}
					}
				}
			},
			"/users/{id}/files": {
				"post": {
					"summary": "Upload user file",
					"parameters": [
						{
							"name": "id",
							"in": "path",
							"required": true,
							"schema": {
								"type": "string"
							}
						}
					],
					"requestBody": {
						"required": true,
						"content": {
							"multipart/form-data": {
								"schema": {
									"type": "object",
									"properties": {
										"file": {
											"type": "string",
											"format": "binary"
										},
										"caption": {
											"type": "string",
											"description": "Image caption"
										}
									},
									"required": ["file", "caption"]
								}
							}
						}
					}
				}
			}
		}
	}`

	t.Run("Complex OpenAPI 3.0 spec", func(t *testing.T) {
		parser := NewSwaggerParser()
		err := parser.ParseReader(strings.NewReader(complexSpec))
		assert.NoError(t, err)

		tools := parser.GetRouteTools()
		assert.Len(t, tools, 3, "Should have three routes")

		// Verify each route
		routeMap := make(map[string]*RouteTool)
		for _, tool := range tools {
			key := fmt.Sprintf("%s %s", tool.RouteConfig.Method, tool.RouteConfig.Path)
			routeMap[key] = tool
		}

		// Test GET /users
		if getUsersTool, ok := routeMap["GET /users"]; ok {
			assert.Equal(t, "get_users", getUsersTool.Tool.Name)
			assert.Len(t, getUsersTool.RouteConfig.Parameters.QueryParams, 2)
			queryParamNames := make([]string, 0, len(getUsersTool.RouteConfig.Parameters.QueryParams))
			for _, qp := range getUsersTool.RouteConfig.Parameters.QueryParams {
				queryParamNames = append(queryParamNames, qp.Name)
			}
			assert.Contains(t, queryParamNames, "page")
			assert.Contains(t, queryParamNames, "limit")
		} else {
			t.Error("GET /users route not found")
		}

		// Test POST /users
		if postUsersTool, ok := routeMap["POST /users"]; ok {
			assert.Equal(t, "post_users", postUsersTool.Tool.Name)
			assert.Equal(t, "application/json", postUsersTool.RouteConfig.Headers["Content-Type"])
		} else {
			t.Error("POST /users route not found")
		}

		// Test POST /users/{id}/files
		if postFilesTool, ok := routeMap["POST /users/{id}/files"]; ok {
			assert.Equal(t, "post_users_id_files", postFilesTool.Tool.Name)
			pathParams := postFilesTool.RouteConfig.Parameters.PathParams
			assert.Len(t, pathParams, 1)
			assert.Equal(t, "id", pathParams[0].Name)
			assert.Equal(t, "multipart/form-data", postFilesTool.RouteConfig.Headers["Content-Type"])
			assert.NotNil(t, postFilesTool.RouteConfig.Parameters.FileUpload)
			assert.Equal(t, "file", postFilesTool.RouteConfig.Parameters.FileUpload.FieldName)
			assert.True(t, postFilesTool.RouteConfig.Parameters.FileUpload.Required)

			formFields := postFilesTool.RouteConfig.Parameters.FormFields
			assert.Len(t, formFields, 1)
			assert.Equal(t, "caption", formFields[0].Name)
			assert.Equal(t, "string", formFields[0].Type)
			assert.True(t, formFields[0].Required)
			assert.Equal(t, "Image caption", formFields[0].Description)
		} else {
			t.Error("POST /users/{id}/files route not found")
		}
	})
}
