// Package mcp provides types and interfaces for the Model Context Protocol (MCP).
package mcp

import (
	"context"
	"encoding/json"
	"sync"
)

// JSONRPCVersion represents the JSON-RPC version
const JSONRPCVersion = "2.0"

// JSONRPCRequest represents a JSON-RPC 2.0 request
type JSONRPCRequest struct {
	JSONRPC string                 `json:"jsonrpc"`
	ID      interface{}            `json:"id,omitempty"`
	Method  string                 `json:"method"`
	Params  json.RawMessage        `json:"params,omitempty"`
	Meta    map[string]interface{} `json:"_meta,omitempty"`
}

// JSONRPCResponse represents a JSON-RPC 2.0 response
type JSONRPCResponse struct {
	JSONRPC string      `json:"jsonrpc"`
	ID      interface{} `json:"id,omitempty"`
	Result  interface{} `json:"result,omitempty"`
	Error   *RPCError   `json:"error,omitempty"`
}

// JSONRPCNotification represents a JSON-RPC 2.0 notification
type JSONRPCNotification struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// RPCError represents a JSON-RPC error
type RPCError struct {
	Code    int         `json:"code"`
	Message string      `json:"message"`
	Data    interface{} `json:"data,omitempty"`
}

// Error implements the error interface
func (e *RPCError) Error() string {
	return e.Message
}

// Common RPC error codes
const (
	ParseError     = -32700
	InvalidRequest = -32600
	MethodNotFound = -32601
	InvalidParams  = -32602
	InternalError  = -32603
)

// Handler represents a method handler function
type Handler func(ctx context.Context, params json.RawMessage) (interface{}, error)

// NotificationHandler represents a notification handler function
type NotificationHandler func(ctx context.Context, params json.RawMessage) error

// Transport represents the communication transport interface
type Transport interface {
	// Start starts the transport
	Start(ctx context.Context) error
	// Stop stops the transport
	Stop() error
	// Send sends a message
	Send(message []byte) error
	// Receive returns a channel for receiving messages
	Receive() <-chan []byte
	// Close closes the transport
	Close() error
}

// Server represents the MCP server
type Server struct {
	handlers                  map[string]Handler
	notifications             map[string]NotificationHandler
	transport                 Transport
	tools                     map[string]*ToolRegistration
	toolsMu                   sync.RWMutex
	started                   bool
	supportedProtocolVersions []string
	preferredProtocolVersion  string
}

// ToolRegistration pairs a tool definition with its handler.
type ToolRegistration struct {
	Tool    Tool
	Handler ToolHandler
}

// Protocol versions this framework can speak in the initialize-era handshake.
// The pinned spec revision (2026-07-28) replaces the handshake with a stateless
// model that this framework does not implement yet — see umbrella issue #39.
const (
	ProtocolVersion20241105 = "2024-11-05"
	ProtocolVersion20250326 = "2025-03-26"
	ProtocolVersion20251125 = "2025-11-25"
)

// DefaultSupportedProtocolVersions lists the initialize-era revisions this
// server understands, oldest first.
var DefaultSupportedProtocolVersions = []string{
	ProtocolVersion20241105,
	ProtocolVersion20250326,
	ProtocolVersion20251125,
}

// DiscoverResult represents the result of server/discover, the discovery RPC
// required by spec revision 2026-07-28 (SEP-2575). It advertises the protocol
// versions, capabilities and identity a server supports without a handshake.
type DiscoverResult struct {
	ProtocolVersions []string            `json:"protocolVersions"`
	Capabilities     *ServerCapabilities `json:"capabilities,omitempty"`
	ServerInfo       *ServerInfo         `json:"serverInfo,omitempty"`
	ResultType       string              `json:"resultType,omitempty"`
}

// ServerInfo represents server information
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// InitializeParams represents initialization parameters
type InitializeParams struct {
	ProtocolVersion string             `json:"protocolVersion"`
	Capabilities    ClientCapabilities `json:"capabilities"`
	ClientInfo      ServerInfo         `json:"clientInfo"`
}

// InitializeResult represents initialization result
type InitializeResult struct {
	ProtocolVersion string                 `json:"protocolVersion"`
	Capabilities    ServerCapabilities     `json:"capabilities"`
	ServerInfo      ServerInfo             `json:"serverInfo"`
	ResultType      string                 `json:"resultType,omitempty"`
	Meta            map[string]interface{} `json:"_meta,omitempty"`
}

// Tool represents an MCP tool
type Tool struct {
	Name         string                 `json:"name"`
	Description  string                 `json:"description"`
	InputSchema  map[string]interface{} `json:"inputSchema"`
	OutputSchema map[string]interface{} `json:"outputSchema,omitempty"`
	Annotations  *ToolAnnotations       `json:"annotations,omitempty"`
}

// ToolAnnotations carries optional per-tool behaviour hints (MCP tools spec).
type ToolAnnotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    *bool  `json:"readOnlyHint,omitempty"`
	DestructiveHint *bool  `json:"destructiveHint,omitempty"`
	IdempotentHint  *bool  `json:"idempotentHint,omitempty"`
	OpenWorldHint   *bool  `json:"openWorldHint,omitempty"`
}

// Content represents content in MCP responses. Besides text, the spec's tool
// results and resource links carry base64 data (image/audio) and URI-bearing
// resource links (spec revision 2026-07-28 Server features; issue #25).
type Content struct {
	Type        string `json:"type"`
	Text        string `json:"text,omitempty"`
	Data        string `json:"data,omitempty"`
	MimeType    string `json:"mimeType,omitempty"`
	URI         string `json:"uri,omitempty"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

// ToolHandler implements a registered tool: it receives the decoded call
// arguments and returns the tools/call result.
type ToolHandler func(ctx context.Context, arguments map[string]interface{}) (*ToolResult, error)

// ToolResult is the tools/call result produced by a ToolHandler.
type ToolResult struct {
	Content           []Content   `json:"content,omitempty"`
	StructuredContent interface{} `json:"structuredContent,omitempty"`
	IsError           bool        `json:"isError,omitempty"`
}

// NewTextToolResult is a convenience constructor for text-only results.
func NewTextToolResult(text string) *ToolResult {
	return &ToolResult{
		Content: []Content{{Type: "text", Text: text}},
	}
}

// CallToolResult represents the result of calling a tool
type CallToolResult struct {
	Content           []Content              `json:"content"`
	IsError           bool                   `json:"isError,omitempty"`
	StructuredContent interface{}            `json:"structuredContent,omitempty"`
	ResultType        string                 `json:"resultType,omitempty"`
	Meta              map[string]interface{} `json:"_meta,omitempty"`
}

// ToolsCapability represents tools capability
type ToolsCapability struct {
	ListChanged bool `json:"listChanged,omitempty"`
}

// ServerCapabilities represents server capabilities
type ServerCapabilities struct {
	Tools *ToolsCapability `json:"tools,omitempty"`
}

// ClientCapabilities represents client capabilities
type ClientCapabilities struct {
	// Add client-specific capabilities here as needed
}

// CallToolParams represents call tool request parameters
type CallToolParams struct {
	Name      string                 `json:"name"`
	Arguments map[string]interface{} `json:"arguments,omitempty"`
}

// TextContent represents text content
type TextContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// ToolsListResult represents the result of tools/list
type ToolsListResult struct {
	Tools      []Tool                 `json:"tools"`
	ResultType string                 `json:"resultType,omitempty"`
	Meta       map[string]interface{} `json:"_meta,omitempty"`
}

// ToolsCallParams represents the parameters for tools/call
type ToolsCallParams struct {
	Name      string                 `json:"name"`
	Arguments map[string]interface{} `json:"arguments,omitempty"`
}

// ToolsCallResult represents the result of tools/call
type ToolsCallResult struct {
	Content           []Content              `json:"content"`
	IsError           bool                   `json:"isError,omitempty"`
	StructuredContent interface{}            `json:"structuredContent,omitempty"`
	ResultType        string                 `json:"resultType,omitempty"`
	Meta              map[string]interface{} `json:"_meta,omitempty"`
}
