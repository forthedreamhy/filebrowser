//go:build !dev

package fbhttp

// global headers to append to every response
var globalHeaders = map[string]string{
	"Cache-Control":          "no-cache, no-store, must-revalidate",
	"Referrer-Policy":        "no-referrer",
	"X-Content-Type-Options": "nosniff",
	"X-Frame-Options":        "SAMEORIGIN",
}

// Revalidate replaced files in the browser without allowing shared caches
// to store responses that depend on the user's identity and scope.
const fileCacheControl = "private, no-cache"
