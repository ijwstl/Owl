//go:build windows

package acp

import (
	"os/exec"
	"strconv"
	"syscall"
)

const createNewProcessGroupFlag = 0x00000200

func configureACPProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNewProcessGroupFlag,
	}
}

func killACPProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	killCmd := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	killCmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = killCmd.Run()
}
