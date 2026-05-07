package requester

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
)

// createRequestBody picks the right body shape for the route. GET returns no
// body. POST/PUT/PATCH may produce multipart/form-data (when the route
// declares a file upload) or application/json (when the params include a
// "body" key). Other methods JSON-encode the params as a fallback.
func (b *HTTPRequestBuilder) createRequestBody(routeConfig *RouteConfig, params map[string]interface{}) (io.Reader, string, error) {
	switch routeConfig.Method {
	case "GET":
		return nil, "", nil

	case "POST", "PUT", "PATCH":
		// Handle multipart/form-data
		if routeConfig.MethodConfig.FileUpload != nil {
			return b.createMultipartBody(routeConfig, params)
		}

		// Handle regular JSON body
		if body, ok := params["body"]; ok {
			jsonData, err := json.Marshal(body)
			if err != nil {
				return nil, "", fmt.Errorf("failed to marshal request body: %w", err)
			}
			return bytes.NewBuffer(jsonData), "application/json", nil
		}
		return nil, "", nil

	default:
		// For other methods, just send the params as JSON if not nil
		if params != nil {
			jsonData, err := json.Marshal(params)
			if err != nil {
				return nil, "", fmt.Errorf("failed to marshal request body: %w", err)
			}
			return bytes.NewBuffer(jsonData), "application/json", nil
		}
		return nil, "", nil
	}
}

// createMultipartBody assembles a multipart/form-data body containing the
// declared file upload field plus any plain form fields. The returned content
// type already includes the multipart boundary, so the caller can use it
// directly as the Content-Type header value.
func (b *HTTPRequestBuilder) createMultipartBody(routeConfig *RouteConfig, params map[string]interface{}) (io.Reader, string, error) {
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	// Add file if present
	if file, ok := params[routeConfig.MethodConfig.FileUpload.FieldName].(multipart.File); ok {
		part, err := writer.CreateFormFile(routeConfig.MethodConfig.FileUpload.FieldName, "file")
		if err != nil {
			return nil, "", fmt.Errorf("failed to create form file: %w", err)
		}
		if _, err := io.Copy(part, file); err != nil {
			return nil, "", fmt.Errorf("failed to copy file: %w", err)
		}
	}

	// Add other form fields
	for _, field := range routeConfig.MethodConfig.FormFields {
		if value, exists := params[field]; exists {
			if err := writer.WriteField(field, fmt.Sprintf("%v", value)); err != nil {
				return nil, "", fmt.Errorf("failed to write form field: %w", err)
			}
		}
	}

	if err := writer.Close(); err != nil {
		return nil, "", fmt.Errorf("failed to close multipart writer: %w", err)
	}

	return body, writer.FormDataContentType(), nil
}
