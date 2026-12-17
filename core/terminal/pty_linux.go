//go:build linux || freebsd || openbsd || netbsd

package terminal

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

type shellProcess struct {
	cmd       *exec.Cmd
	shellName string
	reader    io.ReadCloser
	writer    io.WriteCloser
	ptmx      *os.File
	isPTY     bool
	echoInput bool
	pgid      int
}

func openLinuxPTY() (ptmx *os.File, pts *os.File, err error) {
	ptmx, err = os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	closeMaster := func() { _ = ptmx.Close() }

	n, err := unix.IoctlGetInt(int(ptmx.Fd()), unix.TIOCGPTN)
	if err != nil {
		closeMaster()
		return nil, nil, err
	}
	if err := unix.IoctlSetPointerInt(int(ptmx.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		closeMaster()
		return nil, nil, err
	}

	slaveName := fmt.Sprintf("/dev/pts/%d", n)
	pts, err = os.OpenFile(slaveName, os.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		closeMaster()
		return nil, nil, err
	}
	return ptmx, pts, nil
}

func startShellProcess(cwd string, cols, rows int) (*shellProcess, error) {
	shellBin := strings.TrimSpace(os.Getenv("SHELL"))
	if shellBin == "" {
		shellBin = "/bin/bash"
	}
	if _, err := os.Stat(shellBin); err != nil {
		shellBin = "/bin/sh"
	}

	env := append(os.Environ(),
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
		"LANG=C.UTF-8",
		"LC_ALL=C.UTF-8",
		"PYTHONIOENCODING=utf-8",
	)

	if ptmx, pts, err := openLinuxPTY(); err == nil {
		if cols > 0 && rows > 0 {
			_ = unix.IoctlSetWinsize(int(ptmx.Fd()), unix.TIOCSWINSZ, &unix.Winsize{
				Row: uint16(rows),
				Col: uint16(cols),
			})
		}
		cmd := exec.Command(shellBin, "-i")
		cmd.Dir = cwd
		cmd.Env = env
		cmd.Stdin = pts
		cmd.Stdout = pts
		cmd.Stderr = pts
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Setsid:  true,
			Setctty: true,
			Ctty:    0,
		}
		if startErr := cmd.Start(); startErr == nil {
			_ = pts.Close()
			return &shellProcess{
				cmd:       cmd,
				shellName: shellBin,
				reader:    ptmx,
				writer:    ptmx,
				ptmx:      ptmx,
				isPTY:     true,
				echoInput: false,
				pgid:      cmd.Process.Pid,
			}, nil
		}
		_ = pts.Close()
		_ = ptmx.Close()
	}

	cmd := exec.Command(shellBin)
	cmd.Dir = cwd
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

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

	return &shellProcess{
		cmd:       cmd,
		shellName: shellBin,
		reader:    pr,
		writer:    stdin,
		isPTY:     false,
		echoInput: true,
		pgid:      cmd.Process.Pid,
	}, nil
}

func (p *shellProcess) Resize(cols, rows int) error {
	if !p.isPTY || p.ptmx == nil || cols <= 0 || rows <= 0 {
		return nil
	}
	return unix.IoctlSetWinsize(int(p.ptmx.Fd()), unix.TIOCSWINSZ, &unix.Winsize{
		Row: uint16(rows),
		Col: uint16(cols),
	})
}

func (p *shellProcess) Interrupt() error {
	if p.isPTY && p.writer != nil {
		_, err := p.writer.Write([]byte{0x03})
		return err
	}
	if p.pgid > 0 {
		return syscall.Kill(-p.pgid, syscall.SIGINT)
	}
	return nil
}

func (p *shellProcess) Kill() {
	if p.pgid > 0 {
		_ = syscall.Kill(-p.pgid, syscall.SIGKILL)
	}
	if p.writer != nil {
		_ = p.writer.Close()
	}
	if p.reader != nil && any(p.reader) != any(p.writer) {
		_ = p.reader.Close()
	}
}
