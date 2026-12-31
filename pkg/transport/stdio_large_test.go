package transport

import (
	"bytes"
	"context"
	"io"
	"os"
	"testing"
	"time"
)

// TestSTDIOTransportReadsLargeMessages asserts messages well over the old
// 64 KiB bufio.Scanner cap are delivered (issue #20). Pre-fix, a >64 KiB line
// produced "bufio.Scanner: token too long" and the read loop exited, leaving
// the transport permanently deaf.
func TestSTDIOTransportReadsLargeMessages(t *testing.T) {
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	defer inR.Close()

	tr := NewSTDIOTransportWithIO(inR, io.Discard)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := tr.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer tr.Close()

	go func() {
		big := append([]byte(`{"jsonrpc":"2.0","method":"ping","data":"`),
			bytes.Repeat([]byte("x"), 100*1024)...)
		big = append(big, "\"}\n"...)
		inW.Write(big) //nolint:errcheck // test writer; errors surface via timeout
		inW.Close()
	}()

	select {
	case msg := <-tr.Receive():
		if len(msg) < 100*1024 {
			t.Errorf("received %d bytes, want > 100 KiB", len(msg))
		}
	case <-time.After(10 * time.Second):
		t.Fatal("large message not delivered (pre-fix: 64 KiB scanner cap killed the read loop)")
	}
}

// TestSTDIOTransportDropsOversizedAndSurvives asserts an over-cap message is
// dropped while the transport keeps serving subsequent messages.
func TestSTDIOTransportDropsOversizedAndSurvives(t *testing.T) {
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	defer inR.Close()

	tr := NewSTDIOTransportWithIO(inR, io.Discard)
	tr.maxMessageSize = 1024 // same-package test override before Start

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := tr.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer tr.Close()

	go func() {
		inW.Write(bytes.Repeat([]byte("x"), 4096))                    //nolint:errcheck // oversized, must be dropped
		inW.Write([]byte("\n"))                                       //nolint:errcheck // test writer
		inW.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)) //nolint:errcheck // test writer
		inW.Write([]byte("\n"))                                       //nolint:errcheck // test writer
	}()

	select {
	case msg := <-tr.Receive():
		if !bytes.Contains(msg, []byte("ping")) {
			t.Errorf("expected the post-oversized message to survive, got %q", msg)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("transport died on oversized message (framing not preserved)")
	}
}
