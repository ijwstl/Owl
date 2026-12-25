package skill

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/proxy"
)

const (
	maxSkillArchiveBytes   = 25 * 1024 * 1024 // 25MB archive & unpacked ceiling
	maxSkillFileBytes      = 10 * 1024 * 1024 // 10MB per bundled asset
	maxSkillArchiveEntries = 500
	defaultCodeloadBase    = "https://codeload.github.com"
	defaultGitHubAPIBase   = "https://api.github.com"
)

// ImportZipInput carries a raw .zip (or single .md / SKILL.md) upload payload for skill import.
type ImportZipInput struct {
	Scope       string `json:"scope"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	Filename    string `json:"filename,omitempty"`
	Data        []byte `json:"-"`
}

// ImportGitHubInput carries a GitHub repository, tree directory, blob, or raw URL for skill import.
type ImportGitHubInput struct {
	Scope       string       `json:"scope"`
	WorkspaceID string       `json:"workspace_id,omitempty"`
	URL         string       `json:"url"`
	ProxyURL    string       `json:"-"`
	HTTPClient  *http.Client `json:"-"`

	// Test-only endpoint overrides (default to official GitHub hosts).
	codeloadBase string
	apiBase      string
}

// ImportSkillResult summarizes the skills installed by a ZIP or GitHub import.
type ImportSkillResult struct {
	Imported []SkillRecord `json:"imported"`
	Warnings []string      `json:"warnings,omitempty"`
	Source   string        `json:"source"`
}

// ImportFromZip unpacks a .zip skill archive (single or multi-skill, with scripts/ and references/)
// or a standalone .md / SKILL.md document and installs all discovered skills into Owl.
func (m *Manager) ImportFromZip(ctx context.Context, in ImportZipInput) (*ImportSkillResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(in.Data) == 0 {
		return nil, errors.New("skill import: empty file payload")
	}
	if len(in.Data) > maxSkillArchiveBytes {
		return nil, fmt.Errorf("skill import: archive exceeds %d MB limit", maxSkillArchiveBytes/(1024*1024))
	}

	normScope, normWSID, err := normalizeScopeAndWorkspace(in.Scope, in.WorkspaceID, false)
	if err != nil {
		return nil, err
	}

	filename := strings.TrimSpace(in.Filename)
	isZip := len(in.Data) >= 4 && bytes.Equal(in.Data[:4], []byte{'P', 'K', 0x03, 0x04})
	if !isZip {
		// Allow direct upload of a standalone SKILL.md or *.md file.
		if strings.HasSuffix(strings.ToLower(filename), ".md") || utf8.Valid(in.Data) {
			fallbackSlug := deriveFallbackSlugFromFilename(filename)
			return m.importSingleMarkdown(ctx, normScope, normWSID, fallbackSlug, string(in.Data), "import-file", filename)
		}
		return nil, errors.New("skill import: file must be a valid .zip archive or UTF-8 Markdown (.md) file")
	}

	fallbackSlug := deriveFallbackSlugFromFilename(filename)
	return m.importFromZipBytes(ctx, normScope, normWSID, in.Data, "", fallbackSlug, "import-zip", filename)
}

// ImportFromGitHub downloads a skill (or skill collection) from a GitHub URL
// (repo root, /tree/<ref>/<subpath>, /blob/<ref>/<path>/SKILL.md, or raw.githubusercontent.com)
// using pure-Go net/http without requiring a local git binary.
func (m *Manager) ImportFromGitHub(ctx context.Context, in ImportGitHubInput) (*ImportSkillResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	normScope, normWSID, err := normalizeScopeAndWorkspace(in.Scope, in.WorkspaceID, false)
	if err != nil {
		return nil, err
	}

	spec, err := parseGitHubURL(in.URL)
	if err != nil {
		return nil, err
	}

	client := in.HTTPClient
	if client == nil {
		client = buildSkillImportHTTPClient(in.ProxyURL)
	}
	codeloadBase := strings.TrimRight(strings.TrimSpace(in.codeloadBase), "/")
	if codeloadBase == "" {
		codeloadBase = defaultCodeloadBase
	}
	apiBase := strings.TrimRight(strings.TrimSpace(in.apiBase), "/")
	if apiBase == "" {
		apiBase = defaultGitHubAPIBase
	}

	// Direct raw URL (raw.githubusercontent.com/.../SKILL.md): try repo archive parent dir first
	// if owner/repo/ref are parsed, otherwise download raw markdown directly.
	if spec.IsRawFile && spec.RawURL != "" {
		if spec.Owner != "" && spec.Repo != "" && spec.Ref != "" {
			parentDir := path.Dir(spec.SubPath)
			if parentDir == "." {
				parentDir = ""
			}
			if zipBytes, zErr := downloadGitHubArchive(ctx, client, codeloadBase, spec.Owner, spec.Repo, spec.Ref); zErr == nil {
				fallbackSlug := deriveGitHubFallbackSlug(spec.Repo, parentDir)
				res, impErr := m.importFromZipBytes(ctx, normScope, normWSID, zipBytes, parentDir, fallbackSlug, "github", spec.CanonicalURL)
				if impErr == nil && len(res.Imported) > 0 {
					return res, nil
				}
			}
		}
		rawBytes, dlErr := httpDownloadBytes(ctx, client, spec.RawURL, maxSkillFileBytes)
		if dlErr != nil {
			return nil, fmt.Errorf("skill import: download raw file failed: %w", dlErr)
		}
		fallbackSlug := deriveGitHubFallbackSlug(spec.Repo, path.Dir(spec.SubPath))
		return m.importSingleMarkdown(ctx, normScope, normWSID, fallbackSlug, string(rawBytes), "github", spec.CanonicalURL)
	}

	// Resolve candidate branch refs to fetch archive zip from codeload.github.com.
	refsToTry := []string{}
	if spec.Ref != "" {
		refsToTry = append(refsToTry, spec.Ref)
	} else {
		refsToTry = append(refsToTry, "main", "master")
	}

	var zipBytes []byte
	var lastErr error
	for _, ref := range refsToTry {
		data, dlErr := downloadGitHubArchive(ctx, client, codeloadBase, spec.Owner, spec.Repo, ref)
		if dlErr == nil {
			zipBytes = data
			break
		}
		lastErr = dlErr
	}

	// If default branches main/master both failed and ref was omitted, query GitHub API for default_branch.
	if len(zipBytes) == 0 && spec.Ref == "" {
		if defBranch, apiErr := fetchGitHubDefaultBranch(ctx, client, apiBase, spec.Owner, spec.Repo); apiErr == nil && defBranch != "" && defBranch != "main" && defBranch != "master" {
			data, dlErr := downloadGitHubArchive(ctx, client, codeloadBase, spec.Owner, spec.Repo, defBranch)
			if dlErr == nil {
				zipBytes = data
			} else {
				lastErr = dlErr
			}
		}
	}

	if len(zipBytes) == 0 {
		if lastErr != nil {
			return nil, fmt.Errorf("skill import: failed to download GitHub archive for %s/%s: %w", spec.Owner, spec.Repo, lastErr)
		}
		return nil, fmt.Errorf("skill import: failed to download GitHub archive for %s/%s", spec.Owner, spec.Repo)
	}

	subPath := spec.SubPath
	if spec.IsBlobFile && strings.HasSuffix(strings.ToLower(subPath), ".md") {
		subPath = path.Dir(subPath)
		if subPath == "." {
			subPath = ""
		}
	}
	fallbackSlug := deriveGitHubFallbackSlug(spec.Repo, subPath)
	return m.importFromZipBytes(ctx, normScope, normWSID, zipBytes, subPath, fallbackSlug, "github", spec.CanonicalURL)
}

type githubURLSpec struct {
	Owner        string
	Repo         string
	Ref          string
	SubPath      string
	IsBlobFile   bool
	IsRawFile    bool
	RawURL       string
	CanonicalURL string
}

func parseGitHubURL(raw string) (*githubURLSpec, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("skill import: GitHub URL must not be empty")
	}
	if !strings.HasPrefix(trimmed, "http://") && !strings.HasPrefix(trimmed, "https://") {
		trimmed = "https://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("skill import: invalid URL: %w", err)
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	segs := splitCleanPath(u.Path)

	switch host {
	case "github.com", "www.github.com":
		if len(segs) < 2 {
			return nil, errors.New("skill import: GitHub URL must include owner and repository (e.g. https://github.com/owner/repo)")
		}
		owner := segs[0]
		repo := strings.TrimSuffix(segs[1], ".git")
		if owner == "" || repo == "" {
			return nil, errors.New("skill import: invalid GitHub owner/repository")
		}
		spec := &githubURLSpec{
			Owner:        owner,
			Repo:         repo,
			CanonicalURL: trimmed,
		}
		if len(segs) >= 4 && (segs[2] == "tree" || segs[2] == "blob") {
			spec.Ref = segs[3]
			if len(segs) > 4 {
				spec.SubPath = strings.Join(segs[4:], "/")
			}
			spec.IsBlobFile = segs[2] == "blob"
		}
		return spec, nil

	case "raw.githubusercontent.com":
		// Format: /owner/repo/ref/path/to/SKILL.md
		if len(segs) < 4 {
			return nil, errors.New("skill import: invalid raw.githubusercontent.com URL")
		}
		return &githubURLSpec{
			Owner:        segs[0],
			Repo:         segs[1],
			Ref:          segs[2],
			SubPath:      strings.Join(segs[3:], "/"),
			IsRawFile:    true,
			RawURL:       trimmed,
			CanonicalURL: trimmed,
		}, nil

	default:
		return nil, fmt.Errorf("skill import: unsupported host %q (expected github.com or raw.githubusercontent.com)", host)
	}
}

func splitCleanPath(p string) []string {
	cleaned := strings.Trim(path.Clean("/"+p), "/")
	if cleaned == "" {
		return nil
	}
	parts := strings.Split(cleaned, "/")
	out := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg != "" && seg != "." && seg != ".." {
			out = append(out, seg)
		}
	}
	return out
}

func (m *Manager) importSingleMarkdown(ctx context.Context, scope, workspaceID, fallbackSlug, rawMD, sourceID, sourceItemID string) (*ImportSkillResult, error) {
	if strings.TrimSpace(rawMD) == "" {
		return nil, errors.New("skill import: Markdown content is empty")
	}
	parsed := ParseSkillMarkdown(fallbackSlug, rawMD)
	slug := SanitizeSlug(parsed.Name)
	if slug == "" {
		slug = SanitizeSlug(fallbackSlug)
	}
	if slug == "" {
		slug = "imported-skill"
	}

	rec, err := m.SaveSkill(ctx, SaveSkillInput{
		Key:          slug,
		Scope:        scope,
		WorkspaceID:  workspaceID,
		Name:         parsed.Name,
		Description:  parsed.Description,
		Tags:         parsed.Tags,
		Content:      rawMD,
		SourceID:     sourceID,
		SourceItemID: sourceItemID,
	})
	if err != nil {
		return nil, err
	}
	_ = m.SetEnabled(ctx, rec.Key, scope, workspaceID, true)
	rec.Enabled = true

	return &ImportSkillResult{
		Imported: []SkillRecord{*rec},
		Source:   sourceItemID,
	}, nil
}

func (m *Manager) importFromZipBytes(ctx context.Context, scope, workspaceID string, zipBytes []byte, subPathFilter, fallbackSlug, sourceID, sourceItemID string) (*ImportSkillResult, error) {
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return nil, fmt.Errorf("skill import: invalid zip archive: %w", err)
	}
	if len(zr.File) == 0 {
		return nil, errors.New("skill import: zip archive is empty")
	}
	if len(zr.File) > maxSkillArchiveEntries {
		return nil, fmt.Errorf("skill import: archive has too many entries (%d > %d)", len(zr.File), maxSkillArchiveEntries)
	}

	type zipEntry struct {
		relPath string
		file    *zip.File
	}

	rawEntries := make([]zipEntry, 0, len(zr.File))
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		norm := strings.ReplaceAll(f.Name, "\\", "/")
		cleaned := strings.TrimPrefix(path.Clean("/"+norm), "/")
		if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "..") {
			continue
		}
		if strings.HasPrefix(cleaned, "__MACOSX/") || strings.HasSuffix(cleaned, "/.DS_Store") || cleaned == ".DS_Store" {
			continue
		}
		rawEntries = append(rawEntries, zipEntry{relPath: cleaned, file: f})
	}
	if len(rawEntries) == 0 {
		return nil, errors.New("skill import: archive contains no readable files")
	}

	// Detect if every entry shares a single top-level wrapper folder (standard GitHub archive or zipped directory).
	topPrefix := ""
	allShareTop := true
	for i, e := range rawEntries {
		slashIdx := strings.IndexByte(e.relPath, '/')
		if slashIdx <= 0 {
			allShareTop = false
			break
		}
		top := e.relPath[:slashIdx]
		if i == 0 {
			topPrefix = top
		} else if top != topPrefix {
			allShareTop = false
			break
		}
	}

	entries := make([]zipEntry, 0, len(rawEntries))
	for _, e := range rawEntries {
		rel := e.relPath
		if allShareTop && topPrefix != "" {
			rel = strings.TrimPrefix(rel, topPrefix+"/")
		}
		entries = append(entries, zipEntry{relPath: rel, file: e.file})
	}

	// Apply subPathFilter (e.g. from GitHub /tree/<ref>/skills/my-skill).
	normFilter := strings.Trim(path.Clean("/"+strings.ReplaceAll(subPathFilter, "\\", "/")), "/")
	if normFilter == "." {
		normFilter = ""
	}
	if normFilter != "" {
		filtered := make([]zipEntry, 0)
		prefix := normFilter + "/"
		for _, e := range entries {
			if e.relPath == normFilter || strings.HasPrefix(e.relPath, prefix) {
				trimmed := strings.TrimPrefix(e.relPath, prefix)
				if trimmed == e.relPath && e.relPath == normFilter {
					trimmed = path.Base(e.relPath)
				}
				filtered = append(filtered, zipEntry{relPath: trimmed, file: e.file})
			}
		}
		if len(filtered) == 0 {
			return nil, fmt.Errorf("skill import: path %q not found inside archive", normFilter)
		}
		entries = filtered
	}

	// Find all SKILL.md roots.
	skillDirMap := make(map[string]zipEntry)
	for _, e := range entries {
		if strings.EqualFold(path.Base(e.relPath), SkillFileName) {
			dir := path.Dir(e.relPath)
			if dir == "." {
				dir = ""
			}
			skillDirMap[dir] = e
		}
	}

	// Fallback: if no SKILL.md found, check for a single top-level .md file (excluding README.md unless it's the sole .md).
	if len(skillDirMap) == 0 {
		var mdCandidates []zipEntry
		for _, e := range entries {
			if strings.HasSuffix(strings.ToLower(e.relPath), ".md") && !strings.Contains(e.relPath, "/") {
				mdCandidates = append(mdCandidates, e)
			}
		}
		if len(mdCandidates) == 1 {
			skillDirMap[""] = mdCandidates[0]
		}
	}

	if len(skillDirMap) == 0 {
		return nil, errors.New("skill import: no SKILL.md found in archive")
	}

	dirs := make([]string, 0, len(skillDirMap))
	for d := range skillDirMap {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)

	imported := make([]SkillRecord, 0, len(dirs))
	var warnings []string
	var totalUnpackedBytes int64

	for _, skillDir := range dirs {
		skillEntry := skillDirMap[skillDir]
		rawMDBytes, readErr := readZipEntryBounded(skillEntry.file, maxSkillFileBytes)
		if readErr != nil {
			warnings = append(warnings, fmt.Sprintf("skipped %s: %v", skillEntry.relPath, readErr))
			continue
		}
		totalUnpackedBytes += int64(len(rawMDBytes))
		rawMD := string(rawMDBytes)

		dirFallback := fallbackSlug
		if skillDir != "" {
			dirFallback = path.Base(skillDir)
		} else if allShareTop && topPrefix != "" && normFilter == "" {
			// Strip common "-main" / "-master" suffix from GitHub archive root name if used as fallback.
			cleanedTop := strings.TrimSuffix(strings.TrimSuffix(topPrefix, "-main"), "-master")
			if s := SanitizeSlug(cleanedTop); s != "" {
				dirFallback = s
			}
		}
		parsed := ParseSkillMarkdown(dirFallback, rawMD)
		slug := SanitizeSlug(parsed.Name)
		if slug == "" {
			slug = SanitizeSlug(dirFallback)
		}
		if slug == "" {
			slug = "imported-skill"
		}

		// Collect ALL bundled files inside this skill directory (scripts/, references/, assets/,
		// templates/, data/, sibling files, and binary assets), excluding nested sub-skills and metadata junk.
		scripts := map[string]string{}
		references := map[string]string{}
		extraFiles := map[string][]byte{}
		extraModes := map[string]os.FileMode{}
		dirPrefix := ""
		if skillDir != "" {
			dirPrefix = skillDir + "/"
		}
		for _, e := range entries {
			if e.relPath == skillEntry.relPath {
				continue
			}
			if dirPrefix != "" && !strings.HasPrefix(e.relPath, dirPrefix) {
				continue
			}
			// Do not swallow files that belong to a nested sub-skill directory.
			belongsToNestedSkill := false
			for _, otherDir := range dirs {
				if otherDir == skillDir || otherDir == "" {
					continue
				}
				if (skillDir == "" || strings.HasPrefix(otherDir, dirPrefix)) &&
					(e.relPath == otherDir || strings.HasPrefix(e.relPath, otherDir+"/")) {
					belongsToNestedSkill = true
					break
				}
			}
			if belongsToNestedSkill {
				continue
			}
			if e.file.Mode()&os.ModeSymlink != 0 {
				warnings = append(warnings, fmt.Sprintf("%s: skipped symlink %s", slug, e.relPath))
				continue
			}

			subRel := strings.TrimPrefix(e.relPath, dirPrefix)
			if subRel == "" || strings.EqualFold(subRel, SkillFileName) || hasIgnoredZipSegment(subRel) {
				continue
			}

			remainingBudget := int64(maxSkillArchiveBytes) - totalUnpackedBytes
			if remainingBudget <= 0 {
				warnings = append(warnings, fmt.Sprintf("%s: skipped %s (archive unpacked size limit exceeded)", slug, subRel))
				continue
			}
			perFileCap := int64(maxSkillFileBytes)
			if remainingBudget < perFileCap {
				perFileCap = remainingBudget
			}
			b, rErr := readZipEntryBounded(e.file, perFileCap)
			if rErr != nil {
				warnings = append(warnings, fmt.Sprintf("%s: skipped %s (%v)", slug, subRel, rErr))
				continue
			}
			totalUnpackedBytes += int64(len(b))

			switch {
			case strings.HasPrefix(subRel, "scripts/") && utf8.Valid(b) && !hasHiddenDotSegment(strings.TrimPrefix(subRel, "scripts/")):
				assetRel := strings.TrimPrefix(subRel, "scripts/")
				if assetRel != "" {
					scripts[assetRel] = string(b)
				}
			case strings.HasPrefix(subRel, "references/") && utf8.Valid(b) && !hasHiddenDotSegment(strings.TrimPrefix(subRel, "references/")):
				assetRel := strings.TrimPrefix(subRel, "references/")
				if assetRel != "" {
					references[assetRel] = string(b)
				}
			default:
				extraFiles[subRel] = b
				if mode := e.file.Mode(); mode != 0 {
					extraModes[subRel] = mode
				}
			}
		}

		in := SaveSkillInput{
			Key:            slug,
			Scope:          scope,
			WorkspaceID:    workspaceID,
			Name:           parsed.Name,
			Description:    parsed.Description,
			Tags:           parsed.Tags,
			Content:        rawMD,
			ExtraFiles:     extraFiles,
			ExtraFileModes: extraModes,
			ReplaceAssets:  true,
			SourceID:       sourceID,
			SourceItemID:   sourceItemID,
		}
		if len(scripts) > 0 {
			in.Scripts = scripts
		}
		if len(references) > 0 {
			in.References = references
		}

		rec, saveErr := m.SaveSkill(ctx, in)
		if saveErr != nil {
			warnings = append(warnings, fmt.Sprintf("failed to save %s: %v", slug, saveErr))
			continue
		}
		_ = m.SetEnabled(ctx, rec.Key, scope, workspaceID, true)
		rec.Enabled = true
		imported = append(imported, *rec)
	}

	if len(imported) == 0 {
		if len(warnings) > 0 {
			return nil, fmt.Errorf("skill import: failed to import any skills (%s)", strings.Join(warnings, "; "))
		}
		return nil, errors.New("skill import: no valid skills could be imported")
	}

	return &ImportSkillResult{
		Imported: imported,
		Warnings: warnings,
		Source:   sourceItemID,
	}, nil
}

func hasIgnoredZipSegment(rel string) bool {
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." || seg == ".git" || seg == ".DS_Store" || seg == "__MACOSX" {
			return true
		}
	}
	return false
}

func hasHiddenDotSegment(rel string) bool {
	for _, seg := range strings.Split(rel, "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

func readZipEntryBounded(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	lr := io.LimitReader(rc, limit+1)
	b, err := io.ReadAll(lr)
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("file exceeds %d byte limit", limit)
	}
	return b, nil
}

func deriveFallbackSlugFromFilename(filename string) string {
	base := path.Base(strings.ReplaceAll(strings.TrimSpace(filename), "\\", "/"))
	base = strings.TrimSuffix(base, path.Ext(base))
	if strings.EqualFold(base, "skill") || base == "" || base == "." {
		return "imported-skill"
	}
	if slug := SanitizeSlug(base); slug != "" {
		return slug
	}
	return "imported-skill"
}

func deriveGitHubFallbackSlug(repo, subPath string) string {
	sub := strings.Trim(strings.ReplaceAll(strings.TrimSpace(subPath), "\\", "/"), "/")
	if sub != "" && sub != "." {
		if s := SanitizeSlug(path.Base(sub)); s != "" && !strings.EqualFold(s, "skills") {
			return s
		}
	}
	if s := SanitizeSlug(repo); s != "" {
		return s
	}
	return "github-skill"
}

func downloadGitHubArchive(ctx context.Context, client *http.Client, codeloadBase, owner, repo, ref string) ([]byte, error) {
	endpoint := fmt.Sprintf("%s/%s/%s/zip/refs/heads/%s",
		codeloadBase,
		url.PathEscape(owner),
		url.PathEscape(repo),
		url.PathEscape(ref),
	)
	data, err := httpDownloadBytes(ctx, client, endpoint, maxSkillArchiveBytes)
	if err == nil {
		return data, nil
	}
	// Retry generic /zip/<ref> to support tags or commit SHAs as well.
	altEndpoint := fmt.Sprintf("%s/%s/%s/zip/%s",
		codeloadBase,
		url.PathEscape(owner),
		url.PathEscape(repo),
		url.PathEscape(ref),
	)
	return httpDownloadBytes(ctx, client, altEndpoint, maxSkillArchiveBytes)
}

func fetchGitHubDefaultBranch(ctx context.Context, client *http.Client, apiBase, owner, repo string) (string, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/%s", apiBase, url.PathEscape(owner), url.PathEscape(repo))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Owl-Agent/1.0")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("github api status %d", resp.StatusCode)
	}
	var meta struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&meta); err != nil {
		return "", err
	}
	return strings.TrimSpace(meta.DefaultBranch), nil
}

func httpDownloadBytes(ctx context.Context, client *http.Client, endpoint string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Owl-Agent/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, endpoint)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("download exceeds %d MB limit", maxBytes/(1024*1024))
	}
	return data, nil
}

func buildSkillImportHTTPClient(proxyRaw string) *http.Client {
	transport := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout: 15 * time.Second,
	}
	proxyRaw = strings.TrimSpace(proxyRaw)
	if proxyRaw != "" {
		if u, err := url.Parse(proxyRaw); err == nil && u.Scheme != "" {
			switch strings.ToLower(u.Scheme) {
			case "socks5", "socks5h":
				var auth *proxy.Auth
				if u.User != nil {
					pass, _ := u.User.Password()
					auth = &proxy.Auth{User: u.User.Username(), Password: pass}
				}
				if dialer, err := proxy.SOCKS5("tcp", u.Host, auth, proxy.Direct); err == nil {
					if ctxDialer, ok := dialer.(proxy.ContextDialer); ok {
						transport.DialContext = ctxDialer.DialContext
					}
				}
			default:
				transport.Proxy = http.ProxyURL(u)
			}
		}
	}
	return &http.Client{
		Transport: transport,
		Timeout:   45 * time.Second,
	}
}
