// Package stdioframing provides a capped line reader for newline-delimited
// stdio transports (the MCP stdio binding, spec revision 2026-07-28).
//
// bufio.Scanner (previously used by both stdio transports) caps tokens at
// 64 KiB by default and — worse — a token-too-long error is unrecoverable:
// Scan returns false forever and the transport dies (issue #20). This reader
// accumulates lines up to a configurable cap, drops (drains) oversized lines
// while preserving framing, and otherwise behaves like a line scanner.
package stdioframing

import (
	"bufio"
	"bytes"
	"errors"
	"io"
)

// DefaultMaxLineSize is the default per-message cap (16 MiB). MCP payloads
// routinely exceed 64 KiB (base64 images, large tool arguments, big schemas).
const DefaultMaxLineSize = 16 << 20

// ErrLineTooLarge is returned by Reader.NextLine when a line exceeds the
// configured maximum. The oversized line has been drained, so the next call
// reads the following line — the stream framing stays intact.
var ErrLineTooLarge = errors.New("stdioframing: line exceeds maximum size")

// Reader reads newline-delimited lines from an io.Reader with a size cap.
type Reader struct {
	r     *bufio.Reader
	stash []byte
	Max   int
}

// NewReader returns a Reader over r. maxLine <= 0 selects DefaultMaxLineSize.
func NewReader(r io.Reader, maxLine int) *Reader {
	if maxLine <= 0 {
		maxLine = DefaultMaxLineSize
	}
	return &Reader{
		r:   bufio.NewReaderSize(r, 64*1024),
		Max: maxLine,
	}
}

// NextLine returns the next line without its trailing newline. The returned
// slice is owned by the Reader's internal state: consume or copy it before
// the next NextLine call.
//
//   - (line, nil): a line was read (possibly empty).
//   - (nil, ErrLineTooLarge): the line exceeded Max and was drained; call
//     again to read the next line.
//   - (nil, io.EOF): end of input (a final line without a trailing newline
//     is delivered first).
//   - (nil, err): a read error.
func (rd *Reader) NextLine() ([]byte, error) {
	for {
		if i := bytes.IndexByte(rd.stash, '\n'); i >= 0 {
			line := rd.stash[:i]
			rd.stash = rd.stash[i+1:]
			if len(line) > rd.Max {
				// Complete oversized line: drop it, framing already advanced.
				return nil, ErrLineTooLarge
			}
			return line, nil
		}
		if len(rd.stash) > rd.Max {
			// Partial line exceeds the cap: drop what we hold and drain the
			// rest of the line from the stream so framing survives. (The
			// stash can only be a partial line here — complete lines were
			// consumed by the branch above.)
			rd.stash = nil
			if err := rd.drainLine(); err != nil {
				return nil, err
			}
			return nil, ErrLineTooLarge
		}
		chunk := make([]byte, 32*1024)
		n, err := rd.r.Read(chunk)
		if n > 0 {
			rd.stash = append(rd.stash, chunk[:n]...)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if len(rd.stash) > 0 {
					line := rd.stash
					rd.stash = nil
					if len(line) > rd.Max {
						return nil, ErrLineTooLarge
					}
					return line, nil
				}
				return nil, io.EOF
			}
			return nil, err
		}
	}
}

// drainLine discards input up to and including the next newline, keeping the
// stream framed. Memory use is O(chunk): oversized bytes are not retained.
func (rd *Reader) drainLine() error {
	chunk := make([]byte, 32*1024)
	for {
		n, err := rd.r.Read(chunk)
		if n > 0 {
			if i := bytes.IndexByte(chunk[:n], '\n'); i >= 0 {
				// Retain any bytes after the newline: they are the start of
				// the NEXT line and routinely share a read with the
				// terminating newline of the oversized line. Dropping them
				// would silently corrupt or lose the following message
				// (review blocker, PR #45). The stash is nil at this point,
				// so this allocates; an over-cap remainder is handled by the
				// next NextLine call.
				rd.stash = append(rd.stash, chunk[i+1:n]...)
				return nil
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				// Partial oversized line at EOF: discard it so the next
				// call reports a clean io.EOF instead of looping.
				rd.stash = nil
				return nil
			}
			return err
		}
	}
}
