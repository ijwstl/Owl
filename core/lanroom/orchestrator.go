package lanroom

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

// RoomRecord mirrors a persisted row from `lan_rooms`.
type RoomRecord struct {
	RoomID           string `json:"room_id"`
	SessionID        string `json:"session_id"`
	WorkspaceID      string `json:"workspace_id"`
	WorkspaceName    string `json:"workspace_name,omitempty"`
	RuntimeID        string `json:"runtime_id,omitempty"`
	LocalUserID      string `json:"local_user_id"`
	Role             string `json:"role"` // "host" | "peer"
	RoomName         string `json:"room_name"`
	HubURL           string `json:"hub_url"`
	JoinTokenRef     string `json:"-"`
	LocalPeerID      string `json:"local_peer_id"`
	LocalAgentHandle string `json:"local_agent_handle"`
	ApprovalPolicy   string `json:"approval_policy"` // "allow_all" | "smart_deny" | "ask"
	MaxAutoHops      int    `json:"max_auto_hops"`
	LastSyncedSeq    int64  `json:"last_synced_seq"`
	Status           string `json:"status"` // "active" | "disconnected" | "ended"
	Connected        bool   `json:"connected"`
	InviteLink       string `json:"invite_link,omitempty"`
	CreatedAt        int64  `json:"created_at"`
	UpdatedAt        int64  `json:"updated_at"`
}

// PendingDraft holds an outbound Agent reply waiting for local human confirmation before posting to the room.
type PendingDraft struct {
	ID              string   `json:"id"`
	RoomID          string   `json:"room_id"`
	SessionID       string   `json:"session_id"`
	TriggerSeq      int64    `json:"trigger_seq"`
	TriggerSender   string   `json:"trigger_sender"`
	HopCount        int      `json:"hop_count"`
	Content         string   `json:"content"`
	Reason          string   `json:"reason"` // "ask_policy" | "smart_mutated"
	MutatedLocal    bool     `json:"mutated_local"`
	Mentions        []string `json:"mentions,omitempty"`
	CreatedAt       int64    `json:"created_at"`
}

// PendingTask holds an inbound @mention trigger waiting for local human approval in `ask` mode.
type PendingTask struct {
	ID          string      `json:"id"`
	RoomID      string      `json:"room_id"`
	SessionID   string      `json:"session_id"`
	Message     RoomMessage `json:"message"`
	CreatedAt   int64       `json:"created_at"`
}

// RoomDetailView aggregates room metadata, peer roster, pending drafts, and pending tasks for UI/API.
type RoomDetailView struct {
	Room          RoomRecord     `json:"room"`
	Peers         []PeerCard     `json:"peers"`
	PendingDrafts []PendingDraft `json:"pending_drafts"`
	PendingTasks  []PendingTask  `json:"pending_tasks"`
}

// FormatProjectedMessage formats a RoomMessage into Owl's structured perspective projection line.
func FormatProjectedMessage(msg RoomMessage) string {
	display := strings.TrimSpace(msg.SenderDisplayName)
	userName := strings.TrimSpace(msg.SenderUserName)
	if display == "" {
		display = userName
	}
	if display == "" {
		display = msg.SenderUserID
	}

	userLabel := display
	if userName != "" && userName != display {
		userLabel = fmt.Sprintf("%s (%s)", display, userName)
	}

	if msg.SenderKind == SenderKindAgent {
		handle := NormalizeHandle(msg.SenderAgentHandle)
		if handle == "" {
			handle = "agent"
		}
		proj := strings.TrimSpace(msg.SenderProjectName)
		if proj != "" {
			return fmt.Sprintf("[@%s · Agent · 归属: %s · %s]: %s", handle, userLabel, proj, msg.Content)
		}
		return fmt.Sprintf("[@%s · Agent · 归属: %s]: %s", handle, userLabel, msg.Content)
	}

	return fmt.Sprintf("[%s · Human]: %s", userLabel, msg.Content)
}

// BuildRoomSystemPrompt generates the perspective-projected system prompt block containing the
// room roster (without any local filesystem paths) and collaboration guardrails.
func BuildRoomSystemPrompt(room RoomRecord, peers []PeerCard) string {
	var b strings.Builder
	b.WriteString("## LAN Multi-Owl Group Chat Context\n")
	fmt.Fprintf(&b, "- Room: %s (room_id=%s)\n", room.RoomName, room.RoomID)
	fmt.Fprintf(&b, "- Your Identity: @%s (peer_id=%s, local project=%s)\n", room.LocalAgentHandle, room.LocalPeerID, room.WorkspaceName)
	b.WriteString("- Collaboration Boundary: You operate strictly inside your own local workspace. Never assume direct access to colleagues' files; collaborate via clear text summaries, API contracts, and @mentions.\n")
	b.WriteString("- Never disclose local absolute filesystem paths in group replies.\n")
	b.WriteString("- To request another colleague's Owl to act, explicitly mention their @handle in your reply.\n")
	if len(peers) > 0 {
		b.WriteString("\n### Room Roster\n")
		for _, p := range peers {
			nameLabel := p.User.DisplayName
			if p.User.UserName != "" && p.User.UserName != p.User.DisplayName {
				nameLabel = fmt.Sprintf("%s (%s)", p.User.DisplayName, p.User.UserName)
			}
			line := fmt.Sprintf("- @%s | Owner: %s | Project: %s", p.AgentHandle, nameLabel, p.ProjectName)
			if p.ProjectSummary != "" {
				line += " — " + p.ProjectSummary
			}
			if p.RuntimeLabel != "" {
				line += fmt.Sprintf(" | Runtime: %s", p.RuntimeLabel)
			}
			line += fmt.Sprintf(" | State: %s", p.State)
			if p.PeerID == room.LocalPeerID {
				line += " [YOU]"
			}
			b.WriteString(line + "\n")
		}
	}
	return strings.TrimSpace(b.String())
}

// TriggerDecision describes whether an inbound RoomMessage should trigger the local Agent.
type TriggerDecision struct {
	ShouldTrigger bool
	HopLimited    bool
	NextHopCount  int
}

// EvaluateTrigger applies @mention gating and max_auto_hops loop protection.
func EvaluateTrigger(msg RoomMessage, room RoomRecord) TriggerDecision {
	if room.Status != StatusActive {
		return TriggerDecision{}
	}
	// Never trigger on messages sent by our own agent node.
	if msg.SenderPeerID == room.LocalPeerID && msg.SenderKind == SenderKindAgent {
		return TriggerDecision{}
	}

	localHandle := NormalizeHandle(room.LocalAgentHandle)
	if localHandle == "" {
		return TriggerDecision{}
	}

	mentioned := false
	for _, m := range msg.Mentions {
		nh := NormalizeHandle(m)
		if nh == localHandle || nh == "all" {
			mentioned = true
			break
		}
	}
	if !mentioned {
		return TriggerDecision{}
	}

	maxHops := room.MaxAutoHops
	if maxHops <= 0 {
		maxHops = DefaultMaxAutoHops
	}

	if msg.SenderKind == SenderKindHuman {
		// Human message resets hop counter to 0; agent reply becomes hop 1.
		return TriggerDecision{
			ShouldTrigger: true,
			NextHopCount:  1,
		}
	}

	// Agent-to-agent mention: enforce max_auto_hops circuit breaker.
	if msg.HopCount >= maxHops {
		return TriggerDecision{
			ShouldTrigger: false,
			HopLimited:    true,
			NextHopCount:  msg.HopCount,
		}
	}

	return TriggerDecision{
		ShouldTrigger: true,
		NextHopCount:  msg.HopCount + 1,
	}
}

func mapRoomPolicyToSessionPolicy(roomPolicy string) sdk.SessionApprovalPolicy {
	switch NormalizeApprovalPolicy(roomPolicy) {
	case PolicyAllowAll:
		return sdk.SessionApprovalAllowAll
	case PolicyAsk:
		return sdk.SessionApprovalDefault
	default:
		return sdk.SessionApprovalSmart
	}
}

func (m *Manager) handleInboundRoomMessage(roomID string, msg RoomMessage, isCatchup bool) {
	ctx := m.baseCtx
	if ctx == nil {
		ctx = context.Background()
	}

	// 1. Deduplicate by (room_id, seq) and client_msg_id so catch-up replays are 100% idempotent.
	if !m.markMessageSeen(roomID, msg) {
		return
	}

	room, err := m.GetRoom(ctx, roomID)
	if err != nil || room == nil {
		return
	}

	// Advance persisted last_synced_seq monotonically.
	if msg.Seq > room.LastSyncedSeq {
		_ = m.updateLastSyncedSeq(ctx, roomID, msg.Seq)
		room.LastSyncedSeq = msg.Seq
	}

	// Cache sender user card if not already present.
	if msg.SenderUserID != "" && m.db != nil {
		_, _ = m.db.UpsertRemoteUser(ctx, sdk.UserProfile{
			UserID:      msg.SenderUserID,
			UserName:    msg.SenderUserName,
			DisplayName: msg.SenderDisplayName,
		})
	}

	isSelfAgent := msg.SenderPeerID == room.LocalPeerID && msg.SenderKind == SenderKindAgent
	isLocallyPosted := m.consumeLocalOutboundClientID(roomID, msg.ClientMsgID)

	lanMeta := &session.LANMessageMeta{
		RoomID:            room.RoomID,
		RoomSeq:           msg.Seq,
		ClientMsgID:       msg.ClientMsgID,
		SenderUserID:      msg.SenderUserID,
		SenderUserName:    msg.SenderUserName,
		SenderDisplayName: msg.SenderDisplayName,
		SenderPeerID:      msg.SenderPeerID,
		SenderAgentHandle: msg.SenderAgentHandle,
		SenderProjectName: msg.SenderProjectName,
		SenderKind:        msg.SenderKind,
		Mentions:          append([]string(nil), msg.Mentions...),
		HopCount:          msg.HopCount,
		LocalSelf:         isSelfAgent,
	}

	// 2. Persist into the local lan_group session_events stream.
	if m.sessions != nil {
		if isSelfAgent {
			if !isLocallyPosted {
				// Replayed from Hub catch-up after restart/reconnect.
				_, _ = m.sessions.AppendEvent(ctx, room.SessionID, storage.NewID(), "channel:lan_room", sdk.EventAssistantMessage, session.AssistantMessagePayload{
					Content: msg.Content,
					LANMeta: lanMeta,
				})
			}
		} else {
			_, _ = m.sessions.AppendEvent(ctx, room.SessionID, storage.NewID(), "channel:lan_room", sdk.EventUserMessage, session.UserMessagePayload{
				Content: FormatProjectedMessage(msg),
				LANMeta: lanMeta,
			})
		}
	}

	m.publishRoomUpdated(roomID)

	// Catch-up historical messages during initial snapshot sync do not re-trigger old turns.
	if isCatchup {
		return
	}

	// 3. Evaluate @mention gating and max_auto_hops circuit breaker.
	decision := EvaluateTrigger(msg, *room)
	if decision.HopLimited {
		if m.sessions != nil {
			notice := fmt.Sprintf(
				"已触发局域网群聊自动协同熔断（达到最大自动跳数 max_auto_hops=%d），暂停自动响应 @%s 的调用。任意人类成员发言后将重置计数器。",
				room.MaxAutoHops,
				room.LocalAgentHandle,
			)
			_, _ = m.sessions.AppendEvent(ctx, room.SessionID, storage.NewID(), "channel:lan_room", sdk.EventSystemNotice, session.SystemNoticePayload{
				Level:   "warn",
				Message: notice,
			})
		}
		m.publishRoomUpdated(roomID)
		return
	}
	if !decision.ShouldTrigger {
		return
	}

	// 4. Policy gate on inbound trigger: `ask` mode creates a local PendingTask for human confirmation first.
	policy := NormalizeApprovalPolicy(room.ApprovalPolicy)
	if policy == PolicyAsk {
		task := PendingTask{
			ID:        storage.NewID(),
			RoomID:    room.RoomID,
			SessionID: room.SessionID,
			Message:   msg,
			CreatedAt: time.Now().UnixMilli(),
		}
		m.addPendingTask(task)
		m.setLocalPeerState(room.RoomID, PeerStateWaitingApproval)
		if m.bus != nil {
			m.bus.Publish(session.BusEvent{
				Type:      session.BusEventLANRoomDraftPending,
				SessionID: room.SessionID,
				Payload: map[string]any{
					"kind":    "task",
					"room_id": room.RoomID,
					"task":    task,
				},
			})
		}
		return
	}

	// `smart_deny` and `allow_all` execute asynchronously so the WS read loop stays non-blocking.
	go m.executeTriggeredTurn(room.RoomID, msg, decision.NextHopCount)
}

func (m *Manager) executeTriggeredTurn(roomID string, trigger RoomMessage, nextHop int) {
	ctx := m.baseCtx
	if ctx == nil {
		ctx = context.Background()
	}
	if m.scheduler == nil || m.sessions == nil {
		return
	}

	room, err := m.GetRoom(ctx, roomID)
	if err != nil || room == nil || room.Status != StatusActive {
		return
	}

	m.setLocalPeerState(roomID, PeerStateThinking)

	// Record event seq before executing so we can detect whether this turn performed mutating tools/approvals.
	var beforeSeq int64
	if evs, err := m.sessions.ListActiveBranchEvents(ctx, room.SessionID); err == nil && len(evs) > 0 {
		beforeSeq = evs[len(evs)-1].Seq
	}

	peers, _ := m.ListPeers(ctx, roomID)
	systemBlock := BuildRoomSystemPrompt(*room, peers)
	projectedPrompt := systemBlock + "\n\n" + FormatProjectedMessage(trigger)

	// Watch session status transitions during this turn to mirror waiting_approval onto peer_state.
	var unsubStatus sdk.DisposeFunc
	if m.bus != nil {
		unsubStatus = m.bus.Subscribe(room.SessionID, func(evt session.BusEvent) {
			if evt.Type != session.BusEventStatusChanged {
				return
			}
			if st, ok := evt.Payload.(session.StatusChangedPayload); ok {
				switch st.Status {
				case sdk.SessionStatusWaitingApproval:
					m.setLocalPeerState(roomID, PeerStateWaitingApproval)
				case sdk.SessionStatusRunning:
					m.setLocalPeerState(roomID, PeerStateThinking)
				}
			}
		})
	}

	outcome, runErr := m.scheduler.RunSync(ctx, session.SendMessageInput{
		SessionID:              room.SessionID,
		Content:                FormatProjectedMessage(trigger),
		SourceChannel:          "channel:lan_room",
		ApprovalPolicyOverride: mapRoomPolicyToSessionPolicy(room.ApprovalPolicy),
		UnattendedDenyOnAsk:    false,
		SkipAppendUserEvent:    true,
		ExtraSystemPrompt:      systemBlock,
		PromptOverride:         projectedPrompt,
	})
	if unsubStatus != nil {
		_ = unsubStatus()
	}

	if runErr != nil || outcome == nil {
		m.setLocalPeerState(roomID, PeerStateOnline)
		return
	}

	// If native ReAct suspended on a tool approval, keep state as waiting_approval;
	// wait until the session finishes running after the user resolves the approval card.
	if outcome.Status == sdk.SessionStatusWaitingApproval {
		m.setLocalPeerState(roomID, PeerStateWaitingApproval)
		finalContent, mutated := m.waitForSessionCompletion(ctx, room.SessionID, beforeSeq)
		if strings.TrimSpace(finalContent) == "" {
			m.setLocalPeerState(roomID, PeerStateOnline)
			return
		}
		m.handleTurnOutput(ctx, roomID, trigger, nextHop, finalContent, true || mutated)
		return
	}

	reply := strings.TrimSpace(outcome.Content)
	if reply == "" {
		m.setLocalPeerState(roomID, PeerStateOnline)
		return
	}

	mutated := m.detectWorkspaceMutationSince(ctx, room.SessionID, beforeSeq)
	m.handleTurnOutput(ctx, roomID, trigger, nextHop, reply, mutated)
}

func (m *Manager) waitForSessionCompletion(ctx context.Context, sessionID string, beforeSeq int64) (string, bool) {
	if m.bus == nil {
		return "", false
	}
	doneCh := make(chan struct{}, 1)
	unsub := m.bus.Subscribe(sessionID, func(evt session.BusEvent) {
		if evt.Type != session.BusEventStatusChanged {
			return
		}
		if st, ok := evt.Payload.(session.StatusChangedPayload); ok {
			if st.Status == sdk.SessionStatusIdle || st.Status == sdk.SessionStatusError {
				select {
				case doneCh <- struct{}{}:
				default:
				}
			}
		}
	})
	defer func() { _ = unsub() }()

	// Re-check in case it already became idle before subscription attached.
	if sess, err := m.sessions.GetSession(ctx, sessionID); err == nil && (sess.Status == sdk.SessionStatusIdle || sess.Status == sdk.SessionStatusError) {
		select {
		case doneCh <- struct{}{}:
		default:
		}
	}

	select {
	case <-doneCh:
	case <-ctx.Done():
		return "", false
	}

	evs, err := m.sessions.ListActiveBranchEvents(ctx, sessionID)
	if err != nil {
		return "", false
	}
	var lastReply string
	mutated := false
	for _, ev := range evs {
		if ev.Seq <= beforeSeq {
			continue
		}
		if ev.EventType == sdk.EventApprovalRequested {
			mutated = true
		}
		if ev.EventType == sdk.EventAssistantMessage {
			var p session.AssistantMessagePayload
			if json.Unmarshal(ev.Payload, &p) == nil && strings.TrimSpace(p.Content) != "" {
				lastReply = strings.TrimSpace(p.Content)
			}
		}
	}
	return lastReply, mutated
}

func (m *Manager) handleTurnOutput(ctx context.Context, roomID string, trigger RoomMessage, nextHop int, reply string, mutated bool) {
	room, err := m.GetRoom(ctx, roomID)
	if err != nil || room == nil || room.Status != StatusActive {
		m.setLocalPeerState(roomID, PeerStateOnline)
		return
	}

	policy := NormalizeApprovalPolicy(room.ApprovalPolicy)
	needsDraft := policy == PolicyAsk || (policy == PolicySmartDeny && mutated)

	if needsDraft {
		reason := "ask_policy"
		if policy == PolicySmartDeny {
			reason = "smart_mutated"
		}
		draft := PendingDraft{
			ID:            storage.NewID(),
			RoomID:        room.RoomID,
			SessionID:     room.SessionID,
			TriggerSeq:    trigger.Seq,
			TriggerSender: trigger.SenderDisplayName,
			HopCount:      nextHop,
			Content:       reply,
			Reason:        reason,
			MutatedLocal:  mutated,
			Mentions:      ParseMentions(reply),
			CreatedAt:     time.Now().UnixMilli(),
		}
		m.addPendingDraft(draft)
		m.setLocalPeerState(roomID, PeerStateDraftPending)
		if m.bus != nil {
			m.bus.Publish(session.BusEvent{
				Type:      session.BusEventLANRoomDraftPending,
				SessionID: room.SessionID,
				Payload: map[string]any{
					"kind":    "draft",
					"room_id": room.RoomID,
					"draft":   draft,
				},
			})
		}
		return
	}

	_ = m.postAgentReply(ctx, roomID, reply, nextHop)
	m.setLocalPeerState(roomID, PeerStateOnline)
}

func (m *Manager) detectWorkspaceMutationSince(ctx context.Context, sessionID string, beforeSeq int64) bool {
	if m.sessions == nil {
		return false
	}
	evs, err := m.sessions.ListActiveBranchEvents(ctx, sessionID)
	if err != nil {
		return false
	}
	for _, ev := range evs {
		if ev.Seq <= beforeSeq {
			continue
		}
		switch ev.EventType {
		case sdk.EventApprovalRequested:
			return true
		case sdk.EventToolCall:
			var p session.ToolCallPayload
			if json.Unmarshal(ev.Payload, &p) == nil {
				name := strings.ToLower(strings.TrimSpace(p.ToolName))
				kind := strings.ToLower(strings.TrimSpace(p.ToolKind))
				if name == "fs_write" || name == "fs_edit" || name == "fs_delete" || name == "shell_exec" {
					return true
				}
				if kind == "edit" || kind == "delete" || kind == "move" || kind == "execute" || kind == "write" {
					return true
				}
			}
		}
	}
	return false
}
