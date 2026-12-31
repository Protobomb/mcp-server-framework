package transport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestSSETransportErrorResponseEchoesRequestID asserts that error responses
// pushed over the SSE stream carry the request's ID instead of a hardcoded
// nil (issue #27). JSON-RPC 2.0 requires responses to echo the request ID so
// clients can correlate them.
func TestSSETransportErrorResponseEchoesRequestID(t *testing.T) {
	tr := NewSSETransport(":8080")

	sessionID := generateSessionID()
	client := &SSEClient{
		id:       sessionID,
		messages: make(chan []byte, 10),
		done:     make(chan struct{}),
	}
	tr.mu.Lock()
	tr.clients[sessionID] = client
	tr.mu.Unlock()

	tr.SetMessageHandler(func(message []byte) ([]byte, error) {
		return nil, http.ErrAbortHandler // any error triggers the error path
	})

	req := httptest.NewRequest("POST", messageURLPattern+sessionID,
		strings.NewReader(`{"jsonrpc":"2.0","id":42,"method":"tools/list"}`))
	w := httptest.NewRecorder()
	tr.handleMessage(w, req)

	if w.Code != http.StatusAccepted {
		t.Fatalf("Expected status 202, got %d", w.Code)
	}

	select {
	case data := <-client.messages:
		var resp map[string]interface{}
		if err := json.Unmarshal(data, &resp); err != nil {
			t.Fatalf("Failed to unmarshal error response: %v", err)
		}
		if resp["error"] == nil {
			t.Fatalf("Expected error response, got: %s", data)
		}
		// JSON decodes numeric IDs as float64; compare numerically.
		id, ok := resp["id"].(float64)
		if !ok || id != 42 {
			t.Errorf("Expected error response to echo id 42, got %#v", resp["id"])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Timed out waiting for error response on SSE stream")
	}
}

// TestSSETransportErrorResponseWithoutID covers a message with no ID member:
// the error response must still be delivered, with a null ID.
func TestSSETransportErrorResponseWithoutID(t *testing.T) {
	tr := NewSSETransport(":8080")

	sessionID := generateSessionID()
	client := &SSEClient{
		id:       sessionID,
		messages: make(chan []byte, 10),
		done:     make(chan struct{}),
	}
	tr.mu.Lock()
	tr.clients[sessionID] = client
	tr.mu.Unlock()

	tr.SetMessageHandler(func(message []byte) ([]byte, error) {
		return nil, http.ErrAbortHandler
	})

	req := httptest.NewRequest("POST", messageURLPattern+sessionID,
		strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	w := httptest.NewRecorder()
	tr.handleMessage(w, req)

	select {
	case data := <-client.messages:
		var resp map[string]interface{}
		if err := json.Unmarshal(data, &resp); err != nil {
			t.Fatalf("Failed to unmarshal error response: %v", err)
		}
		if resp["error"] == nil {
			t.Fatalf("Expected error response, got: %s", data)
		}
		if _, exists := resp["id"]; !exists {
			t.Errorf("Expected an id member (null) in error response: %s", data)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Timed out waiting for error response on SSE stream")
	}
}
