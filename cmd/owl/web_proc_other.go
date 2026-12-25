//go:build !windows

package main

import "os/exec"

func hidePickerWindow(_ *exec.Cmd) {}
