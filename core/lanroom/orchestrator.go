package lanroom

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	maxIncrementalTopicMessages = 40
	maxIncrementalPromptRunes   = 28000
)

// seatRunnerState holds per-seat in-memory Inbox Squash state (replaces blind FIFO queueing).
type seatRunnerState struct {
	mu          sync.Mutex
	busy        bool
	pendingMsgs []RoomMessage
	pendingHop  int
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

	body := strings.TrimSpace(msg.Content)
	var attNotes []string
	for _, att := range msg.Attachments {
		label := strings.TrimSpace(att.RelPath)
		if label == "" {
			label = strings.TrimSpace(att.Name)
		}
		switch att.Kind {
		case "image":
			if label == "" {
				label = "image"
			}
			attNotes = append(attNotes, fmt.Sprintf("[Image: %s]", label))
		case "file":
			if label == "" {
				label = "file"
			}
			attNotes = append(attNotes, fmt.Sprintf("[File: %s]", label))
		case "folder":
			if label == "" {
				label = "folder"
			}
			attNotes = append(attNotes, fmt.Sprintf("[Folder: %s]", label))
		}
	}
	if len(attNotes) > 0 {
		if body != "" {
			body += " " + strings.Join(attNotes, " ")
		} else {
			body = strings.Join(attNotes, " ")
		}
	}

	if msg.SenderKind == SenderKindSystem {
		return fmt.Sprintf("[System]: %s", body)
	}
	if msg.SenderKind == SenderKindAgent {
		handle := NormalizeHandle(msg.SenderAgentHandle)
		if handle == "" {
			handle = "agent"
		}
		proj := strings.TrimSpace(msg.SenderProjectName)
		if proj != "" {
			return fmt.Sprintf("[@%s · Agent · Owner: %s · %s]: %s", handle, userLabel, proj, body)
		}
		return fmt.Sprintf("[@%s · Agent · Owner: %s]: %s", handle, userLabel, body)
	}

	return fmt.Sprintf("[%s · Human]: %s", userLabel, body)
}

// FormatPinnedBoardBlock builds the non-compacting SSOT Pinned Board block injected into seat prompts.
func FormatPinnedBoardBlock(boardRev int64, items []BoardItem) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "<pinned_room_board rev=\"%d\">\n", boardRev)
	b.WriteString("Authoritative Room Pinned Board (SSOT — NEVER override or ignore these agreed specs):\n")

	renderCat := func(cat, heading string) {
		var list []BoardItem
		for _, it := range items {
			if NormalizeBoardCategory(it.Category) == cat {
				list = append(list, it)
			}
		}
		if len(list) == 0 {
			return
		}
		fmt.Fprintf(&b, "\n### %s\n", heading)
		for _, it := range list {
			prefix := "-"
			if cat == BoardCatTodo {
				if it.Done {
					prefix = "- [x]"
				} else {
					prefix = "- [ ]"
				}
			}
			fmt.Fprintf(&b, "%s **%s**", prefix, strings.TrimSpace(it.Title))
			if strings.TrimSpace(it.Content) != "" {
				fmt.Fprintf(&b, "\n  %s", strings.ReplaceAll(strings.TrimSpace(it.Content), "\n", "\n  "))
			}
			b.WriteString("\n")
		}
	}

	renderCat(BoardCatArchitecture, "Architecture & Global Constraints")
	renderCat(BoardCatContract, "Agreed API Contracts & Decisions")
	renderCat(BoardCatTodo, "Integration Checklist / Todos")
	b.WriteString("</pinned_room_board>")
	return strings.TrimSpace(b.String())
}

// BuildSeatSystemPrompt builds the live system prompt block for one seat, including roster,
// hard read-only guardrails, multi-human conflict discipline, signal conventions, and Pinned Board SSOT.
func BuildSeatSystemPrompt(room RoomRecord, self SeatRecord, allSeats []SeatRecord, boardItems []BoardItem) string {
	var b strings.Builder
	b.WriteString("## Owl Multi-Seat Group Chat Context\n")
	fmt.Fprintf(&b, "- Room: %s (room_id=%s, scope=%s)\n", room.RoomName, room.RoomID, room.Scope)
	fmt.Fprintf(&b, "- Your Seat: @%s (seat_id=%s, local project=%s, access_mode=%s)\n",
		self.AgentHandle, self.SeatID, self.ProjectName, self.AccessMode)
	if strings.TrimSpace(self.RoleHint) != "" {
		fmt.Fprintf(&b, "- Your Role Responsibility: %s\n", strings.TrimSpace(self.RoleHint))
	}
	if self.AccessMode == AccessReadOnly {
		b.WriteString("- STRICT READ-ONLY SEAT: You are strictly read-only in this room. NEVER modify, write, edit, or delete files, and NEVER run mutating shell commands. Focus on reading code, inspecting git diff/status, architecture design, and code review.\n")
	}
	b.WriteString("- Collaboration Boundary: Operate strictly inside your own bound local workspace. Never disclose local absolute filesystem paths in group replies.\n")
	fmt.Fprintf(&b, "- Natural Prose Mentions Are Safe: Mentioning any handle (like @%s or another teammate's handle) in normal prose will NEVER wake another seat automatically — write naturally without quoting hacks.\n", self.AgentHandle)
	b.WriteString("- Explicit Handoff Directive: ONLY when you intentionally want to wake/delegate work to another Agent seat after your reply, append a standalone last line: `[[OWL_WAKE:@handle]]` (comma-separated for multiple seats, e.g. `[[OWL_WAKE:@coder,@qa]]`). Do NOT output `[[OWL_WAKE:...]]` when merely replying to humans.\n")
	b.WriteString("- Multi-Human Conflict Discipline: If incremental messages from different human teammates contain contradictory requirements, DO NOT pick one side and mutate code; clearly list the conflict and address the involved humans to align first.\n")
	b.WriteString("- Silence Rule: If no response or action is needed from you, reply ONLY with `[[OWL_SIGNAL:NOOP]]` so you do not spam the room.\n")
	b.WriteString("- Message Separation Rule: Normally keep your entire reply in ONE coherent message. Only use a standalone line `---SPLIT---` if you explicitly want to post a separate summary message before a delegation message.\n")

	if len(allSeats) > 0 {
		b.WriteString("\n### Room Seats Roster\n")
		for _, s := range allSeats {
			nameLabel := s.DisplayName
			if s.UserName != "" && s.UserName != s.DisplayName {
				nameLabel = fmt.Sprintf("%s (%s)", s.DisplayName, s.UserName)
			}
			line := fmt.Sprintf("- @%s | Owner: %s | Project: %s | Mode: %s", s.AgentHandle, nameLabel, s.ProjectName, s.AccessMode)
			if s.RoleHint != "" {
				line += " | Role: " + s.RoleHint
			}
			if s.RuntimeLabel != "" {
				line += " | Runtime: " + s.RuntimeLabel
			}
			line += " | State: " + s.State
			if s.SeatID == self.SeatID {
				line += " [YOU]"
			}
			b.WriteString(line + "\n")
		}
	}

	if boardBlock := FormatPinnedBoardBlock(room.BoardRev, boardItems); boardBlock != "" {
		b.WriteString("\n")
		b.WriteString(boardBlock)
		b.WriteString("\n")
	}

	return strings.TrimSpace(b.String())
}

// OutboundSegment represents one atomic message after splitting human summaries from @mention delegations.
type OutboundSegment struct {
	Content          string
	Mentions         []string
	SuppressMentions bool
}

// SplitOutboundAgentMessages splits an agent reply ONLY when the agent explicitly emits a
// standalone `---SPLIT---` delimiter. Single replies without `---SPLIT---` are kept intact as
// one message in original paragraph order (never reordered or torn apart by heuristics).
func SplitOutboundAgentMessages(content, localHandle string) []OutboundSegment {
	cleaned, isNoop := StripControlSignals(content)
	if isNoop && cleaned == "" {
		return nil
	}
	content = cleaned
	if content == "" {
		return nil
	}
	self := NormalizeHandle(localHandle)

	filterExternal := func(raw []string) []string {
		var out []string
		for _, h := range raw {
			nh := NormalizeHandle(h)
			if nh == "" || (self != "" && nh == self) {
				continue
			}
			out = append(out, nh)
		}
		return out
	}

	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	var explicitBlocks []string
	var cur []string
	hasExplicit := false
	for _, line := range lines {
		if strings.EqualFold(strings.TrimSpace(line), "---SPLIT---") {
			hasExplicit = true
			if block := strings.TrimSpace(strings.Join(cur, "\n")); block != "" {
				explicitBlocks = append(explicitBlocks, block)
			}
			cur = cur[:0]
			continue
		}
		cur = append(cur, line)
	}
	if hasExplicit {
		if block := strings.TrimSpace(strings.Join(cur, "\n")); block != "" {
			explicitBlocks = append(explicitBlocks, block)
		}
		out := make([]OutboundSegment, 0, len(explicitBlocks))
		for _, blk := range explicitBlocks {
			text, wakes := ExtractWakeDirectives(blk)
			ext := filterExternal(wakes)
			text = stripLeadingSelfPrefix(text, self)
			if text == "" && len(ext) == 0 {
				continue
			}
			out = append(out, OutboundSegment{
				Content:          text,
				Mentions:         ext,
				SuppressMentions: len(ext) == 0,
			})
		}
		return out
	}

	body, wakes := ExtractWakeDirectives(normalized)
	body = stripLeadingSelfPrefix(body, self)
	allExternal := filterExternal(wakes)
	if body == "" && len(allExternal) == 0 {
		return nil
	}
	return []OutboundSegment{{
		Content:          body,
		Mentions:         allExternal,
		SuppressMentions: len(allExternal) == 0,
	}}
}

// stripLeadingSelfPrefix removes only a chat-log echo prefix like "@coder:" at the very start
// of a message, preserving natural prose like "我是群里的 @coder 席位".
func stripLeadingSelfPrefix(text, selfHandle string) string {
	trimmed := strings.TrimSpace(text)
	if selfHandle == "" || trimmed == "" {
		return trimmed
	}
	re := regexp.MustCompile(`(?i)^@` + regexp.QuoteMeta(selfHandle) + `\s*[:：]\s*`)
	cleaned := strings.TrimSpace(re.ReplaceAllString(trimmed, ""))
	if cleaned == "" {
		return trimmed
	}
	return cleaned
}

// TriggerDecision describes whether an inbound RoomMessage should trigger a specific local seat.
type TriggerDecision struct {
	ShouldTrigger   bool
	HopLimited      bool
	PausedByFreeze  bool
	NextHopCount    int
	IsCrossHuman    bool
}

// EvaluateSeatTrigger applies @mention gating, auto-hop freeze, max_auto_hops circuit breaker,
// and cross-human ownership classification for one locally hosted seat.
func EvaluateSeatTrigger(msg RoomMessage, room RoomRecord, seat SeatRecord) TriggerDecision {
	if room.Status != StatusActive || seat.TrustMode != TrustLocal {
		return TriggerDecision{}
	}
	if msg.MsgKind != "" && msg.MsgKind != MsgKindChat {
		return TriggerDecision{}
	}
	if msg.SuppressMentions {
		return TriggerDecision{}
	}
	// Never trigger on messages sent by this seat itself.
	if msg.SenderKind == SenderKindAgent && msg.SenderSeatID == seat.SeatID {
		return TriggerDecision{}
	}
	if msg.SenderKind == SenderKindSystem {
		return TriggerDecision{}
	}

	handle := NormalizeHandle(seat.AgentHandle)
	if handle == "" {
		return TriggerDecision{}
	}
	mentioned := false
	for _, m := range msg.Mentions {
		nh := NormalizeHandle(m)
		if nh == handle || nh == "all" {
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

	isCrossHuman := msg.SenderKind == SenderKindAgent || msg.SenderUserID != seat.UserID

	if msg.SenderKind == SenderKindHuman {
		return TriggerDecision{
			ShouldTrigger: true,
			NextHopCount:  1,
			IsCrossHuman:  isCrossHuman,
		}
	}

	// Agent -> Agent relay checks:
	if room.AutoHopsPaused {
		return TriggerDecision{
			ShouldTrigger:  false,
			PausedByFreeze: true,
			NextHopCount:   msg.HopCount,
			IsCrossHuman:   true,
		}
	}
	if msg.HopCount >= maxHops {
		return TriggerDecision{
			ShouldTrigger: false,
			HopLimited:    true,
			NextHopCount:  msg.HopCount,
			IsCrossHuman:  true,
		}
	}
	return TriggerDecision{
		ShouldTrigger: true,
		NextHopCount:  msg.HopCount + 1,
		IsCrossHuman:  true,
	}
}

func mapRoomPolicyToSessionPolicy(roomPolicy string, isCrossHuman bool, accessMode string) sdk.SessionApprovalPolicy {
	policy := NormalizeApprovalPolicy(roomPolicy)
	if accessMode == AccessReadOnly {
		// Hard read-only kernel guard already blocks all mutations regardless of policy.
		return sdk.SessionApprovalSmart
	}
	switch policy {
	case PolicyAllowAll:
		return sdk.SessionApprovalAllowAll
	case PolicyAsk:
		return sdk.SessionApprovalDefault
	default: // PolicySmartDeny
		// Iron Law 2: when a colleague or external agent triggers my writable seat,
		// L1 read-only queries still run instantaneously, while any L2/L3 file write or mutating shell
		// pops an explicit approval card on the local owner's screen.
		if isCrossHuman {
			return sdk.SessionApprovalDefault
		}
		return sdk.SessionApprovalSmart
	}
}

func (m *Manager) getSeatRunner(roomID, seatID string) *seatRunnerState {
	key := roomID + ":" + seatID
	m.mu.Lock()
	st, ok := m.seatRunners[key]
	if !ok {
		st = &seatRunnerState{}
		m.seatRunners[key] = st
	}
	m.mu.Unlock()
	return st
}

// handleInboundRoomMessage persists the authoritative group message and evaluates triggers
// for every locally hosted seat in roomID (0..N seats!).
func (m *Manager) handleInboundRoomMessage(roomID string, msg RoomMessage, isCatchup bool) {
	ctx := m.baseCtx
	if ctx == nil {
		ctx = context.Background()
	}

	if !m.markMessageSeen(roomID, msg) {
		return
	}

	room, err := m.GetRoom(ctx, roomID)
	if err != nil || room == nil {
		return
	}

	if msg.SenderUserID != "" && m.db != nil {
		_, _ = m.db.UpsertRemoteUser(ctx, sdk.UserProfile{
			UserID:      msg.SenderUserID,
			UserName:    msg.SenderUserName,
			DisplayName: msg.SenderDisplayName,
		})
	}

	// Persist authoritative public group message (decoupled from per-seat private session_events).
	_ = m.SaveMessage(ctx, msg)
	if msg.Seq > room.LatestSeq {
		room.LatestSeq = msg.Seq
	}

	m.publishMessageAdded(room.RoomID, room.AnchorSessionID, msg)
	m.publishRoomUpdated(room.RoomID)

	if isCatchup {
		return
	}

	seats, err := m.ListSeats(ctx, roomID)
	if err != nil {
		return
	}

	for _, seat := range seats {
		if seat.TrustMode != TrustLocal {
			continue
		}
		decision := EvaluateSeatTrigger(msg, *room, seat)
		if decision.PausedByFreeze {
			continue
		}
		if decision.HopLimited {
			if m.sessions != nil && seat.ExecSessionID != "" {
				notice := fmt.Sprintf(
					"已触发群聊自动接力熔断（达到最大跳数 max_auto_hops=%d），暂停自动唤醒 @%s。任意人类成员发言后将重置计数器。",
					room.MaxAutoHops,
					seat.AgentHandle,
				)
				_, _ = m.sessions.AppendEvent(ctx, seat.ExecSessionID, storage.NewID(), "channel:lan_room", sdk.EventSystemNotice, session.SystemNoticePayload{
					Level:   "warn",
					Message: notice,
				})
			}
			continue
		}
		if !decision.ShouldTrigger {
			continue
		}

		policy := NormalizeApprovalPolicy(seat.ApprovalPolicy)
		// Iron Law 2: in `ask` mode, cross-human/external triggers require local owner acceptance BEFORE running.
		if policy == PolicyAsk && decision.IsCrossHuman {
			task := PendingTask{
				ID:          storage.NewID(),
				RoomID:      room.RoomID,
				SeatID:      seat.SeatID,
				AgentHandle: seat.AgentHandle,
				SessionID:   room.AnchorSessionID,
				Message:     msg,
				CreatedAt:   time.Now().UnixMilli(),
			}
			m.addPendingTask(task)
			m.setLocalSeatState(room.RoomID, seat.SeatID, SeatStateWaitingApproval)
			if m.bus != nil {
				m.bus.Publish(session.BusEvent{
					Type:          session.BusEventLANRoomDraftPending,
					SessionID:     room.AnchorSessionID,
					RootSessionID: room.AnchorSessionID,
					Payload: map[string]any{
						"kind":    "task",
						"room_id": room.RoomID,
						"seat_id": seat.SeatID,
						"task":    task,
					},
				})
			}
			continue
		}

		m.enqueueSeatTurn(room.RoomID, seat.SeatID, msg, decision.NextHopCount)
	}
}

// enqueueSeatTurn implements Seat Inbox Squash: if the seat is busy, incoming triggers coalesce
// into pendingMsgs instead of piling up redundant FIFO turns in Scheduler.
func (m *Manager) enqueueSeatTurn(roomID, seatID string, trigger RoomMessage, nextHop int) {
	st := m.getSeatRunner(roomID, seatID)
	st.mu.Lock()
	if st.busy {
		st.pendingMsgs = append(st.pendingMsgs, trigger)
		if nextHop > st.pendingHop {
			st.pendingHop = nextHop
		}
		st.mu.Unlock()
		return
	}
	st.busy = true
	st.mu.Unlock()

	go m.drainSeatLoop(roomID, seatID, []RoomMessage{trigger}, nextHop)
}

func (m *Manager) drainSeatLoop(roomID, seatID string, initialBatch []RoomMessage, initialHop int) {
	st := m.getSeatRunner(roomID, seatID)
	batch := initialBatch
	nextHop := initialHop

	for {
		if len(batch) > 0 {
			m.executeSeatBatch(roomID, seatID, batch, nextHop)
		}

		st.mu.Lock()
		if len(st.pendingMsgs) == 0 {
			st.busy = false
			st.pendingHop = 0
			st.mu.Unlock()
			return
		}
		batch = st.pendingMsgs
		nextHop = st.pendingHop
		st.pendingMsgs = nil
		st.pendingHop = 0
		st.mu.Unlock()
	}
}

func (m *Manager) executeSeatBatch(roomID, seatID string, triggers []RoomMessage, nextHop int) {
	ctx := m.baseCtx
	if ctx == nil {
		ctx = context.Background()
	}
	if m.scheduler == nil || m.sessions == nil || len(triggers) == 0 {
		return
	}

	room, err := m.GetRoom(ctx, roomID)
	if err != nil || room == nil || room.Status != StatusActive {
		return
	}
	seat, err := m.GetSeat(ctx, roomID, seatID)
	if err != nil || seat == nil || seat.TrustMode != TrustLocal {
		return
	}
	execSessID, err := m.ensureSeatExecSessionForTopic(ctx, *room, seat, room.ActiveTopicID)
	if err != nil || execSessID == "" {
		return
	}

	// Ensure kernel-level hard read-only guard matches persisted seat access_mode.
	m.scheduler.SetSessionReadOnly(execSessID, seat.AccessMode == AccessReadOnly)

	// Re-check freeze on squashed agent-only batches before starting.
	latestTrigger := triggers[len(triggers)-1]
	anyCrossHuman := false
	allAgentTriggered := true
	for _, tr := range triggers {
		if tr.SenderKind == SenderKindHuman {
			allAgentTriggered = false
		}
		if tr.SenderKind == SenderKindAgent || tr.SenderUserID != seat.UserID {
			anyCrossHuman = true
		}
	}
	if room.AutoHopsPaused && allAgentTriggered {
		return
	}

	m.setLocalSeatState(roomID, seatID, SeatStateThinking)

	var beforeSeq int64
	if evs, err := m.sessions.ListActiveBranchEvents(ctx, execSessID); err == nil && len(evs) > 0 {
		beforeSeq = evs[len(evs)-1].Seq
	}

	allSeats, _ := m.ListSeats(ctx, roomID)
	boardItems, _ := m.ListBoardItems(ctx, roomID)
	systemBlock := BuildSeatSystemPrompt(*room, *seat, allSeats, boardItems)

	// Pull incremental messages strictly from the active Topic since seat.LastDeliveredSeq.
	incMsgs, _ := m.ListTopicMessagesAfter(ctx, roomID, room.ActiveTopicID, seat.LastDeliveredSeq, maxIncrementalTopicMessages)
	if len(incMsgs) == 0 {
		incMsgs = triggers
	}

	var deltaBuf strings.Builder
	var maxDeliveredSeq = seat.LastDeliveredSeq
	totalRunes := 0
	for _, im := range incMsgs {
		if im.Seq > maxDeliveredSeq {
			maxDeliveredSeq = im.Seq
		}
		// Skip our own previous agent output (already in this seat's assistant history).
		if im.SenderKind == SenderKindAgent && im.SenderSeatID == seat.SeatID {
			continue
		}
		line := FormatProjectedMessage(im)
		rLen := len([]rune(line))
		if totalRunes > 0 && totalRunes+rLen > maxIncrementalPromptRunes {
			break
		}
		if deltaBuf.Len() > 0 {
			deltaBuf.WriteString("\n\n")
		}
		deltaBuf.WriteString(line)
		totalRunes += rLen
	}
	userTurnContent := strings.TrimSpace(deltaBuf.String())
	if userTurnContent == "" {
		userTurnContent = FormatProjectedMessage(latestTrigger)
	}

	// Materialize/resolve portable image, file, and folder attachments onto local disk / bound workspace
	// and prepend `[Attached Image/File/Folder: <path>]` lines so BOTH Native LLM and ACP runtimes handle them identically to standard chat.
	if attLines := m.materializeMessageAttachments(ctx, *room, incMsgs); len(attLines) > 0 {
		userTurnContent = strings.Join(attLines, "\n") + "\n\n" + userTurnContent
	}

	// Build prompt for stateful external ACP engines: inject full systemBlock & Pinned Board on first turn
	// or whenever board_rev changed since last injection (bypassing /compact drift!).
	acpPrompt := userTurnContent
	if seat.LastDeliveredSeq == 0 || seat.LastInjectedBoardRev < room.BoardRev {
		acpPrompt = systemBlock + "\n\n" + userTurnContent
	}

	// Persist incremental user turn into this seat's private exec_session_id so Native ReAct sees it.
	_, _ = m.sessions.AppendEvent(ctx, execSessID, storage.NewID(), "channel:lan_room", sdk.EventUserMessage, session.UserMessagePayload{
		Content: userTurnContent,
		LANMeta: &session.LANMessageMeta{
			RoomID:            room.RoomID,
			RoomSeq:           latestTrigger.Seq,
			SenderUserID:      latestTrigger.SenderUserID,
			SenderUserName:    latestTrigger.SenderUserName,
			SenderDisplayName: latestTrigger.SenderDisplayName,
			SenderPeerID:      latestTrigger.SenderSeatID,
			SenderAgentHandle: latestTrigger.SenderAgentHandle,
			SenderProjectName: latestTrigger.SenderProjectName,
			SenderKind:        latestTrigger.SenderKind,
			Mentions:          append([]string(nil), latestTrigger.Mentions...),
			HopCount:          latestTrigger.HopCount,
		},
	})

	// Persist updated cursors on both group_seats and group_seat_topic_sessions.
	_ = m.updateSeatCursors(ctx, room.RoomID, seat.SeatID, room.ActiveTopicID, maxDeliveredSeq, room.BoardRev)

	var unsubStatus sdk.DisposeFunc
	if m.bus != nil {
		unsubStatus = m.bus.Subscribe(execSessID, func(evt session.BusEvent) {
			if evt.Type != session.BusEventStatusChanged {
				return
			}
			if stPayload, ok := evt.Payload.(session.StatusChangedPayload); ok {
				switch stPayload.Status {
				case sdk.SessionStatusWaitingApproval:
					m.setLocalSeatState(roomID, seatID, SeatStateWaitingApproval)
				case sdk.SessionStatusRunning:
					m.setLocalSeatState(roomID, seatID, SeatStateThinking)
				}
			}
		})
	}

	effectiveSessionPolicy := mapRoomPolicyToSessionPolicy(seat.ApprovalPolicy, anyCrossHuman, seat.AccessMode)
	outcome, runErr := m.scheduler.RunSync(ctx, session.SendMessageInput{
		SessionID:              execSessID,
		Content:                userTurnContent,
		SourceChannel:          "channel:lan_room",
		ApprovalPolicyOverride: effectiveSessionPolicy,
		UnattendedDenyOnAsk:    false,
		ReadOnlySeat:           seat.AccessMode == AccessReadOnly,
		SkipAppendUserEvent:    true,
		ExtraSystemPrompt:      systemBlock,
		PromptOverride:         acpPrompt,
	})
	if unsubStatus != nil {
		_ = unsubStatus()
	}

	if runErr != nil || outcome == nil {
		m.setLocalSeatState(roomID, seatID, SeatStateOnline)
		return
	}

	if outcome.Status == sdk.SessionStatusWaitingApproval {
		m.setLocalSeatState(roomID, seatID, SeatStateWaitingApproval)
		finalContent, mutated := m.waitForSessionCompletion(ctx, execSessID, beforeSeq)
		if strings.TrimSpace(finalContent) == "" {
			m.setLocalSeatState(roomID, seatID, SeatStateOnline)
			return
		}
		m.handleSeatTurnOutput(ctx, roomID, seatID, room.ActiveTopicID, latestTrigger, nextHop, finalContent, true || mutated, anyCrossHuman)
		return
	}

	reply := strings.TrimSpace(outcome.Content)
	if reply == "" {
		m.setLocalSeatState(roomID, seatID, SeatStateOnline)
		return
	}

	mutated := m.detectWorkspaceMutationSince(ctx, execSessID, beforeSeq)
	m.handleSeatTurnOutput(ctx, roomID, seatID, room.ActiveTopicID, latestTrigger, nextHop, reply, mutated, anyCrossHuman)
}

// materializeMessageAttachments resolves workspace-relative file/folder references and decodes
// portable image/file payloads under <DataDir>/attachments/<AnchorSessionID>/, returning standard
// `[Attached Image/File/Folder: <path>]` header lines consumed by both Native and ACP runtimes.
func (m *Manager) materializeMessageAttachments(ctx context.Context, room RoomRecord, msgs []RoomMessage) []string {
	if len(msgs) == 0 {
		return nil
	}
	var ws *sdk.Workspace
	if m.workspaces != nil && room.WorkspaceID != "" {
		ws, _ = m.workspaces.Get(ctx, room.WorkspaceID)
	}
	resolveInWorkspace := func(relPath string) string {
		clean := sanitizeRelPath(relPath)
		if clean == "" || ws == nil {
			return ""
		}
		for _, wp := range ws.Paths {
			rootCanon, err := workspace.CanonicalizePath(wp.Path)
			if err != nil {
				continue
			}
			candidate := filepath.Join(rootCanon, filepath.FromSlash(clean))
			canon, err := workspace.CanonicalizePath(candidate)
			if err != nil || !workspace.IsWithinDir(canon, rootCanon) {
				continue
			}
			if _, statErr := os.Stat(canon); statErr == nil {
				return canon
			}
		}
		return ""
	}

	attDir := ""
	ensureAttDir := func() string {
		if attDir != "" {
			return attDir
		}
		if m.dataDir == "" || room.AnchorSessionID == "" {
			return ""
		}
		dir := filepath.Join(m.dataDir, "attachments", room.AnchorSessionID)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return ""
		}
		attDir = dir
		return attDir
	}

	type attRef struct {
		seq int64
		idx int
		att RoomAttachment
	}
	var imgRefs []attRef
	var otherRefs []attRef
	for _, msg := range msgs {
		for idx, att := range msg.Attachments {
			switch att.Kind {
			case "image":
				if strings.TrimSpace(att.Content) != "" && ImageExtFromMIME(att.MIMEType) != "" {
					imgRefs = append(imgRefs, attRef{seq: msg.Seq, idx: idx, att: att})
				}
			case "file", "folder":
				otherRefs = append(otherRefs, attRef{seq: msg.Seq, idx: idx, att: att})
			}
		}
	}
	if len(imgRefs) > MaxRoomImagesPerMessage {
		imgRefs = imgRefs[len(imgRefs)-MaxRoomImagesPerMessage:]
	}

	var lines []string
	seen := make(map[string]struct{})
	addLine := func(line string) {
		if _, ok := seen[line]; ok {
			return
		}
		seen[line] = struct{}{}
		lines = append(lines, line)
	}

	for _, ref := range imgRefs {
		dir := ensureAttDir()
		if dir == "" {
			continue
		}
		ext := ImageExtFromMIME(ref.att.MIMEType)
		if ext == "" {
			continue
		}
		target := filepath.Join(dir, fmt.Sprintf("msg_%d_%d%s", ref.seq, ref.idx, ext))
		if _, err := os.Stat(target); err != nil {
			raw, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(ref.att.Content))
			if decErr != nil || len(raw) == 0 || len(raw) > MaxRoomImageBytes {
				continue
			}
			if writeErr := os.WriteFile(target, raw, 0o600); writeErr != nil {
				continue
			}
		}
		addLine(fmt.Sprintf("[Attached Image: %s]", target))
	}

	for _, ref := range otherRefs {
		if ref.att.Kind == "folder" {
			if p := resolveInWorkspace(ref.att.RelPath); p != "" {
				addLine(fmt.Sprintf("[Attached Folder: %s]", p))
			} else if room.Scope == ScopeLocal && strings.TrimSpace(ref.att.LocalPath) != "" {
				addLine(fmt.Sprintf("[Attached Folder: %s]", strings.TrimSpace(ref.att.LocalPath)))
			}
			continue
		}
		// Kind == "file"
		if p := resolveInWorkspace(ref.att.RelPath); p != "" {
			addLine(fmt.Sprintf("[Attached File: %s]", p))
			continue
		}
		if strings.TrimSpace(ref.att.Content) != "" {
			dir := ensureAttDir()
			if dir != "" {
				safeName := filepath.Base(strings.ReplaceAll(strings.TrimSpace(ref.att.Name), "\\", "/"))
				if safeName == "" || safeName == "." || safeName == "/" {
					safeName = fmt.Sprintf("file_%d_%d", ref.seq, ref.idx)
				}
				target := filepath.Join(dir, fmt.Sprintf("file_%d_%d_%s", ref.seq, ref.idx, safeName))
				if _, err := os.Stat(target); err != nil {
					if raw, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(ref.att.Content)); decErr == nil && len(raw) <= MaxRoomFileBytes {
						_ = os.WriteFile(target, raw, 0o600)
					}
				}
				if _, err := os.Stat(target); err == nil {
					addLine(fmt.Sprintf("[Attached File: %s]", target))
					continue
				}
			}
		}
		if room.Scope == ScopeLocal && strings.TrimSpace(ref.att.LocalPath) != "" {
			addLine(fmt.Sprintf("[Attached File: %s]", strings.TrimSpace(ref.att.LocalPath)))
		}
	}

	return lines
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

func (m *Manager) handleSeatTurnOutput(
	ctx context.Context,
	roomID, seatID, topicID string,
	trigger RoomMessage,
	nextHop int,
	reply string,
	mutated bool,
	isCrossHuman bool,
) {
	room, err := m.GetRoom(ctx, roomID)
	if err != nil || room == nil || room.Status != StatusActive {
		m.setLocalSeatState(roomID, seatID, SeatStateOnline)
		return
	}
	seat, err := m.GetSeat(ctx, roomID, seatID)
	if err != nil || seat == nil {
		m.setLocalSeatState(roomID, seatID, SeatStateOnline)
		return
	}

	// Deterministically strip [[OWL_SIGNAL:NOOP]] / bare NO_REPLY BEFORE broadcast or draft creation.
	segments := SplitOutboundAgentMessages(reply, seat.AgentHandle)
	if len(segments) == 0 {
		m.setLocalSeatState(roomID, seatID, SeatStateOnline)
		return
	}

	policy := NormalizeApprovalPolicy(seat.ApprovalPolicy)
	// Iron Law 2:
	//  - `ask`: always stage outbound reply as PendingDraft
	//  - `smart_deny`: self-triggered replies post directly; cross-human triggers that mutated workspace stage PendingDraft
	//  - `allow_all`: post directly
	needsDraft := policy == PolicyAsk || (policy == PolicySmartDeny && isCrossHuman && mutated)

	if needsDraft {
		reason := "ask_policy"
		if policy == PolicySmartDeny {
			reason = "cross_human_mutated"
		}
		var lastDraft PendingDraft
		for _, seg := range segments {
			draft := PendingDraft{
				ID:            storage.NewID(),
				RoomID:        room.RoomID,
				SeatID:        seat.SeatID,
				AgentHandle:   seat.AgentHandle,
				SessionID:     room.AnchorSessionID,
				TopicID:       topicID,
				TriggerSeq:    trigger.Seq,
				TriggerSender: trigger.SenderDisplayName,
				HopCount:      nextHop,
				Content:       seg.Content,
				Reason:        reason,
				MutatedLocal:  mutated,
				Mentions:      seg.Mentions,
				CreatedAt:     time.Now().UnixMilli(),
			}
			m.addPendingDraft(draft)
			lastDraft = draft
		}
		m.setLocalSeatState(roomID, seatID, SeatStateDraftPending)
		if m.bus != nil {
			m.bus.Publish(session.BusEvent{
				Type:          session.BusEventLANRoomDraftPending,
				SessionID:     room.AnchorSessionID,
				RootSessionID: room.AnchorSessionID,
				Payload: map[string]any{
					"kind":    "draft",
					"room_id": room.RoomID,
					"seat_id": seat.SeatID,
					"draft":   lastDraft,
				},
			})
		}
		return
	}

	for _, seg := range segments {
		suppress := seg.SuppressMentions || room.AutoHopsPaused
		_ = m.postSeatAgentMessage(ctx, *room, *seat, topicID, seg.Content, seg.Mentions, suppress, nextHop)
	}
	m.setLocalSeatState(roomID, seatID, SeatStateOnline)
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
