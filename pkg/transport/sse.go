package transport

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

// SSETransportOptions configures optional security controls for the SSE
// transport (issue #23). The zero value preserves the historical listening
// behavior except for CORS: no cross-origin access is granted.
type SSETransportOptions struct {
	// AllowedOrigins restricts CORS to these exact origins. Empty (default)
	// means no cross-origin access: no Access-Control-Allow-Origin header is
	// ever set.
	AllowedOrigins []string

	// ValidateBearerToken, when non-nil, requires a valid
	// "Authorization: Bearer <token>" header on /sse and /message requests;
	// the function returns true for accepted tokens. Nil (default) means no
	// authentication — fine for localhost, NOT for network deployments
	// (see the pinned 2026-07-28 authorization spec, umbrella #39). Note
	// browser EventSource cannot send Authorization headers, so enabling
	// this disables browser-based SSE clients by design.
	ValidateBearerToken func(token string) bool
}

// SSETransport implements the Transport interface using Server-Sent Events
type SSETransport struct {
	addr                string
	server              *http.Server
	clients             map[string]*SSEClient
	messages            chan []byte
	done                chan struct{}
	mu                  sync.RWMutex
	closed              bool
	messageHandler      func([]byte) ([]byte, error)
	debug               bool
	allowedOrigins      map[string]struct{}
	validateBearerToken func(token string) bool
}

// SSEClient represents a connected SSE client
type SSEClient struct {
	id       string
	writer   http.ResponseWriter
	flusher  http.Flusher
	messages chan []byte
	done     chan struct{}
}

// SSEMessage represents a message sent via SSE
type SSEMessage struct {
	Type string      `json:"type"`
	Data interface{} `json:"data"`
}

// generateSessionID generates a random session ID
func generateSessionID() string {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		// Fallback to a simple timestamp-based ID if random generation fails
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(bytes)
}

// NewSSETransport creates a new SSE transport
func NewSSETransport(addr string) *SSETransport {
	return NewSSETransportWithOptions(addr, SSETransportOptions{})
}

// NewSSETransportWithOptions creates a new SSE transport with security
// options (CORS allow-list, bearer-token validation).
func NewSSETransportWithOptions(addr string, opts SSETransportOptions) *SSETransport {
	t := &SSETransport{
		addr:                addr,
		clients:             make(map[string]*SSEClient),
		messages:            make(chan []byte, 100),
		done:                make(chan struct{}),
		debug:               false,
		allowedOrigins:      make(map[string]struct{}, len(opts.AllowedOrigins)),
		validateBearerToken: opts.ValidateBearerToken,
	}
	for _, o := range opts.AllowedOrigins {
		t.allowedOrigins[o] = struct{}{}
	}
	return t
}

// NewSSETransportWithDebug creates a new SSE transport with debug logging
func NewSSETransportWithDebug(addr string, debug bool) *SSETransport {
	t := NewSSETransportWithOptions(addr, SSETransportOptions{})
	t.debug = debug
	return t
}

// applyCORS grants cross-origin access only to allow-listed origins (issue
// #23). The historical wildcard is gone: an empty allow-list means no
// cross-origin access at all.
func (t *SSETransport) applyCORS(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return
	}
	// The response depends on Origin whether or not it is allowed, so caches
	// must key on it in both cases.
	w.Header().Set("Vary", "Origin")
	t.mu.RLock()
	_, allowed := t.allowedOrigins[origin]
	t.mu.RUnlock()
	if !allowed {
		return
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
}

// requireAuth enforces bearer-token authentication when a validator is
// configured (issue #23). Returns true when the request may proceed.
func (t *SSETransport) requireAuth(w http.ResponseWriter, r *http.Request) bool {
	t.mu.RLock()
	validate := t.validateBearerToken
	t.mu.RUnlock()
	if validate == nil {
		return true
	}
	const prefix = "Bearer "
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, prefix) || !validate(strings.TrimSpace(auth[len(prefix):])) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

// debugLog prints debug messages only when debug mode is enabled
func (t *SSETransport) debugLog(format string, args ...interface{}) {
	if t.debug {
		log.Printf("[DEBUG] "+format, args...)
	}
}

// SetMessageHandler sets the message handler function
func (t *SSETransport) SetMessageHandler(handler func([]byte) ([]byte, error)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.messageHandler = handler
}

// SetDebug enables or disables debug logging
func (t *SSETransport) SetDebug(debug bool) {
	t.debug = debug
}

// Start starts the SSE transport
func (t *SSETransport) Start(ctx context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.closed {
		return fmt.Errorf("transport is closed")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/sse", t.handleSSE)
	mux.HandleFunc("/message", t.handleMessage)
	mux.HandleFunc("/health", t.handleHealth)

	readTimeout, idleTimeout := newServerTimeouts()
	t.server = &http.Server{
		Addr:              t.addr,
		Handler:           t.enableCORS(mux),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       readTimeout,
		IdleTimeout:       idleTimeout,
	}

	// Start the server in a goroutine
	go func() {
		log.Printf("Starting SSE server on %s", t.addr)
		if err := t.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("SSE server error: %v", err)
		}
	}()

	return nil
}

// Stop stops the SSE transport
func (t *SSETransport) Stop() error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.closed {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Close done channel safely
	select {
	case <-t.done:
		// Already closed
	default:
		close(t.done)
	}

	// Close all clients
	for _, client := range t.clients {
		close(client.done)
	}

	if t.server != nil {
		return t.server.Shutdown(ctx)
	}

	return nil
}

// Send sends a message to all connected clients
func (t *SSETransport) Send(message []byte) error {
	t.mu.RLock()
	defer t.mu.RUnlock()

	if t.closed {
		return fmt.Errorf("transport is closed")
	}

	// Send to all connected clients
	for _, client := range t.clients {
		select {
		case client.messages <- message:
		default:
			// Client buffer is full, skip
			log.Printf("Client %s buffer full, skipping message", client.id)
		}
	}

	return nil
}

// Receive returns a channel for receiving messages
func (t *SSETransport) Receive() <-chan []byte {
	return t.messages
}

// Close closes the SSE transport
func (t *SSETransport) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.closed {
		return nil
	}

	t.closed = true

	// Close channels safely
	select {
	case <-t.done:
		// Already closed
	default:
		close(t.done)
	}

	select {
	case <-t.messages:
		// Already closed
	default:
		close(t.messages)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if t.server != nil {
		return t.server.Shutdown(ctx)
	}

	return nil
}

// handleSSE handles SSE connections
func (t *SSETransport) handleSSE(w http.ResponseWriter, r *http.Request) {
	t.debugLog("SSE connection request from %s", r.RemoteAddr)
	t.debugLog("Request URL: %s", r.URL.String())

	// Authenticate before streaming anything (issue #23).
	if !t.requireAuth(w, r) {
		return
	}

	// Set SSE headers
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	// CORS: allow-list only, no wildcard (issue #23)
	t.applyCORS(w, r)

	flusher, ok := w.(http.Flusher)
	if !ok {
		t.debugLog("Streaming unsupported for client %s", r.RemoteAddr)
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	// Get or generate session ID
	sessionID := r.URL.Query().Get("sessionId")
	if sessionID == "" {
		sessionID = generateSessionID()
		t.debugLog("Generated new session ID: %s", sessionID)
	} else {
		t.debugLog("Using existing session ID: %s", sessionID)
	}

	client := &SSEClient{
		id:       sessionID,
		writer:   w,
		flusher:  flusher,
		messages: make(chan []byte, 100),
		done:     make(chan struct{}),
	}

	t.mu.Lock()
	t.clients[sessionID] = client
	clientCount := len(t.clients)
	t.mu.Unlock()
	t.debugLog("Added client %s, total clients: %d", sessionID, clientCount)

	defer func() {
		t.mu.Lock()
		delete(t.clients, sessionID)
		remainingClients := len(t.clients)
		t.mu.Unlock()
		close(client.done)
		t.debugLog("Removed client %s, remaining clients: %d", sessionID, remainingClients)
	}()

	// Send endpoint event as per MCP SSE protocol
	// The client expects an "endpoint" event with the POST URL including sessionId
	endpointURL := fmt.Sprintf("/message?sessionId=%s", sessionID)
	t.debugLog("Sending endpoint event: %s", endpointURL)
	fmt.Fprintf(w, "event: endpoint\ndata: %s\n\n", endpointURL)
	flusher.Flush()
	t.debugLog("Endpoint event sent and flushed for session %s", sessionID)

	// Handle client messages
	t.debugLog("Starting message loop for session %s", sessionID)
	for {
		select {
		case <-r.Context().Done():
			t.debugLog("Client context done for session %s", sessionID)
			return
		case <-t.done:
			t.debugLog("Transport done for session %s", sessionID)
			return
		case <-client.done:
			t.debugLog("Client done for session %s", sessionID)
			return
		case message := <-client.messages:
			t.debugLog("Sending message to client %s: %s", sessionID, string(message))
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", string(message))
			flusher.Flush()
			t.debugLog("Message sent and flushed to client %s", sessionID)
		}
	}
}

// handleMessage handles incoming messages from clients
func (t *SSETransport) handleMessage(w http.ResponseWriter, r *http.Request) {
	t.debugLog("Message request from %s: %s %s", r.RemoteAddr, r.Method, r.URL.String())

	// Set CORS headers (allow-list only; no wildcard — issue #23)
	t.applyCORS(w, r)

	if r.Method == http.MethodOptions {
		t.debugLog("OPTIONS request handled")
		w.WriteHeader(http.StatusOK)
		return
	}

	// Authenticate before processing any message (issue #23).
	if !t.requireAuth(w, r) {
		return
	}

	if r.Method != http.MethodPost {
		t.debugLog("Invalid method %s, expected POST", r.Method)
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Get session ID from query parameter and resolve the client
	sessionID, client, ok := t.resolveSession(w, r)
	if !ok {
		return
	}

	// Cap the request body before parsing (issue #28).
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodySize)

	var message json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "Request entity too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	// Process the message through the handler if available
	if t.messageHandler != nil {
		response, err := t.messageHandler(message)
		if err != nil {
			log.Printf("Error processing message: %v", err)
			t.sendHandlerError(client, sessionID, message)
		} else if response != nil {
			// Send response to client via SSE
			select {
			case client.messages <- response:
			default:
				log.Printf("Client %s buffer full, dropping response", sessionID)
			}
		}
	} else {
		// Fallback: put message in the general messages channel
		select {
		case t.messages <- message:
		default:
			log.Printf("Message buffer full, dropping message")
		}
	}

	// Always return 202 Accepted to the HTTP request (per MCP SSE protocol)
	w.WriteHeader(http.StatusAccepted)
	if _, err := w.Write([]byte("Accepted")); err != nil {
		// Log error but don't fail the request since status was already written
		log.Printf("Failed to write response body: %v", err)
	}
}

// resolveSession extracts the sessionId query parameter and looks up the
// registered client for it. On failure it writes the appropriate error
// response and returns ok == false (issue #51 extraction).
func (t *SSETransport) resolveSession(w http.ResponseWriter, r *http.Request) (string, *SSEClient, bool) {
	sessionID := r.URL.Query().Get("sessionId")
	if sessionID == "" {
		t.debugLog("Missing sessionId parameter")
		http.Error(w, "Missing sessionId parameter", http.StatusBadRequest)
		return "", nil, false
	}
	t.debugLog("Processing message for session %s", sessionID)

	t.mu.RLock()
	client, exists := t.clients[sessionID]
	t.mu.RUnlock()

	if !exists {
		http.Error(w, "Invalid session ID", http.StatusBadRequest)
		return "", nil, false
	}
	return sessionID, client, true
}

// sendHandlerError builds the internal-error JSON-RPC response for a failed
// message-handler invocation and delivers it to the client via SSE. The
// request's ID is echoed so clients can correlate the error with the request
// it answers (JSON-RPC 2.0; issue #27); it falls back to nil only when the ID
// cannot be recovered (issue #51 extraction).
func (t *SSETransport) sendHandlerError(client *SSEClient, sessionID string, message json.RawMessage) {
	var idEnvelope struct {
		ID interface{} `json:"id"`
	}
	responseID := interface{}(nil)
	if err := json.Unmarshal(message, &idEnvelope); err == nil {
		responseID = idEnvelope.ID
	}

	errorResponse := map[string]interface{}{
		"jsonrpc": "2.0",
		"error": map[string]interface{}{
			"code":    -32603,
			"message": "Internal error",
		},
		"id": responseID,
	}
	errorData, err := json.Marshal(errorResponse)
	if err != nil {
		return
	}
	select {
	case client.messages <- errorData:
	default:
		log.Printf("Client %s buffer full, dropping error response", sessionID)
	}
}

// handleHealth handles health check requests
func (t *SSETransport) handleHealth(w http.ResponseWriter, r *http.Request) {
	t.mu.RLock()
	clientCount := len(t.clients)
	t.mu.RUnlock()

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]interface{}{
		"status":    "ok",
		"clients":   clientCount,
		"transport": "sse",
		"timestamp": time.Now().Unix(),
	}); err != nil {
		log.Printf("Failed to encode health response: %v", err)
	}
}

// enableCORS applies the configured CORS policy to all requests (issue #23:
// allow-list only; the historical wildcard is gone).
func (t *SSETransport) enableCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.applyCORS(w, r)

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusOK)
			return
		}

		next.ServeHTTP(w, r)
	})
}
