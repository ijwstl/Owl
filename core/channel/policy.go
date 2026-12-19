package channel

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	defaultDeduperCapacity    = 2048
	defaultRouteCacheCapacity = 1024
	defaultStreamThrottle     = 400 * time.Millisecond
)

// AccessDecision represents the host-enforced ACL result for an inbound IM message.
type AccessDecision struct {
	Allowed      bool
	SilentIgnore bool
	DenyMessage  string
	Reason       string
}

// EvaluateAccess enforces unified DM/group access control and mention gating for IM channels.
// Desktop channel ("channel:desktop") always bypasses IM ACL checks.
func EvaluateAccess(policy sdk.ChannelPolicy, evt sdk.ChannelEvent) AccessDecision {
	if evt.ChannelID == "" || evt.ChannelID == "channel:desktop" {
		return AccessDecision{Allowed: true}
	}

	chatType := strings.ToLower(strings.TrimSpace(evt.ChatType))
	isGroup := chatType == "group" || chatType == "guild"

	if isGroup && policy.GroupDisabled {
		return AccessDecision{
			Allowed:      false,
			SilentIgnore: true,
			Reason:       "group_disabled",
		}
	}
	if !isGroup && policy.DMDisabled {
		return AccessDecision{
			Allowed:      false,
			SilentIgnore: strings.TrimSpace(policy.DenyMessage) == "",
			DenyMessage:  strings.TrimSpace(policy.DenyMessage),
			Reason:       "dm_disabled",
		}
	}

	// Mention gating applies to group/guild chats (slash commands explicitly targeting the bot still pass).
	if isGroup && policy.RequireMention && !evt.Mentioned {
		if _, _, isCmd := parseSlashCommand(evt.Text); !isCmd {
			return AccessDecision{
				Allowed:      false,
				SilentIgnore: true,
				Reason:       "mention_required",
			}
		}
	}

	effectivePolicy := strings.ToLower(strings.TrimSpace(policy.DMPolicy))
	if isGroup {
		effectivePolicy = strings.ToLower(strings.TrimSpace(policy.GroupPolicy))
	}
	if effectivePolicy == "" {
		effectivePolicy = "open"
	}

	if effectivePolicy == "allowlist" {
		if !isAllowedByList(policy.AllowFrom, evt.SenderID, evt.ExternalChatID) {
			deny := strings.TrimSpace(policy.DenyMessage)
			if deny == "" {
				deny = fmt.Sprintf("Access denied. Ask the Owl owner to allow your ID (%s).", strings.TrimSpace(evt.SenderID))
			}
			return AccessDecision{
				Allowed:      false,
				SilentIgnore: isGroup && strings.TrimSpace(policy.DenyMessage) == "",
				DenyMessage:  deny,
				Reason:       "not_in_allowlist",
			}
		}
	}

	return AccessDecision{Allowed: true}
}

func isAllowedByList(allowList []string, senderID, externalChatID string) bool {
	senderID = strings.TrimSpace(senderID)
	externalChatID = strings.TrimSpace(externalChatID)
	for _, raw := range allowList {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		if entry == "*" {
			return true
		}
		if senderID != "" && entry == senderID {
			return true
		}
		if externalChatID != "" && entry == externalChatID {
			return true
		}
	}
	return false
}

// eventDeduper provides bounded FIFO/LRU-style idempotent event deduplication across reconnects.
type eventDeduper struct {
	mu       sync.Mutex
	capacity int
	ring     []string
	next     int
	seen     map[string]struct{}
}

func newEventDeduper(capacity int) *eventDeduper {
	if capacity <= 0 {
		capacity = defaultDeduperCapacity
	}
	return &eventDeduper{
		capacity: capacity,
		ring:     make([]string, capacity),
		seen:     make(map[string]struct{}, capacity),
	}
}

// SeenOrAdd returns true if key was already observed, otherwise records it and returns false.
func (d *eventDeduper) SeenOrAdd(channelID, eventID string) bool {
	eventID = strings.TrimSpace(eventID)
	if eventID == "" {
		return false
	}
	key := strings.TrimSpace(channelID) + "\x00" + eventID

	d.mu.Lock()
	defer d.mu.Unlock()

	if _, ok := d.seen[key]; ok {
		return true
	}
	if old := d.ring[d.next]; old != "" {
		delete(d.seen, old)
	}
	d.ring[d.next] = key
	d.seen[key] = struct{}{}
	d.next = (d.next + 1) % d.capacity
	return false
}

// routeContext remembers the latest platform-specific routing attributes observed for (channelID, externalChatID),
// enabling outbound messages, streaming cards, and approval updates to reply in-thread or anchor passive replies.
type routeContext struct {
	MessageID string
	ChatType  string
	ThreadID  string
	Metadata  map[string]string
	UpdatedAt int64
}

type routeContextCache struct {
	mu       sync.RWMutex
	capacity int
	items    map[string]routeContext
}

func newRouteContextCache(capacity int) *routeContextCache {
	if capacity <= 0 {
		capacity = defaultRouteCacheCapacity
	}
	return &routeContextCache{
		capacity: capacity,
		items:    make(map[string]routeContext, 64),
	}
}

func routeKey(channelID, externalChatID string) string {
	return strings.TrimSpace(channelID) + "\x00" + strings.TrimSpace(externalChatID)
}

func (c *routeContextCache) Put(channelID, externalChatID string, rc routeContext) {
	if strings.TrimSpace(channelID) == "" || strings.TrimSpace(externalChatID) == "" {
		return
	}
	key := routeKey(channelID, externalChatID)
	now := time.Now().UnixMilli()
	if rc.UpdatedAt <= 0 {
		rc.UpdatedAt = now
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	prev, existed := c.items[key]
	merged := prev
	if rc.MessageID != "" {
		merged.MessageID = rc.MessageID
	}
	if rc.ChatType != "" {
		merged.ChatType = rc.ChatType
	}
	if rc.ThreadID != "" {
		merged.ThreadID = rc.ThreadID
	}
	if len(rc.Metadata) > 0 {
		if merged.Metadata == nil {
			merged.Metadata = make(map[string]string, len(rc.Metadata))
		}
		for k, v := range rc.Metadata {
			if strings.TrimSpace(v) != "" {
				merged.Metadata[k] = v
			}
		}
	}
	merged.UpdatedAt = rc.UpdatedAt

	if !existed && len(c.items) >= c.capacity {
		// Evict oldest entry.
		var oldestKey string
		var oldestTime int64 = 1<<62 - 1
		for k, v := range c.items {
			if v.UpdatedAt < oldestTime {
				oldestTime = v.UpdatedAt
				oldestKey = k
			}
		}
		if oldestKey != "" {
			delete(c.items, oldestKey)
		}
	}
	c.items[key] = merged
}

func (c *routeContextCache) Get(channelID, externalChatID string) (routeContext, bool) {
	c.mu.RLock()
	rc, ok := c.items[routeKey(channelID, externalChatID)]
	c.mu.RUnlock()
	if !ok {
		return routeContext{}, false
	}
	if len(rc.Metadata) > 0 {
		cp := make(map[string]string, len(rc.Metadata))
		for k, v := range rc.Metadata {
			cp[k] = v
		}
		rc.Metadata = cp
	}
	return rc, true
}

func (c *routeContextCache) DeleteChannel(channelID string) {
	prefix := strings.TrimSpace(channelID) + "\x00"
	c.mu.Lock()
	for k := range c.items {
		if strings.HasPrefix(k, prefix) {
			delete(c.items, k)
		}
	}
	c.mu.Unlock()
}

// activeStream tracks accumulated text and throttle state for a single streaming IM response.
type activeStream struct {
	ChannelID            string
	ExternalChatID       string
	SessionID            string
	RunID                string
	Started              bool
	AccumulatedContent   string
	AccumulatedReasoning string
	LastSentAt           time.Time
}

type streamTracker struct {
	mu       sync.Mutex
	active   map[string]*activeStream // key: channelID\0externalChatID\0runID
	finished map[string]int64         // key: channelID\0externalChatID\0runID -> unix ms
}

func newStreamTracker() *streamTracker {
	return &streamTracker{
		active:   make(map[string]*activeStream),
		finished: make(map[string]int64),
	}
}

func streamKey(channelID, externalChatID, runID string) string {
	return strings.TrimSpace(channelID) + "\x00" + strings.TrimSpace(externalChatID) + "\x00" + strings.TrimSpace(runID)
}

func (t *streamTracker) Accumulate(channelID, externalChatID, sessionID, runID, contentDelta, reasoningDelta string, minInterval time.Duration) (chunk sdk.ChannelStreamChunk, shouldSend bool) {
	if minInterval <= 0 {
		minInterval = defaultStreamThrottle
	}
	key := streamKey(channelID, externalChatID, runID)
	now := time.Now()

	t.mu.Lock()
	defer t.mu.Unlock()

	delete(t.finished, key)
	st, ok := t.active[key]
	if !ok {
		st = &activeStream{
			ChannelID:      channelID,
			ExternalChatID: externalChatID,
			SessionID:      sessionID,
			RunID:          runID,
		}
		t.active[key] = st
	}
	st.AccumulatedContent += contentDelta
	st.AccumulatedReasoning += reasoningDelta

	if !st.Started {
		st.Started = true
		st.LastSentAt = now
		return sdk.ChannelStreamChunk{
			ChannelID:            channelID,
			ExternalChatID:       externalChatID,
			SessionID:            sessionID,
			RunID:                runID,
			Phase:                "start",
			ContentDelta:         contentDelta,
			AccumulatedContent:   st.AccumulatedContent,
			ReasoningDelta:       reasoningDelta,
			AccumulatedReasoning: st.AccumulatedReasoning,
		}, true
	}

	if now.Sub(st.LastSentAt) < minInterval {
		return sdk.ChannelStreamChunk{}, false
	}
	st.LastSentAt = now
	return sdk.ChannelStreamChunk{
		ChannelID:            channelID,
		ExternalChatID:       externalChatID,
		SessionID:            sessionID,
		RunID:                runID,
		Phase:                "delta",
		ContentDelta:         contentDelta,
		AccumulatedContent:   st.AccumulatedContent,
		ReasoningDelta:       reasoningDelta,
		AccumulatedReasoning: st.AccumulatedReasoning,
	}, true
}

// FinishSegment closes an in-progress stream segment (for example, pre-tool thinking/text
// before a tool call) without marking the entire run as permanently streamed.
func (t *streamTracker) FinishSegment(channelID, externalChatID, runID string) (sdk.ChannelStreamChunk, bool) {
	key := streamKey(channelID, externalChatID, runID)

	t.mu.Lock()
	defer t.mu.Unlock()

	st, ok := t.active[key]
	if !ok {
		return sdk.ChannelStreamChunk{}, false
	}
	delete(t.active, key)

	return sdk.ChannelStreamChunk{
		ChannelID:            st.ChannelID,
		ExternalChatID:       st.ExternalChatID,
		SessionID:            st.SessionID,
		RunID:                st.RunID,
		Phase:                "end",
		AccumulatedContent:   st.AccumulatedContent,
		AccumulatedReasoning: st.AccumulatedReasoning,
	}, true
}

// Finish closes any open stream for (channelID, externalChatID, runID) and returns a final "end" chunk if one existed.
func (t *streamTracker) Finish(channelID, externalChatID, runID, finalContent, finalReasoning string) (sdk.ChannelStreamChunk, bool) {
	key := streamKey(channelID, externalChatID, runID)

	t.mu.Lock()
	defer t.mu.Unlock()

	st, ok := t.active[key]
	if !ok {
		return sdk.ChannelStreamChunk{}, false
	}
	delete(t.active, key)

	if strings.TrimSpace(finalContent) != "" {
		st.AccumulatedContent = finalContent
	}
	if strings.TrimSpace(finalReasoning) != "" {
		st.AccumulatedReasoning = finalReasoning
	}
	t.markFinishedLocked(key)

	return sdk.ChannelStreamChunk{
		ChannelID:            st.ChannelID,
		ExternalChatID:       st.ExternalChatID,
		SessionID:            st.SessionID,
		RunID:                st.RunID,
		Phase:                "end",
		AccumulatedContent:   st.AccumulatedContent,
		AccumulatedReasoning: st.AccumulatedReasoning,
	}, true
}

// FinishSession closes all active streams belonging to sessionID (used on status change to idle/error/waiting_approval).
func (t *streamTracker) FinishSession(sessionID string) []sdk.ChannelStreamChunk {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	var out []sdk.ChannelStreamChunk
	for key, st := range t.active {
		if st.SessionID != sessionID {
			continue
		}
		delete(t.active, key)
		t.markFinishedLocked(key)
		out = append(out, sdk.ChannelStreamChunk{
			ChannelID:            st.ChannelID,
			ExternalChatID:       st.ExternalChatID,
			SessionID:            st.SessionID,
			RunID:                st.RunID,
			Phase:                "end",
			AccumulatedContent:   st.AccumulatedContent,
			AccumulatedReasoning: st.AccumulatedReasoning,
		})
	}
	return out
}

func (t *streamTracker) WasStreamed(channelID, externalChatID, runID string) bool {
	if strings.TrimSpace(runID) == "" {
		return false
	}
	key := streamKey(channelID, externalChatID, runID)
	t.mu.Lock()
	_, ok := t.finished[key]
	t.mu.Unlock()
	return ok
}

func (t *streamTracker) markFinishedLocked(key string) {
	now := time.Now().UnixMilli()
	t.finished[key] = now
	if len(t.finished) > 512 {
		cutoff := now - int64(5*time.Minute/time.Millisecond)
		for k, ts := range t.finished {
			if ts < cutoff {
				delete(t.finished, k)
			}
		}
	}
}
