package utils

import "strings"

// JoinURLPath 拼接基础 URL 与路径，避免重复或缺失斜杠。
//
// JoinURLPath joins a base URL with a path while normalising the slash between
// them: it tolerates a trailing slash on `base`, a leading slash on `path`,
// neither, or both. Empty inputs are returned as-is.
//
// Examples:
//
//	JoinURLPath("http://api.com",  "/users") -> "http://api.com/users"
//	JoinURLPath("http://api.com/", "users")  -> "http://api.com/users"
//	JoinURLPath("http://api.com/", "/users") -> "http://api.com/users"
//	JoinURLPath("http://api.com",  "users")  -> "http://api.com/users"
func JoinURLPath(base, path string) string {
	if base == "" {
		return path
	}
	if path == "" {
		return base
	}
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(path, "/")
}
