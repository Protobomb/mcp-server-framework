package transport

import (
	"net/http"
	"strings"
	"sync"
)

// Shared CORS/auth enforcement for the two HTTP transports (issue #54).
//
// Both SSETransport and HTTPStreamsTransport need identical origin
// allow-listing and bearer-token validation. The implementations used to be
// duplicated method-for-method in sse.go and http_streams.go (golangci-lint
// dupl), which let the two security-critical bindings drift apart. Each
// transport keeps a thin method wrapper for its own call sites and tests;
// the logic lives here exactly once.

// applyCORSHeaders grants cross-origin access only to allow-listed origins
// (issue #23). The historical wildcard is gone: an empty allow-list means no
// cross-origin access at all. allowHeaders is transport-specific (the
// http-streams binding also advertises Mcp-Session-Id). The origin lookup
// runs under mu, matching the original locking: nothing rebuilds
// allowedOrigins today, but the lookup stays lock-safe if that ever changes.
func applyCORSHeaders(
	w http.ResponseWriter,
	r *http.Request,
	mu *sync.RWMutex,
	allowedOrigins map[string]struct{},
	allowHeaders string,
) {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return
	}
	// The response depends on Origin whether or not it is allowed, so caches
	// must key on it in both cases.
	w.Header().Set("Vary", "Origin")
	mu.RLock()
	_, allowed := allowedOrigins[origin]
	mu.RUnlock()
	if !allowed {
		return
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Access-Control-Allow-Headers", allowHeaders)
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
}

// requireBearerAuth enforces bearer-token authentication when a validator is
// configured (issue #23). Returns true when the request may proceed; on
// failure it writes the 401 response itself. Callers snapshot their
// validateBearerToken field under their own RLock before calling (matching
// the original per-transport locking).
func requireBearerAuth(w http.ResponseWriter, r *http.Request, validate func(token string) bool) bool {
	if validate == nil {
		return true
	}
	const prefix = "Bearer "
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, prefix) || !validate(strings.TrimSpace(auth[len(prefix):])) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}
