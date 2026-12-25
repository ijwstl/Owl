//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

const winCreateNoWindowFlag = 0x08000000

func hidePickerWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: winCreateNoWindowFlag,
	}
}
