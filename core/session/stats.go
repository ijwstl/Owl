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

	stats := &SessionStats{
		SessionID:        sessionID,
		ContextMaxTokens: resolveMaxContextTokens(cfg, cfg.Models.Roles.PrimaryProviderID, cfg.Models.Roles.PrimaryModel),
	}

	var lastProviderID, lastModel string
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
		if p.ProviderID != "" {
			lastProviderID = p.ProviderID
		}
		if p.Model != "" {
			lastModel = p.Model
		}
		if p.ContextMaxTokens > 0 {
			stats.ContextMaxTokens = p.ContextMaxTokens
		}
	}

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

	// Use latest reported prompt + output tokens if available AND no newer context compaction occurred;
	// otherwise estimate from system prompt + currently projected (compacted) messages.
	if stats.LastPromptTokens > 0 && lastCompactSeq <= lastAssistantSeq {
		stats.ContextUsedTokens = stats.LastPromptTokens + stats.LastOutputTokens
	} else {
		est := 0
		if composed, err := s.PreviewSystemPrompt(ctx, sessionID); err == nil && composed != nil {
			est += composed.TotalTokens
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
