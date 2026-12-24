package ui

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/testutil"
)

func TestBashApproverAnswers(t *testing.T) {
	approver := &Approver{Input: NewLineReader(strings.NewReader("y\nn\nplease use make instead\na\n")), Interactive: true}

	if err := approver.Approve(context.Background(), "ls", "."); err != nil {
		t.Fatalf("expected yes to approve, got %v", err)
	}
	if err := approver.Approve(context.Background(), "rm -rf build", "."); !errors.Is(err, ErrDeclined) {
		t.Fatalf("expected no to decline, got %v", err)
	}
	err := approver.Approve(context.Background(), "go build", ".")
	if !errors.Is(err, ErrDeclined) || !strings.Contains(err.Error(), "please use make instead") {
		t.Fatalf("expected feedback to decline with the message, got %v", err)
	}
	if err := approver.Approve(context.Background(), "ls", "."); err != nil || !approver.AutoApprove.Load() {
		t.Fatalf("expected always to approve and stick, got %v (auto=%v)", err, approver.AutoApprove.Load())
	}
	if err := approver.Approve(context.Background(), "ls", "."); err != nil {
		t.Fatalf("expected auto approval without reading input, got %v", err)
	}
}

func TestBashApproverDeclinesWhenInputCloses(t *testing.T) {
	approver := &Approver{Input: NewLineReader(strings.NewReader("")), Interactive: true}
	if err := approver.Approve(context.Background(), "ls", "."); !errors.Is(err, ErrDeclined) {
		t.Fatalf("expected closed input to decline, got %v", err)
	}
}

func TestBashApproverDeclinesWithoutTerminalAndLeavesInputAlone(t *testing.T) {
	input := NewLineReader(strings.NewReader("next scripted prompt\n"))
	approver := &Approver{Input: input}

	err := approver.Approve(context.Background(), "ls", ".")
	if !errors.Is(err, ErrDeclined) || !strings.Contains(err.Error(), "GOAT_AUTO_APPROVE_BASH") {
		t.Fatalf("expected a non-interactive decline, got %v", err)
	}
	if line, err := input.ReadLine(context.Background()); err != nil || line != "next scripted prompt" {
		t.Fatalf("expected the next prompt to remain unread, got %q (%v)", line, err)
	}
}

func TestConfigDirCommandsAlwaysAsk(t *testing.T) {
	cfg := "/srv/cfg"
	if runtime.GOOS == "windows" {
		cfg = `C:\srv\cfg`
	}
	t.Setenv("XDG_CONFIG_HOME", cfg)
	approver := &Approver{}
	approver.AutoApprove.Store(true)
	for _, command := range []string{
		"cat ~/.config/goat/.env",
		"cat $HOME/.config/goat/.env",
		`type %USERPROFILE%\.config\goat\.env`,
		"cat $XDG_CONFIG_HOME/goat/.env",
		"ls " + filepath.Join(cfg, "goat"),
		"ls " + filepath.ToSlash(filepath.Join(cfg, "goat")),
	} {
		if err := approver.Approve(context.Background(), command, "."); err == nil || !strings.Contains(err.Error(), "API keys") {
			t.Errorf("%q: expected the command to need approval, got %v", command, err)
		}
	}
	if err := approver.Approve(context.Background(), "go test ./...", "."); err != nil {
		t.Errorf("an ordinary command should still run: %v", err)
	}
}

func TestConfigDirCommandsAlwaysAskFromNearby(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	approver := &Approver{}
	approver.AutoApprove.Store(true)
	for _, run := range []struct{ command, workdir string }{
		{"cat .env", filepath.Join(home, ".config", "goat")},
		{"cat goat/.env", filepath.Join(home, ".config")},
		{"cat ~/.config//goat/.env", "."},
		{"cat ~/.config/./goat/.env", "."},
	} {
		if err := approver.Approve(context.Background(), run.command, run.workdir); err == nil {
			t.Errorf("%q in %s: expected the command to need approval", run.command, run.workdir)
		}
	}
	if err := approver.Approve(context.Background(), "cat .env", t.TempDir()); err != nil {
		t.Errorf("a project's own .env is not goat's: %v", err)
	}
}

func TestRenderApprovalCard(t *testing.T) {
	testutil.WithColor(t, true)
	raw := renderApprovalCard("echo hi\nrm -rf \x1b[2Jbuild", "sub dir", 80)
	if strings.Contains(raw, "\x1b[2J") {
		t.Errorf("command escape reached the terminal: %q", raw)
	}
	card := style.StripANSI(raw)
	for _, want := range []string{"╭─ Run command?", "in sub dir", "│ echo hi", "│ rm -rf \\x1b[2Jbuild", "[y]es · [n]o · [a]lways", "❯ "} {
		if !strings.Contains(card, want) {
			t.Errorf("card missing %q:\n%s", want, card)
		}
	}
}

func TestRenderApprovalCardWrapsLongCommands(t *testing.T) {
	testutil.WithColor(t, true)
	card := style.StripANSI(renderApprovalCard("echo "+strings.Repeat("x", 120), ".", 50))
	lines := strings.Split(card, "\n")
	joined := ""
	for _, line := range lines[2 : len(lines)-1] {
		if !strings.HasPrefix(line, "│ ") || style.VisibleWidth(line) > 49 {
			t.Errorf("row not framed or too wide: %q", line)
		}
		joined += strings.TrimPrefix(line, "│ ")
	}
	if joined != "echo "+strings.Repeat("x", 120) {
		t.Errorf("command not shown in full: %q", joined)
	}
}

func TestStateDirCommandsAlwaysAsk(t *testing.T) {
	approver := &Approver{}
	approver.AutoApprove.Store(true)
	if err := approver.Approve(context.Background(), "ls", "."); err != nil {
		t.Fatalf("expected an ordinary command to run, got %v", err)
	}
	if err := approver.Approve(context.Background(), "rm -rf .goat/snapshots", "."); err == nil {
		t.Fatal("expected a command touching .goat to need approval")
	}
}
