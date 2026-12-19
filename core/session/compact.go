package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/owl-agent/owl/core/memory"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	compactLLMTimeout        = 60 * time.Second
	compactMaxInputRunes     = 48000
	compactMaxToolEntryRunes = 2400
	compactMaxOutputTokens   = 2048
)

// ErrNothingToCompact is returned when a session has too few messages to compact meaningfully.
var ErrNothingToCompact = errors.New("session: not enough conversation history to compact")

const ContextCompactedNoticeKind = "context_compacted"

// ContextCompactedPayload is persisted as a structured EventSystemNotice (kind="context_compacted")
// on the append-only session branch so it works cleanly with zero SQLite schema migrations.
// ProjectChatMessages uses the latest compaction checkpoint as a synthetic summary preamble and skips
// all earlier events with Seq < KeepFromSeq while preserving full history for audit/display.
type ContextCompactedPayload struct {
	Kind                  string `json:"kind"`
	Level                 string `json:"level,omitempty"`
	Message               string `json:"message,omitempty"`
	Summary               string `json:"summary"`
	KeepFromSeq           int64  `json:"keep_from_seq"`
	CompactedEventCount   int    `json:"compacted_event_count"`
	KeptRecentMessages    int    `json:"kept_recent_messages"`
	EstimatedBeforeTokens int    `json:"estimated_before_tokens"`
	EstimatedAfterTokens  int    `json:"estimated_after_tokens"`
	Model                 string `json:"model,omitempty"`
}

func parseContextCompactedEvent(ev sdk.SessionEvent) (ContextCompactedPayload, bool) {
	if ev.EventType != sdk.EventContextCompacted && ev.EventType != sdk.EventSystemNotice {
		return ContextCompactedPayload{}, false
	}
	var cp ContextCompactedPayload
	if err := json.Unmarshal(ev.Payload, &cp); err != nil {
		return ContextCompactedPayload{}, false
	}
	if ev.EventType == sdk.EventSystemNotice && cp.Kind != ContextCompactedNoticeKind {
		return ContextCompactedPayload{}, false
	}
	if strings.TrimSpace(cp.Summary) == "" {
		return ContextCompactedPayload{}, false
	}
	return cp, true
}

// CompactSession summarizes earlier turns of a session via the configured LLM and appends
// an EventContextCompacted checkpoint so subsequent LLM turns consume dramatically fewer tokens
// while preserving the append-only UI history and recent working context.
func (s *Scheduler) CompactSession(ctx context.Context, sessionID, focus string) (*ContextCompactedPayload, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, fmt.Errorf("%w: empty session id", sdk.ErrNotFound)
	}
	if s.store == nil {
		return nil, errors.New("session: store is nil")
	}
	if s.modelResolver == nil {
		return nil, errors.New("session: model resolver is not configured")
	}

	sess, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if sess.Status == sdk.SessionStatusRunning || sess.Status == sdk.SessionStatusWaitingApproval {
		return nil, ErrSessionBusy
	}

	// Also confirm no active runner goroutine or concurrent compaction is executing for this session.
	s.mu.Lock()
	if s.compacting == nil {
		s.compacting = make(map[string]struct{})
	}
	if _, already := s.compacting[sessionID]; already {
		s.mu.Unlock()
		return nil, ErrSessionBusy
	}
	runner := s.runners[sessionID]
	if runner != nil {
		runner.mu.Lock()
		running := runner.running
		runner.mu.Unlock()
		if running {
			s.mu.Unlock()
			return nil, ErrSessionBusy
		}
	}
	s.compacting[sessionID] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.compacting, sessionID)
		s.mu.Unlock()
	}()

	events, err := s.store.ListActiveBranchEvents(ctx, sessionID)
	if err != nil {
		return nil, err
	}

	beforeMsgs, _ := ProjectChatMessages(events)
	if len(beforeMsgs) < 2 {
		return nil, ErrNothingToCompact
	}

	// Determine compaction cut point `keepFromSeq`:
	// - Scan active events AFTER the latest prior compaction checkpoint.
	// - Collect EventUserMessage sequence boundaries.
	// - If >= 3 user messages exist in the uncompacted window, keep the latest user turn verbatim
	//   (starting at the last EventUserMessage.Seq) so immediate working context stays intact.
	// - Otherwise compact the entire current window (keepFromSeq = lastEvent.Seq + 1).
	// Landing strictly on an EventUserMessage boundary or past the last event guarantees we never
	// split an assistant(tool_calls) -> tool_result batch.
	lastCompactIdx := -1
	for i := len(events) - 1; i >= 0; i-- {
		if _, ok := parseContextCompactedEvent(events[i]); ok {
			lastCompactIdx = i
			break
		}
	}

	var userSeqs []int64
	for i := lastCompactIdx + 1; i < len(events); i++ {
		if events[i].EventType == sdk.EventUserMessage {
			userSeqs = append(userSeqs, events[i].Seq)
		}
	}

	lastSeq := events[len(events)-1].Seq
	keepFromSeq := lastSeq + 1
	if len(userSeqs) >= 3 {
		keepFromSeq = userSeqs[len(userSeqs)-1]
	}

	// Slice events that will be summarized (including any previous compaction checkpoint so chained compactions retain prior context).
	var eventsToCompact []sdk.SessionEvent
	compactedEventCount := 0
	for _, ev := range events {
		if ev.Seq < keepFromSeq {
			eventsToCompact = append(eventsToCompact, ev)
			if _, isCompact := parseContextCompactedEvent(ev); !isCompact {
				compactedEventCount++
			}
		}
	}
	compactMsgs, _ := ProjectChatMessages(eventsToCompact)
	if len(compactMsgs) < 2 {
		// Fall back to compacting everything when slicing left too little to summarize.
		keepFromSeq = lastSeq + 1
		eventsToCompact = events
		compactedEventCount = 0
		for _, ev := range events {
			if _, isCompact := parseContextCompactedEvent(ev); !isCompact {
				compactedEventCount++
			}
		}
		compactMsgs = beforeMsgs
	}

	transcript := formatMessagesForCompaction(compactMsgs)
	if strings.TrimSpace(transcript) == "" {
		return nil, ErrNothingToCompact
	}

	cfg := s.currentConfig()
	provider, modelName, err := s.modelResolver(ctx, cfg, sess)
	if err != nil || provider == nil || strings.TrimSpace(modelName) == "" {
		if err != nil {
			return nil, fmt.Errorf("compact: resolve model: %w", err)
		}
		return nil, errors.New("compact: no active model provider configured")
	}

	sysPrompt := "You are compacting an ongoing AI assistant conversation to free up context window space while preserving all essential state. " +
		"Write a crisp, high-signal structured summary in the same language as the conversation covering:\n" +
		"1. User Goals & Requirements (what the user asked to achieve)\n" +
		"2. Completed Work & Key Findings (exact file paths, symbols, commands, URLs, and verified facts)\n" +
		"3. Technical Decisions & Constraints (agreements, preferences, edge cases, and non-goals)\n" +
		"4. Open Issues & Next Steps (unresolved errors, pending tasks, or exact continuation point)\n" +
		"Be concise and factual; omit verbose raw logs or redundant back-and-forth, and output ONLY the summary."

	userPrompt := "Please summarize the following conversation history so the assistant can continue seamlessly:"
	if trimmedFocus := strings.TrimSpace(focus); trimmedFocus != "" {
		userPrompt += "\nSpecial focus requested by user: " + trimmedFocus
	}
	userPrompt += "\n\n<conversation_history>\n" + transcript + "\n</conversation_history>"

	callCtx, cancel := context.WithTimeout(ctx, compactLLMTimeout)
	defer cancel()

	temp := 0.2
	req := sdk.ChatRequest{
		SessionID:      sessionID,
		ProviderID:     provider.ID(),
		Model:          modelName,
		Temperature:    &temp,
		MaxTokens:      compactMaxOutputTokens,
		ThinkingEffort: "off",
		Messages: []sdk.ChatMessage{
			{Role: "system", Content: sysPrompt},
			{Role: "user", Content: userPrompt},
		},
	}

	ch, err := provider.ChatStream(callCtx, req)
	if err != nil {
		return nil, fmt.Errorf("compact: llm request failed: %w", err)
	}
	var sb strings.Builder
	for chunk := range ch {
		if chunk.Err != nil {
			return nil, fmt.Errorf("compact: llm stream error: %w", chunk.Err)
		}
		if chunk.ContentDelta != "" {
			sb.WriteString(chunk.ContentDelta)
		}
	}

	summary := strings.TrimSpace(reThinkBlock.ReplaceAllString(sb.String(), ""))
	if summary == "" {
		return nil, errors.New("compact: model returned an empty summary")
	}

	beforeTokens := estimateMessagesTokens(beforeMsgs)

	payload := ContextCompactedPayload{
		Kind:                  ContextCompactedNoticeKind,
		Level:                 "info",
		Summary:               summary,
		KeepFromSeq:           keepFromSeq,
		CompactedEventCount:   compactedEventCount,
		EstimatedBeforeTokens: beforeTokens,
		Model:                 modelName,
	}

	// Simulate post-compaction projection to record accurate after-token and kept-message counts.
	rawPayload, _ := json.Marshal(payload)
	simulated := append(append([]sdk.SessionEvent(nil), events...), sdk.SessionEvent{
		Seq:       lastSeq + 1,
		EventType: sdk.EventSystemNotice,
		Payload:   rawPayload,
	})
	afterMsgs, _ := ProjectChatMessages(simulated)
	payload.EstimatedAfterTokens = estimateMessagesTokens(afterMsgs)
	// Subtract the 2 synthetic preamble messages (user summary + assistant ack) to count kept recent messages.
	if len(afterMsgs) > 2 {
		payload.KeptRecentMessages = len(afterMsgs) - 2
	}
	payload.Message = fmt.Sprintf(
		"Context compacted (%d events summarized): ~%d → ~%d tokens",
		payload.CompactedEventCount,
		payload.EstimatedBeforeTokens,
		payload.EstimatedAfterTokens,
	)

	if _, err := s.store.AppendEvent(ctx, sessionID, "", DefaultChannelDesktop, sdk.EventSystemNotice, payload); err != nil {
		return nil, fmt.Errorf("compact: persist compaction event: %w", err)
	}

	return &payload, nil
}

func estimateMessagesTokens(msgs []sdk.ChatMessage) int {
	total := 0
	for _, m := range msgs {
		total += memory.EstimateTokens(m.Content)
		if m.Reasoning != "" {
			total += memory.EstimateTokens(m.Reasoning)
		}
		for _, tc := range m.ToolCalls {
			total += memory.EstimateTokens(tc.Name) + memory.EstimateTokens(string(tc.Arguments))
		}
	}
	return total
}

func formatMessagesForCompaction(msgs []sdk.ChatMessage) string {
	var b strings.Builder
	remaining := compactMaxInputRunes
	for _, m := range msgs {
		if remaining <= 200 {
			b.WriteString("\n...[earlier content truncated for compaction budget]...\n")
			break
		}
		var entry strings.Builder
		switch m.Role {
		case "user":
			entry.WriteString("[USER]: ")
			entry.WriteString(strings.TrimSpace(m.Content))
		case "assistant":
			entry.WriteString("[ASSISTANT]: ")
			if txt := strings.TrimSpace(m.Content); txt != "" {
				entry.WriteString(txt)
			}
			if len(m.ToolCalls) > 0 {
				names := make([]string, 0, len(m.ToolCalls))
				for _, tc := range m.ToolCalls {
					names = append(names, tc.Name)
				}
				if entry.Len() > len("[ASSISTANT]: ") {
					entry.WriteString(" ")
				}
				entry.WriteString("(tool_calls: " + strings.Join(names, ", ") + ")")
			}
		case "tool":
			entry.WriteString("[TOOL ")
			entry.WriteString(m.ToolName)
			entry.WriteString("]: ")
			entry.WriteString(truncateRunes(strings.TrimSpace(m.Content), compactMaxToolEntryRunes))
		default:
			continue
		}
		line := entry.String()
		runes := []rune(line)
		if len(runes) > remaining {
			line = string(runes[:remaining]) + "..."
			remaining = 0
		} else {
			remaining -= len(runes)
		}
		b.WriteString(line)
		b.WriteString("\n\n")
	}
	return strings.TrimSpace(b.String())
}
