package ui

import "context"

// keyCapture reads keys into the queue while a turn runs.
type keyCapture struct {
	input  *LineReader
	parent context.Context
	cancel context.CancelFunc
	done   chan struct{}
}

func (c *keyCapture) run() {
	ctx, cancel := context.WithCancel(c.parent)
	c.cancel, c.done = cancel, make(chan struct{})
	turnQueue.mu.Lock()
	turnQueue.capturing = true
	turnQueue.mu.Unlock()
	go func() {
		defer close(c.done)
		for {
			key, err := c.input.readKey(ctx)
			if err != nil {
				return
			}
			queueKey(key)
			redrawSpinner()
		}
	}()
}

// pause stops reading, so a question asked mid-turn gets the keys, and waits until the
// reader is done. A key read in flight is kept for whoever reads next.
func (c *keyCapture) pause() {
	if c == nil || c.cancel == nil {
		return
	}
	turnQueue.mu.Lock()
	turnQueue.capturing = false
	turnQueue.mu.Unlock()
	c.cancel()
	<-c.done
	c.cancel = nil
}

func (c *keyCapture) resume() {
	if c == nil || c.cancel != nil {
		return
	}
	c.run()
}

// activeKeyCapture is the capture of the turn that is running, if any.
var activeKeyCapture *keyCapture

// CapturingKeys reports whether a turn's keys are being captured.
func CapturingKeys() bool { return currentKeyCapture() != nil }

func currentKeyCapture() *keyCapture {
	uiMu.Lock()
	defer uiMu.Unlock()
	return activeKeyCapture
}

func setActiveKeyCapture(c *keyCapture) {
	uiMu.Lock()
	defer uiMu.Unlock()
	activeKeyCapture = c
}

// StartKeyCapture starts reading keys into the queue until StopKeyCapture. The line
// left unsent at the previous prompt, if any, is where typing continues.
func StartKeyCapture(ctx context.Context, input *LineReader) {
	turnQueue.mu.Lock()
	turnQueue.editor.setText(turnQueue.editorText() + input.Partial)
	turnQueue.editor.menuClosed = true
	turnQueue.mu.Unlock()
	input.Partial = ""

	c := &keyCapture{input: input, parent: ctx}
	setActiveKeyCapture(c)
	c.run()
}

// StopKeyCapture ends the turn's capture. The line typed but not queued goes back to
// the prompt.
func StopKeyCapture() {
	uiMu.Lock()
	c := activeKeyCapture
	activeKeyCapture = nil
	uiMu.Unlock()
	if c == nil {
		return
	}
	c.pause()
	turnQueue.mu.Lock()
	c.input.Partial = turnQueue.editorText()
	turnQueue.editor.setText("")
	turnQueue.footer = nil
	turnQueue.mu.Unlock()
}
