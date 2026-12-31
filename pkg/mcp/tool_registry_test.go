package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// recvSentTimeout bounds how long recvSent waits for a sent message.
const recvSentTimeout = 2 * time.Second

// recvSent returns the next message the transport sent, as a decoded JSON
// object, waiting up to recvSentTimeout. Fails the test on timeout or bad JSON.
func recvSent(t *testing.T, tr *MockTransport) map[string]interface{} {
	t.Helper()
	deadline := time.After(recvSentTimeout)
	for {
		select {
		case msg := <-tr.sendChan:
			var out map[string]interface{}
			if err := json.Unmarshal(msg, &out); err != nil {
				t.Fatalf("sent message is not a JSON object: %v (%s)", err, msg)
			}
			return out
		case <-deadline:
			t.Fatal("timed out waiting for a sent message")
			return nil
		}
	}
}

func TestRegisterToolValidation(t *testing.T) {
	srv := NewServer(NewMockTransport())
	handler := func(ctx context.Context, arguments map[string]interface{}) (*ToolResult, error) {
		return NewTextToolResult("ok"), nil
	}

	if err := srv.RegisterTool(Tool{}, handler); err == nil {
		t.Error("want error for empty tool name")
	}
	if err := srv.RegisterTool(Tool{Name: "   "}, handler); err == nil {
		t.Error("want error for whitespace-only tool name")
	}
	if err := srv.RegisterTool(Tool{Name: "nohandler"}, nil); err == nil {
		t.Error("want error for nil handler")
	}
	if err := srv.RegisterTool(Tool{Name: "dup"}, handler); err != nil {
		t.Fatalf("first registration: %v", err)
	}
	if err := srv.RegisterTool(Tool{Name: "dup"}, handler); err == nil {
		t.Error("want error for duplicate tool name")
	}
	if !srv.HasTool("dup") {
		t.Error("HasTool(dup) = false after successful registration")
	}
	if srv.HasTool("nope") {
		t.Error("HasTool(nope) = true for unregistered name")
	}
}

func TestRegisterToolDefaultsInputSchema(t *testing.T) {
	srv := NewServer(NewMockTransport())
	handler := func(ctx context.Context, arguments map[string]interface{}) (*ToolResult, error) {
		return NewTextToolResult("ok"), nil
	}
	if err := srv.RegisterTool(Tool{Name: "noschema"}, handler); err != nil {
		t.Fatalf("register: %v", err)
	}

	result, err := srv.handleToolsList(context.Background(), nil)
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	tools := result.(ToolsListResult).Tools
	if len(tools) != 1 {
		t.Fatalf("want 1 tool, got %d", len(tools))
	}
	if tools[0].InputSchema == nil {
		t.Error("nil InputSchema was not defaulted to an object schema")
	}
}

func TestToolsListSortedByRegistry(t *testing.T) {
	srv := NewServer(NewMockTransport())
	handler := func(ctx context.Context, arguments map[string]interface{}) (*ToolResult, error) {
		return NewTextToolResult("ok"), nil
	}
	for _, name := range []string{"zeta", "alpha", "mid"} {
		if err := srv.RegisterTool(Tool{Name: name}, handler); err != nil {
			t.Fatalf("register %s: %v", name, err)
		}
	}

	result, err := srv.handleToolsList(context.Background(), nil)
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	tools := result.(ToolsListResult).Tools
	want := []string{"alpha", "mid", "zeta"}
	if len(tools) != len(want) {
		t.Fatalf("want %d tools, got %d", len(want), len(tools))
	}
	for i, name := range want {
		if tools[i].Name != name {
			t.Errorf("tools[%d].Name = %q, want %q (registry listing must be name-sorted)", i, tools[i].Name, name)
		}
	}
}

func TestToolsCallDispatch(t *testing.T) {
	srv := NewServer(NewMockTransport())

	var gotArgs map[string]interface{}
	var gotArgsNil bool
	captureHandler := func(ctx context.Context, arguments map[string]interface{}) (*ToolResult, error) {
		gotArgs = arguments
		if arguments == nil {
			gotArgsNil = true
		}
		return NewTextToolResult("captured"), nil
	}
	if err := srv.RegisterTool(Tool{Name: "capture"}, captureHandler); err != nil {
		t.Fatalf("register: %v", err)
	}

	// nil arguments must arrive as an empty (non-nil) map.
	params, _ := json.Marshal(ToolsCallParams{Name: "capture"})
	result, err := srv.handleToolsCall(context.Background(), params)
	if err != nil {
		t.Fatalf("tools/call: %v", err)
	}
	if gotArgsNil {
		t.Error("handler received nil arguments; want empty map")
	}
	if len(gotArgs) != 0 {
		t.Errorf("handler received non-empty arguments: %v", gotArgs)
	}
	callResult, ok := result.(ToolsCallResult)
	if !ok {
		t.Fatalf("want ToolsCallResult, got %T", result)
	}
	if len(callResult.Content) != 1 || callResult.Content[0].Text != "captured" {
		t.Errorf("unexpected content: %+v", callResult.Content)
	}

	// Unknown tool -> InvalidParams.
	params, _ = json.Marshal(ToolsCallParams{Name: "ghost"})
	if _, err := srv.handleToolsCall(context.Background(), params); err == nil {
		t.Error("want error for unknown tool")
	} else if rpcErr, ok := err.(*RPCError); !ok || rpcErr.Code != InvalidParams {
		t.Errorf("want InvalidParams for unknown tool, got %v", err)
	}

	// Missing name -> InvalidParams (and empty params must not panic).
	if _, err := srv.handleToolsCall(context.Background(), nil); err == nil {
		t.Error("want error for missing tool name")
	}
}

func TestToolsCallErrorMapping(t *testing.T) {
	srv := NewServer(NewMockTransport())

	cases := []struct {
		name    string
		handler ToolHandler
		wantErr *RPCError
		check   func(t *testing.T, result interface{})
	}{
		{
			name: "RPCError passes through",
			handler: func(ctx context.Context, arguments map[string]interface{}) (*ToolResult, error) {
				return nil, NewInvalidParamsError("bad argument")
			},
			wantErr: &RPCError{Code: InvalidParams, Message: "bad argument"},
		},
		{
			name: "generic error becomes InternalError",
			handler: func(ctx context.Context, arguments map[string]interface{}) (*ToolResult, error) {
				return nil, errors.New("boom")
			},
			wantErr: &RPCError{Code: InternalError},
		},
		{
			name: "nil result is InternalError",
			handler: func(ctx context.Context, arguments map[string]interface{}) (*ToolResult, error) {
				return nil, nil
			},
			wantErr: &RPCError{Code: InternalError},
		},
		{
			name: "isError result passes through",
			handler: func(ctx context.Context, arguments map[string]interface{}) (*ToolResult, error) {
				return &ToolResult{IsError: true, Content: []Content{{Type: "text", Text: "tool failed"}}}, nil
			},
			check: func(t *testing.T, result interface{}) {
				callResult, ok := result.(ToolsCallResult)
				if !ok {
					t.Fatalf("want ToolsCallResult, got %T", result)
				}
				if !callResult.IsError {
					t.Error("want isError true to pass through")
				}
				if len(callResult.Content) != 1 || callResult.Content[0].Text != "tool failed" {
					t.Errorf("unexpected content: %+v", callResult.Content)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := srv.RegisterTool(Tool{Name: "t-" + tc.name}, tc.handler); err != nil {
				t.Fatalf("register: %v", err)
			}
			params, _ := json.Marshal(ToolsCallParams{Name: "t-" + tc.name})
			result, err := srv.handleToolsCall(context.Background(), params)
			if tc.wantErr != nil {
				if err == nil {
					t.Fatal("want error, got nil")
				}
				rpcErr, ok := err.(*RPCError)
				if !ok {
					t.Fatalf("want *RPCError, got %T: %v", err, err)
				}
				if rpcErr.Code != tc.wantErr.Code {
					t.Errorf("want code %d, got %d (%s)", tc.wantErr.Code, rpcErr.Code, rpcErr.Message)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			tc.check(t, result)
		})
	}
}

func TestBuiltinEchoEndToEnd(t *testing.T) {
	tr := NewMockTransport()
	srv := NewServer(tr)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := srv.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}

	// tools/list must include the built-in echo tool.
	req, _ := json.Marshal(JSONRPCRequest{JSONRPC: JSONRPCVersion, ID: 1, Method: "tools/list"})
	tr.SendMessage(req)
	resp := recvSent(t, tr)
	respBody, _ := json.Marshal(resp["result"])
	var listRes ToolsListResult
	if err := json.Unmarshal(respBody, &listRes); err != nil {
		t.Fatalf("decode tools/list result: %v (%s)", err, respBody)
	}
	if len(listRes.Tools) != 1 || listRes.Tools[0].Name != "echo" {
		t.Fatalf("want built-in echo tool in list, got %+v", listRes.Tools)
	}

	// tools/call echo with a message.
	callParams, _ := json.Marshal(ToolsCallParams{Name: "echo", Arguments: map[string]interface{}{"message": "hello"}})
	req, _ = json.Marshal(JSONRPCRequest{JSONRPC: JSONRPCVersion, ID: 2, Method: "tools/call", Params: callParams})
	tr.SendMessage(req)
	resp = recvSent(t, tr)
	respBody, _ = json.Marshal(resp["result"])
	var callRes ToolsCallResult
	if err := json.Unmarshal(respBody, &callRes); err != nil {
		t.Fatalf("decode tools/call result: %v (%s)", err, respBody)
	}
	if len(callRes.Content) != 1 || callRes.Content[0].Text != "Echo: hello" {
		t.Errorf("want 'Echo: hello', got %+v", callRes.Content)
	}

	// tools/call echo without the required argument -> InvalidParams (-32602).
	callParams, _ = json.Marshal(ToolsCallParams{Name: "echo"})
	req, _ = json.Marshal(JSONRPCRequest{JSONRPC: JSONRPCVersion, ID: 3, Method: "tools/call", Params: callParams})
	tr.SendMessage(req)
	resp = recvSent(t, tr)
	errObj, ok := resp["error"].(map[string]interface{})
	if !ok {
		t.Fatalf("want JSON-RPC error for missing argument, got %v", resp)
	}
	if code, _ := errObj["code"].(float64); code != float64(InvalidParams) {
		t.Errorf("want code %d, got %v", InvalidParams, errObj["code"])
	}
}

func TestRegisterToolListChangedNotification(t *testing.T) {
	tr := NewMockTransport()
	srv := NewServer(tr)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	handler := func(ctx context.Context, arguments map[string]interface{}) (*ToolResult, error) {
		return NewTextToolResult("ok"), nil
	}

	// Registration BEFORE Start must not emit a notification (no client yet).
	if err := srv.RegisterTool(Tool{Name: "early"}, handler); err != nil {
		t.Fatalf("register early: %v", err)
	}
	select {
	case msg := <-tr.sendChan:
		t.Fatalf("unexpected pre-start notification: %s", msg)
	default:
	}

	if err := srv.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}

	// Registration AFTER Start emits notifications/tools/list_changed.
	if err := srv.RegisterTool(Tool{Name: "late"}, handler); err != nil {
		t.Fatalf("register late: %v", err)
	}
	notif := recvSent(t, tr)
	if method, _ := notif["method"].(string); method != "notifications/tools/list_changed" {
		t.Errorf("want notifications/tools/list_changed, got %v", notif)
	}
}

// TestUserEchoSurvivesStart asserts the built-in echo guard: an embedder's
// echo registered before Start wins; Start must not clobber it or log an
// error (review MINOR/NIT, PR #49).
func TestUserEchoSurvivesStart(t *testing.T) {
	tr := NewMockTransport()
	srv := NewServer(tr)

	if err := srv.RegisterTool(Tool{
		Name:        "echo",
		Description: "user-provided echo",
	}, func(ctx context.Context, arguments map[string]interface{}) (*ToolResult, error) {
		return NewTextToolResult("user-echo"), nil
	}); err != nil {
		t.Fatalf("register user echo: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}

	result, err := srv.handleToolsList(context.Background(), nil)
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	tools := result.(ToolsListResult).Tools
	if len(tools) != 1 || tools[0].Description != "user-provided echo" {
		t.Fatalf("built-in echo clobbered the user echo: %+v", tools)
	}

	params, _ := json.Marshal(ToolsCallParams{Name: "echo", Arguments: map[string]interface{}{"message": "x"}})
	callResult, err := srv.handleToolsCall(context.Background(), params)
	if err != nil {
		t.Fatalf("tools/call: %v", err)
	}
	if cr, ok := callResult.(ToolsCallResult); !ok || len(cr.Content) != 1 || cr.Content[0].Text != "user-echo" {
		t.Errorf("user echo handler was not dispatched: %+v", callResult)
	}
}

// TestToolsCallWrappedRPCErrorPassthrough asserts errors.As unwrapping: a
// handler error wrapping an *RPCError passes through with its original code
// (review MINOR, PR #49).
func TestToolsCallWrappedRPCErrorPassthrough(t *testing.T) {
	srv := NewServer(NewMockTransport())
	wrappedHandler := func(ctx context.Context, arguments map[string]interface{}) (*ToolResult, error) {
		return nil, fmt.Errorf("validating arguments: %w", NewInvalidParamsError("bad argument"))
	}
	if err := srv.RegisterTool(Tool{Name: "wrapped"}, wrappedHandler); err != nil {
		t.Fatalf("register: %v", err)
	}

	params, _ := json.Marshal(ToolsCallParams{Name: "wrapped"})
	_, err := srv.handleToolsCall(context.Background(), params)
	rpcErr, ok := err.(*RPCError)
	if !ok {
		t.Fatalf("want *RPCError, got %T: %v", err, err)
	}
	if rpcErr.Code != InvalidParams {
		t.Errorf("want InvalidParams (%d), got %d", InvalidParams, rpcErr.Code)
	}
}

// TestToolsCallNilContentDefaultsToEmptyArray asserts the wire contract:
// content is always an array, never null (review MINOR, PR #49), and
// structuredContent passes through when set.
func TestToolsCallNilContentDefaultsToEmptyArray(t *testing.T) {
	srv := NewServer(NewMockTransport())
	structuredHandler := func(ctx context.Context, arguments map[string]interface{}) (*ToolResult, error) {
		return &ToolResult{StructuredContent: map[string]interface{}{"answer": 42}}, nil
	}
	if err := srv.RegisterTool(Tool{Name: "structured"}, structuredHandler); err != nil {
		t.Fatalf("register: %v", err)
	}

	params, _ := json.Marshal(ToolsCallParams{Name: "structured"})
	result, err := srv.handleToolsCall(context.Background(), params)
	if err != nil {
		t.Fatalf("tools/call: %v", err)
	}

	wire, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var shape map[string]json.RawMessage
	if err := json.Unmarshal(wire, &shape); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	contentRaw, ok := shape["content"]
	if !ok {
		t.Fatal("content field missing from wire shape")
	}
	if string(contentRaw) != "[]" {
		t.Errorf("want content [], got %s", contentRaw)
	}
	if _, ok := shape["structuredContent"]; !ok {
		t.Error("structuredContent missing from wire shape")
	}
}

func TestToolRegistryConcurrentAccess(t *testing.T) {
	srv := NewServer(NewMockTransport())
	handler := func(ctx context.Context, arguments map[string]interface{}) (*ToolResult, error) {
		return NewTextToolResult("ok"), nil
	}

	const writers = 8
	const perWriter = 25
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				name := fmt.Sprintf("tool-%d-%d", w, i)
				if err := srv.RegisterTool(Tool{Name: name}, handler); err != nil {
					t.Errorf("register %s: %v", name, err)
					return
				}
			}
		}(w)
	}
	// Concurrent readers must see a consistent snapshot without racing.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 50; i++ {
			if _, err := srv.handleToolsList(context.Background(), nil); err != nil {
				t.Errorf("tools/list: %v", err)
				return
			}
		}
	}()
	wg.Wait()
	<-done

	if !srv.HasTool(fmt.Sprintf("tool-%d-%d", writers-1, perWriter-1)) {
		t.Error("last registration missing")
	}
}
