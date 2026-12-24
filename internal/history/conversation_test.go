package history

import (
	"testing"

	"github.com/azs06/goat/internal/provider"
)

// goat -c without a session file continues main's conversation, never a subagent's.
func TestResumeFromHistorySkipsSubagentConversations(t *testing.T) {
	newWorkspace(t)
	for _, e := range []Entry{
		{Type: "user", Content: "hi", ConversationID: "c-main", Provider: provider.OpenAI},
		{Type: "assistant", Content: "hello", ResponseID: "resp_main", ConversationID: "c-main", Provider: provider.OpenAI},
		{Type: "user", Content: "task", ConversationID: "c-main-sub1", ParentID: "c-main", Provider: provider.OpenAI},
		{Type: "assistant", Content: "done", ResponseID: "resp_sub", ConversationID: "c-main-sub1", ParentID: "c-main", Provider: provider.OpenAI},
	} {
		Record(e)
	}
	response, conversation, err := LatestResumable()
	if err != nil || response != "resp_main" || conversation != "c-main" {
		t.Fatalf("got %q %q %v, want main's response", response, conversation, err)
	}
}
