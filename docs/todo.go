package docs

// 用户提到 /v1/item/get_item_info 这个工具传的是 formData，但前端没有正确展示
// 必填参数校验失败应该直接返回，不会请求上游
// openapi url权限校验
