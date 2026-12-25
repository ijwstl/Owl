package skill

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

const (
	// ScopeGlobal identifies user-wide skills stored under <dataDir>/skills/<slug>/.
	ScopeGlobal = "global"
	// ScopeWorkspace identifies project/workspace-scoped skills.
	ScopeWorkspace = "workspace"
	// ScopeAll selects the effective merged view of global + workspace skills.
	ScopeAll = "all"

	SourceOwlGlobal       = "owl_global"
	SourceOwlWorkspace    = "owl_workspace"
	SourceWorkspaceDotOwl = "workspace_dot_owl"
	SourceWorkspaceAgents = "workspace_agents"
	SourceWorkspaceClaude = "workspace_claude"

	// SkillFileName is the canonical skill definition filename inside each skill directory.
	SkillFileName = "SKILL.md"

	maxSlugLength        = 128
	maxFallbackDescRunes = 240
)

// SkillRecord represents a discovered or persisted pure SKILL.md package.
type SkillRecord struct {
	Key                    string   `json:"key"`         // canonical slug (directory name or normalized name)
	Name                   string   `json:"name"`        // frontmatter name (fallback slug)
	Description            string   `json:"description"` // frontmatter description (fallback first non-empty body line)
	Scope                  string   `json:"scope"`       // "global" | "workspace"
	WorkspaceID            string   `json:"workspace_id,omitempty"`
	SourceKind             string   `json:"source_kind"` // "owl_global" | "owl_workspace" | "workspace_dot_owl" | "workspace_agents" | "workspace_claude"
	SourceID               string   `json:"source_id,omitempty"`
	SourceItemID           string   `json:"source_item_id,omitempty"`
	Version                string   `json:"version,omitempty"`
	InstalledAt            int64    `json:"installed_at,omitempty"`
	DirPath                string   `json:"dir_path"`
	FilePath               string   `json:"file_path"`
	Tags                   []string `json:"tags,omitempty"`
	AllowedTools           []string `json:"allowed_tools,omitempty"`
	DisableModelInvocation bool     `json:"disable_model_invocation,omitempty"`
	Enabled                bool     `json:"enabled"`
	ReadOnly               bool     `json:"read_only,omitempty"`  // true for external auto-discovered .agents/.claude or readonly workspace dirs
	Scripts                []string `json:"scripts,omitempty"`    // relative paths under scripts/
	References             []string `json:"references,omitempty"` // relative paths under references/
	Files                  []string `json:"files,omitempty"`      // relative paths of other bundled files inside the skill directory
	Content                string   `json:"content,omitempty"`    // full raw SKILL.md (populated on GetSkill)
	Body                   string   `json:"body,omitempty"`       // markdown body without frontmatter
	UpdatedAt              int64    `json:"updated_at"`
}

// ParsedSkill holds structured metadata and the Markdown body parsed from a SKILL.md document.
type ParsedSkill struct {
	Key                    string            `json:"key"`
	Name                   string            `json:"name"`
	Description            string            `json:"description"`
	Tags                   []string          `json:"tags,omitempty"`
	AllowedTools           []string          `json:"allowed_tools,omitempty"`
	DisableModelInvocation bool              `json:"disable_model_invocation,omitempty"`
	Metadata               map[string]string `json:"metadata,omitempty"`
	Body                   string            `json:"body"`
}

// SanitizeSlug normalizes name into a safe single-segment directory slug.
// It rejects any input containing path traversal (".."), path separators ('/' or '\'),
// null bytes, or leading dot segments by returning "".
func SanitizeSlug(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed == "." {
		return ""
	}
	if strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, "/\\\x00") {
		return ""
	}
	if strings.HasPrefix(trimmed, ".") {
		return ""
	}

	var b strings.Builder
	b.Grow(len(trimmed))
	lastDash := false
	for _, r := range trimmed {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(unicode.ToLower(r))
			lastDash = false
		case r == '_' || r == '.':
			b.WriteRune(r)
			lastDash = false
		case r == '-' || unicode.IsSpace(r):
			if b.Len() > 0 && !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		default:
			if b.Len() > 0 && !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}

	slug := strings.Trim(b.String(), "-_.")
	if slug == "" || slug == "." || strings.Contains(slug, "..") {
		return ""
	}

	// Enforce maximum rune length cleanly.
	runes := []rune(slug)
	if len(runes) > maxSlugLength {
		slug = strings.Trim(string(runes[:maxSlugLength]), "-_.")
	}
	if slug == "" || slug == "." || strings.Contains(slug, "..") {
		return ""
	}
	return slug
}

// ParseSkillMarkdown parses a SKILL.md document with optional YAML frontmatter (`--- ... ---`)
// and Markdown instruction body without requiring external YAML dependencies.
func ParseSkillMarkdown(slug, raw string) ParsedSkill {
	normalized := normalizeNewlines(stripUTF8BOM(raw))
	fmLines, body := splitFrontmatter(normalized)

	parsed := ParsedSkill{
		Body: strings.TrimSpace(body),
	}

	if len(fmLines) > 0 {
		parseFrontmatterLines(fmLines, &parsed)
	}

	cleanSlug := SanitizeSlug(slug)
	if parsed.Name == "" {
		if strings.TrimSpace(slug) != "" {
			parsed.Name = strings.TrimSpace(slug)
		} else {
			parsed.Name = cleanSlug
		}
	}

	if cleanSlug != "" {
		parsed.Key = cleanSlug
	} else {
		parsed.Key = SanitizeSlug(parsed.Name)
	}

	if parsed.Description == "" {
		parsed.Description = extractFallbackDescription(parsed.Body)
	}

	return parsed
}

// FormatSkillMarkdown formats skill metadata and Markdown body into a standard SKILL.md document.
func FormatSkillMarkdown(name, description string, tags []string, body string) string {
	return formatSkillMarkdown(name, description, tags, nil, false, body)
}

func formatSkillMarkdown(name, description string, tags, allowedTools []string, disableModelInvocation bool, body string) string {
	var b strings.Builder
	b.WriteString("---\n")

	if n := strings.TrimSpace(name); n != "" {
		b.WriteString("name: ")
		b.WriteString(formatYAMLScalar(n))
		b.WriteByte('\n')
	}

	if d := strings.TrimSpace(normalizeNewlines(description)); d != "" {
		if strings.Contains(d, "\n") {
			b.WriteString("description: |-\n")
			for _, line := range strings.Split(d, "\n") {
				if line == "" {
					b.WriteByte('\n')
				} else {
					b.WriteString("  ")
					b.WriteString(line)
					b.WriteByte('\n')
				}
			}
		} else {
			b.WriteString("description: ")
			b.WriteString(formatYAMLScalar(d))
			b.WriteByte('\n')
		}
	}

	cleanTags := dedupeTrimmed(tags)
	if len(cleanTags) > 0 {
		b.WriteString("tags: [")
		for i, t := range cleanTags {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(formatYAMLListItem(t))
		}
		b.WriteString("]\n")
	}

	cleanTools := dedupeTrimmed(allowedTools)
	if len(cleanTools) > 0 {
		b.WriteString("allowed_tools: [")
		for i, t := range cleanTools {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(formatYAMLListItem(t))
		}
		b.WriteString("]\n")
	}

	if disableModelInvocation {
		b.WriteString("disable_model_invocation: true\n")
	}

	b.WriteString("---\n")

	cleanBody := strings.TrimSpace(normalizeNewlines(body))
	if cleanBody != "" {
		b.WriteByte('\n')
		b.WriteString(cleanBody)
		b.WriteByte('\n')
	}
	return b.String()
}

func stripUTF8BOM(s string) string {
	return strings.TrimPrefix(s, "\uFEFF")
}

func normalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func splitFrontmatter(doc string) ([]string, string) {
	lines := strings.Split(doc, "\n")
	if len(lines) == 0 {
		return nil, doc
	}
	if strings.TrimRight(lines[0], " \t") != "---" {
		return nil, doc
	}

	for i := 1; i < len(lines); i++ {
		trimmed := strings.TrimRight(lines[i], " \t")
		if trimmed == "---" || trimmed == "..." {
			body := ""
			if i+1 < len(lines) {
				body = strings.Join(lines[i+1:], "\n")
			}
			return lines[1:i], body
		}
	}

	// Unclosed frontmatter delimiter: treat entire input as plain Markdown body.
	return nil, doc
}

func parseFrontmatterLines(lines []string, dst *ParsedSkill) {
	i := 0
	for i < len(lines) {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			i++
			continue
		}

		// Only top-level key: value pairs are processed here.
		if leadingIndent(line) > 0 {
			i++
			continue
		}

		colonIdx := strings.IndexByte(line, ':')
		if colonIdx <= 0 {
			i++
			continue
		}

		rawKey := strings.TrimSpace(line[:colonIdx])
		normKey := normalizeFrontmatterKey(rawKey)
		valPart := strings.TrimSpace(line[colonIdx+1:])
		i++

		// 1. Block scalar: |, |-, |+, >, >-, >+
		if style, chomp, explicitIndent, ok := parseBlockScalarHeader(valPart); ok {
			var blockLines []string
			for i < len(lines) {
				next := lines[i]
				if strings.TrimSpace(next) == "" {
					blockLines = append(blockLines, "")
					i++
					continue
				}
				if leadingIndent(next) == 0 {
					break
				}
				blockLines = append(blockLines, next)
				i++
			}
			val := decodeBlockScalar(blockLines, style, chomp, explicitIndent)
			assignScalarField(dst, normKey, val)
			continue
		}

		// 2. Empty value (or comment-only): may be multiline array, nested map, or indented scalar.
		valNoComment := stripInlineComment(valPart)
		if valNoComment == "" {
			items, nestedMap, plainLines, consumed := consumeIndentedOrListBlock(lines[i:])
			i += consumed
			if len(items) > 0 {
				assignListField(dst, normKey, items)
			} else if len(nestedMap) > 0 {
				if dst.Metadata == nil {
					dst.Metadata = make(map[string]string, len(nestedMap))
				}
				for mk, mv := range nestedMap {
					if normKey == "metadata" {
						dst.Metadata[mk] = mv
					} else {
						dst.Metadata[normKey+"."+mk] = mv
					}
				}
			} else if len(plainLines) > 0 {
				assignScalarField(dst, normKey, strings.Join(plainLines, " "))
			}
			continue
		}

		// 3. Inline YAML array: [a, b, "c"]
		if strings.HasPrefix(valNoComment, "[") && strings.HasSuffix(valNoComment, "]") {
			items := parseInlineArray(valNoComment)
			assignListField(dst, normKey, items)
			continue
		}

		// 4. Scalar value (quoted or unquoted), with optional indented plain continuation lines.
		scalar, wasQuoted := parseYAMLScalar(valPart)
		if !wasQuoted {
			var cont []string
			for i < len(lines) {
				next := lines[i]
				nt := strings.TrimSpace(next)
				if nt == "" {
					// Look ahead: only keep blank line if followed by an indented plain continuation.
					if hasIndentedPlainContinuation(lines[i+1:]) {
						cont = append(cont, "\n")
						i++
						continue
					}
					break
				}
				if leadingIndent(next) == 0 || strings.HasPrefix(nt, "#") || strings.HasPrefix(nt, "- ") || nt == "-" {
					break
				}
				cont = append(cont, stripInlineComment(nt))
				i++
			}
			if len(cont) > 0 {
				var sb strings.Builder
				sb.WriteString(scalar)
				for _, part := range cont {
					if part == "\n" {
						sb.WriteByte('\n')
					} else {
						if sb.Len() > 0 && !strings.HasSuffix(sb.String(), "\n") {
							sb.WriteByte(' ')
						}
						sb.WriteString(part)
					}
				}
				scalar = strings.TrimSpace(sb.String())
			}
		}

		assignScalarField(dst, normKey, scalar)
	}
}

func normalizeFrontmatterKey(k string) string {
	k = strings.TrimSpace(k)
	k = strings.Trim(k, `"'`)
	k = strings.ToLower(k)
	return strings.ReplaceAll(k, "-", "_")
}

func assignScalarField(dst *ParsedSkill, key, val string) {
	val = strings.TrimSpace(val)
	switch key {
	case "name":
		dst.Name = val
	case "description":
		dst.Description = val
	case "tags":
		dst.Tags = parseCommaSeparatedList(val)
	case "allowed_tools", "tools":
		dst.AllowedTools = parseCommaSeparatedList(val)
	case "disable_model_invocation":
		if b, ok := parseYAMLBool(val); ok {
			dst.DisableModelInvocation = b
		}
	default:
		if key != "" && val != "" {
			if dst.Metadata == nil {
				dst.Metadata = make(map[string]string)
			}
			dst.Metadata[key] = val
		}
	}
}

func assignListField(dst *ParsedSkill, key string, items []string) {
	cleaned := dedupeTrimmed(items)
	switch key {
	case "tags":
		dst.Tags = cleaned
	case "allowed_tools", "tools":
		dst.AllowedTools = cleaned
	default:
		if key != "" && len(cleaned) > 0 {
			if dst.Metadata == nil {
				dst.Metadata = make(map[string]string)
			}
			dst.Metadata[key] = strings.Join(cleaned, ", ")
		}
	}
}

func parseBlockScalarHeader(val string) (style byte, chomp byte, explicitIndent int, ok bool) {
	header := stripInlineComment(strings.TrimSpace(val))
	if header == "" {
		return 0, 0, 0, false
	}
	if header[0] != '|' && header[0] != '>' {
		return 0, 0, 0, false
	}
	style = header[0]
	rest := header[1:]
	if len(rest) > 2 {
		return 0, 0, 0, false
	}
	for j := 0; j < len(rest); j++ {
		c := rest[j]
		switch {
		case (c == '-' || c == '+') && chomp == 0:
			chomp = c
		case c >= '1' && c <= '9' && explicitIndent == 0:
			explicitIndent = int(c - '0')
		default:
			return 0, 0, 0, false
		}
	}
	return style, chomp, explicitIndent, true
}

func decodeBlockScalar(lines []string, style, chomp byte, explicitIndent int) string {
	// Determine base indentation from first non-empty line unless explicitly specified.
	baseIndent := explicitIndent
	if baseIndent == 0 {
		for _, l := range lines {
			if strings.TrimSpace(l) != "" {
				baseIndent = leadingIndent(l)
				break
			}
		}
	}

	// Count and separate trailing blank lines for chomping.
	end := len(lines)
	for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	trailingBlanks := len(lines) - end
	contentLines := lines[:end]

	stripped := make([]string, len(contentLines))
	for i, l := range contentLines {
		if strings.TrimSpace(l) == "" {
			stripped[i] = ""
			continue
		}
		stripped[i] = stripLeadingSpaces(l, baseIndent)
	}

	var result string
	if style == '|' {
		result = strings.Join(stripped, "\n")
	} else {
		result = foldBlockLines(stripped)
	}

	switch chomp {
	case '-':
		return result
	case '+':
		if result == "" && trailingBlanks == 0 {
			return ""
		}
		return result + strings.Repeat("\n", trailingBlanks+1)
	default:
		// Clip mode: keep single trailing newline (caller trims for scalar fields).
		return result
	}
}

func foldBlockLines(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	var b strings.Builder
	blankCount := 0
	prevMoreIndented := false
	hasContent := false

	for _, line := range lines {
		if line == "" {
			blankCount++
			continue
		}

		moreIndented := len(line) > 0 && (line[0] == ' ' || line[0] == '\t')
		if hasContent {
			if blankCount > 0 {
				if prevMoreIndented || moreIndented {
					b.WriteString(strings.Repeat("\n", blankCount+1))
				} else {
					b.WriteString(strings.Repeat("\n", blankCount))
				}
			} else if prevMoreIndented || moreIndented {
				b.WriteByte('\n')
			} else {
				b.WriteByte(' ')
			}
		}
		b.WriteString(line)
		hasContent = true
		blankCount = 0
		prevMoreIndented = moreIndented
	}
	return b.String()
}

func consumeIndentedOrListBlock(rest []string) (items []string, nested map[string]string, plain []string, consumed int) {
	i := 0
	// Scan ahead to inspect what kind of block follows.
	mode := "" // "list" | "map" | "plain"
	for i < len(rest) {
		line := rest[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			// Only consume trailing blanks/comments if another block line follows.
			if !hasMatchingBlockContinuation(rest[i+1:], mode) {
				break
			}
			i++
			continue
		}

		indent := leadingIndent(line)
		isDash := trimmed == "-" || strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "-\t")

		if mode == "" {
			if isDash {
				mode = "list"
			} else if indent > 0 {
				if idx := strings.IndexByte(trimmed, ':'); idx > 0 {
					mode = "map"
				} else {
					mode = "plain"
				}
			} else {
				break
			}
		}

		switch mode {
		case "list":
			if !isDash {
				return items, nested, plain, i
			}
			rawItem := strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
			if rawItem != "" {
				val, _ := parseYAMLScalar(rawItem)
				if val != "" {
					items = append(items, val)
				}
			}
			i++
		case "map":
			if indent == 0 {
				return items, nested, plain, i
			}
			idx := strings.IndexByte(trimmed, ':')
			if idx <= 0 {
				i++
				continue
			}
			subKey := normalizeFrontmatterKey(trimmed[:idx])
			subVal, _ := parseYAMLScalar(strings.TrimSpace(trimmed[idx+1:]))
			if subKey != "" && subVal != "" {
				if nested == nil {
					nested = make(map[string]string)
				}
				nested[subKey] = subVal
			}
			i++
		case "plain":
			if indent == 0 || isDash {
				return items, nested, plain, i
			}
			plain = append(plain, stripInlineComment(trimmed))
			i++
		}
	}
	return items, nested, plain, i
}

func hasMatchingBlockContinuation(rest []string, mode string) bool {
	for _, line := range rest {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := leadingIndent(line)
		isDash := trimmed == "-" || strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "-\t")
		switch mode {
		case "list":
			return isDash
		case "map":
			return indent > 0 && strings.IndexByte(trimmed, ':') > 0
		case "plain":
			return indent > 0 && !isDash
		default:
			return isDash || indent > 0
		}
	}
	return false
}

func hasIndentedPlainContinuation(rest []string) bool {
	for _, line := range rest {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if leadingIndent(line) == 0 || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "- ") || trimmed == "-" {
			return false
		}
		return true
	}
	return false
}

func parseInlineArray(s string) []string {
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return nil
	}
	var items []string
	var cur strings.Builder
	var quote byte
	escaped := false

	flush := func() {
		raw := strings.TrimSpace(cur.String())
		cur.Reset()
		if raw == "" {
			return
		}
		val, _ := parseYAMLScalar(raw)
		if val != "" {
			items = append(items, val)
		}
	}

	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if quote != 0 {
			cur.WriteByte(c)
			if quote == '"' {
				if escaped {
					escaped = false
				} else if c == '\\' {
					escaped = true
				} else if c == '"' {
					quote = 0
				}
			} else if quote == '\'' {
				if c == '\'' {
					if i+1 < len(inner) && inner[i+1] == '\'' {
						cur.WriteByte('\'')
						i++
					} else {
						quote = 0
					}
				}
			}
			continue
		}

		switch c {
		case '"', '\'':
			quote = c
			cur.WriteByte(c)
		case ',':
			flush()
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return items
}

func parseYAMLScalar(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}

	// Double-quoted scalar.
	if s[0] == '"' {
		if val, ok := unquoteDoubleYAML(s); ok {
			return val, true
		}
	}

	// Single-quoted scalar.
	if s[0] == '\'' {
		if val, ok := unquoteSingleYAML(s); ok {
			return val, true
		}
	}

	return stripInlineComment(s), false
}

func unquoteDoubleYAML(s string) (string, bool) {
	if len(s) < 2 || s[0] != '"' {
		return "", false
	}
	var b strings.Builder
	escaped := false
	for i := 1; i < len(s); i++ {
		c := s[i]
		if escaped {
			switch c {
			case '"':
				b.WriteByte('"')
			case '\\':
				b.WriteByte('\\')
			case '/':
				b.WriteByte('/')
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case '0':
				b.WriteByte(0)
			default:
				b.WriteByte(c)
			}
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if c == '"' {
			trailing := strings.TrimSpace(s[i+1:])
			if trailing == "" || strings.HasPrefix(trailing, "#") {
				return b.String(), true
			}
			return "", false
		}
		b.WriteByte(c)
	}
	return "", false
}

func unquoteSingleYAML(s string) (string, bool) {
	if len(s) < 2 || s[0] != '\'' {
		return "", false
	}
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		c := s[i]
		if c == '\'' {
			if i+1 < len(s) && s[i+1] == '\'' {
				b.WriteByte('\'')
				i++
				continue
			}
			trailing := strings.TrimSpace(s[i+1:])
			if trailing == "" || strings.HasPrefix(trailing, "#") {
				return b.String(), true
			}
			return "", false
		}
		b.WriteByte(c)
	}
	return "", false
}

func stripInlineComment(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || s[0] == '#' {
		return ""
	}
	var quote byte
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if quote == '"' {
				if escaped {
					escaped = false
				} else if c == '\\' {
					escaped = true
				} else if c == '"' {
					quote = 0
				}
			} else if quote == '\'' {
				if c == '\'' {
					if i+1 < len(s) && s[i+1] == '\'' {
						i++
					} else {
						quote = 0
					}
				}
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '#' && i > 0 && (s[i-1] == ' ' || s[i-1] == '\t') {
			return strings.TrimSpace(s[:i])
		}
	}
	return s
}

func parseYAMLBool(s string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "yes", "on", "1":
		return true, true
	case "false", "no", "off", "0":
		return false, true
	default:
		return false, false
	}
}

func parseCommaSeparatedList(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return dedupeTrimmed(out)
}

func dedupeTrimmed(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		t := strings.TrimSpace(item)
		if t == "" {
			continue
		}
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func extractFallbackDescription(body string) string {
	if strings.TrimSpace(body) == "" {
		return ""
	}
	inFence := false
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		// Skip pure horizontal rules.
		if isHorizontalRule(trimmed) {
			continue
		}
		cleaned := stripMarkdownLinePrefix(trimmed)
		if cleaned == "" {
			continue
		}
		runes := []rune(cleaned)
		if len(runes) > maxFallbackDescRunes {
			return strings.TrimSpace(string(runes[:maxFallbackDescRunes])) + "..."
		}
		return cleaned
	}
	return ""
}

func isHorizontalRule(s string) bool {
	if len(s) < 3 {
		return false
	}
	ch := s[0]
	if ch != '-' && ch != '*' && ch != '_' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] != ch && s[i] != ' ' {
			return false
		}
	}
	return true
}

func stripMarkdownLinePrefix(s string) string {
	for {
		switch {
		case strings.HasPrefix(s, "#"):
			s = strings.TrimSpace(strings.TrimLeft(s, "#"))
		case strings.HasPrefix(s, ">"):
			s = strings.TrimSpace(strings.TrimPrefix(s, ">"))
		case strings.HasPrefix(s, "- "):
			s = strings.TrimSpace(s[2:])
		case strings.HasPrefix(s, "* "):
			s = strings.TrimSpace(s[2:])
		case strings.HasPrefix(s, "+ "):
			s = strings.TrimSpace(s[2:])
		default:
			return s
		}
	}
}

func leadingIndent(line string) int {
	n := 0
	for n < len(line) && (line[n] == ' ' || line[n] == '\t') {
		n++
	}
	return n
}

func stripLeadingSpaces(line string, n int) string {
	removed := 0
	i := 0
	for i < len(line) && removed < n {
		if line[i] == ' ' || line[i] == '\t' {
			i++
			removed++
		} else {
			break
		}
	}
	return line[i:]
}

func formatYAMLScalar(s string) string {
	if needsYAMLQuoting(s, false) {
		return quoteDoubleYAML(s)
	}
	return s
}

func formatYAMLListItem(s string) string {
	if needsYAMLQuoting(s, true) {
		return quoteDoubleYAML(s)
	}
	return s
}

func needsYAMLQuoting(s string, inFlowList bool) bool {
	if s == "" {
		return true
	}
	if strings.TrimSpace(s) != s {
		return true
	}
	lower := strings.ToLower(s)
	switch lower {
	case "true", "false", "yes", "no", "on", "off", "null", "~":
		return true
	}
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return true
	}
	if strings.ContainsAny(s, "\"'\n\r\t#:") {
		return true
	}
	if inFlowList && strings.ContainsAny(s, "[],{}") {
		return true
	}
	switch s[0] {
	case '-', '?', '&', '*', '!', '|', '>', '%', '@', '`', '[', ']', '{', '}':
		return true
	}
	return false
}

func quoteDoubleYAML(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				b.WriteString(fmt.Sprintf(`\u%04x`, r))
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
