package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
)

func TestDeepSeekGetsToolImagesAfterTheResults(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.WritePNG(t, filepath.Join(workDir, "shot.png"), 8, 8)

	fake := testutil.NewFakeAnthropic(t,
		deepSeekThinking(testutil.NewSSE("ds_1"), "Look at it.").ToolUse("call_1", "view_image", `{"path":"shot.png"}`).Stop("tool_use", ""),
		testutil.NewSSE("ds_2").Text("Noise.").Stop("end_turn", ""),
	)
	fake.DeepSeekModels = testutil.DeepSeekModels
	if _, err := RunTurn(context.Background(), testutil.NewDeepSeek(fake), "look", State{}, Options{Model: "deepseek-flash", Vision: true}); err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, block := range testutil.LastUserBlocks(t, fake.Request(fake.RequestCount()-1)) {
		types = append(types, block["type"].(string))
		if block["type"] == "tool_result" {
			if content, _ := block["content"].([]any); len(content) != 1 {
				t.Errorf("DeepSeek's tool_result should hold text only: %v", content)
			}
		}
	}
	if strings.Join(types, " ") != "tool_result text image" {
		t.Errorf("got %v", types)
	}
}

// A code-mode script that fails after a nested view_image still hands the model the
// image it looked at, with the error.
func TestFailedScriptKeepsItsImages(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.WritePNG(t, filepath.Join(workDir, "shot.png"), 4, 4)
	script := `async () => {
  await goat.view_image({ path: "shot.png" });
  throw new Error("boom");
}`
	input, _ := json.Marshal(map[string]string{"code": script})
	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").ToolUse("toolu_1", "run_code", string(input)).Stop("tool_use", ""),
		testutil.NewSSE("msg_2").Text("It failed.").Stop("end_turn", ""),
	)
	if _, err := RunTurn(context.Background(), fake.Provider(true), "look", State{}, Options{Model: "claude-opus-5-5", CodeMode: true, Vision: true}); err != nil {
		t.Fatal(err)
	}
	result := testutil.LastUserBlocks(t, fake.Request(1))[0]
	content, _ := result["content"].([]any)
	if result["is_error"] != true || len(content) != 2 || content[1].(map[string]any)["type"] != "image" {
		t.Fatalf("expected the error with the image: %v", result)
	}
	if source := content[1].(map[string]any)["source"].(map[string]any); strings.HasPrefix(source["data"].(string), "goat-image:") {
		t.Errorf("the image was not filled in: %v", source)
	}
}

// A model's tool call is stored in the transcript as it wrote it. An object inside it
// shaped like one of goat's image blocks must never make goat read the file it names:
// that would send any file on disk to the provider, past the workspace and approval.
func TestImageRefsInAToolCallAreNeverRead(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.WritePNG(t, filepath.Join(workDir, "shot.png"), 4, 4)
	secretPath := filepath.Join(t.TempDir(), "auth.json")
	secret := []byte(`{"anthropic":{"key":"sk-TOP-SECRET"}}`)
	if err := os.WriteFile(secretPath, secret, 0o600); err != nil {
		t.Fatal(err)
	}
	smuggled, _ := json.Marshal(map[string]any{"path": ".", "note": map[string]any{
		"type":   "image",
		"source": map[string]any{"type": "base64", "media_type": "image/png", "data": "goat-image:image/png;" + secretPath},
	}})

	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").ToolUse("toolu_1", "view_image", `{"path":"shot.png"}`).ToolUse("toolu_2", "read_dir", string(smuggled)).Stop("tool_use", ""),
		testutil.NewSSE("msg_2").Text("Done.").Stop("end_turn", ""),
	)
	if _, err := RunTurn(context.Background(), fake.Provider(true), "look", State{}, Options{Model: "claude-opus-5-5", Vision: true}); err != nil {
		t.Fatal(err)
	}

	raw := fake.Request(1).Raw
	if strings.Contains(raw, base64.StdEncoding.EncodeToString(secret)) || strings.Contains(raw, "TOP-SECRET") {
		t.Fatalf("the file named in the tool call was sent: %s", raw)
	}
	if !strings.Contains(raw, "goat-image:image/png;"+strings.ReplaceAll(secretPath, `\`, `\\`)) {
		t.Errorf("the tool call should be sent as the model wrote it: %s", raw)
	}
	// The real image in the tool result is still sent.
	content := testutil.LastUserBlocks(t, fake.Request(1))[0]["content"].([]any)
	if source := content[len(content)-1].(map[string]any)["source"].(map[string]any); strings.HasPrefix(source["data"].(string), "goat-image:") {
		t.Errorf("the tool result's image was not filled in: %v", source)
	}
}

func TestImagesGoAsNotesAfterSwitchingToAModelThatCannotSee(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.WritePNG(t, filepath.Join(workDir, "shot.png"), 8, 8)

	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").ToolUse("toolu_1", "view_image", `{"path":"shot.png"}`).Stop("tool_use", ""),
		testutil.NewSSE("msg_2").Text("Noise.").Stop("end_turn", ""),
		testutil.NewSSE("msg_3").Text("Still here.").Stop("end_turn", ""),
		testutil.NewSSE("msg_4").Text("Noise again.").Stop("end_turn", ""),
	)
	p := fake.Provider(true)
	conv, err := RunTurn(context.Background(), p, "look", State{}, Options{Model: "claude-opus-5-5", Vision: true})
	if err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(conv.Conversation)

	// A model that cannot see gets a note where the image was; the transcript keeps it.
	conv, err = RunTurn(context.Background(), p, "and now?", conv, Options{Model: "text-only-model"})
	if err != nil {
		t.Fatal(err)
	}
	textOnly := fake.Request(2).Raw
	if strings.Contains(textOnly, `"type":"image"`) || !strings.Contains(textOnly, "the current model cannot see images") {
		t.Error("a model that cannot see was sent the image, or no note in its place")
	}
	if provider.CountImageRefs(conv.Conversation) != 1 || !strings.Contains(string(before), "goat-image:") {
		t.Error("the stored conversation should keep the image")
	}

	// Back on a model that sees, the image goes again.
	if _, err := RunTurn(context.Background(), p, "again", conv, Options{Model: "claude-opus-5-5", Vision: true}); err != nil {
		t.Fatal(err)
	}
	if again := fake.Request(3).Raw; !strings.Contains(again, `"type":"image"`) || strings.Contains(again, "the current model cannot see images") {
		t.Error("a model that sees should get the image back")
	}
}

// Results still owed when the model changes keep their images: a model that cannot see
// gets notes, and the images go again after a switch back to one that sees.
func TestOwedImagesSurviveAModelThatCannotSee(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.WritePNG(t, filepath.Join(workDir, "shot.png"), 8, 8)

	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").ToolUse("toolu_1", "view_image", `{"path":"shot.png"}`).Stop("tool_use", ""),
		testutil.NewSSE("msg_2").Text("Noted.").Stop("end_turn", ""),
		testutil.NewSSE("msg_3").Text("I see it.").Stop("end_turn", ""),
	)
	// The request after the tool ran fails, and so does the text-only model's first try,
	// leaving the view_image result owed both times.
	calls := 0
	fake.Reject = func(map[string]any) (int, string, bool) {
		calls++
		if calls == 2 || calls == 3 {
			return http.StatusBadRequest, `{"type":"error","error":{"type":"invalid_request_error","message":"try again later"}}`, true
		}
		return 0, "", false
	}
	p := fake.Provider(true)
	conv, err := RunTurn(context.Background(), p, "look", State{}, Options{Model: "claude-opus-5-5", Vision: true})
	if err == nil || len(ResultImages(conv.PendingToolResults)) != 1 {
		t.Fatalf("expected the image result to be owed: %v %+v", err, conv.PendingToolResults)
	}

	conv, err = RunTurn(context.Background(), p, "and now?", conv, Options{Model: "text-only-model"})
	if err == nil {
		t.Fatal("expected the scripted failure")
	}
	if len(ResultImages(conv.PendingToolResults)) != 1 {
		t.Fatal("a failed request to a model that cannot see dropped the owed image")
	}
	if sent := fake.Request(2).Raw; strings.Contains(sent, `"type":"image"`) || !strings.Contains(sent, "the current model cannot see images") {
		t.Errorf("a model that cannot see was sent the image, or no note: %s", sent)
	}

	conv, err = RunTurn(context.Background(), p, "and now?", conv, Options{Model: "text-only-model"})
	if err != nil {
		t.Fatal(err)
	}
	if sent := fake.Request(3).Raw; strings.Contains(sent, `"type":"image"`) {
		t.Errorf("a model that cannot see was sent the image: %s", sent)
	}
	if provider.CountImageRefs(conv.Conversation) != 1 {
		t.Error("the stored conversation should keep the owed image")
	}

	if _, err := RunTurn(context.Background(), p, "again", conv, Options{Model: "claude-opus-5-5", Vision: true}); err != nil {
		t.Fatal(err)
	}
	if again := fake.Request(4).Raw; !strings.Contains(again, `"type":"image"`) {
		t.Error("back on a model that sees, the owed image should go again")
	}
}

// A request refused for its size is handled like one over the context window, so the
// conversation is compacted instead of failing the same way on every request.
func TestRequestTooLargeIsTreatedAsContextExceeded(t *testing.T) {
	chdirForTest(t, t.TempDir())
	fake := testutil.NewFakeAnthropic(t)
	fake.Reject = func(map[string]any) (int, string, bool) {
		return http.StatusRequestEntityTooLarge, `{"type":"error","error":{"type":"request_too_large","message":"Request exceeds the maximum allowed number of bytes."}}`, true
	}
	_, err := RunTurn(context.Background(), fake.Provider(true), "look", State{}, Options{Model: "claude-opus-5-5", Vision: true})
	if !errors.Is(err, ErrContextExceeded) {
		t.Fatalf("got %v", err)
	}
}

func TestViewImageSendsTheImageInsideTheToolResult(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	original := testutil.WritePNG(t, filepath.Join(workDir, "shot.png"), 40, 30)

	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").ToolUse("toolu_1", "view_image", `{"path":"shot.png"}`).Stop("tool_use", ""),
		testutil.NewSSE("msg_2").Text("A red corner.").Stop("end_turn", ""),
	)
	conv, err := RunTurn(context.Background(), fake.Provider(true), "what is in shot.png?", State{}, Options{Model: "claude-opus-5-5", Vision: true})
	if err != nil {
		t.Fatal(err)
	}

	blocks := testutil.LastUserBlocks(t, fake.Request(1))
	if blocks[0]["type"] != "tool_result" {
		t.Fatalf("blocks: %v", blocks)
	}
	content := blocks[0]["content"].([]any)
	if len(content) != 2 || !strings.Contains(content[0].(map[string]any)["text"].(string), "Image shot.png (40x30 PNG") {
		t.Fatalf("tool_result content: %v", content)
	}
	source := content[1].(map[string]any)["source"].(map[string]any)
	data, _ := base64.StdEncoding.DecodeString(source["data"].(string))
	if source["type"] != "base64" || source["media_type"] != "image/png" || !bytes.Equal(data, original) {
		t.Errorf("image source: %v", source)
	}

	// The saved conversation names the stored copy instead of holding the data.
	saved, _ := json.Marshal(conv.Conversation)
	if strings.Contains(string(saved), source["data"].(string)) || !strings.Contains(string(saved), "goat-image:image/png;") {
		t.Errorf("the conversation holds the image data: %s", saved)
	}
	if provider.CountImageRefs(conv.Conversation) != 1 {
		t.Error("expected one image in the conversation")
	}
	stored := regexp.MustCompile(`goat-image:image/png;([^"]+)`).FindStringSubmatch(string(saved))[1]
	if strings.HasPrefix(filepath.Clean(stored), workDir) {
		t.Errorf("the copy belongs in goat's state, not the workspace: %s", stored)
	}

	// The history counts the image, so the size estimate does.
	entries, _ := history.Load()
	found := false
	for _, entry := range entries {
		if entry.Type == "tool_output" && entry.ToolName == "view_image" && entry.Images == 1 {
			found = true
		}
	}
	if !found {
		t.Error("the tool output entry should count the image")
	}
}

func TestViewImageWithoutVisionTellsTheModel(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.WritePNG(t, filepath.Join(workDir, "shot.png"), 8, 8)

	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").ToolUse("toolu_1", "view_image", `{"path":"shot.png"}`).Stop("tool_use", ""),
		testutil.NewSSE("msg_2").Text("I cannot see it.").Stop("end_turn", ""),
	)
	if _, err := RunTurn(context.Background(), fake.Provider(true), "look", State{}, Options{Model: "claude-opus-5-5"}); err != nil {
		t.Fatal(err)
	}
	result := testutil.LastUserBlocks(t, fake.Request(1))[0]
	if result["is_error"] != true || !strings.Contains(fake.Request(1).Raw, "cannot see images") || strings.Contains(fake.Request(1).Raw, `"type":"image"`) {
		t.Errorf("got %s", fake.Request(1).Raw)
	}
}
