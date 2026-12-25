package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os/exec"
	"path"
	"runtime"
	"strings"
	"time"

	owl "github.com/owl-agent/owl"
	"github.com/owl-agent/owl/core/kernel"
)

// runWebServer serves Owl's embedded React SPA together with /api/v1/*, /api/v1/events (SSE),
// and sandboxed /plugins/{id}/* CSP static routes on addr.
func runWebServer(ctx context.Context, addr string, k *kernel.Kernel) error {
	// Enable native OS folder, file & save-file pickers (macOS osascript / Linux zenity / Windows PowerShell) in local web mode too.
	k.SetDirectoryPicker(pickDirectoriesViaOSCommand)
	k.SetFilePicker(pickFilesViaOSCommand)
	k.SetSaveFilePicker(pickSaveFileViaOSCommand)

	distFS := owl.FrontendDistFS()
	spaHandler := newSPAHandler(distFS)
	handler := kernel.NewHTTPMiddleware(k)(spaHandler)

	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		cfg := k.Config.Current()
		fmt.Printf("%s v%s listening on http://%s (data: %s)\n", cfg.AppName, k.AppVersion, addr, k.DataDir)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}

func pickDirectoriesViaOSCommand(ctx context.Context, title string, multiple bool) ([]string, error) {
	if strings.TrimSpace(title) == "" {
		title = "Select Workspace Folder"
	}
	switch runtime.GOOS {
	case "darwin":
		escapedTitle := strings.ReplaceAll(title, `"`, `\"`)
		script := fmt.Sprintf(`set f to choose folder with prompt "%s"
return POSIX path of f`, escapedTitle)
		if multiple {
			script = fmt.Sprintf(`set fs to choose folder with prompt "%s" with multiple selections allowed
set out to ""
repeat with f in fs
  set out to out & (POSIX path of f) & linefeed
end repeat
return out`, escapedTitle)
		}
		cmd := exec.CommandContext(ctx, "osascript", "-e", script)
		var out, errBuf bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errBuf
		if err := cmd.Run(); err != nil {
			// User clicking Cancel in Finder returns exit code 1 with "-128"
			if strings.Contains(errBuf.String(), "-128") {
				return []string{}, nil
			}
			return nil, fmt.Errorf("open macOS Finder dialog: %w", err)
		}
		return splitNonEmptyLines(out.String()), nil

	case "linux":
		args := []string{"--file-selection", "--directory", "--title=" + title}
		if multiple {
			args = append(args, "--multiple", "--separator=\n")
		}
		cmd := exec.CommandContext(ctx, "zenity", args...)
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
				return []string{}, nil
			}
			return nil, fmt.Errorf("open Linux folder dialog (zenity): %w", err)
		}
		return splitNonEmptyLines(out.String()), nil

	case "windows":
		escapedTitle := strings.ReplaceAll(title, "'", "''")
		ps := fmt.Sprintf(`Add-Type -AssemblyName System.Windows.Forms; $d = New-Object System.Windows.Forms.FolderBrowserDialog; $d.Description = '%s'; if ($d.ShowDialog() -eq 'OK') { [Console]::Out.WriteLine($d.SelectedPath) }`, escapedTitle)
		cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-STA", "-Command", ps)
		hidePickerWindow(cmd)
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("open Windows folder dialog: %w", err)
		}
		return splitNonEmptyLines(out.String()), nil

	default:
		return nil, errors.New("native folder picker requires desktop runtime")
	}
}

func pickFilesViaOSCommand(ctx context.Context, title string, multiple bool) ([]string, error) {
	if strings.TrimSpace(title) == "" {
		title = "Select Files"
	}
	switch runtime.GOOS {
	case "darwin":
		escapedTitle := strings.ReplaceAll(title, `"`, `\"`)
		script := fmt.Sprintf(`set f to choose file with prompt "%s"
return POSIX path of f`, escapedTitle)
		if multiple {
			script = fmt.Sprintf(`set fs to choose file with prompt "%s" with multiple selections allowed
set out to ""
repeat with f in fs
  set out to out & (POSIX path of f) & linefeed
end repeat
return out`, escapedTitle)
		}
		cmd := exec.CommandContext(ctx, "osascript", "-e", script)
		var out, errBuf bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errBuf
		if err := cmd.Run(); err != nil {
			if strings.Contains(errBuf.String(), "-128") {
				return []string{}, nil
			}
			return nil, fmt.Errorf("open macOS Finder file dialog: %w", err)
		}
		return splitNonEmptyLines(out.String()), nil

	case "linux":
		args := []string{"--file-selection", "--title=" + title}
		if multiple {
			args = append(args, "--multiple", "--separator=\n")
		}
		cmd := exec.CommandContext(ctx, "zenity", args...)
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
				return []string{}, nil
			}
			return nil, fmt.Errorf("open Linux file dialog (zenity): %w", err)
		}
		return splitNonEmptyLines(out.String()), nil

	case "windows":
		escapedTitle := strings.ReplaceAll(title, "'", "''")
		multiFlag := "$false"
		if multiple {
			multiFlag = "$true"
		}
		ps := fmt.Sprintf(`Add-Type -AssemblyName System.Windows.Forms; $d = New-Object System.Windows.Forms.OpenFileDialog; $d.Title = '%s'; $d.Multiselect = %s; if ($d.ShowDialog() -eq 'OK') { $d.FileNames | ForEach-Object { [Console]::Out.WriteLine($_) } }`, escapedTitle, multiFlag)
		cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-STA", "-Command", ps)
		hidePickerWindow(cmd)
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("open Windows file dialog: %w", err)
		}
		return splitNonEmptyLines(out.String()), nil

	default:
		return nil, errors.New("native file picker requires desktop runtime")
	}
}

func pickSaveFileViaOSCommand(ctx context.Context, title, defaultFilename string) (string, error) {
	if strings.TrimSpace(title) == "" {
		title = "Export File"
	}
	defaultFilename = strings.TrimSpace(defaultFilename)
	switch runtime.GOOS {
	case "darwin":
		escapedTitle := strings.ReplaceAll(title, `"`, `\"`)
		escapedName := strings.ReplaceAll(defaultFilename, `"`, `\"`)
		script := fmt.Sprintf(`set f to choose file name with prompt "%s"`, escapedTitle)
		if escapedName != "" {
			script += fmt.Sprintf(` default name "%s"`, escapedName)
		}
		script += "\nreturn POSIX path of f"
		cmd := exec.CommandContext(ctx, "osascript", "-e", script)
		var out, errBuf bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errBuf
		if err := cmd.Run(); err != nil {
			if strings.Contains(errBuf.String(), "-128") {
				return "", nil
			}
			return "", fmt.Errorf("open macOS Finder save dialog: %w", err)
		}
		return strings.TrimSpace(out.String()), nil

	case "linux":
		args := []string{"--file-selection", "--save", "--confirm-overwrite", "--title=" + title}
		if defaultFilename != "" {
			args = append(args, "--filename="+defaultFilename)
		}
		cmd := exec.CommandContext(ctx, "zenity", args...)
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
				return "", nil
			}
			return "", fmt.Errorf("open Linux save dialog (zenity): %w", err)
		}
		return strings.TrimSpace(out.String()), nil

	case "windows":
		escapedTitle := strings.ReplaceAll(title, "'", "''")
		escapedName := strings.ReplaceAll(defaultFilename, "'", "''")
		ps := fmt.Sprintf(`Add-Type -AssemblyName System.Windows.Forms; $d = New-Object System.Windows.Forms.SaveFileDialog; $d.Title = '%s'; $d.FileName = '%s'; if ($d.ShowDialog() -eq 'OK') { [Console]::Out.WriteLine($d.FileName) }`, escapedTitle, escapedName)
		cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-STA", "-Command", ps)
		hidePickerWindow(cmd)
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("open Windows save dialog: %w", err)
		}
		return strings.TrimSpace(out.String()), nil

	default:
		return "", errors.New("native save dialog requires desktop runtime")
	}
}

func splitNonEmptyLines(s string) []string {
	var paths []string
	for _, line := range strings.Split(s, "\n") {
		p := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if p == "" {
			continue
		}
		if p != "/" && !(len(p) == 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/')) {
			p = strings.TrimRight(p, "/\\")
		}
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths
}

func newSPAHandler(distFS fs.FS) http.Handler {
	fileServer := http.FileServer(http.FS(distFS))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cleanPath := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if cleanPath == "" || cleanPath == "." {
			fileServer.ServeHTTP(w, r)
			return
		}
		if _, err := fs.Stat(distFS, cleanPath); err == nil {
			fileServer.ServeHTTP(w, r)
			return
		}
		// Fallback unknown client-side routes to index.html for SPA navigation.
		indexBytes, err := fs.ReadFile(distFS, "index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(indexBytes)
	})
}
