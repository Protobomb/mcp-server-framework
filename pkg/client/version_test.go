package client

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/protobomb/mcp-server-framework/pkg/mcp"
)

// captureTransport records the request it is given and feeds one canned
// initialize response, then blocks (no busy-spinning during the test).
type captureTransport struct {
	sent      *mcp.JSONRPCRequest
	respID    interface{}
	delivered bool
}

func (t *captureTransport) Send(request *mcp.JSONRPCRequest) error {
	t.sent = request
	return nil
}

func (t *captureTransport) Receive() (*mcp.JSONRPCResponse, error) {
	if t.delivered {
		select {} // park; the test's ctx cancel ends the processResponses goroutine's usefulness
	}
	t.delivered = true
	return &mcp.JSONRPCResponse{
		JSONRPC: "2.0",
		ID:      t.respID,
		Result:  map[string]interface{}{"protocolVersion": "2025-03-26"},
	}, nil
}

func (t *captureTransport) Close() error { return nil }

// TestClientSendsConfiguredProtocolVersion asserts the client sends its
// configured ProtocolVersion instead of a hardcoded string (issue #24).
func TestClientSendsConfiguredProtocolVersion(t *testing.T) {
	tr := &captureTransport{respID: 0} // int key matches the pending map on this code path
	c := NewClient(tr)
	c.ProtocolVersion = mcp.ProtocolVersion20250326

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer c.Close()

	result, err := c.Initialize(ctx, mcp.ServerInfo{Name: "version-test", Version: "0"})
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}

	if tr.sent == nil {
		t.Fatal("no request was sent")
	}
	var params mcp.InitializeParams
	if err := json.Unmarshal(tr.sent.Params, &params); err != nil {
		t.Fatalf("unmarshal params: %v", err)
	}
	if params.ProtocolVersion != mcp.ProtocolVersion20250326 {
		t.Errorf("want requested %s, got %s", mcp.ProtocolVersion20250326, params.ProtocolVersion)
	}
	if result.ProtocolVersion != "2025-03-26" {
		t.Errorf("want echoed 2025-03-26, got %s", result.ProtocolVersion)
	}
}

// TestClientDefaultProtocolVersion asserts the default requested version is
// 2024-11-05 (unchanged wire behavior for existing users).
func TestClientDefaultProtocolVersion(t *testing.T) {
	tr := &captureTransport{respID: 0}
	c := NewClient(tr)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer c.Close()

	if _, err := c.Initialize(ctx, mcp.ServerInfo{Name: "version-test", Version: "0"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	var params mcp.InitializeParams
	if err := json.Unmarshal(tr.sent.Params, &params); err != nil {
		t.Fatalf("unmarshal params: %v", err)
	}
	if params.ProtocolVersion != mcp.ProtocolVersion20241105 {
		t.Errorf("want default %s, got %s", mcp.ProtocolVersion20241105, params.ProtocolVersion)
	}
}
