package ui

import (
	"context"
	"testing"
	"time"

	"github.com/azs06/goat/internal/terminal"
	"github.com/azs06/goat/internal/testutil"
)

func TestActiveTerminalStateIsSafeToShare(t *testing.T) {
	savedCapture, savedGuard := currentKeyCapture(), currentInputGuard()
	t.Cleanup(func() {
		setActiveKeyCapture(savedCapture)
		setActiveInputGuard(savedGuard)
	})
	capture, guard := &keyCapture{}, &terminal.InputGuard{}
	testutil.Hammer(
		func(i int) {
			if i%2 == 0 {
				setActiveKeyCapture(capture)
			} else {
				setActiveKeyCapture(nil)
			}
		},
		func(i int) {
			if i%2 == 0 {
				setActiveInputGuard(guard)
			} else {
				setActiveInputGuard(nil)
			}
		},
		func(int) { _ = currentKeyCapture() },
		func(int) { _ = currentInputGuard() },
	)
}

func TestAutoApproveIsSafeToShare(t *testing.T) {
	approver := &Approver{}
	testutil.Hammer(
		func(i int) { approver.AutoApprove.Store(i%2 == 0) },
		func(int) { _ = approver.Approve(context.Background(), "ls", ".") },
	)
	approver.AutoApprove.Store(true)
	if err := approver.Approve(context.Background(), "ls", "."); err != nil {
		t.Fatalf("expected auto-approval, got %v", err)
	}
}

func TestInputWaitTotalIsSafeToShare(t *testing.T) {
	before := InputWaitTotal.Load()
	testutil.Hammer(
		func(int) { InputWaitTotal.Add(int64(time.Microsecond)) },
		func(int) { _ = time.Duration(InputWaitTotal.Load()) },
	)
	if got := InputWaitTotal.Load() - before; got != int64(800*time.Microsecond) {
		t.Fatalf("expected 800µs added, got %s", time.Duration(got))
	}
}
