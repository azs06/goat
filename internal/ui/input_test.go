package ui

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestLineReaderKeepsLineFromCancelledRead(t *testing.T) {
	pipeReader, pipeWriter := io.Pipe()
	reader := NewLineReader(pipeReader)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := reader.ReadLine(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected the read to give up, got %v", err)
	}

	go pipeWriter.Write([]byte("typed later\n"))
	got, err := reader.ReadLine(context.Background())
	if err != nil || got != "typed later" {
		t.Fatalf("expected the abandoned read's line, got %q (%v)", got, err)
	}
}

func TestLineReaderReturnsEOFAfterLastLine(t *testing.T) {
	reader := NewLineReader(strings.NewReader("first\r\nsecond"))

	for _, want := range []string{"first", "second"} {
		got, err := reader.ReadLine(context.Background())
		if err != nil || got != want {
			t.Fatalf("expected %q, got %q (%v)", want, got, err)
		}
	}

	for i := 0; i < 2; i++ {
		if _, err := reader.ReadLine(context.Background()); !errors.Is(err, io.EOF) {
			t.Fatalf("expected io.EOF, got %v", err)
		}
	}
}

func TestReadKeyFromLoneEscape(t *testing.T) {
	if key, err := readKeyFrom(bufio.NewReader(strings.NewReader("\x1b"))); err != nil || key != "\x1b" {
		t.Fatalf("got %q, %v", key, err)
	}
}

func TestReadKeyGroupsEscapeSequences(t *testing.T) {
	reader := NewLineReader(strings.NewReader("a\x1b[A\x1b[3~\x1bOHé\x1b"))
	var keys []string
	for {
		key, err := reader.readKey(context.Background())
		if err != nil {
			break
		}
		keys = append(keys, key)
	}
	want := []string{"a", "\x1b[A", "\x1b[3~", "\x1bOH", "é", "\x1b"}
	if strings.Join(keys, "|") != strings.Join(want, "|") {
		t.Fatalf("keys = %q, want %q", keys, want)
	}
}
