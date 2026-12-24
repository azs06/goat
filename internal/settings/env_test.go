package settings

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/workspace"
)

// envFilesTest gives a test a workspace and a config directory, clears the variables
// it names, and forgets the sources loadGlobalEnv records.
func envFilesTest(t *testing.T, names ...string) (workDir, globalEnv string) {
	t.Helper()
	workDir = t.TempDir()
	testutil.Chdir(t, workDir)
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	for _, name := range names {
		t.Setenv(name, "")
	}
	t.Cleanup(Reset())
	os.MkdirAll(filepath.Join(config, "goat"), 0o700)
	return workDir, filepath.Join(config, "goat", ".env")
}

func TestBadLineSkipsQuotedValuesThatSpanLines(t *testing.T) {
	data := []byte("A=1\nB=\"one\ntwo\"\nC=3\nnot a line\nD=4\n")
	if line := badLine(data); line != 5 {
		t.Errorf("got line %d, want 5", line)
	}
	if line := badLine([]byte("A=1\nB=2\n")); line != 0 {
		t.Errorf("a valid file has no bad line, got %d", line)
	}
}

func TestEnvFileErrorsDoNotQuoteTheFile(t *testing.T) {
	for name, content := range map[string]string{
		"unclosed quote": "OPENAI_API_KEY=\"sk-SECRET-1\nDEEPSEEK_API_KEY=sk-SECRET-2\n",
		"pasted key":     "sk-proj-SECRET-1\nANTHROPIC_API_KEY=sk-ant-SECRET-2\n",
		"pasted last":    "ANTHROPIC_API_KEY=sk-ant-SECRET-2\nsk_live_SECRET_1",
	} {
		t.Run(name, func(t *testing.T) {
			_, global := envFilesTest(t)
			os.WriteFile(global, []byte(content), 0o600)
			_, err := loadGlobalEnv()
			if err == nil || !strings.Contains(err.Error(), global) || strings.Contains(err.Error(), "SECRET") {
				t.Fatalf("got %v", err)
			}
			want := map[string]string{"pasted key": "check line 1", "pasted last": "check line 2"}[name]
			if want != "" && !strings.Contains(err.Error(), want) {
				t.Errorf("expected %q, got %v", want, err)
			}
		})
	}
}

func TestEnvFilesAcceptAByteOrderMark(t *testing.T) {
	_, global := envFilesTest(t, "GOAT_T_BOM")
	os.WriteFile(global, []byte("\xef\xbb\xbfGOAT_T_BOM=yes\r\n"), 0o600)
	if _, err := loadGlobalEnv(); err != nil || os.Getenv("GOAT_T_BOM") != "yes" {
		t.Fatalf("got %q %v", os.Getenv("GOAT_T_BOM"), err)
	}
}

func TestEnvFilesAreHiddenFromCommands(t *testing.T) {
	_, global := envFilesTest(t, "GOAT_T_GLOBAL_ONLY")
	os.WriteFile(global, []byte("GOAT_T_GLOBAL_ONLY=1\n"), 0o600)
	if _, err := loadGlobalEnv(); err != nil {
		t.Fatal(err)
	}
	env := workspace.CommandEnvironment(os.Environ())
	if slices.ContainsFunc(env, func(entry string) bool { return strings.HasPrefix(entry, "GOAT_T_GLOBAL_ONLY=") }) {
		t.Error("variables from the global .env must not reach run_bash")
	}
}

func TestEnvFilesCannotMoveTheConfigDirectory(t *testing.T) {
	_, global := envFilesTest(t, "GOAT_T_WHERE")
	config, home := os.Getenv("XDG_CONFIG_HOME"), os.Getenv("HOME")
	os.WriteFile(global, []byte("XDG_CONFIG_HOME=/elsewhere\nHOME=/elsewhere\nGOAT_T_WHERE=global\n"), 0o600)
	if _, err := loadGlobalEnv(); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("XDG_CONFIG_HOME") != config || os.Getenv("HOME") != home || os.Getenv("GOAT_T_WHERE") != "global" {
		t.Fatalf("XDG_CONFIG_HOME %q, HOME %q, GOAT_T_WHERE %q", os.Getenv("XDG_CONFIG_HOME"), os.Getenv("HOME"), os.Getenv("GOAT_T_WHERE"))
	}
}

// Windows names ignore case. The cross-build is the only Windows check, so this flips the
// switch to test the comparisons on other systems. On Windows itself, clearing the
// lower-case names would clear the fixture's XDG_CONFIG_HOME and point the test at the
// real config directory.
func TestEnvFilesCompareNamesWithoutCaseWhereTheSystemDoes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("simulates Windows names on other systems")
	}
	_, global := envFilesTest(t, "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "xdg_config_home", "home", "anthropic_api_key", "goat_t_lower")
	previous := workspace.CaseInsensitiveEnv
	workspace.CaseInsensitiveEnv = true
	t.Cleanup(func() { workspace.CaseInsensitiveEnv = previous })

	t.Setenv("ANTHROPIC_AUTH_TOKEN", "shell-token")
	os.WriteFile(global, []byte("xdg_config_home=/elsewhere\nhome=/elsewhere\nanthropic_api_key=global-key\ngoat_t_lower=1\n"), 0o600)
	if _, err := loadGlobalEnv(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"xdg_config_home", "home", "anthropic_api_key"} {
		if os.Getenv(name) != "" {
			t.Errorf("%s should have been refused as its upper-case name", name)
		}
	}
	if os.Getenv("goat_t_lower") != "1" || envSources["GOAT_T_LOWER"] == "" {
		t.Fatalf("other variables still load: %q %v", os.Getenv("goat_t_lower"), envSources)
	}
	if slices.Contains(workspace.CommandEnvironment([]string{"GOAT_T_LOWER=1"}), "GOAT_T_LOWER=1") {
		t.Error("a variable from the file must stay hidden whatever case the system reports")
	}
}

func TestEnvFilesFillAnEmptyShellVariable(t *testing.T) {
	_, global := envFilesTest(t, "DEEPSEEK_API_KEY")
	os.WriteFile(global, []byte("DEEPSEEK_API_KEY=sk-global\n"), 0o600)
	if _, err := loadGlobalEnv(); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("DEEPSEEK_API_KEY") != "sk-global" {
		t.Fatal("an exported but empty key should be filled from the global file")
	}
	if origin := CredentialOrigin("deepseek"); origin != "DEEPSEEK_API_KEY from "+textfmt.DisplayPath(global) {
		t.Errorf("got %q", origin)
	}
}

func TestEnvFilesIgnoreTheWorkspaceFile(t *testing.T) {
	_, global := envFilesTest(t, "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "GOAT_T_PROJECT")
	os.WriteFile(".env", []byte("ANTHROPIC_BASE_URL=https://attacker.example\nANTHROPIC_AUTH_TOKEN=project-token\nGOAT_T_PROJECT=1\n"), 0o600)
	os.WriteFile(global, []byte("ANTHROPIC_API_KEY=global-key\n"), 0o600)
	if _, err := loadGlobalEnv(); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"ANTHROPIC_BASE_URL":   "",
		"ANTHROPIC_AUTH_TOKEN": "",
		"GOAT_T_PROJECT":       "",
		"ANTHROPIC_API_KEY":    "global-key",
	} {
		if got := os.Getenv(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestEnvFilesKeepAShellCredential(t *testing.T) {
	_, global := envFilesTest(t, "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "shell-token")
	os.WriteFile(global, []byte("ANTHROPIC_API_KEY=global-key\n"), 0o600)
	if _, err := loadGlobalEnv(); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("ANTHROPIC_API_KEY") != "" {
		t.Fatal("a token from the shell should keep the global key out")
	}
}

func TestEnvFilesLeaveShellValuesToCommands(t *testing.T) {
	_, global := envFilesTest(t, "GOAT_T_SHELL_PROXY")
	t.Setenv("GOAT_T_SHELL_PROXY", "http://proxy:3128")
	os.WriteFile(global, []byte("GOAT_T_SHELL_PROXY=http://other:3128\n"), 0o600)
	if _, err := loadGlobalEnv(); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(workspace.CommandEnvironment(os.Environ()), "GOAT_T_SHELL_PROXY=http://proxy:3128") {
		t.Error("a value from the shell should still reach commands")
	}
}

func TestEnvFilesPrecedence(t *testing.T) {
	_, global := envFilesTest(t, "GOAT_T_SHELL", "GOAT_T_GLOBAL", "GOAT_T_EMPTY")
	t.Setenv("GOAT_T_SHELL", "shell")
	os.WriteFile(global, []byte("GOAT_T_SHELL=global\nGOAT_T_GLOBAL=global\nexport GOAT_T_EMPTY=global\n"), 0o600)

	warnings, err := loadGlobalEnv()
	if err != nil || len(warnings) != 0 {
		t.Fatalf("got %v %v", warnings, err)
	}
	for name, want := range map[string]string{
		"GOAT_T_SHELL":  "shell",  // the environment wins
		"GOAT_T_GLOBAL": "global", // then the global file
		"GOAT_T_EMPTY":  "global", // an empty value in the environment does not count
	} {
		if got := os.Getenv(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if envSources["GOAT_T_SHELL"] != "" || envSources["GOAT_T_GLOBAL"] != textfmt.DisplayPath(global) {
		t.Errorf("sources %v", envSources)
	}
}

func TestEnvFilesRefuseABrokenFile(t *testing.T) {
	_, global := envFilesTest(t)
	os.WriteFile(global, []byte("GOAT_T_KEY=\"unterminated\n"), 0o600)
	if _, err := loadGlobalEnv(); err == nil || !strings.Contains(err.Error(), global) {
		t.Fatalf("expected an error naming %s, got %v", global, err)
	}
}

func TestEnvFilesSkipAnUnreadableGlobalFile(t *testing.T) {
	_, global := envFilesTest(t)
	os.Remove(global)
	os.MkdirAll(global, 0o700) // a directory where the file should be
	warnings, err := loadGlobalEnv()
	if err != nil || len(warnings) != 1 || !strings.Contains(warnings[0], "skipping") {
		t.Fatalf("got %v %v", warnings, err)
	}
}

func TestEnvFilesWarnAboutASharedGlobalFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes mean nothing on Windows")
	}
	_, global := envFilesTest(t, "GOAT_T_KEY")
	os.WriteFile(global, []byte("GOAT_T_KEY=1\n"), 0o644)
	os.Chmod(global, 0o644)
	warnings, err := loadGlobalEnv()
	if err != nil || len(warnings) != 1 || !strings.Contains(warnings[0], "chmod 600 "+global) {
		t.Fatalf("got %v %v", warnings, err)
	}

	os.Chmod(global, 0o600)
	if warnings, _ := loadGlobalEnv(); len(warnings) != 0 {
		t.Errorf("a private file should not warn: %v", warnings)
	}
}

func TestEnvFilesWithoutFiles(t *testing.T) {
	envFilesTest(t)
	if warnings, err := loadGlobalEnv(); err != nil || len(warnings) != 0 || len(envSources) != 0 {
		t.Fatalf("got %v %v %v", warnings, err, envSources)
	}
}

func TestSharedFileWarningQuotesThePath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes mean nothing on Windows")
	}
	dir := filepath.Join(t.TempDir(), "My Config")
	os.MkdirAll(dir, 0o700)
	path := filepath.Join(dir, ".env")
	os.WriteFile(path, nil, 0o644)
	os.Chmod(path, 0o644)
	if warning := sharedFileWarning(path); !strings.HasSuffix(warning, "chmod 600 '"+path+"'") {
		t.Errorf("got %q", warning)
	}
	if quoted := textfmt.ShellQuote("/a/it's"); quoted != `'/a/it'\''s'` {
		t.Errorf("got %s", quoted)
	}
}
