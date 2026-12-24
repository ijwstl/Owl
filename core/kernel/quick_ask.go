package kernel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	quickAskMaxContextTurns = 12
	quickAskMaxTurnRunes    = 1200
	quickAskMaxTotalRunes   = 10000
	quickAskMaxQuoteRunes   = 3000
)

// QuickAskMessage is a single ephemeral turn inside the floating Quick Ask popup.
type QuickAskMessage struct {
	Role    string `json:"role"` // "user" | "assistant"
	Content string `json:"content"`
}

// QuickAskRequest initiates a lightweight, pure-text, zero-persistence streaming side Q&A.
type QuickAskRequest struct {
	SessionID     string            `json:"session_id,omitempty"`
	SelectedText  string            `json:"selected_text,omitempty"`
	ModelOverride string            `json:"model_override,omitempty"`
	Messages      []QuickAskMessage `json:"messages"`
}

// StreamQuickAsk executes an ephemeral pure-text LLM stream with optional read-only context
// from an existing main session and highlighted excerpt. It NEVER writes to SQLite or EventBus
// and never exposes tools or triggers approvals.
func (k *Kernel) StreamQuickAsk(ctx context.Context, req QuickAskRequest) (<-chan sdk.ChatChunk, error) {
	if k == nil {
		return nil, errors.New("quick ask: kernel is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	turns := make([]sdk.ChatMessage, 0, len(req.Messages))
	hasUser := false
	for _, m := range req.Messages {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		content := strings.TrimSpace(m.Content)
		if content == "" {
			continue
		}
		if role != "user" && role != "assistant" {
			continue
		}
		if role == "user" {
			hasUser = true
		}
		turns = append(turns, sdk.ChatMessage{
			Role:    role,
			Content: content,
		})
	}
	if !hasUser {
		return nil, errors.New("quick ask: at least one user message is required")
	}

	// Resolve Quick Ask model independently from the main/ACP session so external ACP model IDs
	// (e.g. claude-sonnet-4-6, gpt-5.4[high]) never fail against Owl's native provider.
	// Priority: explicit req.ModelOverride (only if valid native) > QuickAsk role > Light role > Primary role.
	cfg := k.Config.Current()
	virtualSess := &sdk.Session{
		Mode:      sdk.SessionModeChat,
		Incognito: true,
	}

	if explicit := strings.TrimSpace(req.ModelOverride); explicit != "" {
		virtualSess.ModelOverride = explicit
	} else if cfg != nil {
		if qaModel := strings.TrimSpace(cfg.Models.Roles.QuickAskModel); qaModel != "" {
			if qaProv := strings.TrimSpace(cfg.Models.Roles.QuickAskProviderID); qaProv != "" {
				virtualSess.ModelOverride = qaProv + "/" + qaModel
			} else {
				virtualSess.ModelOverride = qaModel
			}
		} else if lightModel := strings.TrimSpace(cfg.Models.Roles.LightModel); lightModel != "" {
			if lightProv := strings.TrimSpace(cfg.Models.Roles.LightProviderID); lightProv != "" {
				virtualSess.ModelOverride = lightProv + "/" + lightModel
			} else {
				virtualSess.ModelOverride = lightModel
			}
		}
	}

	var contextExcerpt string
	sid := strings.TrimSpace(req.SessionID)
	if sid != "" && k.Sessions != nil {
		contextExcerpt = k.buildQuickAskMainContext(ctx, sid)
	}

	resolver := k.modelResolver
	if resolver == nil {
		resolver = k.defaultModelResolver
	}
	provider, modelName, err := resolver(ctx, cfg, virtualSess)
	if err != nil {
		return nil, err
	}

	sysPrompt := buildQuickAskSystemPrompt(contextExcerpt, strings.TrimSpace(req.SelectedText))
	chatMessages := make([]sdk.ChatMessage, 0, 1+len(turns))
	chatMessages = append(chatMessages, sdk.ChatMessage{
		Role:    "system",
		Content: sysPrompt,
	})
	chatMessages = append(chatMessages, turns...)

	return provider.ChatStream(ctx, sdk.ChatRequest{
		Model:    modelName,
		Messages: chatMessages,
		Tools:    nil, // Strictly pure-text lightweight Q&A: zero tools, zero approvals.
	})
}

func (k *Kernel) buildQuickAskMainContext(ctx context.Context, sessionID string) string {
	events, err := k.Sessions.ListActiveBranchEvents(ctx, sessionID)
	if err != nil || len(events) == 0 {
		return ""
	}

	type msgPair struct {
		role string
		text string
	}
	collected := make([]msgPair, 0, len(events))
	for _, ev := range events {
		switch ev.EventType {
		case sdk.EventUserMessage:
			var p session.UserMessagePayload
			if json.Unmarshal(ev.Payload, &p) == nil && strings.TrimSpace(p.Content) != "" {
				collected = append(collected, msgPair{role: "User", text: strings.TrimSpace(p.Content)})
			}
		case sdk.EventAssistantMessage:
			var p session.AssistantMessagePayload
			if json.Unmarshal(ev.Payload, &p) == nil && strings.TrimSpace(p.Content) != "" {
				collected = append(collected, msgPair{role: "Assistant", text: strings.TrimSpace(p.Content)})
			}
		}
	}
	if len(collected) == 0 {
		return ""
	}
	if len(collected) > quickAskMaxContextTurns {
		collected = collected[len(collected)-quickAskMaxContextTurns:]
	}

	var b strings.Builder
	totalRunes := 0
	for _, item := range collected {
		snippet := truncateQuickAskRunes(item.text, quickAskMaxTurnRunes)
		line := fmt.Sprintf("[%s]: %s\n", item.role, snippet)
		lineLen := len([]rune(line))
		if totalRunes+lineLen > quickAskMaxTotalRunes {
			break
		}
		b.WriteString(line)
		totalRunes += lineLen
	}
	return strings.TrimSpace(b.String())
}

func buildQuickAskSystemPrompt(mainContext, selectedText string) string {
	var b strings.Builder
	b.WriteString("You are Owl's Quick Ask (随时问) temporary side assistant.\n")
	b.WriteString("- Answer the user's ad-hoc question concisely, accurately, and in the same language as the user.\n")
	b.WriteString("- This is a lightweight, ephemeral side conversation that is NOT saved to the database and has NO access to local files, shell, or tools. Never claim to run commands or edit files.\n")
	b.WriteString("- Use the background context and/or quoted excerpt below when relevant.\n")

	if mainContext != "" {
		b.WriteString("\n<main_conversation_context>\n")
		b.WriteString(mainContext)
		b.WriteString("\n</main_conversation_context>\n")
	}
	if selectedText != "" {
		b.WriteString("\n<quoted_excerpt>\n")
		b.WriteString(truncateQuickAskRunes(selectedText, quickAskMaxQuoteRunes))
		b.WriteString("\n</quoted_excerpt>\n")
	}
	return b.String()
}

func truncateQuickAskRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	if maxRunes <= 1 {
		return "…"
	}
	return string(r[:maxRunes-1]) + "…"
}

func registerQuickAskRoutes(v1 *gin.RouterGroup, k *Kernel) {
	v1.POST("/quick-ask/stream", func(c *gin.Context) {
		var req QuickAskRequest
		if err := bindJSON(c, &req, false); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		ch, err := k.StreamQuickAsk(c.Request.Context(), req)
		if err != nil {
			respondServiceError(c, err)
			return
		}

		w := c.Writer
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)

		flusher, canFlush := w.(http.Flusher)
		writeFrame := func(payload map[string]any) {
			raw, mErr := json.Marshal(payload)
			if mErr != nil {
				return
			}
			_, _ = w.Write([]byte("data: "))
			_, _ = w.Write(raw)
			_, _ = w.Write([]byte("\n\n"))
			if canFlush {
				flusher.Flush()
			}
		}

		for {
			select {
			case <-c.Request.Context().Done():
				return
			case chunk, ok := <-ch:
				if !ok {
					writeFrame(map[string]any{"done": true})
					return
				}
				if chunk.Err != nil {
					writeFrame(map[string]any{"error": chunk.Err.Error()})
					return
				}
				if chunk.ContentDelta != "" || chunk.ReasoningDelta != "" {
					frame := map[string]any{}
					if chunk.ContentDelta != "" {
						frame["content_delta"] = chunk.ContentDelta
					}
					if chunk.ReasoningDelta != "" {
						frame["reasoning_delta"] = chunk.ReasoningDelta
					}
					writeFrame(frame)
				}
			}
		}
	})
}
