package hosts

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

const maxBrowseDirEntries = 500

// BrowseDirectories safely lists child directories at rawPath on the current machine.
// Used by a controlling Owl UI to browse directories on a paired remote Owl host when
// creating projects or mounting folders (where local OS file pickers cannot reach).
func BrowseDirectories(rawPath string) (*DirBrowseResult, error) {
	homePath, _ := os.UserHomeDir()
	homePath = filepath.Clean(strings.TrimSpace(homePath))
	if homePath == "." {
		homePath = ""
	}

	roots := discoverFilesystemRoots()
	target := strings.TrimSpace(rawPath)
	if target == "" {
		if homePath != "" {
			target = homePath
		} else if len(roots) > 0 {
			target = roots[0]
		} else {
			target = string(filepath.Separator)
		}
	}

	// Expand leading "~" convenience shortcut.
	if homePath != "" && (target == "~" || strings.HasPrefix(target, "~/") || strings.HasPrefix(target, `~\`)) {
		if target == "~" {
			target = homePath
		} else {
			target = filepath.Join(homePath, target[2:])
		}
	}

	// On Windows, requesting "/" lists top-level drive letters cleanly.
	if runtime.GOOS == "windows" && (target == "/" || target == `\`) {
		entries := make([]DirBrowseEntry, 0, len(roots))
		for _, r := range roots {
			entries = append(entries, DirBrowseEntry{
				Name: r,
				Path: r,
			})
		}
		return &DirBrowseResult{
			CurrentPath: "/",
			ParentPath:  "",
			HomePath:    homePath,
			Platform:    runtime.GOOS,
			Roots:       roots,
			Entries:     entries,
		}, nil
	}

	absPath, err := filepath.Abs(target)
	if err != nil {
		return nil, fmt.Errorf("invalid directory path %q: %w", rawPath, err)
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return nil, fmt.Errorf("directory does not exist: %s", absPath)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("path is not a directory: %s", absPath)
	}

	dirEntries, err := os.ReadDir(absPath)
	if err != nil {
		return nil, fmt.Errorf("read directory %s: %w", absPath, err)
	}

	entries := make([]DirBrowseEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		if name == "" || name == "." || name == ".." {
			continue
		}
		fullPath := filepath.Join(absPath, name)
		isDir := de.IsDir()
		if !isDir && (de.Type()&os.ModeSymlink != 0) {
			if targetInfo, statErr := os.Stat(fullPath); statErr == nil && targetInfo.IsDir() {
				isDir = true
			}
		}
		if !isDir {
			continue
		}
		entries = append(entries, DirBrowseEntry{
			Name:     name,
			Path:     fullPath,
			IsHidden: strings.HasPrefix(name, "."),
		})
	}

	// Non-hidden directories first, sorted case-insensitively.
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsHidden != entries[j].IsHidden {
			return !entries[i].IsHidden
		}
		li := strings.ToLower(entries[i].Name)
		lj := strings.ToLower(entries[j].Name)
		if li != lj {
			return li < lj
		}
		return entries[i].Name < entries[j].Name
	})

	if len(entries) > maxBrowseDirEntries {
		entries = entries[:maxBrowseDirEntries]
	}

	parent := computeParentPath(absPath)
	return &DirBrowseResult{
		CurrentPath: absPath,
		ParentPath:  parent,
		HomePath:    homePath,
		Platform:    runtime.GOOS,
		Roots:       roots,
		Entries:     entries,
	}, nil
}

func computeParentPath(absPath string) string {
	cleaned := filepath.Clean(absPath)
	if runtime.GOOS == "windows" {
		vol := filepath.VolumeName(cleaned)
		if vol != "" && (cleaned == vol+`\` || cleaned == vol) {
			return "/"
		}
	}
	parent := filepath.Dir(cleaned)
	if parent == cleaned {
		return ""
	}
	return parent
}

func discoverFilesystemRoots() []string {
	if runtime.GOOS != "windows" {
		return []string{"/"}
	}
	var drives []string
	for c := 'A'; c <= 'Z'; c++ {
		drive := fmt.Sprintf("%c:\\", c)
		if info, err := os.Stat(drive); err == nil && info.IsDir() {
			drives = append(drives, drive)
		}
	}
	if len(drives) == 0 {
		return []string{`C:\`}
	}
	return drives
}
