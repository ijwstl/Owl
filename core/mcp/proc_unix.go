//go:build !windows

package mcp

import (
	"os"
	"os/exec"
	"syscall"
)

func configureSubprocess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func hideProbeWindow(_ *exec.Cmd) {}

func killSubprocessTree(pgid int, proc *os.Process) {
	if pgid > 0 {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}
	if proc != nil {
		_ = proc.Kill()
	}
}
