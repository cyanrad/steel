package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// Git Bash puts mingw64/bin/git.exe before cmd/git.exe. Claude's usual
// discovery then looks for Bash one directory too deep and falls back to
// PowerShell. Resolve only this layout and leave explicit shell choices alone.
func claudeEnvironment(env []string) []string {
	ps := os.Getenv("CLAUDE_CODE_USE_POWERSHELL_TOOL")
	if os.Getenv("CLAUDE_CODE_GIT_BASH_PATH") != "" || os.Getenv("CLAUDE_CODE_SHELL") != "" || (ps != "" && ps != "0") {
		return env
	}
	git, err := exec.LookPath("git.exe")
	if err != nil || !filepath.IsAbs(git) {
		return env
	}
	bin := filepath.Dir(git)
	if !strings.EqualFold(filepath.Base(bin), "bin") {
		return env
	}
	prefix := filepath.Dir(bin)
	switch strings.ToLower(filepath.Base(prefix)) {
	case "mingw32", "mingw64", "usr":
		bash := filepath.Join(filepath.Dir(prefix), "bin", "bash.exe")
		if info, err := os.Stat(bash); err == nil && info.Mode().IsRegular() {
			return append(env, "CLAUDE_CODE_GIT_BASH_PATH="+bash)
		}
	}
	return env
}

// exeSuffix is appended to bare CLI names when probing well-known install locations.
const exeSuffix = ".exe"

// createNoWindow prevents Windows from allocating a console window (which steals focus in GlazeWM).
const createNoWindow = 0x08000000

// configureChildProcess suppresses console allocation and window flash when launched from the Windows GUI binary.
func configureChildProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
}

// killProcessTree terminates a CLI process and any child processes so inherited stdout pipes close immediately.
func killProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	configureChildProcess(kill)
	_ = kill.Run()
}
