package client

import (
	"bytes"
	"io"
	"os"
	"testing"
	"time"
)

// TestClientSTDIOTransportReadsLargeResponses asserts the client stdio
// transport receives responses far over the old 64 KiB bufio.Scanner cap
// (issue #20). Pre-fix, such a response produced "token too long" and killed
// the read loop.
func TestClientSTDIOTransportReadsLargeResponses(t *testing.T) {
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	defer inR.Close()

	tr := NewSTDIOTransport(inR, io.Discard)

	go func() {
		text := string(bytes.Repeat([]byte("y"), 100*1024))
		resp := `{"jsonrpc":"2.0","id":1,"result":{"text":"` + text + `"}}` + "\n"
		inW.Write([]byte(resp)) //nolint:errcheck // test writer; errors surface via timeout
		inW.Close()
	}()

	done := make(chan struct{})
	var gotText string
	go func() {
		defer close(done)
		resp, err := tr.Receive()
		if err != nil {
			t.Errorf("Receive: %v", err)
			return
		}
		resultMap, ok := resp.Result.(map[string]interface{})
		if !ok {
			t.Errorf("unexpected result type %T", resp.Result)
			return
		}
		gotText, _ = resultMap["text"].(string)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("large response not delivered (pre-fix: 64 KiB scanner cap killed the read loop)")
	}

	if len(gotText) != 100*1024 {
		t.Errorf("received text of %d bytes, want %d", len(gotText), 100*1024)
	}
}
