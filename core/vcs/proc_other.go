//go:build !windows

package vcs

import "os/exec"

func configureVCSProcAttr(_ *exec.Cmd) {}
