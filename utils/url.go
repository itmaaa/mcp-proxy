package utils

import "strings"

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
