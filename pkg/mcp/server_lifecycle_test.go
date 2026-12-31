package mcp

import (
	"context"
	"io"
	"os"
	"testing"
	"time"

	"github.com/protobomb/mcp-server-framework/pkg/transport"
)

// newSTDIOTransportForTest builds a real stdio transport reading from r.
func newSTDIOTransportForTest(r io.Reader) Transport {
	return transport.NewSTDIOTransportWithIO(r, io.Discard)
}

// closedChannelTransport is a Transport whose Receive channel is already
// closed, mimicking a transport that has finished (issue #21).
type closedChannelTransport struct {
	ch chan []byte
}

func (t *closedChannelTransport) Start(ctx context.Context) error { return nil }
func (t *closedChannelTransport) Stop() error                     { return nil }
func (t *closedChannelTransport) Send(message []byte) error       { return nil }
func (t *closedChannelTransport) Receive() <-chan []byte          { return t.ch }
func (t *closedChannelTransport) Close() error                    { return nil }

func newTestServer(t Transport) *Server {
	return &Server{
		handlers:      make(map[string]Handler),
		notifications: make(map[string]NotificationHandler),
		transport:     t,
	}
}

// TestProcessMessagesExitsWhenReceiveChannelClosed asserts that
// processMessages returns promptly when the transport's receive channel is
// closed, instead of busy-looping on the zero value a closed channel yields.
// Pre-fix this looped forever at 100% CPU (issue #21, empirically reproduced
// at HEAD a7dda5a: 66-83% CPU after stdio EOF).
func TestProcessMessagesExitsWhenReceiveChannelClosed(t *testing.T) {
	ch := make(chan []byte)
	close(ch)

	s := newTestServer(&closedChannelTransport{ch: ch})
	done := make(chan struct{})
	go func() {
		s.processMessages(context.Background())
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("processMessages did not return after receive channel closed (busy-loop)")
	}
}

// TestProcessMessagesExitsAfterStdioEOF exercises the real stdio transport:
// with stdin at EOF the read loop closes the messages channel and
// processMessages must return.
func TestProcessMessagesExitsAfterStdioEOF(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	// Close the write end immediately so the reader sees EOF.
	if err := w.Close(); err != nil {
		t.Fatalf("close pipe writer: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tr := newSTDIOTransportForTest(r)
	if err := tr.Start(ctx); err != nil {
		t.Fatalf("transport start: %v", err)
	}

	s := newTestServer(tr)
	done := make(chan struct{})
	go func() {
		s.processMessages(ctx)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("processMessages did not return after stdio EOF (busy-loop)")
	}
}
