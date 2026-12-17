//go:build darwin

package terminal

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"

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

func openDarwinPTY() (ptmx *os.File, pts *os.File, err error) {
	ptmx, err = os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	closeMaster := func() { _ = ptmx.Close() }

	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, ptmx.Fd(), unix.TIOCPTYGRANT, 0); errno != 0 {
		closeMaster()
		return nil, nil, errno
	}
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, ptmx.Fd(), unix.TIOCPTYUNLK, 0); errno != 0 {
		closeMaster()
		return nil, nil, errno
	}

	var nameBuf [128]byte
	if _, _, errno := unix.Syscall(
		unix.SYS_IOCTL,
		ptmx.Fd(),
		unix.TIOCPTYGNAME,
		uintptr(unsafe.Pointer(&nameBuf[0])),
	); errno != 0 {
		closeMaster()
		return nil, nil, errno
	}
	nul := bytes.IndexByte(nameBuf[:], 0)
	if nul < 0 {
		nul = len(nameBuf)
	}
	slaveName := string(nameBuf[:nul])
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
		shellBin = "/bin/zsh"
	}
	if _, err := os.Stat(shellBin); err != nil {
		shellBin = "/bin/sh"
	}

	env := append(os.Environ(),
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
		"LANG=en_US.UTF-8",
		"LC_ALL=en_US.UTF-8",
		"PYTHONIOENCODING=utf-8",
	)

	// Prefer native pure-Go PTY for authentic interactive shell behavior (prompts, colors, Ctrl+C, cd).
	if ptmx, pts, err := openDarwinPTY(); err == nil {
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

	// Fallback: interactive pipe-backed shell (works inside restricted sandboxes).
	return startUnixPipeFallback(shellBin, cwd, env)
}

func startUnixPipeFallback(shellBin, cwd string, env []string) (*shellProcess, error) {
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
		_, err := p.writer.Write([]byte{0x03}) // ETX / Ctrl+C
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
