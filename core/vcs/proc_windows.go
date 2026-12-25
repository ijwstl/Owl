//go:build windows

package vcs

import (
	"os/exec"
	"syscall"
)

// winCreateNoWindow suppresses console window creation for git.exe / svn.exe and any
// grandchild helper processes when Owl desktop is compiled with -H=windowsgui.
const winCreateNoWindow = 0x08000000

func configureVCSProcAttr(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: winCreateNoWindow,
	}
}
