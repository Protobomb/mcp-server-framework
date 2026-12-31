package transport

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestApplyCORSAllowHeadersPerTransport pins the one intentional difference
// between the transports' Access-Control-Allow-Headers values (review MINOR,
// PR #55): the http-streams binding advertises Mcp-Session-Id, SSE does not.
// Swapping the allowHeaders argument between the two wrappers must fail here.
func TestApplyCORSAllowHeadersPerTransport(t *testing.T) {
	t.Run("SSE", func(t *testing.T) {
		tr := NewSSETransportWithOptions(":8080", SSETransportOptions{
			AllowedOrigins: []string{"https://app.example"},
		})
		req := httptest.NewRequest("GET", "/sse", http.NoBody)
		req.Header.Set("Origin", "https://app.example")
		w := httptest.NewRecorder()
		tr.applyCORS(w, req)
		want := "Content-Type, Authorization"
		if got := w.Header().Get("Access-Control-Allow-Headers"); got != want {
			t.Errorf("SSE Access-Control-Allow-Headers = %q, want %q", got, want)
		}
	})

	t.Run("HTTPStreams", func(t *testing.T) {
		tr := NewHTTPStreamsTransportWithOptions(":8080", HTTPStreamsTransportOptions{
			AllowedOrigins: []string{"https://app.example"},
		})
		req := httptest.NewRequest("GET", "/mcp", http.NoBody)
		req.Header.Set("Origin", "https://app.example")
		w := httptest.NewRecorder()
		tr.applyCORS(w, req)
		want := "Content-Type, Authorization, Mcp-Session-Id"
		if got := w.Header().Get("Access-Control-Allow-Headers"); got != want {
			t.Errorf("http-streams Access-Control-Allow-Headers = %q, want %q", got, want)
		}
	})
}
