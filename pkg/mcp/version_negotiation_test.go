package mcp

import (
	"context"
	"encoding/json"
	"testing"
)

// TestInitializeEchoesSupportedVersion asserts the server echoes the client's
// requested protocol version when it supports it (issue #24). Pre-fix every
// client got a hardcoded "2024-11-05" regardless of what it asked for.
func TestInitializeEchoesSupportedVersion(t *testing.T) {
	s := NewServer(nil)
	s.registerDefaultHandlers()

	result, err := s.handleInitialize(context.Background(), json.RawMessage(
		`{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"c","version":"0"}}`))
	if err != nil {
		t.Fatalf("handleInitialize: %v", err)
	}
	initResult, ok := result.(InitializeResult)
	if !ok {
		t.Fatalf("unexpected result type %T", result)
	}
	if initResult.ProtocolVersion != ProtocolVersion20250326 {
		t.Errorf("want echoed %s, got %s", ProtocolVersion20250326, initResult.ProtocolVersion)
	}
	if initResult.ResultType != "complete" {
		t.Errorf("want resultType complete, got %q", initResult.ResultType)
	}
}

// TestInitializeFallsBackToPreferred covers unsupported and empty client
// versions: the server answers with its preferred version.
func TestInitializeFallsBackToPreferred(t *testing.T) {
	s := NewServer(nil)
	s.registerDefaultHandlers()

	for _, requested := range []string{"1999-01-01", ""} {
		params := `{"protocolVersion":"` + requested + `","capabilities":{},"clientInfo":{"name":"c","version":"0"}}`
		result, err := s.handleInitialize(context.Background(), json.RawMessage(params))
		if err != nil {
			t.Fatalf("handleInitialize(%q): %v", requested, err)
		}
		initResult := result.(InitializeResult)
		if initResult.ProtocolVersion != ProtocolVersion20241105 {
			t.Errorf("requested %q: want preferred %s, got %s",
				requested, ProtocolVersion20241105, initResult.ProtocolVersion)
		}
	}
}

// TestInitializeNegotiatesWithCustomVersions covers SetProtocolVersions:
// the preferred version becomes the fallback and supported versions echo.
func TestInitializeNegotiatesWithCustomVersions(t *testing.T) {
	s := NewServer(nil)
	if err := s.SetProtocolVersions([]string{ProtocolVersion20241105, ProtocolVersion20251125}, ""); err != nil {
		t.Fatalf("SetProtocolVersions: %v", err)
	}

	result, err := s.handleInitialize(context.Background(), json.RawMessage(
		`{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"c","version":"0"}}`))
	if err != nil {
		t.Fatalf("handleInitialize: %v", err)
	}
	if got := result.(InitializeResult).ProtocolVersion; got != ProtocolVersion20251125 {
		t.Errorf("want %s, got %s", ProtocolVersion20251125, got)
	}

	// 2025-03-26 is no longer supported -> preferred (2025-11-25).
	result, err = s.handleInitialize(context.Background(), json.RawMessage(
		`{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"c","version":"0"}}`))
	if err != nil {
		t.Fatalf("handleInitialize: %v", err)
	}
	if got := result.(InitializeResult).ProtocolVersion; got != ProtocolVersion20251125 {
		t.Errorf("want preferred %s, got %s", ProtocolVersion20251125, got)
	}
}

// TestSetProtocolVersionsValidation covers the guard rails.
func TestSetProtocolVersionsValidation(t *testing.T) {
	s := NewServer(nil)
	if err := s.SetProtocolVersions(nil, ""); err == nil {
		t.Error("want error for empty supported list")
	}
	if err := s.SetProtocolVersions([]string{ProtocolVersion20241105}, ProtocolVersion20250326); err == nil {
		t.Error("want error when preferred is not supported")
	}
	if err := s.SetProtocolVersions([]string{ProtocolVersion20241105}, ProtocolVersion20241105); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}

// TestServerDiscover asserts the 2026-07-28-required server/discover RPC is
// registered and advertises protocol versions, capabilities and identity.
func TestServerDiscover(t *testing.T) {
	s := NewServer(nil)
	s.registerDefaultHandlers()

	handler := s.GetHandler("server/discover")
	if handler == nil {
		t.Fatal("server/discover is not registered")
	}

	result, err := handler(context.Background(), nil)
	if err != nil {
		t.Fatalf("server/discover: %v", err)
	}
	discover, ok := result.(DiscoverResult)
	if !ok {
		t.Fatalf("unexpected result type %T", result)
	}

	found := false
	for _, v := range discover.ProtocolVersions {
		if v == ProtocolVersion20241105 {
			found = true
		}
	}
	if !found {
		t.Errorf("protocolVersions missing %s: %v", ProtocolVersion20241105, discover.ProtocolVersions)
	}
	if discover.Capabilities == nil || discover.Capabilities.Tools == nil || !discover.Capabilities.Tools.ListChanged {
		t.Errorf("unexpected capabilities: %+v", discover.Capabilities)
	}
	if discover.ServerInfo == nil || discover.ServerInfo.Name == "" {
		t.Errorf("unexpected serverInfo: %+v", discover.ServerInfo)
	}
	if discover.ResultType != "complete" {
		t.Errorf("want resultType complete, got %q", discover.ResultType)
	}
}
