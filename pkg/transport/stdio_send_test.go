package transport

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"testing"
)

// TestSTDIOTransportSendConcurrentFramesIntact hammers Send from many
// goroutines and asserts every received line is a complete, valid JSON frame.
// Pre-fix, Send wrote the message and the newline as two separate writes
// under a shared RLock, so concurrent senders could interleave partial frames
// (issue #36). Run with -race (CI does).
func TestSTDIOTransportSendConcurrentFramesIntact(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	defer r.Close()

	tr := NewSTDIOTransportWithIO(r, w)

	const senders = 8
	const perSender = 50
	var wg sync.WaitGroup
	for i := 0; i < senders; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < perSender; j++ {
				msg := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":"%d-%d","method":"ping"}`, id, j))
				if err := tr.Send(msg); err != nil {
					t.Errorf("sender %d/%d: Send failed: %v", id, j, err)
					return
				}
			}
		}(i)
	}
	wg.Wait()

	// All writes are done; closing the writer side ends the stream.
	if err := w.Close(); err != nil {
		t.Fatalf("close pipe writer: %v", err)
	}

	count := 0
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		var frame map[string]interface{}
		if err := json.Unmarshal(line, &frame); err != nil {
			t.Fatalf("corrupted frame %q: %v", line, err)
		}
		if frame["method"] != "ping" {
			t.Fatalf("unexpected frame: %q", line)
		}
		count++
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scanner: %v", err)
	}
	if count != senders*perSender {
		t.Errorf("received %d frames, want %d", count, senders*perSender)
	}
}
