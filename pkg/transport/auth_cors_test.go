package transport

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestHTTPStreamsRequireAuth asserts bearer-token enforcement on /mcp when a
// validator is configured (issue #23).
func TestHTTPStreamsRequireAuth(t *testing.T) {
	tr := NewHTTPStreamsTransportWithOptions(":8080", HTTPStreamsTransportOptions{
		ValidateBearerToken: func(token string) bool { return token == "good-token" },
	})

	cases := []struct {
		name       string
		authHeader string
		wantStatus int
	}{
		{"no Authorization header", "", http.StatusUnauthorized},
		{"wrong scheme", "Basic dXNlcjpwYXNz", http.StatusUnauthorized},
		{"wrong token", "Bearer bad-token", http.StatusUnauthorized},
		{"correct token", "Bearer good-token", http.StatusBadRequest}, // proceeds to parse (invalid JSON body)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/mcp", strings.NewReader("not json"))
			if tc.authHeader != "" {
				req.Header.Set("Authorization", tc.authHeader)
			}
			w := httptest.NewRecorder()
			tr.handleMCP(w, req)
			if w.Code != tc.wantStatus {
				t.Errorf("want status %d, got %d (body %q)", tc.wantStatus, w.Code, w.Body.String())
			}
			if tc.wantStatus == http.StatusUnauthorized && w.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Error("want WWW-Authenticate: Bearer on 401")
			}
		})
	}
}

// TestHTTPStreamsNoAuthByDefault asserts the default (no validator) keeps
// requests flowing — auth is opt-in (issue #23 bounded scope).
func TestHTTPStreamsNoAuthByDefault(t *testing.T) {
	tr := NewHTTPStreamsTransport(":8080")
	req := httptest.NewRequest("POST", "/mcp", strings.NewReader("not json"))
	w := httptest.NewRecorder()
	tr.handleMCP(w, req)
	if w.Code == http.StatusUnauthorized {
		t.Error("default transport must not require auth")
	}
}

// TestHTTPStreamsCORSAllowList asserts wildcard CORS is gone: only
// allow-listed origins get Access-Control-Allow-Origin (issue #23).
func TestHTTPStreamsCORSAllowList(t *testing.T) {
	tr := NewHTTPStreamsTransportWithOptions(":8080", HTTPStreamsTransportOptions{
		AllowedOrigins: []string{"https://app.example"},
	})

	cases := []struct {
		name     string
		origin   string
		wantACAO string
	}{
		{"allowed origin", "https://app.example", "https://app.example"},
		{"non-allowed origin", "https://evil.example", ""},
		{"no origin header", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/mcp", http.NoBody)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			w := httptest.NewRecorder()
			tr.applyCORS(w, req)
			if got := w.Header().Get("Access-Control-Allow-Origin"); got != tc.wantACAO {
				t.Errorf("want ACAO %q, got %q", tc.wantACAO, got)
			}
			// Vary: Origin must be present whenever the request carries an
			// Origin header, allowed or not (review finding on PR #47).
			if tc.origin != "" && w.Header().Get("Vary") == "" {
				t.Error("want Vary: Origin whenever Origin header is present")
			}
		})
	}

	// Preflight for an allowed origin succeeds with CORS headers.
	req := httptest.NewRequest("OPTIONS", "/mcp", http.NoBody)
	req.Header.Set("Origin", "https://app.example")
	w := httptest.NewRecorder()
	tr.handleMCP(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("want 200 for preflight, got %d", w.Code)
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "https://app.example" {
		t.Errorf("want echoed ACAO on preflight, got %q", w.Header().Get("Access-Control-Allow-Origin"))
	}
}

// TestSSEMessageRequireAuth asserts bearer-token enforcement on /message and
// /sse when a validator is configured (issue #23).
func TestSSEMessageRequireAuth(t *testing.T) {
	tr := NewSSETransportWithOptions(":8080", SSETransportOptions{
		ValidateBearerToken: func(token string) bool { return token == "good-token" },
	})

	// /message without token -> 401
	req := httptest.NewRequest("POST", "/message", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	w := httptest.NewRecorder()
	tr.handleMessage(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("/message: want 401, got %d", w.Code)
	}

	// /message with correct token -> proceeds (invalid session -> 400)
	req = httptest.NewRequest("POST", "/message?sessionId=nope",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Authorization", "Bearer good-token")
	w = httptest.NewRecorder()
	tr.handleMessage(w, req)
	if w.Code == http.StatusUnauthorized {
		t.Error("/message: correct token must not 401")
	}

	// /sse without token -> 401 (before any streaming headers)
	req = httptest.NewRequest("GET", "/sse", http.NoBody)
	w = httptest.NewRecorder()
	tr.handleSSE(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("/sse: want 401, got %d", w.Code)
	}
	if strings.Contains(w.Header().Get("Content-Type"), "text/event-stream") {
		t.Error("/sse: unauthenticated request must not start an event stream")
	}
}

// TestSSENoAuthByDefault asserts the default SSE transport requires no auth.
func TestSSENoAuthByDefault(t *testing.T) {
	tr := NewSSETransport(":8080")
	req := httptest.NewRequest("POST", "/message?sessionId=nope",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	w := httptest.NewRecorder()
	tr.handleMessage(w, req)
	if w.Code == http.StatusUnauthorized {
		t.Error("default transport must not require auth")
	}
}
