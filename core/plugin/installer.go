package plugin

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxPluginArchiveBytes = 32 * 1024 * 1024
	maxPluginFilesCount   = 1000
)

// InstallFromDirectory validates and copies a local plugin folder (containing plugin.json)
// into <pluginsDir>/<plugin_id>, persists it to SQLite, and activates it live.
func (m *Manager) InstallFromDirectory(ctx context.Context, srcDir string) (*PluginRecord, error) {
	if ctx == nil {
		ctx = m.appCtx
	}
	srcDir = strings.TrimSpace(srcDir)
	if srcDir == "" {
		return nil, errors.New("plugin: source directory is required")
	}
	if m.pluginsDir == "" {
		return nil, errors.New("plugin: plugins directory is not configured")
	}

	man, err := LoadManifestFile(srcDir)
	if err != nil {
		return nil, err
	}

	if err := os.MkdirAll(m.pluginsDir, 0o755); err != nil {
		return nil, fmt.Errorf("plugin: create plugins dir: %w", err)
	}

	destDir := filepath.Join(m.pluginsDir, man.ID)
	absSrc, _ := filepath.Abs(srcDir)
	absDest, _ := filepath.Abs(destDir)

	// Dispose any prior running instance before overwriting files.
	m.mu.RLock()
	_, alreadyInstalled := m.plugins[man.ID]
	m.mu.RUnlock()
	if alreadyInstalled {
		_, _ = m.Disable(ctx, man.ID)
	}

	if absSrc != absDest {
		if err := os.RemoveAll(destDir); err != nil {
			return nil, fmt.Errorf("plugin: clean existing dir: %w", err)
		}
		if err := copyDirSafe(srcDir, destDir); err != nil {
			_ = os.RemoveAll(destDir)
			return nil, err
		}
	}

	return m.registerAndActivateInstalled(ctx, man, destDir)
}

// InstallFromZip extracts a .zip plugin archive safely (with zip-slip & size protection)
// into <pluginsDir>/<plugin_id> and activates it live.
func (m *Manager) InstallFromZip(ctx context.Context, zipBytes []byte) (*PluginRecord, error) {
	if ctx == nil {
		ctx = m.appCtx
	}
	if len(zipBytes) == 0 {
		return nil, errors.New("plugin: zip archive is empty")
	}
	if len(zipBytes) > maxPluginArchiveBytes {
		return nil, fmt.Errorf("plugin: zip archive exceeds %d MB limit", maxPluginArchiveBytes/(1024*1024))
	}

	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return nil, fmt.Errorf("plugin: invalid zip archive: %w", err)
	}
	if len(zr.File) > maxPluginFilesCount {
		return nil, fmt.Errorf("plugin: zip archive contains too many files (%d > %d)", len(zr.File), maxPluginFilesCount)
	}

	tmpDir, err := os.MkdirTemp("", "owl-plugin-unzip-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	var totalExtracted int64
	for _, f := range zr.File {
		cleaned := filepath.Clean(strings.ReplaceAll(f.Name, "\\", "/"))
		if cleaned == "." || cleaned == "" || strings.HasPrefix(cleaned, "..") || filepath.IsAbs(cleaned) {
			return nil, fmt.Errorf("plugin: unsafe zip entry path %q", f.Name)
		}
		target := filepath.Join(tmpDir, cleaned)
		if !strings.HasPrefix(target, tmpDir+string(filepath.Separator)) && target != tmpDir {
			return nil, fmt.Errorf("plugin: zip-slip detected for %q", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return nil, err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return nil, err
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, f.Mode().Perm()|0o600)
		if err != nil {
			_ = rc.Close()
			return nil, err
		}
		n, cerr := io.Copy(out, io.LimitReader(rc, maxPluginArchiveBytes-totalExtracted+1))
		_ = rc.Close()
		_ = out.Close()
		if cerr != nil {
			return nil, cerr
		}
		totalExtracted += n
		if totalExtracted > maxPluginArchiveBytes {
			return nil, errors.New("plugin: extracted archive exceeds size limit")
		}
	}

	// Support both root-level plugin.json and single top-level wrapper folder.
	rootDir := tmpDir
	if _, err := os.Stat(filepath.Join(rootDir, "plugin.json")); err != nil {
		entries, _ := os.ReadDir(tmpDir)
		for _, ent := range entries {
			if ent.IsDir() && !strings.HasPrefix(ent.Name(), "__MACOSX") {
				cand := filepath.Join(tmpDir, ent.Name())
				if _, serr := os.Stat(filepath.Join(cand, "plugin.json")); serr == nil {
					rootDir = cand
					break
				}
			}
		}
	}

	return m.InstallFromDirectory(ctx, rootDir)
}

func (m *Manager) registerAndActivateInstalled(ctx context.Context, man *Manifest, destDir string) (*PluginRecord, error) {
	now := time.Now().UnixMilli()
	m.mu.Lock()
	existing, hadPrev := m.plugins[man.ID]
	installedAt := now
	prevCfg := map[string]any{}
	if hadPrev {
		installedAt = existing.installedAt
		if existing.config != nil {
			prevCfg = existing.config
		}
	}
	rp := &runningPlugin{
		manifest:    man,
		installPath: destDir,
		config:      prevCfg,
		enabled:     true,
		status:      StatusStopped,
		installedAt: installedAt,
		updatedAt:   now,
		slots:       make(map[string]ActiveSlot),
	}
	m.plugins[man.ID] = rp
	_ = m.persistPluginRow(ctx, rp)
	m.mu.Unlock()

	if err := m.activatePlugin(ctx, man.ID); err != nil {
		rec, _ := m.Get(man.ID)
		return rec, err
	}
	m.recordAudit(ctx, man.ID, "plugin.install", "allow", fmt.Sprintf("installed %s v%s (%s)", man.ID, man.Version, man.Runtime))
	return m.Get(man.ID)
}

func copyDirSafe(src, dst string) error {
	count := 0
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			// Skip symlinks for security isolation.
			return nil
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		count++
		if count > maxPluginFilesCount {
			return fmt.Errorf("plugin: directory exceeds %d file limit", maxPluginFilesCount)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer func() { _ = in.Close() }()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm()|0o600)
		if err != nil {
			return err
		}
		_, cerr := io.Copy(out, in)
		closeErr := out.Close()
		if cerr != nil {
			return cerr
		}
		return closeErr
	})
}
