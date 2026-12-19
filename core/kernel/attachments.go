package kernel

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/workspace"
)

const (
	maxAttachmentUploadBytes = 15 * 1024 * 1024 // 15 MiB decoded cap for inline chat uploads
	maxDroppedStageBytes     = 25 * 1024 * 1024 // 25 MiB cap for native OS dropped files (matches Skill ZIP ceiling)
)

// UploadAttachmentInput carries a pasted image or dropped file from the frontend composer.
type UploadAttachmentInput struct {
	SessionID  string `json:"session_id,omitempty"`
	Filename   string `json:"filename"`
	MIMEType   string `json:"mime_type,omitempty"`
	DataBase64 string `json:"data_base64"`
}

// UploadedAttachment describes a persisted attachment file ready to reference in chat messages.
type UploadedAttachment struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	MIMEType  string `json:"mime_type"`
	SizeBytes int64  `json:"size_bytes"`
	IsImage   bool   `json:"is_image"`
}

func isImageExtension(ext string) bool {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
		return true
	default:
		return false
	}
}

func mimeFromImageExt(ext string) string {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	default:
		return ""
	}
}

func extFromImageMIME(mime string) string {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	default:
		return ""
	}
}

func sanitizeAttachmentFilename(raw, mimeType string) string {
	base := filepath.Base(strings.TrimSpace(raw))
	if base == "" || base == "." || base == "/" || base == `\` {
		base = "attachment"
	}
	var b strings.Builder
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == '.', r == '-', r == '_',
			r >= 0x4e00 && r <= 0x9fff:
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	clean := strings.Trim(b.String(), "._ ")
	if clean == "" {
		clean = "attachment"
	}
	if len(clean) > 80 {
		ext := filepath.Ext(clean)
		stem := strings.TrimSuffix(clean, ext)
		if len(stem) > 64 {
			stem = stem[:64]
		}
		clean = stem + ext
	}
	if filepath.Ext(clean) == "" {
		if ext := extFromImageMIME(mimeType); ext != "" {
			clean += ext
		}
	}
	return clean
}

// UploadAttachment decodes a base64 payload (pasted screenshot or dropped file) and stores it
// inside <DataDir>/attachments/<session_id>/ so it can be displayed in chat and read by vision/FS tools.
func (s *WorkspaceService) UploadAttachment(ctx context.Context, in UploadAttachmentInput) (*UploadedAttachment, error) {
	_ = defaultCtx(ctx)
	if strings.TrimSpace(s.k.DataDir) == "" {
		return nil, errors.New("attachments: data directory is not configured")
	}

	rawB64 := strings.TrimSpace(in.DataBase64)
	if idx := strings.Index(rawB64, ","); idx >= 0 && strings.HasPrefix(strings.ToLower(rawB64[:idx]), "data:") {
		rawB64 = strings.TrimSpace(rawB64[idx+1:])
	}
	if rawB64 == "" {
		return nil, errors.New("attachments: data_base64 must not be empty")
	}
	// Quick pre-check before allocating full decoded buffer.
	if len(rawB64) > (maxAttachmentUploadBytes*4)/3+1024 {
		return nil, fmt.Errorf("attachments: file exceeds maximum size (%d MB)", maxAttachmentUploadBytes/(1024*1024))
	}

	decoded, err := base64.StdEncoding.DecodeString(rawB64)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(rawB64)
		if err != nil {
			return nil, fmt.Errorf("attachments: invalid base64 payload: %w", err)
		}
	}
	if len(decoded) == 0 {
		return nil, errors.New("attachments: empty file content")
	}
	if len(decoded) > maxAttachmentUploadBytes {
		return nil, fmt.Errorf("attachments: file exceeds maximum size (%d MB)", maxAttachmentUploadBytes/(1024*1024))
	}

	mimeType := strings.TrimSpace(in.MIMEType)
	if mimeType == "" {
		mimeType = http.DetectContentType(decoded)
	}
	// Strip charset parameters if present.
	if semi := strings.IndexByte(mimeType, ';'); semi >= 0 {
		mimeType = strings.TrimSpace(mimeType[:semi])
	}

	cleanName := sanitizeAttachmentFilename(in.Filename, mimeType)
	if m := mimeFromImageExt(filepath.Ext(cleanName)); m != "" && !strings.HasPrefix(mimeType, "image/") {
		mimeType = m
	}
	isImage := strings.HasPrefix(strings.ToLower(mimeType), "image/") && isImageExtension(filepath.Ext(cleanName))

	subDir := "shared"
	if sid := strings.TrimSpace(in.SessionID); sid != "" {
		safeSID := sanitizeAttachmentFilename(sid, "")
		if safeSID != "" {
			subDir = safeSID
		}
	}

	destDir := filepath.Join(s.k.DataDir, "attachments", subDir)
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return nil, fmt.Errorf("attachments: create dir: %w", err)
	}

	fileID := storage.NewID()
	if len(fileID) > 10 {
		fileID = fileID[:10]
	}
	destPath := filepath.Join(destDir, fileID+"_"+cleanName)
	if err := os.WriteFile(destPath, decoded, 0o600); err != nil {
		return nil, fmt.Errorf("attachments: write file: %w", err)
	}
	if canon, cerr := workspace.CanonicalizePath(destPath); cerr == nil {
		destPath = canon
	}

	return &UploadedAttachment{
		Path:      destPath,
		Name:      cleanName,
		MIMEType:  mimeType,
		SizeBytes: int64(len(decoded)),
		IsImage:   isImage,
	}, nil
}

// DroppedPathItem describes a file or folder dropped onto the native desktop window.
type DroppedPathItem struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	IsDir   bool   `json:"is_dir"`
	IsImage bool   `json:"is_image"`
}

func (s *WorkspaceService) collectAttachmentAllowedRoots(ctx context.Context) []string {
	seen := make(map[string]struct{})
	var roots []string
	addRoot := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		canon, err := workspace.CanonicalizePath(trimmed)
		if err != nil {
			return
		}
		if _, ok := seen[canon]; ok {
			return
		}
		seen[canon] = struct{}{}
		roots = append(roots, canon)
	}
	if strings.TrimSpace(s.k.DataDir) != "" {
		addRoot(filepath.Join(s.k.DataDir, "attachments"))
	}
	if s.k.Workspaces != nil {
		if all, err := s.k.Workspaces.List(ctx); err == nil {
			for _, ws := range all {
				for _, wp := range ws.Paths {
					addRoot(wp.Path)
				}
			}
		}
	}
	return roots
}

// StageDroppedPaths normalizes native OS file-drop paths. Files already inside a workspace root
// or <DataDir>/attachments keep their original paths; external regular files within the size cap
// are copied into <DataDir>/attachments/dropped/ so thumbnails and multimodal vision work safely.
func (s *WorkspaceService) StageDroppedPaths(ctx context.Context, rawPaths []string) []DroppedPathItem {
	ctx = defaultCtx(ctx)
	allowedRoots := s.collectAttachmentAllowedRoots(ctx)
	out := make([]DroppedPathItem, 0, len(rawPaths))
	seen := make(map[string]struct{}, len(rawPaths))
	for _, raw := range rawPaths {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		canon, err := workspace.CanonicalizePath(trimmed)
		if err != nil {
			continue
		}
		if _, ok := seen[canon]; ok {
			continue
		}
		seen[canon] = struct{}{}
		info, err := os.Stat(canon)
		if err != nil {
			continue
		}
		if info.IsDir() {
			out = append(out, DroppedPathItem{
				Path:    canon,
				Name:    filepath.Base(canon),
				IsDir:   true,
				IsImage: false,
			})
			continue
		}
		ext := filepath.Ext(canon)
		isImg := isImageExtension(ext)
		withinAllowed := false
		for _, root := range allowedRoots {
			if workspace.IsWithinDir(canon, root) {
				withinAllowed = true
				break
			}
		}
		finalPath := canon
		if !withinAllowed && strings.TrimSpace(s.k.DataDir) != "" && info.Size() > 0 && info.Size() <= maxDroppedStageBytes {
			if data, rerr := os.ReadFile(canon); rerr == nil {
				mimeType := mimeFromImageExt(ext)
				if mimeType == "" {
					mimeType = http.DetectContentType(data)
				}
				cleanName := sanitizeAttachmentFilename(filepath.Base(canon), mimeType)
				destDir := filepath.Join(s.k.DataDir, "attachments", "dropped")
				if mkErr := os.MkdirAll(destDir, 0o700); mkErr == nil {
					fileID := storage.NewID()
					if len(fileID) > 10 {
						fileID = fileID[:10]
					}
					destPath := filepath.Join(destDir, fileID+"_"+cleanName)
					if werr := os.WriteFile(destPath, data, 0o600); werr == nil {
						if cpath, cerr := workspace.CanonicalizePath(destPath); cerr == nil {
							finalPath = cpath
						} else {
							finalPath = destPath
						}
					}
				}
			}
		}
		out = append(out, DroppedPathItem{
			Path:    finalPath,
			Name:    filepath.Base(canon),
			IsDir:   false,
			IsImage: isImg,
		})
	}
	return out
}

// ResolveAttachmentFile validates that rawPath resides inside <DataDir>/attachments or any configured
// workspace root (explicitly excluding other DataDir files like config.json or owl.db) and returns
// the canonical absolute file path and MIME type for safe HTTP serving.
func (s *WorkspaceService) ResolveAttachmentFile(ctx context.Context, rawPath, sessionID, workspaceID string) (string, string, error) {
	ctx = defaultCtx(ctx)
	_, _ = sessionID, workspaceID
	cleanPath := strings.TrimSpace(rawPath)
	if cleanPath == "" {
		return "", "", errors.New("attachments: path must not be empty")
	}

	canon, err := workspace.CanonicalizePath(cleanPath)
	if err != nil {
		return "", "", fmt.Errorf("attachments: invalid path: %w", err)
	}
	info, err := os.Stat(canon)
	if err != nil {
		return "", "", err
	}
	if info.IsDir() {
		return "", "", errors.New("attachments: path is a directory")
	}

	allowed := false
	for _, root := range s.collectAttachmentAllowedRoots(ctx) {
		if workspace.IsWithinDir(canon, root) {
			allowed = true
			break
		}
	}
	if !allowed {
		return "", "", ErrPreviewOutsideWorkspace
	}

	mimeType := mimeFromImageExt(filepath.Ext(canon))
	if mimeType == "" {
		f, ferr := os.Open(canon)
		if ferr == nil {
			buf := make([]byte, 512)
			n, _ := f.Read(buf)
			_ = f.Close()
			mimeType = http.DetectContentType(buf[:n])
		} else {
			mimeType = "application/octet-stream"
		}
	}
	return canon, mimeType, nil
}
