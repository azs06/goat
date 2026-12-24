package main

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/testutil"
)

func TestCommandCodeMode(t *testing.T) {
	testutil.WithColor(t, false)
	cfg := &config{}
	for _, step := range []struct {
		args []string
		want bool
	}{{nil, true}, {nil, false}, {[]string{"on"}, true}, {[]string{"on"}, true}, {[]string{"off"}, false}} {
		testutil.CaptureStdout(t, func() {
			if err := commandCodeMode(context.Background(), cfg, step.args); err != nil {
				t.Fatal(err)
			}
		})
		if cfg.codeMode != step.want {
			t.Fatalf("/codemode %v: code mode %v, want %v", step.args, cfg.codeMode, step.want)
		}
	}
	if err := commandCodeMode(context.Background(), cfg, []string{"maybe"}); err == nil {
		t.Error("expected an error for an unknown argument")
	}

	cfg.codeMode = true
	if !strings.Contains(strings.Join(footerParts(cfg), " | "), "code mode") {
		t.Error("the footer should show code mode")
	}
}

func TestCodeModeFlagAndEnv(t *testing.T) {
	opts, err := parseCLI([]string{"--codemode", "go"}, io.Discard)
	if err != nil || !opts.codeMode || opts.prompt != "go" {
		t.Fatalf("got %+v %v", opts, err)
	}

	chdirForTest(t, t.TempDir())
	t.Setenv("GOAT_CODEMODE", "1")
	if cfg := loadConfig(cliOptions{}); !cfg.codeMode {
		t.Error("GOAT_CODEMODE=1 should start in code mode")
	}
	t.Setenv("GOAT_CODEMODE", "")
	if cfg := loadConfig(cliOptions{codeMode: true}); !cfg.codeMode {
		t.Error("--codemode should start in code mode")
	}
	if cfg := loadConfig(cliOptions{}); cfg.codeMode {
		t.Error("code mode should be off by default")
	}
}
