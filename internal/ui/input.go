package ui

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"
)

// keyResult is one key read, or why there is none.
type keyResult struct {
	key string
	err error
}

// LineReader reads input without blocking callers that need to give up when their
// context is cancelled. It reads one key at a time, so the same reader serves both
// whole lines (ReadLine) and the prompt editor's keystrokes (readKey). A read abandoned
// on cancellation stays in flight, and the next read receives its key, and a line
// cancelled halfway is kept for the next ReadLine, so typed input is never dropped. It
// is not safe for concurrent use.
type LineReader struct {
	reader   *bufio.Reader
	results  chan keyResult
	inFlight bool
	// Partial is the start of a line whose ReadLine was cancelled before its newline.
	Partial string
	// LastTerminated reports whether the last line read ended with a newline; a line
	// ended by Ctrl-D at a terminal does not, so no newline was echoed after it.
	LastTerminated bool
}

// NewLineReader returns a LineReader on r.
func NewLineReader(r io.Reader) *LineReader {
	return &LineReader{
		reader:  bufio.NewReader(r),
		results: make(chan keyResult, 1),
	}
}

// ReadLine returns the next line without its line ending, or io.EOF once input is closed.
func (r *LineReader) ReadLine(ctx context.Context) (string, error) {
	for {
		key, err := r.readKey(ctx)
		if err != nil {
			if errors.Is(err, io.EOF) && r.Partial != "" {
				return r.takeLine(false), nil
			}
			return "", err
		}
		if key == "\n" {
			return r.takeLine(true), nil
		}
		r.Partial += key
	}
}

func (r *LineReader) takeLine(terminated bool) string {
	line := strings.TrimSuffix(r.Partial, "\r")
	r.Partial = ""
	r.LastTerminated = terminated
	return line
}

// readKey returns the next key: one rune, or a whole escape sequence such as the
// "\x1b[A" an arrow key sends.
func (r *LineReader) readKey(ctx context.Context) (string, error) {
	if !r.inFlight {
		r.inFlight = true
		go func() {
			key, err := readKeyFrom(r.reader)
			r.results <- keyResult{key: key, err: err}
		}()
	}

	select {
	case result := <-r.results:
		r.inFlight = false
		return result.key, result.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// readKeyOr is readKey that also returns, with woke set, when a or b receives a
// value. A key read meanwhile stays in flight for the next read. Nil channels never
// wake it.
func (r *LineReader) readKeyOr(ctx context.Context, a, b <-chan struct{}) (key string, woke bool, err error) {
	if a == nil && b == nil {
		key, err = r.readKey(ctx)
		return key, false, err
	}
	if !r.inFlight {
		r.inFlight = true
		go func() {
			key, err := readKeyFrom(r.reader)
			r.results <- keyResult{key: key, err: err}
		}()
	}
	select {
	case result := <-r.results:
		r.inFlight = false
		return result.key, false, result.err
	case <-a:
		return "", true, nil
	case <-b:
		return "", true, nil
	case <-ctx.Done():
		return "", false, ctx.Err()
	}
}

// readKeyFrom reads one rune, or one escape sequence when an ESC arrives with more
// bytes right behind it. A lone ESC (the Escape key) has nothing buffered after it.
func readKeyFrom(br *bufio.Reader) (string, error) {
	first, _, err := br.ReadRune()
	if err != nil {
		return "", err
	}
	if first != 0x1b || br.Buffered() == 0 {
		return string(first), nil
	}
	next, _, err := br.ReadRune()
	if err != nil {
		return string(first), nil
	}
	seq := []rune{first, next}
	switch next {
	case '[': // CSI: parameters, then a final byte in @..~
		for br.Buffered() > 0 {
			ch, _, err := br.ReadRune()
			if err != nil {
				break
			}
			seq = append(seq, ch)
			if ch >= 0x40 && ch <= 0x7e {
				break
			}
		}
	case 'O': // SS3: one more byte
		if br.Buffered() > 0 {
			if ch, _, err := br.ReadRune(); err == nil {
				seq = append(seq, ch)
			}
		}
	}
	return string(seq), nil
}
