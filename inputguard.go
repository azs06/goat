package main

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/azs06/goat/internal/terminal"
)

// uiMu guards activeInputGuard and activeKeyCapture, which goroutines other than
// main may look at.
var uiMu sync.Mutex

// activeInputGuard is the guard of the command or turn currently running, if any.
var activeInputGuard *terminal.InputGuard

func currentInputGuard() *terminal.InputGuard {
	uiMu.Lock()
	defer uiMu.Unlock()
	return activeInputGuard
}

func setActiveInputGuard(guard *terminal.InputGuard) {
	uiMu.Lock()
	defer uiMu.Unlock()
	activeInputGuard = guard
}

func runWithInputGuard(cbreak bool, work func() error) error {
	guard, err := terminal.BeginInputGuard(cbreak)
	if err != nil {
		return err
	}
	setActiveInputGuard(guard)
	defer func() {
		setActiveInputGuard(nil)
		if closeErr := guard.Close(); closeErr != nil {
			warnf("failed to restore terminal input state: %v", closeErr)
		}
	}()

	return work()
}

// suspendInputGuard turns terminal echo back on so the user can answer a question in
// the middle of a turn, and returns the function that turns it off again.
func suspendInputGuard() func() {
	resumeSpinner := pauseSpinner()
	capture := currentKeyCapture()
	capture.pause()
	suspended := time.Now()
	guard := currentInputGuard()
	if err := guard.Suspend(); err != nil {
		warnf("failed to restore terminal echo: %v", err)
	}
	return func() {
		inputWaitTotal.Add(int64(time.Since(suspended)))
		if err := guard.Resume(); err != nil {
			warnf("failed to disable terminal echo: %v", err)
		}
		capture.resume()
		resumeSpinner()
	}
}

// inputWaitTotal is the total time spent waiting on the user's answers mid-turn, so
// a tool's elapsed time can leave out how long its approval took. It counts
// nanoseconds.
var inputWaitTotal atomic.Int64
