package agent

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestClaudeGitBashDiscovery(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Git for Windows")
	file := func(name string) string {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, key := range []string{"CLAUDE_CODE_GIT_BASH_PATH", "CLAUDE_CODE_SHELL", "CLAUDE_CODE_USE_POWERSHELL_TOOL"} {
		t.Setenv(key, "")
	}
	env := []string{"STEEL_WORKDIR=example"}
	t.Setenv("PATH", filepath.Dir(file("mingw64/bin/git.exe")))
	if got := claudeEnvironment(env); !slices.Equal(got, env) {
		t.Fatalf("missing Bash: %v", got)
	}
	bash := file("bin/bash.exe")
	for _, git := range []string{"mingw64/bin/git.exe", "mingw32/bin/git.exe", "usr/bin/git.exe"} {
		t.Setenv("PATH", filepath.Dir(file(git)))
		if got := claudeEnvironment(env); !slices.Equal(got, []string{env[0], "CLAUDE_CODE_GIT_BASH_PATH=" + bash}) {
			t.Errorf("%s: %v", git, got)
		}
	}
	for _, key := range []string{"CLAUDE_CODE_GIT_BASH_PATH", "CLAUDE_CODE_SHELL", "CLAUDE_CODE_USE_POWERSHELL_TOOL"} {
		t.Setenv(key, "1")
		if got := claudeEnvironment(env); !slices.Equal(got, env) {
			t.Errorf("overrode %s: %v", key, got)
		}
		t.Setenv(key, "")
	}
	t.Setenv("PATH", filepath.Dir(file("cmd/git.exe")))
	if got := claudeEnvironment(env); !slices.Equal(got, env) {
		t.Fatalf("normal Windows launch changed: %v", got)
	}
}
