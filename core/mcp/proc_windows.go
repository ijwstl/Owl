//go:build windows

package mcp

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

func configureSubprocess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

func hideProbeWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

func killSubprocessTree(pgid int, proc *os.Process) {
	if pgid > 0 {
		killCmd := exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(pgid))
		killCmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		_ = killCmd.Run()
	}
	if proc != nil {
		_ = proc.Kill()
	}
}
