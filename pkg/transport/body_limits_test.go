package transport

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// validJSONPrefix is the head of a well-formed JSON-RPC request body used by
// the size-boundary fixtures below; "pad" absorbs the exact byte count.
const validJSONPrefix = `{"jsonrpc":"2.0","id":1,"method":"ping","pad":"`

// oversizedBody returns a syntactically VALID JSON body one byte over the cap
// (issue #28). Note: garbage over the cap fails JSON syntax first and yields
// 400 — only well-formed-but-oversized payloads reach the 413 path.
func oversizedBody() *strings.Reader {
	prefix := validJSONPrefix
	suffix := `"}`
	pad := MaxRequestBodySize + 1 - len(prefix) - len(suffix)
	return strings.NewReader(prefix + strings.Repeat("p", pad) + suffix)
}

// TestHTTPStreamsBodyTooLarge asserts POST /mcp rejects bodies over the cap
// with 413 instead of buffering them without limit.
func TestHTTPStreamsBodyTooLarge(t *testing.T) {
	tr := NewHTTPStreamsTransport(":8080")
	req := httptest.NewRequest("POST", "/mcp", oversizedBody())
	w := httptest.NewRecorder()
	tr.handleMessage(w, req)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("want 413, got %d (body %q)", w.Code, w.Body.String())
	}
}

// TestHTTPStreamsBodyAtLimitProceeds asserts the cap boundary: a body of
// exactly MaxRequestBodySize valid bytes is accepted (not a 413).
func TestHTTPStreamsBodyAtLimitProceeds(t *testing.T) {
	prefix := validJSONPrefix
	suffix := `"}`
	pad := MaxRequestBodySize - len(prefix) - len(suffix)
	body := prefix + strings.Repeat("p", pad) + suffix
	if len(body) != MaxRequestBodySize {
		t.Fatalf("test fixture size %d != cap %d", len(body), MaxRequestBodySize)
	}

	tr := NewHTTPStreamsTransport(":8080")
	req := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
	w := httptest.NewRecorder()
	tr.handleMessage(w, req)
	if w.Code == http.StatusRequestEntityTooLarge {
		t.Errorf("body at the cap must not 413 (got %d)", w.Code)
	}
}

// TestHTTPStreamsSmallBodyStillParses asserts the normal flow is untouched:
// a small valid body is parsed and proceeds (non-413 outcome).
func TestHTTPStreamsSmallBodyStillParses(t *testing.T) {
	tr := NewHTTPStreamsTransport(":8080")
	req := httptest.NewRequest("POST", "/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	w := httptest.NewRecorder()
	tr.handleMessage(w, req)
	if w.Code == http.StatusRequestEntityTooLarge {
		t.Errorf("small body must not 413")
	}
	if w.Code == http.StatusBadRequest && strings.Contains(w.Body.String(), "too large") {
		t.Errorf("small body misreported as too large: %q", w.Body.String())
	}
}

// TestSSEMessageBodyTooLarge asserts POST /message rejects oversized bodies
// with 413 (issue #28).
func TestSSEMessageBodyTooLarge(t *testing.T) {
	tr := NewSSETransport(":8080")
	tr.mu.Lock()
	tr.clients["test-session"] = &SSEClient{
		id:       "test-session",
		messages: make(chan []byte, 1),
		done:     make(chan struct{}),
	}
	tr.mu.Unlock()

	req := httptest.NewRequest("POST", "/message?sessionId=test-session", oversizedBody())
	w := httptest.NewRecorder()
	tr.handleMessage(w, req)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("want 413, got %d (body %q)", w.Code, w.Body.String())
	}
}

// TestHTTPStreamsGarbageOverCapIs400 asserts the documented behavior: a
// body that is invalid JSON fails syntax before the cap matters → 400, not
// 413 (the cap protects memory; syntax errors are the caller's problem).
func TestHTTPStreamsGarbageOverCapIs400(t *testing.T) {
	body := strings.Repeat("x", MaxRequestBodySize+1)
	tr := NewHTTPStreamsTransport(":8080")
	req := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
	w := httptest.NewRecorder()
	tr.handleMessage(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("want 400 for garbage over cap, got %d", w.Code)
	}
}

// TestSSEMessageBodyAtLimitProceeds asserts the cap boundary on the SSE
// transport: exactly MaxRequestBodySize valid bytes is accepted (not 413).
func TestSSEMessageBodyAtLimitProceeds(t *testing.T) {
	prefix := validJSONPrefix
	suffix := `"}`
	pad := MaxRequestBodySize - len(prefix) - len(suffix)
	body := prefix + strings.Repeat("p", pad) + suffix
	if len(body) != MaxRequestBodySize {
		t.Fatalf("test fixture size %d != cap %d", len(body), MaxRequestBodySize)
	}

	tr := NewSSETransport(":8080")
	tr.mu.Lock()
	tr.clients["test-session"] = &SSEClient{
		id:       "test-session",
		messages: make(chan []byte, 1),
		done:     make(chan struct{}),
	}
	tr.mu.Unlock()

	req := httptest.NewRequest("POST", "/message?sessionId=test-session", strings.NewReader(body))
	w := httptest.NewRecorder()
	tr.handleMessage(w, req)
	if w.Code == http.StatusRequestEntityTooLarge {
		t.Errorf("body at the cap must not 413 (got %d)", w.Code)
	}
}

// TestSSEMessageBodyWithinLimitProceeds asserts a normal-size body on a valid
// session is accepted (202) and not 413.
func TestSSEMessageBodyWithinLimitProceeds(t *testing.T) {
	tr := NewSSETransport(":8080")
	tr.mu.Lock()
	tr.clients["test-session"] = &SSEClient{
		id:       "test-session",
		messages: make(chan []byte, 1),
		done:     make(chan struct{}),
	}
	tr.mu.Unlock()

	req := httptest.NewRequest("POST", "/message?sessionId=test-session",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	w := httptest.NewRecorder()
	tr.handleMessage(w, req)
	if w.Code == http.StatusRequestEntityTooLarge {
		t.Errorf("normal body must not 413 (got %d)", w.Code)
	}
	if w.Code != http.StatusAccepted {
		t.Errorf("want 202 Accepted for valid message, got %d", w.Code)
	}
}
