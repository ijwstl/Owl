package session

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	autoTitleTimeout   = 25 * time.Second
	maxCJKTitleRunes   = 12
	maxASCIITitleRunes = 32
)

var (
	reThinkBlock  = regexp.MustCompile(`(?is)<think>.*?</think>`)
	reTitlePrefix = regexp.MustCompile(`^(?:标题|会话标题|title)\s*[:：\-]\s*`)
)

func isDefaultSessionTitle(title string) bool {
	t := strings.TrimSpace(title)
	switch strings.ToLower(t) {
	case "", strings.ToLower(DefaultSessionTitle), "new conversation", "new chat", "untitled":
		return true
	default:
		return false
	}
}

// extractUserPromptMeta separates leading control lines (`[Attached File: ...]`, `[Attached Folder: ...]`,
// `[Skill: ...]`) from the clean user prompt text.
func extractUserPromptMeta(raw string) (cleanText string, attachedNames []string, skillKeys []string) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	var bodyLines []string
	inHeader := true
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if inHeader {
			if trimmed == "" {
				continue
			}
			if strings.HasPrefix(trimmed, "[Attached File:") && strings.HasSuffix(trimmed, "]") {
				p := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "[Attached File:"), "]"))
				if p != "" {
					attachedNames = append(attachedNames, filepath.Base(p))
				}
				continue
			}
			if strings.HasPrefix(trimmed, "[Attached Image:") && strings.HasSuffix(trimmed, "]") {
				p := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "[Attached Image:"), "]"))
				if p != "" {
					attachedNames = append(attachedNames, filepath.Base(p))
				}
				continue
			}
			if strings.HasPrefix(trimmed, "[Attached Folder:") && strings.HasSuffix(trimmed, "]") {
				p := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "[Attached Folder:"), "]"))
				if p != "" {
					attachedNames = append(attachedNames, filepath.Base(p))
				}
				continue
			}
			if strings.HasPrefix(trimmed, "[Skill:") && strings.HasSuffix(trimmed, "]") {
				val := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "[Skill:"), "]"))
				if idx := strings.Index(val, "|"); idx >= 0 {
					val = strings.TrimSpace(val[:idx])
				}
				if val != "" {
					skillKeys = append(skillKeys, val)
				}
				continue
			}
			inHeader = false
		}
		bodyLines = append(bodyLines, line)
	}
	return strings.TrimSpace(strings.Join(bodyLines, "\n")), attachedNames, skillKeys
}

// maybeScheduleAutoTitleFromPrompt asynchronously calls the Light (or active) LLM immediately
// upon the first user message of a root session with a default title, generating a concise
// title (~10 Chinese characters or fewer) solely from the user's first input.
func (s *Scheduler) maybeScheduleAutoTitleFromPrompt(sess *sdk.Session, rawUserInput string) {
	if s == nil || s.store == nil || s.modelResolver == nil {
		return
	}
	if sess == nil || sess.ParentSessionID != "" || !isDefaultSessionTitle(sess.Title) {
		return
	}

	promptForTitle := buildPromptForTitle(rawUserInput)
	if promptForTitle == "" {
		return
	}

	// Ensure we trigger at most once concurrently per session.
	s.mu.Lock()
	if s.autoTitling == nil {
		s.autoTitling = make(map[string]struct{})
	}
	if _, already := s.autoTitling[sess.ID]; already {
		s.mu.Unlock()
		return
	}
	s.autoTitling[sess.ID] = struct{}{}
	s.mu.Unlock()

	sessCopy := *sess
	baseCtx := s.appCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}

	go func() {
		defer func() {
			s.mu.Lock()
			delete(s.autoTitling, sessCopy.ID)
			s.mu.Unlock()
		}()

		ctx, cancel := context.WithTimeout(baseCtx, autoTitleTimeout)
		defer cancel()

		// Confirm session still has a default title and has not been manually renamed.
		latest, err := s.store.GetSession(ctx, sessCopy.ID)
		if err != nil || latest == nil || !isDefaultSessionTitle(latest.Title) {
			return
		}

		title := s.generateTitleWithLLM(ctx, &sessCopy, promptForTitle)
		if title == "" {
			title = fallbackTitleFromPrompt(rawUserInput)
		}
		if title == "" {
			return
		}

		// Re-check DB right before persisting so a manual rename during LLM latency always wins.
		latest, err = s.store.GetSession(ctx, sessCopy.ID)
		if err != nil || latest == nil || !isDefaultSessionTitle(latest.Title) {
			return
		}
		_ = s.store.UpdateTitle(ctx, sessCopy.ID, title)
	}()
}

func buildPromptForTitle(rawUserInput string) string {
	clean, files, skills := extractUserPromptMeta(rawUserInput)
	if clean != "" {
		return clean
	}
	if len(files) > 0 {
		limit := len(files)
		if limit > 3 {
			limit = 3
		}
		return "查看文件: " + strings.Join(files[:limit], ", ")
	}
	if len(skills) > 0 {
		return "使用技能: " + skills[0]
	}
	return strings.TrimSpace(rawUserInput)
}

func (s *Scheduler) generateTitleWithLLM(ctx context.Context, sess *sdk.Session, userMsg string) string {
	cfg := s.currentConfig()
	targetSess := *sess
	// Prefer configured Light model for fast/cheap title generation when available.
	if cfg != nil && strings.TrimSpace(cfg.Models.Roles.LightProviderID) != "" && strings.TrimSpace(cfg.Models.Roles.LightModel) != "" {
		targetSess.ModelOverride = strings.TrimSpace(cfg.Models.Roles.LightProviderID) + "/" + strings.TrimSpace(cfg.Models.Roles.LightModel)
	}

	provider, modelName, err := s.modelResolver(ctx, cfg, &targetSess)
	if (err != nil || provider == nil || strings.TrimSpace(modelName) == "") && targetSess.ModelOverride != sess.ModelOverride {
		// Fall back to the session's active/primary model if Light model is unavailable.
		provider, modelName, err = s.modelResolver(ctx, cfg, sess)
	}
	if err != nil || provider == nil || strings.TrimSpace(modelName) == "" {
		return ""
	}

	uSnippet := truncateRunes(userMsg, 500)
	temp := 0.2
	req := sdk.ChatRequest{
		SessionID:      sess.ID,
		ProviderID:     provider.ID(),
		Model:          modelName,
		Temperature:    &temp,
		MaxTokens:      128,
		ThinkingEffort: "off",
		Messages: []sdk.ChatMessage{
			{
				Role: "system",
				Content: "Generate a very concise, accurate conversation title based ONLY on the user's first message, in the exact same language as the user. " +
					"Output ONLY the title text without quotes, brackets, markdown, numbering, prefixes, or trailing punctuation. " +
					"Strictly keep Chinese titles within 10 characters (10字以内) and English titles within 5 words.",
			},
			{
				Role:    "user",
				Content: uSnippet,
			},
		},
	}

	ch, err := provider.ChatStream(ctx, req)
	if err != nil {
		return ""
	}
	var sb strings.Builder
	for chunk := range ch {
		if chunk.Err != nil {
			return ""
		}
		if chunk.ContentDelta != "" {
			sb.WriteString(chunk.ContentDelta)
		}
	}
	return sanitizeGeneratedTitle(sb.String())
}

func containsCJK(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			return true
		}
	}
	return false
}

func sanitizeGeneratedTitle(raw string) string {
	s := reThinkBlock.ReplaceAllString(raw, "")
	s = strings.TrimSpace(s)
	// Pick first non-empty line in case the model added blank leading lines or an explanation below.
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			s = trimmed
			break
		}
	}
	for {
		next := strings.TrimSpace(s)
		next = reTitlePrefix.ReplaceAllString(next, "")
		next = strings.TrimRight(next, "。.!！?？:：;；,，")
		next = strings.Trim(next, "\"'`“”‘’《》【】[]()#*:- ")
		next = strings.TrimSpace(next)
		if next == s {
			break
		}
		s = next
	}
	if s == "" {
		return ""
	}
	if containsCJK(s) {
		return truncateRunes(s, maxCJKTitleRunes)
	}
	return truncateRunes(s, maxASCIITitleRunes)
}

func fallbackTitleFromPrompt(prompt string) string {
	clean := buildPromptForTitle(prompt)
	if clean == "" {
		return ""
	}
	if idx := strings.IndexAny(clean, "\r\n"); idx >= 0 {
		clean = strings.TrimSpace(clean[:idx])
	}
	if clean == "" {
		return ""
	}
	if containsCJK(clean) {
		return truncateRunes(clean, 10)
	}
	return truncateRunes(clean, 24)
}

func truncateRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	var out []rune
	for _, r := range s {
		out = append(out, r)
		if len(out) >= max {
			break
		}
	}
	return strings.TrimSpace(string(out))
}
