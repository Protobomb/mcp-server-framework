package client

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/protobomb/mcp-server-framework/pkg/mcp"
	"github.com/protobomb/mcp-server-framework/pkg/transport"
)

// TestClientServerEndToEnd_Stdio runs the real client against the real server
// over an in-memory stdio pipe pair (no mocks) and asserts that initialize,
// tools/list and tools/call all complete.
//
// Regression test for issue #19: the pending map was keyed by int request IDs
// while JSON decoding produced float64 response IDs, so every Call() over a
// real transport hung until its context deadline.
func TestClientServerEndToEnd_Stdio(t *testing.T) {
	// Two unidirectional pipes: client->server and server->client.
	clientToServerR, clientToServerW, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	serverToClientR, serverToClientW, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	t.Cleanup(func() {
		clientToServerR.Close()
		clientToServerW.Close()
		serverToClientR.Close()
		serverToClientW.Close()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Real server over the server-side of the pipes.
	srvTransport := transport.NewSTDIOTransportWithIO(clientToServerR, serverToClientW)
	srv := mcp.NewServer(srvTransport)
	if srvErr := srv.Start(ctx); srvErr != nil {
		t.Fatalf("server start: %v", srvErr)
	}
	defer srv.Close()

	// Real client over the client-side of the pipes.
	cli := NewClient(NewSTDIOTransport(serverToClientR, clientToServerW))
	if cliErr := cli.Start(ctx); cliErr != nil {
		t.Fatalf("client start: %v", cliErr)
	}
	defer cli.Close()

	initCtx, initCancel := context.WithTimeout(ctx, 10*time.Second)
	defer initCancel()
	result, err := cli.Initialize(initCtx, mcp.ServerInfo{Name: "e2e-test", Version: "0.0.1"})
	if err != nil {
		t.Fatalf("initialize failed: %v", err)
	}
	if result.ProtocolVersion == "" {
		t.Errorf("initialize result has empty protocolVersion: %+v", result)
	}

	tools, err := cli.ListTools(ctx)
	if err != nil {
		t.Fatalf("ListTools failed: %v", err)
	}
	foundEcho := false
	for _, tool := range tools {
		if tool.Name == "echo" {
			foundEcho = true
		}
	}
	if !foundEcho {
		t.Errorf("expected echo tool in tools/list, got: %+v", tools)
	}

	content, err := cli.CallTool(ctx, "echo", map[string]interface{}{"message": "hello"})
	if err != nil {
		t.Fatalf("CallTool failed: %v", err)
	}
	if len(content) == 0 || content[0].Text != "Echo: hello" {
		t.Errorf("unexpected tool result: %+v", content)
	}
}

// TestNormalizeResponseID covers the ID canonicalization used to match
// responses to pending requests (issue #19).
func TestNormalizeResponseID(t *testing.T) {
	cases := []struct {
		name string
		in   interface{}
		want interface{}
	}{
		{"integral float from JSON", float64(1), int(1)},
		{"zero", float64(0), int(0)},
		{"negative integral", float64(-3), int(-3)},
		{"non-integral stays float", float64(1.5), float64(1.5)},
		{"string stays string", "abc", "abc"},
		{"nil stays nil", nil, nil},
		{"int stays int", int(7), int(7)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := normalizeResponseID(tc.in)
			if got != tc.want {
				t.Errorf("normalizeResponseID(%v) = %#v, want %#v", tc.in, got, tc.want)
			}
		})
	}
}
