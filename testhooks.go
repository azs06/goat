package main

import (
	"context"
	"strings"

	"github.com/azs06/goat/internal/settings"
	"github.com/azs06/goat/internal/style"
)

// The functions here are for tests, of this package and of those that use it: they set
// up and look at the queue, the line being typed and the theme, which goat's own code
// reaches only through the rest of the package.

// testingT is what they need of a *testing.T, so that goat does not import testing.
type testingT interface {
	Helper()
	Cleanup(func())
	Setenv(key, value string)
}

// resetQueueForTest empties the queue and forgets all that was set on it, now and when
// the test ends.
func resetQueueForTest(t testingT) {
	t.Helper()
	reset := func() {
		turnQueue.mu.Lock()
		turnQueue.items = nil
		turnQueue.editor = promptEditor{}
		turnQueue.capturing = false
		turnQueue.footer = nil
		turnQueue.openAgents = false
		turnQueue.emptyHint = ""
		turnQueue.midTurn = false
		turnQueue.status = ""
		turnQueue.mu.Unlock()
		for len(lineQueued) > 0 {
			<-lineQueued
		}
	}
	reset()
	t.Cleanup(reset)
}

// typeForTest types text under the spinner, a key for each character.
func typeForTest(text string) {
	for _, r := range text {
		queueKey(string(r))
	}
}

// queueForTest queues lines all at once and wakes whoever waits for one.
func queueForTest(lines ...string) {
	turnQueue.mu.Lock()
	turnQueue.items = append(turnQueue.items, lines...)
	turnQueue.mu.Unlock()
	nudgeLineQueued()
}

// queuedForTest returns the queued lines.
func queuedForTest() []string {
	turnQueue.mu.Lock()
	defer turnQueue.mu.Unlock()
	return append([]string(nil), turnQueue.items...)
}

// setDraftForTest makes text the line being typed under the spinner.
func setDraftForTest(text string) {
	turnQueue.mu.Lock()
	defer turnQueue.mu.Unlock()
	turnQueue.editor.setText(text)
}

// draftForTest returns the line being typed under the spinner.
func draftForTest() string {
	turnQueue.mu.Lock()
	defer turnQueue.mu.Unlock()
	return turnQueue.editorText()
}

// queueHintForTest returns the hint setQueueHint set for the empty input line.
func queueHintForTest() string {
	turnQueue.mu.Lock()
	defer turnQueue.mu.Unlock()
	return turnQueue.emptyHint
}

// turnFrameForTest returns the block under the spinner as it is drawn while keys are
// captured, without its colors.
func turnFrameForTest(width, rows int) string {
	capture := func(on bool) bool {
		turnQueue.mu.Lock()
		defer turnQueue.mu.Unlock()
		previous := turnQueue.capturing
		turnQueue.capturing = on
		return previous
	}
	defer capture(capture(true))
	lines, _, _ := turnFrameLines(width, rows)
	return style.StripANSI(strings.Join(lines, "\n"))
}

// captureKeysForTest makes goat believe that a turn's keys are being captured from
// input, which may be nil, until the test ends. Nothing is read from it until a question
// asked mid-turn has been answered.
func captureKeysForTest(t testingT, input *lineReader) {
	t.Helper()
	previous := currentKeyCapture()
	capture := &keyCapture{}
	if input != nil {
		capture = &keyCapture{input: input, parent: context.Background()}
	}
	setActiveKeyCapture(capture)
	t.Cleanup(func() { setActiveKeyCapture(previous) })
}

// editWithoutTerminalForTest lets editPrompt run without a terminal until the test ends.
func editWithoutTerminalForTest(t testingT) {
	t.Helper()
	previous := enterCbreak
	enterCbreak = func() (func(), error) { return func() {}, nil }
	t.Cleanup(func() { enterCbreak = previous })
}

// isolateThemeForTest keeps the theme and what the test reads from config.json to the
// test.
func isolateThemeForTest(t testingT) {
	t.Helper()
	t.Cleanup(settings.Reset())
	previousInUse, previousFiles := themeInUse, themeFiles
	themeInUse, themeFiles = "", nil
	t.Cleanup(func() {
		themeInUse, themeFiles = previousInUse, previousFiles
		style.Use(style.Default())
	})
	t.Setenv("GOAT_THEME", "")
	t.Setenv("GOAT_CODEMODE", "")
}
