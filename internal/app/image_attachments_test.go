package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/images"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/tools"
)

func TestPromptImagesGoWithTheMessage(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("msg_1").Text("A gradient.").Stop("end_turn", ""))
	cfg := newTestConfig(t, fake.Provider(true))
	sessionSaver = func(string, history.Session) error { return nil }
	t.Cleanup(func() { sessionSaver = history.WriteSession })

	label, err := attachImage(cfg, testutil.WritePNG(t, "", 10, 10), false)
	if err != nil || label != "[image 1]" {
		t.Fatalf("got %q %v", label, err)
	}
	unused, _ := attachImage(cfg, testutil.WritePNG(t, "", 12, 12), false)
	testutil.CaptureStdout(t, func() {
		if err := handleInput(cfg, "what is "+label+"?"); err != nil {
			t.Fatal(err)
		}
	})
	var types []string
	for _, block := range testutil.LastUserBlocks(t, fake.Request(0)) {
		types = append(types, block["type"].(string))
	}
	if strings.Join(types, " ") != "text image" {
		t.Errorf("got %v", types)
	}
	if len(cfg.promptImages) != 0 || len(cfg.lastImages) != 1 || unused != "[image 2]" {
		t.Errorf("the image the message dropped should be let go: %+v %+v", cfg.promptImages, cfg.lastImages)
	}
}

func TestAttachImageNeedsAModelThatSees(t *testing.T) {
	cfg := newTestConfig(t, nil)
	cfg.model = provider.Model{Provider: provider.DeepSeek, ID: "deepseek-v4-pro"}
	if _, err := attachImage(cfg, testutil.WritePNG(t, "", 4, 4), false); err == nil || !strings.Contains(err.Error(), "cannot see images") {
		t.Errorf("got %v", err)
	}
	cfg.model = provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}
	if _, err := attachImage(cfg, []byte("not an image"), false); err == nil {
		t.Error("expected text to be refused")
	}
	if !strings.Contains(imagesStatusText(cfg.model), "read by this model") || !strings.Contains(imagesStatusText(provider.Model{Provider: provider.DeepSeek, ID: "deepseek-v4-pro"}), "not read") {
		t.Error("imagesStatusText")
	}
}

func TestTakePromptImagesKeepsOnlyNamedOrPasted(t *testing.T) {
	cfg := &config{promptImages: []promptImage{
		{label: "[image 1]", image: provider.Image{Path: "a"}},
		{label: "[image 2]", image: provider.Image{Path: "b"}},
		{label: "[image 3]", image: provider.Image{Path: "c"}, always: true},
	}}
	got := takePromptImages(cfg, "compare [image 2] with the other")
	if len(got) != 2 || got[0].Path != "b" || got[1].Path != "c" || cfg.promptImages != nil {
		t.Errorf("got %+v", got)
	}
}

func TestPastedImagePath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "My Shots")
	os.MkdirAll(dir, 0o755)
	path := filepath.Join(dir, "shot (1).png")
	testutil.WritePNG(t, path, 4, 4)
	os.WriteFile(filepath.Join(dir, "fake.png"), []byte("text"), 0o644)

	accepted := []string{path, "'" + path + "'", `"` + path + `"`, "file://" + path, "  " + path + "\t"}
	if filepath.Separator == '/' {
		accepted = append(accepted, strings.NewReplacer(" ", `\ `, "(", `\(`, ")", `\)`).Replace(path))
	}
	for _, text := range accepted {
		if _, ok := pastedImagePath(text); !ok {
			t.Errorf("%q should attach", text)
		}
	}
	for _, text := range []string{"shot.png", path + "\n" + path, filepath.Join(dir, "fake.png"), filepath.Join(dir, "missing.png"), dir, "look at " + path} {
		if _, ok := pastedImagePath(text); ok {
			t.Errorf("%q should stay text", text)
		}
	}
}

func TestStoreImageKeepsItInState(t *testing.T) {
	chdirForTest(t, t.TempDir())
	cfg := &config{model: provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}}
	if _, err := attachImage(cfg, testutil.WritePNG(t, "", 4, 4), true); err != nil {
		t.Fatal(err)
	}
	root := testutil.StatePath(t, "images")
	if !strings.HasPrefix(cfg.promptImages[0].image.Path, root) {
		t.Errorf("stored at %s, want under %s", cfg.promptImages[0].image.Path, root)
	}
}

// When the request after view_image fails and goat compacts and retries, the screenshot
// goes with the results it carries as text; the prompt's own image, which the model
// already had, is not sent again.
func TestRecoveryCarriesTheToolImages(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.WritePNG(t, filepath.Join(workDir, "shot.png"), 4, 4)
	pasted, err := tools.StoreImage(mustPrepare(t, testutil.WritePNG(t, filepath.Join(t.TempDir(), "pasted.png"), 6, 6)))
	if err != nil {
		t.Fatal(err)
	}

	toolRound := &provider.Response{ID: "r1", Stop: provider.StopToolUse, ToolCalls: []provider.ToolCall{{ID: "t1", Name: "view_image", Arguments: `{"path":"shot.png"}`}}, Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}}
	done := &provider.Response{ID: "end", Stop: provider.StopEndTurn, Text: "done", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}}
	p := &testutil.FakeProvider{ProviderName: provider.Anthropic, Summary: "s", Responses: []*provider.Response{toolRound, done}, SendErrs: []error{nil, errors.New("prompt is too long")}}
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, p)

	if err := runPromptWithImages(context.Background(), cfg, "compare these", []provider.Image{pasted}); err != nil {
		t.Fatal(err)
	}
	if first := p.Requests[0]; len(first.UserImages) != 1 || first.UserImages[0] != pasted {
		t.Fatalf("the first request should carry the pasted image: %+v", first.UserImages)
	}
	retry := p.Requests[len(p.Requests)-1]
	if !strings.Contains(retry.UserText, "Result of view_image") || len(retry.UserImages) != 1 || retry.UserImages[0] == pasted || !strings.Contains(retry.UserImages[0].Path, string(filepath.Separator)+"images"+string(filepath.Separator)) {
		t.Fatalf("the retry should carry the screenshot, not the pasted image again: %q %+v", retry.UserText, retry.UserImages)
	}
}

func mustPrepare(t *testing.T, data []byte) images.Prepared {
	t.Helper()
	prepared, err := images.Prepare(data)
	if err != nil {
		t.Fatal(err)
	}
	return prepared
}

func TestPasteCommandAttachesForTheNextMessage(t *testing.T) {
	png := testutil.WritePNG(t, "", 6, 6)
	chdirForTest(t, t.TempDir())
	previous := clipboardImageReader
	clipboardImageReader = func(context.Context) ([]byte, error) { return png, nil }
	t.Cleanup(func() { clipboardImageReader = previous })
	cfg := &config{model: provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}}
	out := testutil.CaptureStdout(t, func() {
		if err := commandPaste(context.Background(), cfg, nil); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "[image 1]") || len(cfg.promptImages) != 1 || !cfg.promptImages[0].always {
		t.Errorf("got %q %+v", out, cfg.promptImages)
	}
	// /paste attaches to the next message even though it does not name the label.
	if images := takePromptImages(cfg, "what is this?"); len(images) != 1 {
		t.Errorf("got %v", images)
	}
	if label, err := (sessionImages{cfg}).PasteClipboard(); err != nil || label != "[image 2]" || cfg.promptImages[0].always {
		t.Errorf("Ctrl-V: %q %v", label, err)
	}
}
