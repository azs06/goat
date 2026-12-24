package agent

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/tools"
	"github.com/azs06/goat/internal/ui"
)

// maxNestedCallsShown is how many of a script's calls are drawn; the rest are counted.
const maxNestedCallsShown = 20

// nestedRenderer draws the calls a run_code script makes, indented under the script's
// own header, while the script runs.
type nestedRenderer struct {
	shown, hidden int
	// sink, when set, gets every call instead of the terminal; it keeps what it shows
	// within its own limits.
	sink Sink
	// inputWait, when set, counts the time the turn waited on the user instead of
	// ui.InputWaitTotal.
	inputWait *atomic.Int64
}

func (r *nestedRenderer) Start(call provider.ToolCall) func(string, error) {
	started, waitedBefore := time.Now(), inputWaited(r.inputWait)
	if r.sink != nil {
		r.sink.ToolStart(call)
		return func(output string, err error) {
			r.sink.ToolResult(call, output, err, time.Since(started)-(inputWaited(r.inputWait)-waitedBefore))
		}
	}
	if r.shown >= maxNestedCallsShown {
		r.hidden++
		return func(string, error) {}
	}
	r.shown++
	width := ui.ToolRenderWidth() - len(ui.NestedIndent)
	r.print(textfmt.Indent(ui.RenderToolHeader(call, width), ui.NestedIndent))
	return func(output string, err error) {
		elapsed := time.Since(started) - (inputWaited(r.inputWait) - waitedBefore)
		first, _, _ := strings.Cut(ui.RenderToolResult(call, output, err, elapsed, width), "\n")
		r.print(ui.NestedIndent + first)
	}
}

// finish notes the calls that were not drawn.
func (r *nestedRenderer) finish() {
	if r.hidden > 0 {
		g := style.Glyphs()
		r.print(ui.NestedIndent + style.Subtle.Render(fmt.Sprintf("%s +%s not shown", g.Ellipsis, textfmt.Plural(r.hidden, "call"))))
	}
}

// print writes a line without drawing over the "Running" spinner.
func (r *nestedRenderer) print(line string) {
	resume := ui.PauseSpinner()
	fmt.Fprintln(ui.ActivityOut, line)
	resume()
}

var _ tools.NestedObserver = (*nestedRenderer)(nil)
