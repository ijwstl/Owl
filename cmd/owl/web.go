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
	// Enable native OS folder & file pickers (Finder via osascript on macOS / zenity on Linux) in local web mode too.
	k.SetDirectoryPicker(pickDirectoriesViaOSCommand)
	k.SetFilePicker(pickFilesViaOSCommand)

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

	default:
		return nil, errors.New("native file picker requires desktop runtime")
	}
}

func splitNonEmptyLines(s string) []string {
	var paths []string
	for _, line := range strings.Split(s, "\n") {
		p := strings.TrimSpace(line)
		p = strings.TrimRight(p, "/")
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
