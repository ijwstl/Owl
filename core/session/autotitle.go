package session

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/owl-agent/owl/pkg/sdk"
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

// maybeScheduleAutoTitle asynchronously calls the Light (or active) LLM to generate a concise
// conversation title after the first completed turn of a root session with a default title.
func (r *sessionRunner) maybeScheduleAutoTitle(sess *sdk.Session, history []sdk.ChatMessage, assistantReply string) {
	if sess == nil || sess.ParentSessionID != "" || !isDefaultSessionTitle(sess.Title) {
		return
	}

	var firstUser string
	userCount := 0
	for _, m := range history {
		if m.Role == "user" && strings.TrimSpace(m.Content) != "" {
			userCount++
			if firstUser == "" {
				firstUser = strings.TrimSpace(m.Content)
			}
		}
	}
	// Only trigger automatically on the first exchange so user renames are never overwritten.
	if firstUser == "" || userCount > 2 {
		return
	}

	s := r.scheduler
	if s == nil || s.store == nil || s.modelResolver == nil {
		return
	}

	sessCopy := *sess
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		// Re-check DB in case the user manually renamed the session while the turn was finishing.
		latest, err := s.store.GetSession(ctx, sessCopy.ID)
		if err != nil || latest == nil || !isDefaultSessionTitle(latest.Title) {
			return
		}

		title := s.generateTitleWithLLM(ctx, &sessCopy, firstUser, assistantReply)
		if title == "" {
			title = fallbackTitleFromPrompt(firstUser)
		}
		if title == "" {
			return
		}
		_ = s.store.UpdateTitle(ctx, sessCopy.ID, title)
	}()
}

func (s *Scheduler) generateTitleWithLLM(ctx context.Context, sess *sdk.Session, userMsg, assistantMsg string) string {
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

	uSnippet := truncateRunes(userMsg, 400)
	aSnippet := truncateRunes(assistantMsg, 400)

	temp := 0.2
	req := sdk.ChatRequest{
		SessionID:   sess.ID,
		ProviderID:  provider.ID(),
		Model:       modelName,
		Temperature: &temp,
		MaxTokens:   48,
		Messages: []sdk.ChatMessage{
			{
				Role: "system",
				Content: "Generate a concise, descriptive conversation title in the same language as the user's message. " +
					"Output ONLY the title text without quotes, markdown, numbering, or trailing punctuation. " +
					"Keep it under 16 Chinese characters or 7 English words.",
			},
			{
				Role:    "user",
				Content: "User: " + uSnippet + "\n\nAssistant: " + aSnippet,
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

func sanitizeGeneratedTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.IndexAny(s, "\r\n"); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	for {
		next := strings.TrimSpace(s)
		next = strings.TrimRight(next, "。.!！?？:：;；")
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
	return truncateRunes(s, 40)
}

func fallbackTitleFromPrompt(prompt string) string {
	lines := strings.Split(strings.ReplaceAll(prompt, "\r\n", "\n"), "\n")
	for _, line := range lines {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "[Attached File:") || strings.HasPrefix(s, "[Attached Folder:") {
			continue
		}
		return truncateRunes(s, 24)
	}
	s := strings.TrimSpace(prompt)
	if idx := strings.IndexAny(s, "\r\n"); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	if s == "" {
		return ""
	}
	return truncateRunes(s, 24)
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
