package stdioframing

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestNextLineBasic(t *testing.T) {
	rd := NewReader(strings.NewReader("a\nb\n"), 0)
	for _, want := range []string{"a", "b"} {
		line, err := rd.NextLine()
		if err != nil {
			t.Fatalf("NextLine: %v", err)
		}
		if string(line) != want {
			t.Errorf("got %q, want %q", line, want)
		}
	}
	if _, err := rd.NextLine(); !errors.Is(err, io.EOF) {
		t.Errorf("want io.EOF, got %v", err)
	}
}

func TestNextLineEmptyLines(t *testing.T) {
	rd := NewReader(strings.NewReader("\n\nx\n"), 0)
	line, err := rd.NextLine()
	if err != nil || len(line) != 0 {
		t.Errorf("want empty line, got (%q, %v)", line, err)
	}
	line, err = rd.NextLine()
	if err != nil || len(line) != 0 {
		t.Errorf("want empty line, got (%q, %v)", line, err)
	}
	line, err = rd.NextLine()
	if err != nil || string(line) != "x" {
		t.Errorf("want x, got (%q, %v)", line, err)
	}
}

func TestNextLineFinalWithoutNewline(t *testing.T) {
	rd := NewReader(strings.NewReader("abc"), 0)
	line, err := rd.NextLine()
	if err != nil || string(line) != "abc" {
		t.Errorf("want (abc, nil), got (%q, %v)", line, err)
	}
	if _, err := rd.NextLine(); !errors.Is(err, io.EOF) {
		t.Errorf("want io.EOF, got %v", err)
	}
}

func TestNextLineTooLargeDrainsAndContinues(t *testing.T) {
	// max=10: a 20-byte line must be dropped while framing survives.
	rd := NewReader(strings.NewReader("short\nAAAAAAAAAAAAAAAAAAAA\nnext\n"), 10)

	line, err := rd.NextLine()
	if err != nil || string(line) != "short" {
		t.Fatalf("want short, got (%q, %v)", line, err)
	}
	if _, derr := rd.NextLine(); !errors.Is(derr, ErrLineTooLarge) {
		t.Fatalf("want ErrLineTooLarge, got %v", derr)
	}
	line, err = rd.NextLine()
	if err != nil || string(line) != "next" {
		t.Errorf("want next after oversized line, got (%q, %v)", line, err)
	}
	if _, derr := rd.NextLine(); !errors.Is(derr, io.EOF) {
		t.Errorf("want io.EOF, got %v", derr)
	}
}

// chunkReader feeds data to the Reader in small fixed-size slices so lines
// routinely span multiple Read calls — and a single drain read can contain a
// newline plus the start of the following line.
type chunkReader struct {
	data []byte
	pos  int
	size int
}

func (cr *chunkReader) Read(p []byte) (int, error) {
	if cr.pos >= len(cr.data) {
		return 0, io.EOF
	}
	n := cr.size
	if n > len(p) {
		n = len(p)
	}
	if cr.pos+n > len(cr.data) {
		n = len(cr.data) - cr.pos
	}
	copy(p, cr.data[cr.pos:cr.pos+n])
	cr.pos += n
	return n, nil
}

// TestNextLineDrainPreservesFollowingLine is the regression test for the
// drainLine blocker on PR #45: bytes after the oversized line's newline share
// a read with the newline and must be retained, not dropped. Pre-fix, the
// following line arrived corrupted or was lost entirely.
func TestNextLineDrainPreservesFollowingLine(t *testing.T) {
	data := strings.Repeat("A", 20) + "\n" + "next-line" + "\n"
	rd := NewReader(&chunkReader{data: []byte(data), size: 4}, 10)

	if _, err := rd.NextLine(); !errors.Is(err, ErrLineTooLarge) {
		t.Fatalf("want ErrLineTooLarge, got %v", err)
	}
	line, err := rd.NextLine()
	if err != nil || string(line) != "next-line" {
		t.Fatalf("want next-line intact after drain, got (%q, %v)", line, err)
	}
	if _, err := rd.NextLine(); !errors.Is(err, io.EOF) {
		t.Fatalf("want clean EOF, got %v", err)
	}
}

// TestNextLineDrainWithLineAtCap asserts the retained remainder is processed
// normally even when it completes a line sitting exactly at the cap (which
// must be delivered, not dropped). Pre-fix, the remainder's first bytes were
// discarded and this line came back short.
func TestNextLineDrainWithLineAtCap(t *testing.T) {
	atCap := strings.Repeat("B", 10) // == Max: delivered, not oversized
	data := strings.Repeat("A", 20) + "\n" + atCap + "\n" + "tail" + "\n"
	rd := NewReader(&chunkReader{data: []byte(data), size: 8}, 10)

	if _, err := rd.NextLine(); !errors.Is(err, ErrLineTooLarge) {
		t.Fatalf("first: want ErrLineTooLarge, got %v", err)
	}
	line, err := rd.NextLine()
	if err != nil || string(line) != atCap {
		t.Fatalf("want %q intact after drain, got (%q, %v)", atCap, line, err)
	}
	line, err = rd.NextLine()
	if err != nil || string(line) != "tail" {
		t.Fatalf("want tail, got (%q, %v)", line, err)
	}
	if _, err := rd.NextLine(); !errors.Is(err, io.EOF) {
		t.Fatalf("want clean EOF, got %v", err)
	}
}

func TestNextLineTooLargeAtEOF(t *testing.T) {
	// An oversized line without a trailing newline at EOF must report
	// ErrLineTooLarge once, then a clean io.EOF (no infinite loop).
	rd := NewReader(strings.NewReader("AAAAAAAAAAAAAAAAAAAA"), 10)
	if _, err := rd.NextLine(); !errors.Is(err, ErrLineTooLarge) {
		t.Fatalf("want ErrLineTooLarge, got %v", err)
	}
	if _, err := rd.NextLine(); !errors.Is(err, io.EOF) {
		t.Fatalf("want io.EOF, got %v", err)
	}
}

func TestNextLineTooLargeSingleChunk(t *testing.T) {
	// The whole oversized line arrives in one read: the cap must still apply
	// to complete lines, and the next line must survive.
	rd := NewReader(strings.NewReader("AAAAAAAAAAAAAAAAAAAA\nnext\n"), 10)
	if _, err := rd.NextLine(); !errors.Is(err, ErrLineTooLarge) {
		t.Fatalf("want ErrLineTooLarge, got %v", err)
	}
	line, err := rd.NextLine()
	if err != nil || string(line) != "next" {
		t.Errorf("want next, got (%q, %v)", line, err)
	}
	if _, err := rd.NextLine(); !errors.Is(err, io.EOF) {
		t.Errorf("want io.EOF, got %v", err)
	}
}

func TestNextLineExactMaxIsDelivered(t *testing.T) {
	rd := NewReader(strings.NewReader("0123456789\n"), 10)
	line, err := rd.NextLine()
	if err != nil {
		t.Fatalf("NextLine: %v", err)
	}
	if len(line) != 10 {
		t.Errorf("want 10-byte line, got %d bytes", len(line))
	}
}
