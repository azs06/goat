package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/tools"
	"github.com/azs06/goat/internal/ui"
	"github.com/openai/openai-go/v3/responses"
)

func TestInputWaitCountsAgainstTheTurn(t *testing.T) {
	var waited atomic.Int64
	waited.Add(int64(time.Second))
	if got := inputWaited(&waited); got != time.Second {
		t.Fatalf("got %s", got)
	}
	before := inputWaited(nil)
	t.Cleanup(func() { ui.InputWaitTotal.Add(-int64(time.Second)) })
	ui.InputWaitTotal.Add(int64(time.Second))
	if got := inputWaited(nil) - before; got != time.Second {
		t.Fatalf("the global counter grew by %s", got)
	}
}

func TestModelReadsTheRestOfAShortenedOutput(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	bashArgs, _ := json.Marshal(map[string]string{"command": "i=1; while [ $i -le 260 ]; do printf 'line-%03d\\n' \"$i\"; i=$((i+1)); done"})
	call := func(id, name, args string) responses.ResponseOutputItemUnion {
		return testutil.OutputItem(t, fmt.Sprintf(`{"type":"function_call","name":%q,"call_id":%q,"arguments":%q}`, name, id, args))
	}
	replies := []*responses.Response{
		{ID: "resp-1", Output: []responses.ResponseOutputItemUnion{call("call-1", "run_bash", string(bashArgs))}},
		{ID: "resp-2", Output: []responses.ResponseOutputItemUnion{call("call-2", "read_output", `{"output":1,"offset":129,"limit":3}`)}},
		{ID: "resp-3", Output: []responses.ResponseOutputItemUnion{
			testutil.OutputItem(t, `{"type":"message","id":"msg-1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Done."}]}`),
		}},
	}
	var sent []string
	stream := func(ctx context.Context, params responses.ResponseNewParams, onText func(string)) (*responses.Response, bool, error) {
		encoded, _ := json.Marshal(params.Input.OfInputItemList)
		sent = append(sent, string(encoded))
		if len(sent) > len(replies) {
			t.Fatalf("unexpected request %d", len(sent))
		}
		return replies[len(sent)-1], false, nil
	}

	if _, err := RunTurn(context.Background(), provider.NewOpenAIWith(nil, stream), "run it", State{}, Options{Model: provider.DefaultOpenAIModel, Effort: provider.DefaultEffort}); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 3 {
		t.Fatalf("expected 3 requests, got %d", len(sent))
	}
	if !strings.Contains(sent[1], "omitted for token safety") || !strings.Contains(sent[1], "read_output with output 1 shows all of it") {
		t.Fatalf("expected the shortened output to say how to read the rest:\n%s", sent[1])
	}
	for _, want := range []string{"Output 1, Bash(", "(lines 129-131 of", "line-128", "line-130", "continue with offset 132"} {
		if !strings.Contains(sent[2], want) {
			t.Errorf("read_output result lacks %q:\n%s", want, sent[2])
		}
	}
	if strings.Contains(sent[2], "line-127") || strings.Contains(sent[2], "shows all of it") {
		t.Errorf("expected only the requested lines and no second note:\n%s", sent[2])
	}
}

// A part of any size the model asks for reaches it whole, so the offset it suggests
// continues exactly after the lines the model saw.
func TestReadOutputPartsAreNeverShortenedAgain(t *testing.T) {
	var lines []string
	for i := 1; i <= 5000; i++ {
		lines = append(lines, fmt.Sprintf("%d", i))
	}
	source := func(int) (string, string, error) { return "Bash(seq)", strings.Join(lines, "\n"), nil }
	out, err := tools.Execute(context.Background(), provider.ToolCall{Name: "read_output", Arguments: `{"output": 1, "limit": 5000}`}, tools.Options{Outputs: source})
	if err != nil {
		t.Fatal(err)
	}
	if shown := ToolOutputForModel("read_output", out); shown != out {
		t.Fatalf("a read_output part was shortened for the model: %d lines, %d chars", strings.Count(out, "\n")+1, len(out))
	}
	if tools.ReadOutputMaxLines+2 > maxToolOutputLinesForModel {
		t.Fatalf("ReadOutputMaxLines (%d) plus its header and footer exceeds the model's line budget (%d)", tools.ReadOutputMaxLines, maxToolOutputLinesForModel)
	}
}

// A shortened result carried into a conversation compacted partway through the turn
// keeps a number read_output can still find.
func TestReadOutputWorksAfterMidTurnCompaction(t *testing.T) {
	chdirForTest(t, t.TempDir())
	previous := history.ActiveConversationID
	t.Cleanup(func() { history.ActiveConversationID = previous })
	history.ActiveConversationID = "c-before"

	bashArgs, _ := json.Marshal(map[string]string{"command": "i=1; while [ $i -le 260 ]; do printf 'line-%03d\\n' \"$i\"; i=$((i+1)); done"})
	call := func(id, name, args string) responses.ResponseOutputItemUnion {
		return testutil.OutputItem(t, fmt.Sprintf(`{"type":"function_call","name":%q,"call_id":%q,"arguments":%q}`, name, id, args))
	}
	var sent []string
	var note string
	stream := func(ctx context.Context, params responses.ResponseNewParams, onText func(string)) (*responses.Response, bool, error) {
		encoded, _ := json.Marshal(params.Input)
		sent = append(sent, string(encoded))
		switch len(sent) {
		case 1:
			return &responses.Response{ID: "resp-1", Output: []responses.ResponseOutputItemUnion{call("call-1", "run_bash", string(bashArgs))}}, false, nil
		case 2:
			// The model asks for the output by the number the carried note gives.
			start := strings.Index(sent[1], "read_output with output ")
			if start < 0 {
				t.Fatalf("expected the carried result to keep its note:\n%s", sent[1])
			}
			fmt.Sscanf(sent[1][start:], "read_output with output %s", &note)
			args := fmt.Sprintf(`{"output":%s,"offset":129,"limit":3}`, note)
			return &responses.Response{ID: "resp-2", Output: []responses.ResponseOutputItemUnion{call("call-2", "read_output", args)}}, false, nil
		default:
			return &responses.Response{ID: "resp-3", Output: []responses.ResponseOutputItemUnion{
				testutil.OutputItem(t, `{"type":"message","id":"msg-1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Done."}]}`),
			}}, false, nil
		}
	}
	compacted := false
	opts := Options{Model: provider.DefaultOpenAIModel, Effort: provider.DefaultEffort,
		// Compacting starts a new conversation, as goat does between tool rounds.
		Compact: func(context.Context) (provider.Conversation, bool) {
			if compacted {
				return provider.Conversation{}, false
			}
			compacted = true
			history.ActiveConversationID = "c-after"
			history.Record(history.Entry{Type: "reset"})
			return provider.Conversation{Provider: provider.OpenAI}, true
		},
	}
	if _, err := RunTurn(context.Background(), provider.NewOpenAIWith(nil, stream), "run it", State{}, opts); err != nil {
		t.Fatal(err)
	}
	if !compacted || len(sent) != 3 {
		t.Fatalf("expected a compaction and 3 requests, got %v and %d", compacted, len(sent))
	}
	for _, want := range []string{"(lines 129-131 of", "line-128", "line-130"} {
		if !strings.Contains(sent[2], want) {
			t.Errorf("read_output after compaction lacks %q:\n%s", want, sent[2])
		}
	}
	if strings.Contains(sent[2], "there is no output") {
		t.Errorf("the carried number no longer finds its output:\n%s", sent[2])
	}
}

func TestOutputNumberIsUniqueUnderConcurrency(t *testing.T) {
	chdirForTest(t, t.TempDir())
	const goroutines, each = 8, 10
	numbers := make(chan int, goroutines*each)
	var wg sync.WaitGroup
	for g := range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			opts := Options{ConversationID: fmt.Sprint("c-", g), ParentID: "c-main"}
			for i := range each {
				response := fmt.Sprintf("r%d-%d", g, i)
				opts.record(history.Entry{Type: "tool_call", ToolName: "read_file", ResponseID: response})
				n, ok := history.RecordOutput(opts.stamp(history.Entry{Type: "tool_output", ToolName: "read_file", Content: response, ResponseID: response, Status: "ok"}), ui.Warnf)
				if !ok {
					t.Error("expected a number")
					return
				}
				// The number names this goroutine's output.
				if _, content, err := toolOutputs(ui.Warnf)(n); err != nil || content != response {
					t.Errorf("output %d: got %q %v, want %q", n, content, err, response)
				}
				numbers <- n
			}
		}()
	}
	wg.Wait()
	close(numbers)
	var got []int
	for n := range numbers {
		got = append(got, n)
	}
	slices.Sort(got)
	for i, n := range got {
		if n != i+1 {
			t.Fatalf("expected the numbers 1 to %d once each, got %v", goroutines*each, got)
		}
	}
	if len(got) != goroutines*each {
		t.Fatalf("got %d numbers", len(got))
	}
}

func TestRunTurnTruncatesLargeRunBashToolOutputForModel(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	command := "i=1; while [ $i -le 260 ]; do printf 'line-%03d\\n' \"$i\"; i=$((i+1)); done"
	argumentsJSON, err := json.Marshal(map[string]string{
		"command": command,
		"workdir": ".",
	})
	if err != nil {
		t.Fatalf("marshal run_bash arguments: %v", err)
	}

	responsesToReturn := []*responses.Response{
		{
			ID: "resp-1",
			Output: []responses.ResponseOutputItemUnion{
				testutil.OutputItem(t, fmt.Sprintf(`{"type":"function_call","name":"run_bash","call_id":"call-1","arguments":%q}`, string(argumentsJSON))),
			},
		},
		{
			ID: "resp-2",
			Output: []responses.ResponseOutputItemUnion{
				testutil.OutputItem(t, `{"type":"message","id":"msg-1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Done."}]}`),
			},
		},
	}

	var receivedParams []responses.ResponseNewParams
	stream := func(ctx context.Context, params responses.ResponseNewParams, onText func(string)) (*responses.Response, bool, error) {
		receivedParams = append(receivedParams, params)
		index := len(receivedParams) - 1
		if index >= len(responsesToReturn) {
			t.Fatalf("unexpected streamed response request %d", index+1)
		}
		return responsesToReturn[index], false, nil
	}

	conv, err := RunTurn(context.Background(), provider.NewOpenAIWith(nil, stream), "run a large bash command", State{}, Options{Model: provider.DefaultOpenAIModel, Effort: provider.DefaultEffort})
	if err != nil {
		t.Fatalf("sendPromptStream returned error: %v", err)
	}
	if conv.Conversation.ResponseID != "resp-2" {
		t.Fatalf("expected resp-2, got %q", conv.Conversation.ResponseID)
	}
	if len(receivedParams) != 2 {
		t.Fatalf("expected 2 streamed response requests, got %d", len(receivedParams))
	}
	if len(receivedParams[1].Input.OfInputItemList) != 1 {
		t.Fatalf("expected one tool output in second request, got %d", len(receivedParams[1].Input.OfInputItemList))
	}

	toolOutputJSON, err := json.Marshal(receivedParams[1].Input.OfInputItemList[0])
	if err != nil {
		t.Fatalf("marshal tool output: %v", err)
	}

	toolOutputText := string(toolOutputJSON)
	if !strings.Contains(toolOutputText, `"call_id":"call-1"`) {
		t.Fatalf("expected second request to include tool output for call-1, got %s", toolOutputJSON)
	}
	if !strings.Contains(toolOutputText, "omitted for token safety") {
		t.Fatalf("expected tool output to be truncated for token safety, got %s", toolOutputJSON)
	}
	if !strings.Contains(toolOutputText, "line-001") || !strings.Contains(toolOutputText, "line-260") {
		t.Fatalf("expected truncated output to preserve the start and end of the command output, got %s", toolOutputJSON)
	}
	if strings.Contains(toolOutputText, "line-130") || strings.Contains(toolOutputText, "line-131") {
		t.Fatalf("expected the middle of the command output to be omitted, got %s", toolOutputJSON)
	}
}
