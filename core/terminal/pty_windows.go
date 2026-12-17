//go:build windows

package terminal

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

const createNewProcessGroupFlag = 0x00000200

type shellProcess struct {
	cmd       *exec.Cmd
	shellName string
	reader    io.ReadCloser
	writer    io.WriteCloser
	isPTY     bool
	echoInput bool
	pid       int
}

func startShellProcess(cwd string, _, _ int) (*shellProcess, error) {
	var (
		cmd       *exec.Cmd
		shellName string
		initCmd   string
	)

	// Prefer PowerShell 7 (pwsh) or Windows PowerShell 5.1 with full UTF-8 codepage & stream setup
	// so Chinese paths, Chinese IME input, and native command output never garble on Windows.
	if pwsh, err := exec.LookPath("pwsh.exe"); err == nil {
		shellName = "pwsh"
		cmd = exec.Command(pwsh, "-NoLogo", "-NoProfile", "-NoExit", "-Command", "-")
		initCmd = "chcp 65001 > $null; [Console]::InputEncoding = [System.Text.UTF8Encoding]::new($false); [Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false); $OutputEncoding = [System.Text.UTF8Encoding]::new($false)\r\n"
	} else if ps, err := exec.LookPath("powershell.exe"); err == nil {
		shellName = "powershell"
		cmd = exec.Command(ps, "-NoLogo", "-NoProfile", "-NoExit", "-Command", "-")
		initCmd = "chcp 65001 > $null; [Console]::InputEncoding = [System.Text.UTF8Encoding]::new($false); [Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false); $OutputEncoding = [System.Text.UTF8Encoding]::new($false)\r\n"
	} else {
		shellName = "cmd.exe"
		cmd = exec.Command("cmd.exe", "/Q", "/K", "chcp 65001 >nul")
	}

	cmd.Dir = cwd
	cmd.Env = append(os.Environ(),
		"PYTHONIOENCODING=utf-8",
		"LANG=zh_CN.UTF-8",
		"LC_ALL=zh_CN.UTF-8",
		"TERM=xterm-256color",
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNewProcessGroupFlag,
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("terminal: stdin pipe: %w", err)
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("terminal: output pipe: %w", err)
	}
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = pr.Close()
		_ = pw.Close()
		return nil, fmt.Errorf("terminal: start shell: %w", err)
	}
	_ = pw.Close()

	if initCmd != "" {
		_, _ = io.WriteString(stdin, initCmd)
	}

	return &shellProcess{
		cmd:       cmd,
		shellName: shellName,
		reader:    pr,
		writer:    stdin,
		isPTY:     false,
		echoInput: true,
		pid:       cmd.Process.Pid,
	}, nil
}

func (p *shellProcess) Resize(_, _ int) error { return nil }

func (p *shellProcess) Interrupt() error {
	if p.writer != nil {
		_, err := p.writer.Write([]byte{0x03})
		return err
	}
	return nil
}

func (p *shellProcess) Kill() {
	if p.pid > 0 {
		killCmd := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(p.pid))
		killCmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		_ = killCmd.Run()
	}
	if p.writer != nil {
		_ = p.writer.Close()
	}
	if p.reader != nil {
		_ = p.reader.Close()
	}
}
