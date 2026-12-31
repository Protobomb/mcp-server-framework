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
	if _, err := rd.NextLine(); !errors.Is(err, ErrLineTooLarge) {
		t.Fatalf("want ErrLineTooLarge, got %v", err)
	}
	line, err = rd.NextLine()
	if err != nil || string(line) != "next" {
		t.Errorf("want next after oversized line, got (%q, %v)", line, err)
	}
	if _, err := rd.NextLine(); !errors.Is(err, io.EOF) {
		t.Errorf("want io.EOF, got %v", err)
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
