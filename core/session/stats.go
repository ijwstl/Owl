package session

import (
	"context"
	"encoding/json"
	"math"
	"strings"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/pkg/sdk"
)

const fallbackDefaultContextTokens = 128000

// SessionStats aggregates real-time context window occupancy, prompt cache hit rate,
// and output generation throughput for a session.
type SessionStats struct {
	SessionID          string  `json:"session_id"`
	ContextUsedTokens  int     `json:"context_used_tokens"`
	ContextMaxTokens   int     `json:"context_max_tokens"`
	ContextUsageRatio  float64 `json:"context_usage_ratio"`
	LastPromptTokens   int     `json:"last_prompt_tokens"`
	LastCachedTokens   int     `json:"last_cached_tokens"`
	LastOutputTokens   int     `json:"last_output_tokens"`
	CacheHitRate       float64 `json:"cache_hit_rate"`
	TotalPromptTokens  int     `json:"total_prompt_tokens"`
	TotalCachedTokens  int     `json:"total_cached_tokens"`
	TotalOutputTokens  int     `json:"total_output_tokens"`
	LastTokensPerSec   float64 `json:"last_tokens_per_sec"`
	LastFirstTokenMs   int64   `json:"last_first_token_ms"`
	LastDurationMs     int64   `json:"last_duration_ms"`
	AssistantTurnCount int     `json:"assistant_turn_count"`
}

// GetSessionStats calculates context occupancy, prompt cache hit rate, and generation speed
// for sessionID from its active branch events and current model/runtime context configuration.
func (s *Scheduler) GetSessionStats(ctx context.Context, sessionID string) (*SessionStats, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sess, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	cfg := s.currentConfig()

	events, err := s.store.ListActiveBranchEvents(ctx, sessionID)
	if err != nil {
		return nil, err
	}

	isExternalRuntime := sess != nil && strings.TrimSpace(sess.RuntimeID) != "" && strings.TrimSpace(sess.RuntimeID) != sdk.DefaultRuntimeID
	defaultMaxCtx := fallbackDefaultContextTokens
	if cfg != nil && cfg.Runtime.DefaultMaxContextTokens > 0 {
		defaultMaxCtx = cfg.Runtime.DefaultMaxContextTokens
	}
	initialMaxCtx := defaultMaxCtx
	if !isExternalRuntime {
		initialMaxCtx = resolveMaxContextTokens(cfg, cfg.Models.Roles.PrimaryProviderID, cfg.Models.Roles.PrimaryModel)
	}

	stats := &SessionStats{
		SessionID:        sessionID,
		ContextMaxTokens: initialMaxCtx,
	}

	var lastProviderID, lastModel string
	var reportedMaxCtx int
	var lastContextUsedTokens int
	var lastAssistantSeq int64 = -1
	var lastCompactSeq int64 = -1
	for _, ev := range events {
		if _, isCompact := parseContextCompactedEvent(ev); isCompact {
			if ev.Seq > lastCompactSeq {
				lastCompactSeq = ev.Seq
			}
			continue
		}
		if ev.EventType != sdk.EventAssistantMessage {
			continue
		}
		var p AssistantMessagePayload
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			continue
		}
		if ev.Seq > lastAssistantSeq {
			lastAssistantSeq = ev.Seq
		}
		stats.AssistantTurnCount++
		stats.TotalPromptTokens += p.PromptTokens
		stats.TotalCachedTokens += p.CachedPromptTokens
		stats.TotalOutputTokens += p.OutputTokens
		stats.LastPromptTokens = p.PromptTokens
		stats.LastCachedTokens = p.CachedPromptTokens
		stats.LastOutputTokens = p.OutputTokens
		stats.LastTokensPerSec = p.TokensPerSec
		stats.LastFirstTokenMs = p.FirstTokenMs
		stats.LastDurationMs = p.DurationMs
		lastContextUsedTokens = p.ContextUsedTokens
		if p.ProviderID != "" {
			lastProviderID = p.ProviderID
		}
		if p.Model != "" {
			lastModel = p.Model
		}
		if p.ContextMaxTokens > 0 {
			reportedMaxCtx = p.ContextMaxTokens
			stats.ContextMaxTokens = p.ContextMaxTokens
		}
	}

	if isExternalRuntime {
		// External ACP runtimes manage their own context window; never overwrite ACP's reported window size
		// with Owl Native's primary model config.
		if reportedMaxCtx > 0 {
			stats.ContextMaxTokens = reportedMaxCtx
		} else {
			modelHint := lastModel
			if sess != nil && strings.TrimSpace(sess.ModelOverride) != "" {
				modelHint = strings.TrimSpace(sess.ModelOverride)
			}
			rtID := ""
			if sess != nil {
				rtID = sess.RuntimeID
			}
			stats.ContextMaxTokens = inferExternalContextMaxTokens(rtID, modelHint, defaultMaxCtx)
		}
	} else {
		if lastProviderID != "" || lastModel != "" {
			if maxCtx := resolveMaxContextTokens(cfg, lastProviderID, lastModel); maxCtx > 0 {
				stats.ContextMaxTokens = maxCtx
			}
		}
		if sess != nil && strings.TrimSpace(sess.ModelOverride) != "" {
			override := strings.TrimSpace(sess.ModelOverride)
			overrideProvider := cfg.Models.Roles.PrimaryProviderID
			overrideModel := override
			if idx := strings.IndexByte(override, '/'); idx > 0 {
				overrideProvider = strings.TrimSpace(override[:idx])
				overrideModel = strings.TrimSpace(override[idx+1:])
			}
			if maxCtx := resolveMaxContextTokens(cfg, overrideProvider, overrideModel); maxCtx > 0 {
				stats.ContextMaxTokens = maxCtx
			}
		}
	}

	// Prefer authoritative context_used_tokens reported directly by the runtime (e.g. ACP usage_update.used),
	// then latest reported prompt + output tokens if no newer compaction occurred; otherwise estimate from projected messages.
	if lastContextUsedTokens > 0 && lastCompactSeq <= lastAssistantSeq {
		stats.ContextUsedTokens = lastContextUsedTokens
	} else if stats.LastPromptTokens > 0 && lastCompactSeq <= lastAssistantSeq {
		stats.ContextUsedTokens = stats.LastPromptTokens + stats.LastOutputTokens
	} else {
		est := 0
		if !isExternalRuntime {
			if composed, err := s.PreviewSystemPrompt(ctx, sessionID); err == nil && composed != nil {
				est += composed.TotalTokens
			}
		}
		msgs, _ := ProjectChatMessages(events)
		est += estimateMessagesTokens(msgs)
		stats.ContextUsedTokens = est
	}

	if stats.ContextMaxTokens <= 0 {
		stats.ContextMaxTokens = fallbackDefaultContextTokens
	}
	stats.ContextUsageRatio = clampRatio(float64(stats.ContextUsedTokens) / float64(stats.ContextMaxTokens))

	if stats.LastPromptTokens > 0 {
		stats.CacheHitRate = clampRatio(float64(stats.LastCachedTokens) / float64(stats.LastPromptTokens))
	} else if stats.TotalPromptTokens > 0 {
		stats.CacheHitRate = clampRatio(float64(stats.TotalCachedTokens) / float64(stats.TotalPromptTokens))
	}

	_ = sess
	return stats, nil
}

func resolveMaxContextTokens(cfg *config.EffectiveConfig, providerID, modelID string) int {
	if cfg != nil {
		if maxCtx := cfg.ResolveModelMaxContext(providerID, modelID); maxCtx > 0 {
			return maxCtx
		}
	}
	return fallbackDefaultContextTokens
}

// inferExternalContextMaxTokens estimates a realistic default context window size for external ACP
// runtimes when the ACP engine has not yet reported an explicit usage_update.size value.
func inferExternalContextMaxTokens(runtimeID, modelHint string, fallback int) int {
	m := strings.ToLower(strings.TrimSpace(modelHint))
	rt := strings.ToLower(strings.TrimSpace(runtimeID))

	switch {
	case strings.Contains(m, "1m") || strings.Contains(m, "gemini"):
		return 1000000
	case strings.Contains(m, "claude") || strings.Contains(m, "sonnet") || strings.Contains(m, "opus") || strings.Contains(m, "haiku"):
		return 200000
	case strings.Contains(m, "gpt-5") || strings.Contains(m, "codex"):
		return 272000
	case strings.Contains(m, "gpt-4.1"):
		return 1000000
	case strings.Contains(m, "o3") || strings.Contains(m, "o4"):
		return 200000
	case strings.Contains(m, "deepseek"):
		return 128000
	}

	switch {
	case strings.Contains(rt, "gemini"):
		return 1000000
	case strings.Contains(rt, "claude"):
		return 200000
	case strings.Contains(rt, "codex"):
		return 272000
	}

	if fallback > 0 {
		return fallback
	}
	return fallbackDefaultContextTokens
}

func roundOneDecimal(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0
	}
	return math.Round(v*10) / 10
}

func clampRatio(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return math.Round(v*1000) / 1000
}
