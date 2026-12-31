package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/protobomb/mcp-server-framework/pkg/mcp"
)

// TestPingIsRegisteredAsRequest asserts that ping is a JSON-RPC request
// handler returning an empty result. JSON-RPC ping carries an id, so the old
// notification registration made every spec-compliant ping fail with
// MethodNotFound (issue #30).
func TestPingIsRegisteredAsRequest(t *testing.T) {
	server := mcp.NewServer(nil)
	registerExampleHandlers(server)

	handler := server.GetHandler("ping")
	if handler == nil {
		t.Fatal("ping is not registered as a request handler")
	}

	result, err := handler(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("ping handler returned error: %v", err)
	}
	if result == nil {
		t.Error("ping handler returned nil result; want empty result object")
	}

	if server.GetNotificationHandler("ping") != nil {
		t.Error("ping should not also be registered as a notification handler")
	}
}
