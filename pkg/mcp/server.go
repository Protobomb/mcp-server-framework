package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
)

// NewServer creates a new MCP server
func NewServer(transport Transport) *Server {
	return &Server{
		handlers:      make(map[string]Handler),
		notifications: make(map[string]NotificationHandler),
		transport:     transport,
		tools:         make(map[string]*ToolRegistration),
		// Default to the initialize-era revisions this framework actually
		// speaks; 2024-11-05 is preferred for backward compatibility.
		// Full 2026-07-28 stateless support is tracked in umbrella #39.
		supportedProtocolVersions: append([]string(nil), DefaultSupportedProtocolVersions...),
		preferredProtocolVersion:  ProtocolVersion20241105,
	}
}

// SetProtocolVersions configures the protocol versions this server can speak
// in the initialize-era handshake. preferred must be one of supported; an
// empty preferred selects the last (most recent) supported version.
func (s *Server) SetProtocolVersions(supported []string, preferred string) error {
	if len(supported) == 0 {
		return fmt.Errorf("at least one protocol version must be supported")
	}
	if preferred == "" {
		preferred = supported[len(supported)-1]
	}
	found := false
	for _, v := range supported {
		if v == preferred {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("preferred protocol version %q is not in the supported list", preferred)
	}
	s.supportedProtocolVersions = append([]string(nil), supported...)
	s.preferredProtocolVersion = preferred
	return nil
}

// isSupportedProtocolVersion reports whether v is in the supported list.
func (s *Server) isSupportedProtocolVersion(v string) bool {
	for _, supported := range s.supportedProtocolVersions {
		if supported == v {
			return true
		}
	}
	return false
}

// RegisterHandler registers a method handler
func (s *Server) RegisterHandler(method string, handler Handler) {
	s.handlers[method] = handler
}

// RegisterNotificationHandler registers a notification handler
func (s *Server) RegisterNotificationHandler(method string, handler NotificationHandler) {
	s.notifications[method] = handler
}

// GetHandler returns the handler for a given method
func (s *Server) GetHandler(method string) Handler {
	return s.handlers[method]
}

// GetNotificationHandler returns the notification handler for a given method
func (s *Server) GetNotificationHandler(method string) NotificationHandler {
	return s.notifications[method]
}

// RegisterTool registers a tool together with its handler. The tool becomes
// visible in tools/list and is dispatched by tools/call (issue #25).
//
// Validation: the name must be non-empty, the handler must be non-nil, and
// the name must not already be registered (duplicate registration is an
// error so that registration bugs surface instead of silently overwriting).
// A nil InputSchema is replaced with an empty object schema.
//
// Once the server has started, a best-effort notifications/tools/list_changed
// notification is sent to the client; a failure to deliver it never fails the
// registration. Embedders that want to replace the built-in "echo" tool must
// register their own before Start (the default registration only fills names
// that are still free).
//
// Concurrency caveat: after Start, RegisterTool calls transport.Send from the
// calling goroutine. On transports whose Send is not internally serialized,
// this can interleave with response sends from message processing (the stdio
// writer gains serialization with the pending atomic-send fix, PR #43);
// serialize post-Start registrations or use a Send-serializing transport.
func (s *Server) RegisterTool(tool Tool, handler ToolHandler) error {
	if strings.TrimSpace(tool.Name) == "" {
		return errors.New("mcp: tool name must not be empty")
	}
	if handler == nil {
		return fmt.Errorf("mcp: tool %q: handler must not be nil", tool.Name)
	}
	if tool.InputSchema == nil {
		tool.InputSchema = map[string]interface{}{"type": "object"}
	}

	s.toolsMu.Lock()
	if s.tools == nil {
		s.tools = make(map[string]*ToolRegistration)
	}
	if _, exists := s.tools[tool.Name]; exists {
		s.toolsMu.Unlock()
		return fmt.Errorf("mcp: tool %q is already registered", tool.Name)
	}
	s.tools[tool.Name] = &ToolRegistration{Tool: tool, Handler: handler}
	started := s.started
	s.toolsMu.Unlock()

	if started {
		// Best effort: a client that cannot receive notifications yet must
		// not fail the registration.
		if err := s.SendNotification("notifications/tools/list_changed", nil); err != nil {
			log.Printf("mcp: failed to send tools/list_changed after registering %q: %v", tool.Name, err)
		}
	}
	return nil
}

// HasTool reports whether a tool with the given name is registered.
func (s *Server) HasTool(name string) bool {
	s.toolsMu.RLock()
	defer s.toolsMu.RUnlock()
	_, ok := s.tools[name]
	return ok
}

// Start starts the MCP server
func (s *Server) Start(ctx context.Context) error {
	// Register default handlers
	s.registerDefaultHandlers()

	// Start the transport
	if err := s.transport.Start(ctx); err != nil {
		return fmt.Errorf("failed to start transport: %w", err)
	}

	// From here on, RegisterTool emits list_changed notifications.
	s.toolsMu.Lock()
	s.started = true
	s.toolsMu.Unlock()

	// Start message processing
	go s.processMessages(ctx)

	return nil
}

// Stop stops the MCP server
func (s *Server) Stop() error {
	return s.transport.Stop()
}

// Close closes the MCP server
func (s *Server) Close() error {
	return s.transport.Close()
}

// SendNotification sends a notification to the client
func (s *Server) SendNotification(method string, params interface{}) error {
	notification := JSONRPCNotification{
		JSONRPC: JSONRPCVersion,
		Method:  method,
	}

	if params != nil {
		paramsBytes, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("failed to marshal params: %w", err)
		}
		notification.Params = paramsBytes
	}

	message, err := json.Marshal(notification)
	if err != nil {
		return fmt.Errorf("failed to marshal notification: %w", err)
	}

	return s.transport.Send(message)
}

// processMessages processes incoming messages
func (s *Server) processMessages(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case message, ok := <-s.transport.Receive():
			if !ok {
				// The transport closed its receive channel (e.g. the stdio
				// read loop hit EOF or Close() ran). Reading from a closed
				// channel yields immediately, so continuing here would spin
				// at 100% CPU forever (issue #21). Stop processing.
				return
			}
			if len(message) == 0 {
				continue
			}
			s.handleMessage(ctx, message)
		}
	}
}

// handleMessage handles a single message
func (s *Server) handleMessage(ctx context.Context, message []byte) {
	// Try to parse as request first
	var request JSONRPCRequest
	if err := json.Unmarshal(message, &request); err == nil && request.Method != "" {
		log.Printf("Parsed as request: method=%s, id=%v", request.Method, request.ID)
		if request.ID != nil {
			// This is a request
			log.Printf("Handling as request: %s", request.Method)
			s.handleRequest(ctx, &request)
		} else {
			// This is a notification
			log.Printf("Handling as notification: %s", request.Method)
			s.handleNotification(ctx, JSONRPCNotification{
				JSONRPC: request.JSONRPC,
				Method:  request.Method,
				Params:  request.Params,
			})
		}
		return
	}

	// Try to parse as notification
	var notification JSONRPCNotification
	if err := json.Unmarshal(message, &notification); err == nil && notification.Method != "" {
		log.Printf("Parsed as notification: %s", notification.Method)
		s.handleNotification(ctx, notification)
		return
	}

	log.Printf("Failed to parse message: %s", string(message))
}

// handleRequest handles a JSON-RPC request
func (s *Server) handleRequest(ctx context.Context, request *JSONRPCRequest) {
	response := JSONRPCResponse{
		JSONRPC: JSONRPCVersion,
		ID:      request.ID,
	}

	handler, exists := s.handlers[request.Method]
	if !exists {
		response.Error = &RPCError{
			Code:    MethodNotFound,
			Message: fmt.Sprintf("Method not found: %s", request.Method),
		}
	} else {
		result, err := handler(ctx, request.Params)
		if err != nil {
			if rpcErr, ok := err.(*RPCError); ok {
				response.Error = rpcErr
			} else {
				response.Error = &RPCError{
					Code:    InternalError,
					Message: err.Error(),
				}
			}
		} else {
			response.Result = result
		}
	}

	responseBytes, err := json.Marshal(response)
	if err != nil {
		log.Printf("Failed to marshal response: %v", err)
		return
	}

	if err := s.transport.Send(responseBytes); err != nil {
		log.Printf("Failed to send response: %v", err)
	}
}

// handleNotification handles a JSON-RPC notification
func (s *Server) handleNotification(ctx context.Context, notification JSONRPCNotification) {
	handler, exists := s.notifications[notification.Method]
	if !exists {
		log.Printf("No handler for notification: %s", notification.Method)
		return
	}

	if err := handler(ctx, notification.Params); err != nil {
		log.Printf("Error handling notification %s: %v", notification.Method, err)
	}
}

// registerDefaultHandlers registers the default MCP handlers
// Only registers handlers if they don't already exist (allows custom overrides)
func (s *Server) registerDefaultHandlers() {
	// Only register if not already registered (allows custom handlers to override)
	if s.GetHandler("initialize") == nil {
		s.RegisterHandler("initialize", s.handleInitialize)
	}
	if s.GetNotificationHandler("notifications/initialized") == nil {
		s.RegisterNotificationHandler("notifications/initialized", s.handleInitialized)
	}
	if s.GetHandler("tools/list") == nil {
		s.RegisterHandler("tools/list", s.handleToolsList)
	}
	if s.GetHandler("tools/call") == nil {
		s.RegisterHandler("tools/call", s.handleToolsCall)
	}
	// server/discover is REQUIRED by spec revision 2026-07-28 (SEP-2575):
	// servers advertise their protocol versions, capabilities and identity.
	if s.GetHandler("server/discover") == nil {
		s.RegisterHandler("server/discover", s.handleServerDiscover)
	}

	// Built-in echo tool, unless an embedder registered their own "echo"
	// before Start. Skip silently when taken: a duplicate at this point is
	// the expected outcome for embedders that provide their own echo, not
	// an error worth logging.
	if !s.HasTool("echo") {
		echoTool, echoHandler := builtinEchoTool()
		if err := s.RegisterTool(echoTool, echoHandler); err != nil {
			log.Printf("mcp: built-in echo tool not registered: %v", err)
		}
	}
}

// builtinEchoTool returns the built-in echo tool definition and handler.
func builtinEchoTool() (Tool, ToolHandler) {
	tool := Tool{
		Name:        "echo",
		Description: "Echo back the provided message",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"message": map[string]interface{}{
					"type":        "string",
					"description": "The message to echo back",
				},
			},
			"required": []string{"message"},
		},
	}
	handler := func(ctx context.Context, arguments map[string]interface{}) (*ToolResult, error) {
		message, ok := arguments["message"].(string)
		if !ok {
			return nil, NewInvalidParamsError("Missing or invalid 'message' argument")
		}
		return NewTextToolResult(fmt.Sprintf("Echo: %s", message)), nil
	}
	return tool, handler
}

// handleServerDiscover answers the 2026-07-28 server/discover RPC.
func (s *Server) handleServerDiscover(ctx context.Context, params json.RawMessage) (interface{}, error) {
	return DiscoverResult{
		ProtocolVersions: append([]string(nil), s.supportedProtocolVersions...),
		Capabilities: &ServerCapabilities{
			Tools: &ToolsCapability{
				ListChanged: true,
			},
		},
		ServerInfo: &ServerInfo{
			Name:    "mcp-server-framework",
			Version: "1.0.0",
		},
		ResultType: "complete",
	}, nil
}

// handleInitialize handles the initialize request
func (s *Server) handleInitialize(ctx context.Context, params json.RawMessage) (interface{}, error) {
	var initParams InitializeParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &initParams); err != nil {
			return nil, &RPCError{
				Code:    InvalidParams,
				Message: "Invalid initialization parameters",
			}
		}
	}

	// Negotiate: echo the client's version when we support it, otherwise
	// answer with our preferred version. Pre-fix the server hardcoded
	// "2024-11-05" for every client with no negotiation (issue #24).
	protocolVersion := s.preferredProtocolVersion
	if initParams.ProtocolVersion != "" && s.isSupportedProtocolVersion(initParams.ProtocolVersion) {
		protocolVersion = initParams.ProtocolVersion
	}

	return InitializeResult{
		ProtocolVersion: protocolVersion,
		ResultType:      "complete",
		Capabilities: ServerCapabilities{
			Tools: &ToolsCapability{
				ListChanged: true,
			},
		},
		ServerInfo: ServerInfo{
			Name:    "mcp-server-framework",
			Version: "1.0.0",
		},
	}, nil
}

// handleInitialized handles the initialized notification
func (s *Server) handleInitialized(ctx context.Context, params json.RawMessage) error {
	log.Println("Server initialized")
	return nil
}

// handleToolsList handles the tools/list request from the tool registry
// (issue #25). Tools are sorted by name for a stable listing.
func (s *Server) handleToolsList(ctx context.Context, params json.RawMessage) (interface{}, error) {
	s.toolsMu.RLock()
	tools := make([]Tool, 0, len(s.tools))
	for _, reg := range s.tools {
		tools = append(tools, reg.Tool)
	}
	s.toolsMu.RUnlock()

	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })

	return ToolsListResult{
		Tools:      tools,
		ResultType: "complete",
	}, nil
}

// handleToolsCall handles the tools/call request by dispatching to the
// registered tool's handler (issue #25).
//
// Error mapping: a handler returning an *RPCError passes through unchanged
// (e.g. the built-in echo's InvalidParams for a missing argument); any other
// handler error becomes an InternalError JSON-RPC error. Expected, tool-level
// failures should be reported by the handler as a *ToolResult with IsError
// set, per the MCP tools spec, so the client can surface them to the model.
func (s *Server) handleToolsCall(ctx context.Context, params json.RawMessage) (interface{}, error) {
	var callParams ToolsCallParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &callParams); err != nil {
			return nil, &RPCError{
				Code:    InvalidParams,
				Message: "Invalid tool call parameters",
			}
		}
	}
	if callParams.Name == "" {
		return nil, &RPCError{
			Code:    InvalidParams,
			Message: "Missing tool name",
		}
	}

	s.toolsMu.RLock()
	reg, ok := s.tools[callParams.Name]
	s.toolsMu.RUnlock()
	if !ok {
		return nil, &RPCError{
			Code:    InvalidParams,
			Message: fmt.Sprintf("Unknown tool: %s", callParams.Name),
		}
	}

	arguments := callParams.Arguments
	if arguments == nil {
		arguments = map[string]interface{}{}
	}

	result, err := reg.Handler(ctx, arguments)
	if err != nil {
		var rpcErr *RPCError
		if errors.As(err, &rpcErr) {
			return nil, rpcErr
		}
		return nil, &RPCError{
			Code:    InternalError,
			Message: fmt.Sprintf("Tool execution failed: %v", err),
		}
	}
	if result == nil {
		return nil, &RPCError{
			Code:    InternalError,
			Message: fmt.Sprintf("Tool %q returned no result", callParams.Name),
		}
	}

	// The MCP CallToolResult schema requires content to be an array; a
	// handler returning isError-only or structuredContent-only results
	// leaves Content nil, which would marshal as null (review MINOR, PR #49).
	content := result.Content
	if content == nil {
		content = []Content{}
	}

	return ToolsCallResult{
		Content:           content,
		IsError:           result.IsError,
		StructuredContent: result.StructuredContent,
		ResultType:        "complete",
	}, nil
}

// Utility functions for creating common responses

// NewRPCError creates a new RPC error
func NewRPCError(code int, message string, data interface{}) *RPCError {
	return &RPCError{
		Code:    code,
		Message: message,
		Data:    data,
	}
}

// NewParseError creates a parse error
func NewParseError(message string) *RPCError {
	return NewRPCError(ParseError, message, nil)
}

// NewInvalidRequestError creates an invalid request error
func NewInvalidRequestError(message string) *RPCError {
	return NewRPCError(InvalidRequest, message, nil)
}

// NewMethodNotFoundError creates a method not found error
func NewMethodNotFoundError(method string) *RPCError {
	return NewRPCError(MethodNotFound, fmt.Sprintf("Method not found: %s", method), nil)
}

// NewInvalidParamsError creates an invalid params error
func NewInvalidParamsError(message string) *RPCError {
	return NewRPCError(InvalidParams, message, nil)
}

// NewInternalError creates an internal error
func NewInternalError(message string) *RPCError {
	return NewRPCError(InternalError, message, nil)
}
