//go:build !windows

package agent

import (
	"os/exec"
	"syscall"
)

// exeSuffix is appended to bare CLI names when probing well-known install locations.
const exeSuffix = ""

func claudeEnvironment(env []string) []string { return env }

// configureChildProcess starts the child in its own process group so killProcessTree can reach its descendants.
func configureChildProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcessTree terminates a CLI process group so inherited stdout pipes close immediately.
func killProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
}
