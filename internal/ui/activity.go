package ui

import (
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"time"

	"github.com/azs06/goat/internal/markdown"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/textfmt"
)

// ActivityOut is where tool calls are shown. A -p run sends them to stderr, so stdout
// holds only the reply.
var ActivityOut io.Writer = os.Stdout

// ToolRenderWidth is the width tool blocks are fitted to. Plain output (pipes, logs,
// NO_COLOR) is never clipped, so logs keep the full command and error text.
func ToolRenderWidth() int {
	if !style.Enabled() {
		return math.MaxInt32
	}
	return TerminalWidth()
}

// NestedIndent goes before the calls a run_code script or a subagent makes, which are
// drawn under the header of the call that started them.
const NestedIndent = "  "

// LogToolCallStart prints the "● Name(args)" header for a tool call. The leading blank
// line separates it from the assistant text or tool block before it.
func LogToolCallStart(toolCall provider.ToolCall) {
	fmt.Fprint(ActivityOut, "\n"+RenderToolHeader(toolCall, ToolRenderWidth())+"\n")
}

// LogToolCallResult prints a finished tool call's result under its header.
func LogToolCallResult(toolCall provider.ToolCall, output string, err error, elapsed time.Duration) {
	fmt.Fprintln(ActivityOut, RenderToolResult(toolCall, output, err, elapsed, ToolRenderWidth()))
}

// PrintModelText shows streamed assistant text. On a color terminal it goes through
// the markdown renderer, which prints each line once it is complete; plain output is
// printed as it arrives. Either way control characters are made visible first (carriage
// returns are dropped), so model text cannot move the cursor, clear the screen or set
// the window title. Lines are printed above the spinner, which stays under them with
// the input line, so where to type never disappears while the reply streams.
func PrintModelText(md *markdown.Stream, text string) {
	text = textfmt.EscapeControls(strings.ReplaceAll(text, "\r", ""))
	if !style.Enabled() || md == nil {
		fmt.Print(text)
		return
	}
	if out := md.Write(text); out != "" {
		RelabelSpinner("Writing")
		PrintAboveSpinner(out)
	}
}
