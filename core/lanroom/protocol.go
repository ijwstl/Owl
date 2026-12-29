package lanroom

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	// Whitelisted WebSocket / In-Process Room protocol frame types (Zero RCE).
	FrameTypeJoin         = "room.join"
	FrameTypeSnapshot     = "room.snapshot"
	FrameTypeSeatManage   = "room.seat_manage"
	FrameTypeParticipant  = "room.participant"
	FrameTypeMsgPost      = "room.msg_post"
	FrameTypeMsgBroadcast = "room.msg_broadcast"
	FrameTypeBoardMutate  = "room.board_mutate"
	FrameTypeBoardSync    = "room.board_sync"
	FrameTypeTopicSwitch  = "room.topic_switch"
	FrameTypeControl      = "room.control"
	FrameTypeInvitePush   = "room.invite_push"
	FrameTypeDissolve     = "room.dissolve"

	// Seat presence states.
	SeatStateOnline          = "online"
	SeatStateThinking        = "thinking"
	SeatStateWaitingApproval = "waiting_approval"
	SeatStateDraftPending    = "draft_pending"
	SeatStateOffline         = "offline"

	// Room scopes and roles.
	ScopeLocal = "local"
	ScopeLAN   = "lan"

	RoleHost = "host"
	RolePeer = "peer"

	StatusActive       = "active"
	StatusDisconnected = "disconnected"
	StatusEnded        = "ended"

	// Trust & access modes.
	TrustLocal         = "local"
	TrustManagedFleet  = "managed_fleet"
	TrustColleaguePeer = "colleague_peer"

	AccessReadWrite = "readwrite"
	AccessReadOnly  = "readonly"

	// Approval policies.
	PolicyAllowAll  = "allow_all"
	PolicySmartDeny = "smart_deny"
	PolicyAsk       = "ask"

	// Message sender kinds and message categories.
	SenderKindHuman  = "human"
	SenderKindAgent  = "agent"
	SenderKindSystem = "system"

	MsgKindChat         = "chat"
	MsgKindBoardNotice  = "board_notice"
	MsgKindTopicDivider = "topic_divider"
	MsgKindSystemNotice = "system_notice"

	// Pinned Board categories.
	BoardCatArchitecture = "architecture"
	BoardCatContract     = "contract"
	BoardCatTodo         = "todo"

	// Topic statuses.
	TopicStatusActive   = "active"
	TopicStatusArchived = "archived"
	TopicStatusReverted = "reverted"

	DefaultMaxAutoHops = 3
)

// UserCard carries public non-sensitive colleague identity inside room protocol frames.
type UserCard struct {
	UserID       string `json:"user_id"`
	UserName     string `json:"user_name"`
	DisplayName  string `json:"display_name"`
	Department   string `json:"department,omitempty"`
	AvatarURL    string `json:"avatar_url,omitempty"`
	AuthProvider string `json:"auth_provider,omitempty"`
	Online       bool   `json:"online,omitempty"`
}

// SeatCard describes one Agent seat participating in a room.
// It NEVER carries local filesystem paths or private local session IDs.
type SeatCard struct {
	SeatID         string   `json:"seat_id"`
	User           UserCard `json:"user"`
	AgentHandle    string   `json:"agent_handle"`
	RoleHint       string   `json:"role_hint,omitempty"`
	ProjectName    string   `json:"project_name"`
	ProjectSummary string   `json:"project_summary,omitempty"`
	RuntimeLabel   string   `json:"runtime_label,omitempty"`
	AccessMode     string   `json:"access_mode"` // "readwrite" | "readonly"
	State          string   `json:"state"`
	LastSeenAt     int64    `json:"last_seen_at,omitempty"`
}

// TopicRecord represents one reversible discussion segment inside a room.
type TopicRecord struct {
	TopicID       string `json:"topic_id"`
	RoomID        string `json:"room_id"`
	TopicIndex    int    `json:"topic_index"`
	Title         string `json:"title"`
	PrevTopicID   string `json:"prev_topic_id,omitempty"`
	StartSeq      int64  `json:"start_seq"`
	Status        string `json:"status"` // "active" | "archived" | "reverted"
	CreatedByName string `json:"created_by_name,omitempty"`
	CreatedAt     int64  `json:"created_at"`
}

// BoardItem represents one pinned SSOT item on the room's non-compacting Pinned Board.
type BoardItem struct {
	ItemID          string `json:"item_id"`
	RoomID          string `json:"room_id,omitempty"`
	Category        string `json:"category"` // "architecture" | "contract" | "todo"
	Title           string `json:"title"`
	Content         string `json:"content"`
	Done            bool   `json:"done,omitempty"`
	SourceSeq       int64  `json:"source_seq,omitempty"`
	Rev             int64  `json:"rev,omitempty"`
	UpdatedByUserID string `json:"updated_by_user_id,omitempty"`
	UpdatedByName   string `json:"updated_by_name,omitempty"`
	SortOrder       int    `json:"sort_order,omitempty"`
	CreatedAt       int64  `json:"created_at,omitempty"`
	UpdatedAt       int64  `json:"updated_at,omitempty"`
}

// RoomAttachment carries structured non-executable text/contract/diff/image/file/folder/metadata attachments.
type RoomAttachment struct {
	Kind      string `json:"kind"` // "text" | "contract" | "diff" | "topic_meta" | "board_diff" | "image" | "file" | "folder"
	Name      string `json:"name,omitempty"`
	MIMEType  string `json:"mime_type,omitempty"`
	RelPath   string `json:"rel_path,omitempty"`   // Safe workspace-relative POSIX path (zero absolute path leak over LAN)
	LocalPath string `json:"local_path,omitempty"` // Local-only input hint; strictly stripped before LAN broadcast
	IsDir     bool   `json:"is_dir,omitempty"`
	Content   string `json:"content,omitempty"`
}

// RoomMessage is an authoritative sequenced group chat message broadcast by RoomHub.
type RoomMessage struct {
	Seq               int64            `json:"seq"`
	RoomID            string           `json:"room_id"`
	ClientMsgID       string           `json:"client_msg_id,omitempty"`
	TopicID           string           `json:"topic_id,omitempty"`
	MsgKind           string           `json:"msg_kind,omitempty"` // "chat" | "board_notice" | "topic_divider" | "system_notice"
	SenderSeatID      string           `json:"sender_seat_id,omitempty"`
	SenderUserID      string           `json:"sender_user_id"`
	SenderUserName    string           `json:"sender_user_name"`
	SenderDisplayName string           `json:"sender_display_name"`
	SenderAgentHandle string           `json:"sender_agent_handle,omitempty"`
	SenderProjectName string           `json:"sender_project_name,omitempty"`
	SenderKind        string           `json:"sender_kind"` // "human" | "agent" | "system"
	Mentions          []string         `json:"mentions,omitempty"`
	SuppressMentions  bool             `json:"suppress_mentions,omitempty"`
	HopCount          int              `json:"hop_count"`
	Content           string           `json:"content"`
	Attachments       []RoomAttachment `json:"attachments,omitempty"`
	Timestamp         int64            `json:"timestamp"`
}

// Envelope is the strict top-level JSON frame wrapper.
type Envelope struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

// JoinPayload is sent by Peer -> Hub in `room.join`.
// Seats may be empty (0 seats) for pure-human participants.
type JoinPayload struct {
	RoomID    string     `json:"room_id"`
	JoinToken string     `json:"join_token"`
	AuthToken string     `json:"auth_token,omitempty"`
	NodeID    string     `json:"node_id"`
	User      UserCard   `json:"user"`
	Seats     []SeatCard `json:"seats,omitempty"`
	LastSeq   int64      `json:"last_seq"`
}

// SnapshotPayload is sent by Hub -> Peer in `room.snapshot`.
type SnapshotPayload struct {
	RoomID         string        `json:"room_id"`
	RoomName       string        `json:"room_name"`
	Scope          string        `json:"scope"`
	MaxAutoHops    int           `json:"max_auto_hops"`
	AutoHopsPaused bool          `json:"auto_hops_paused"`
	ActiveTopicID  string        `json:"active_topic_id"`
	BoardRev       int64         `json:"board_rev"`
	Status         string        `json:"status"`
	Participants   []UserCard    `json:"participants"`
	Seats          []SeatCard    `json:"seats"`
	Topics         []TopicRecord `json:"topics"`
	BoardItems     []BoardItem   `json:"board_items"`
	Messages       []RoomMessage `json:"messages"`
	LatestSeq      int64         `json:"latest_seq"`
}

// SeatManagePayload adds, updates, or removes a seat owned by the sending user.
type SeatManagePayload struct {
	RoomID string   `json:"room_id"`
	Action string   `json:"action"` // "upsert" | "remove" | "state"
	Seat   SeatCard `json:"seat,omitempty"`
	SeatID string   `json:"seat_id,omitempty"`
}

// ParticipantPayload notifies peers when a human participant joins/leaves/reconnects.
type ParticipantPayload struct {
	RoomID string   `json:"room_id"`
	User   UserCard `json:"user"`
	Online bool     `json:"online"`
}

// MsgPostPayload is sent by Peer -> Hub in `room.msg_post`.
type MsgPostPayload struct {
	RoomID            string           `json:"room_id"`
	ClientMsgID       string           `json:"client_msg_id"`
	TopicID           string           `json:"topic_id,omitempty"`
	MsgKind           string           `json:"msg_kind,omitempty"`
	SenderSeatID      string           `json:"sender_seat_id,omitempty"`
	SenderUserID      string           `json:"sender_user_id,omitempty"`
	SenderUserName    string           `json:"sender_user_name,omitempty"`
	SenderDisplayName string           `json:"sender_display_name,omitempty"`
	SenderAgentHandle string           `json:"sender_agent_handle,omitempty"`
	SenderProjectName string           `json:"sender_project_name,omitempty"`
	SenderKind        string           `json:"sender_kind"` // "human" | "agent"
	Mentions          []string         `json:"mentions,omitempty"`
	SuppressMentions  bool             `json:"suppress_mentions,omitempty"`
	HopCount          int              `json:"hop_count"`
	Content           string           `json:"content"`
	Attachments       []RoomAttachment `json:"attachments,omitempty"`
}

// BoardMutatePayload requests an optimistic-locked mutation on the room's Pinned Board.
type BoardMutatePayload struct {
	RoomID           string    `json:"room_id"`
	ClientReqID      string    `json:"client_req_id,omitempty"`
	ExpectedBoardRev int64     `json:"expected_board_rev"`
	Action           string    `json:"action"` // "create" | "update" | "delete" | "toggle_done"
	Item             BoardItem `json:"item,omitempty"`
	ItemID           string    `json:"item_id,omitempty"`
	Done             *bool     `json:"done,omitempty"`
}

// BoardSyncPayload broadcasts the authoritative Pinned Board state (or conflict response).
type BoardSyncPayload struct {
	RoomID      string      `json:"room_id"`
	ClientReqID string      `json:"client_req_id,omitempty"`
	BoardRev    int64       `json:"board_rev"`
	Items       []BoardItem `json:"items"`
	Conflict    bool        `json:"conflict,omitempty"`
	Error       string      `json:"error,omitempty"`
}

// TopicSwitchPayload creates a new topic or restores a previous/historical topic.
type TopicSwitchPayload struct {
	RoomID        string        `json:"room_id"`
	ClientReqID   string        `json:"client_req_id,omitempty"`
	Action        string        `json:"action"` // "create" | "restore"
	Title         string        `json:"title,omitempty"`
	TargetTopicID string        `json:"target_topic_id,omitempty"`
	ActiveTopicID string        `json:"active_topic_id,omitempty"`
	Topics        []TopicRecord `json:"topics,omitempty"`
	Error         string        `json:"error,omitempty"`
}

// ControlPayload carries non-destructive room governance & auto-hop freeze controls.
type ControlPayload struct {
	RoomID         string `json:"room_id"`
	Action         string `json:"action"` // "set_auto_hops_paused" | "kick_seat" | "update_max_hops"
	AutoHopsPaused *bool  `json:"auto_hops_paused,omitempty"`
	SeatID         string `json:"seat_id,omitempty"`
	MaxAutoHops    *int   `json:"max_auto_hops,omitempty"`
	ActorUserID    string `json:"actor_user_id,omitempty"`
	ActorName      string `json:"actor_name,omitempty"`
}

// InvitePushPayload is reserved for Phase 5C registry push invitations (`room.invite_push`).
type InvitePushPayload struct {
	RoomID          string `json:"room_id"`
	RoomName        string `json:"room_name"`
	HubURL          string `json:"hub_url"`
	JoinToken       string `json:"join_token"`
	InviterUserID   string `json:"inviter_user_id"`
	InviterUserName string `json:"inviter_user_name"`
	InviterDisplay  string `json:"inviter_display_name"`
	MaxAutoHops     int    `json:"max_auto_hops,omitempty"`
}

// DissolvePayload is sent by Host -> All in `room.dissolve`.
type DissolvePayload struct {
	RoomID      string `json:"room_id"`
	Reason      string `json:"reason,omitempty"`
	DissolvedBy string `json:"dissolved_by,omitempty"`
	Timestamp   int64  `json:"timestamp"`
}

// DecodedFrame represents a strictly validated inbound protocol frame.
type DecodedFrame struct {
	Type         string
	Join         *JoinPayload
	Snapshot     *SnapshotPayload
	SeatManage   *SeatManagePayload
	Participant  *ParticipantPayload
	MsgPost      *MsgPostPayload
	MsgBroadcast *RoomMessage
	BoardMutate  *BoardMutatePayload
	BoardSync    *BoardSyncPayload
	TopicSwitch  *TopicSwitchPayload
	Control      *ControlPayload
	InvitePush   *InvitePushPayload
	Dissolve     *DissolvePayload
}

// EncodeFrame serializes a whitelisted frame type and payload to JSON.
func EncodeFrame(frameType string, payload any) ([]byte, error) {
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return json.Marshal(Envelope{
		Type:    frameType,
		Payload: rawPayload,
	})
}

// DecodeFrame enforces strict Zero-RCE whitelist deserialization (unknown fields are rejected).
func DecodeFrame(data []byte) (*DecodedFrame, error) {
	var env Envelope
	if err := decodeStrict(data, &env); err != nil {
		return nil, fmt.Errorf("lanroom: invalid envelope: %w", err)
	}
	out := &DecodedFrame{Type: strings.TrimSpace(env.Type)}
	switch out.Type {
	case FrameTypeJoin:
		var p JoinPayload
		if err := decodeStrict(env.Payload, &p); err != nil {
			return nil, fmt.Errorf("lanroom: invalid room.join: %w", err)
		}
		p.User = SanitizeUserCard(p.User)
		for i := range p.Seats {
			p.Seats[i] = SanitizeSeatCard(p.Seats[i])
		}
		out.Join = &p
	case FrameTypeSnapshot:
		var p SnapshotPayload
		if err := decodeStrict(env.Payload, &p); err != nil {
			return nil, fmt.Errorf("lanroom: invalid room.snapshot: %w", err)
		}
		for i := range p.Participants {
			p.Participants[i] = SanitizeUserCard(p.Participants[i])
		}
		for i := range p.Seats {
			p.Seats[i] = SanitizeSeatCard(p.Seats[i])
		}
		out.Snapshot = &p
	case FrameTypeSeatManage:
		var p SeatManagePayload
		if err := decodeStrict(env.Payload, &p); err != nil {
			return nil, fmt.Errorf("lanroom: invalid room.seat_manage: %w", err)
		}
		p.Seat = SanitizeSeatCard(p.Seat)
		out.SeatManage = &p
	case FrameTypeParticipant:
		var p ParticipantPayload
		if err := decodeStrict(env.Payload, &p); err != nil {
			return nil, fmt.Errorf("lanroom: invalid room.participant: %w", err)
		}
		p.User = SanitizeUserCard(p.User)
		out.Participant = &p
	case FrameTypeMsgPost:
		var p MsgPostPayload
		if err := decodeStrict(env.Payload, &p); err != nil {
			return nil, fmt.Errorf("lanroom: invalid room.msg_post: %w", err)
		}
		out.MsgPost = &p
	case FrameTypeMsgBroadcast:
		var p RoomMessage
		if err := decodeStrict(env.Payload, &p); err != nil {
			return nil, fmt.Errorf("lanroom: invalid room.msg_broadcast: %w", err)
		}
		out.MsgBroadcast = &p
	case FrameTypeBoardMutate:
		var p BoardMutatePayload
		if err := decodeStrict(env.Payload, &p); err != nil {
			return nil, fmt.Errorf("lanroom: invalid room.board_mutate: %w", err)
		}
		out.BoardMutate = &p
	case FrameTypeBoardSync:
		var p BoardSyncPayload
		if err := decodeStrict(env.Payload, &p); err != nil {
			return nil, fmt.Errorf("lanroom: invalid room.board_sync: %w", err)
		}
		out.BoardSync = &p
	case FrameTypeTopicSwitch:
		var p TopicSwitchPayload
		if err := decodeStrict(env.Payload, &p); err != nil {
			return nil, fmt.Errorf("lanroom: invalid room.topic_switch: %w", err)
		}
		out.TopicSwitch = &p
	case FrameTypeControl:
		var p ControlPayload
		if err := decodeStrict(env.Payload, &p); err != nil {
			return nil, fmt.Errorf("lanroom: invalid room.control: %w", err)
		}
		out.Control = &p
	case FrameTypeInvitePush:
		var p InvitePushPayload
		if err := decodeStrict(env.Payload, &p); err != nil {
			return nil, fmt.Errorf("lanroom: invalid room.invite_push: %w", err)
		}
		out.InvitePush = &p
	case FrameTypeDissolve:
		var p DissolvePayload
		if err := decodeStrict(env.Payload, &p); err != nil {
			return nil, fmt.Errorf("lanroom: invalid room.dissolve: %w", err)
		}
		out.Dissolve = &p
	default:
		return nil, fmt.Errorf("lanroom: unsupported frame type %q", out.Type)
	}
	return out, nil
}

func decodeStrict(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing json tokens")
	}
	return nil
}

var (
	unixAbsPathRe = regexp.MustCompile(`(?m)(^|[\s"'(\[])(/(?:Users|home|var|etc|opt|tmp|private|Volumes|root)/[^\s"'\]\)]+)`)
	winAbsPathRe  = regexp.MustCompile(`(?i)(^|[\s"'(\[])([a-z]:\\[^\s"'\]\)]+)`)
	fencedCodeRe  = regexp.MustCompile("(?s)```.*?```")
	inlineCodeRe  = regexp.MustCompile("`[^`\n]+`")
	mentionRe     = regexp.MustCompile(`(?:^|[\s(（\[【,;，；:：])@([A-Za-z0-9][A-Za-z0-9._-]{0,47})`)
	wakeDirectiveRe = regexp.MustCompile(`(?im)[` + "`" + `*\s]*\[\[\s*OWL_WAKE\s*:\s*([^\]]+)\]\][` + "`" + `*\s]*`)
	noopSignalRe  = regexp.MustCompile(`(?im)^\s*(?:\[\[OWL_SIGNAL:NOOP\]\]|NO_REPLY)\s*$`)
	inlineNoopRe  = regexp.MustCompile(`(?i)\[\[OWL_SIGNAL:NOOP\]\]`)
)

// SanitizeUserCard trims fields and defaults auth_provider.
func SanitizeUserCard(u UserCard) UserCard {
	u.UserID = strings.TrimSpace(u.UserID)
	u.UserName = strings.TrimSpace(u.UserName)
	u.DisplayName = strings.TrimSpace(u.DisplayName)
	u.Department = strings.TrimSpace(u.Department)
	u.AvatarURL = strings.TrimSpace(u.AvatarURL)
	u.AuthProvider = strings.TrimSpace(u.AuthProvider)
	if u.AuthProvider == "" {
		u.AuthProvider = "local"
	}
	return u
}

// SanitizeSeatCard normalizes SeatCard fields and strips any accidental local filesystem paths.
func SanitizeSeatCard(c SeatCard) SeatCard {
	c.SeatID = strings.TrimSpace(c.SeatID)
	c.User = SanitizeUserCard(c.User)
	c.AgentHandle = NormalizeHandle(c.AgentHandle)
	c.RoleHint = stripLocalPaths(strings.TrimSpace(c.RoleHint))
	c.ProjectName = stripLocalPaths(strings.TrimSpace(c.ProjectName))
	c.ProjectSummary = stripLocalPaths(strings.TrimSpace(c.ProjectSummary))
	c.RuntimeLabel = stripLocalPaths(strings.TrimSpace(c.RuntimeLabel))
	c.AccessMode = NormalizeAccessMode(c.AccessMode)
	c.State = NormalizeSeatState(c.State)
	return c
}

func stripLocalPaths(s string) string {
	if s == "" {
		return ""
	}
	s = unixAbsPathRe.ReplaceAllString(s, "$1[redacted-path]")
	s = winAbsPathRe.ReplaceAllString(s, "$1[redacted-path]")
	return s
}

// StripControlSignals strips [[OWL_SIGNAL:NOOP]] / bare NO_REPLY directives before broadcasting or persisting.
// Returns (cleanedText, isNoop). If isNoop is true and cleanedText is empty, the reply must be silently dropped.
func StripControlSignals(content string) (string, bool) {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return "", true
	}
	isNoop := noopSignalRe.MatchString(trimmed) || inlineNoopRe.MatchString(trimmed)
	cleaned := noopSignalRe.ReplaceAllString(trimmed, "")
	cleaned = inlineNoopRe.ReplaceAllString(cleaned, "")
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return "", true
	}
	return cleaned, isNoop
}

// ExtractWakeDirectives extracts explicit machine-unambiguous [[OWL_WAKE:@handle1,@handle2]]
// handoff directives from an Agent reply and strips them cleanly from visible prose.
// Prose @mentions outside [[OWL_WAKE:...]] are NOT returned so casual references never cause false wakes.
func ExtractWakeDirectives(content string) (string, []string) {
	if strings.TrimSpace(content) == "" {
		return "", nil
	}
	matches := wakeDirectiveRe.FindAllStringSubmatch(content, -1)
	if len(matches) == 0 {
		return strings.TrimSpace(content), nil
	}
	seen := make(map[string]struct{})
	var handles []string
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		rawList := strings.FieldsFunc(m[1], func(r rune) bool {
			return r == ',' || r == '，' || r == ';' || r == '；' || r == ' ' || r == '\t'
		})
		for _, tok := range rawList {
			tok = strings.TrimSpace(strings.TrimPrefix(strings.Trim(tok, "`*\"'"), "@"))
			h := NormalizeHandle(tok)
			if h == "" {
				continue
			}
			if _, dup := seen[h]; dup {
				continue
			}
			seen[h] = struct{}{}
			handles = append(handles, h)
		}
	}
	cleaned := wakeDirectiveRe.ReplaceAllString(content, "\n")
	cleaned = strings.TrimSpace(cleaned)
	return cleaned, handles
}

// NormalizeHandle cleans an @handle into a safe lowercase identifier.
func NormalizeHandle(raw string) string {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, "@")
	raw = strings.ToLower(raw)
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else if r == ' ' || r == '/' {
			b.WriteRune('-')
		}
	}
	out := strings.Trim(b.String(), "-_.")
	if len(out) > 48 {
		out = out[:48]
	}
	return out
}

// NormalizeSeatState returns a valid seat presence state.
func NormalizeSeatState(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case SeatStateOnline, SeatStateThinking, SeatStateWaitingApproval, SeatStateDraftPending, SeatStateOffline:
		return strings.ToLower(strings.TrimSpace(state))
	default:
		return SeatStateOnline
	}
}

// NormalizeAccessMode validates a seat's readwrite/readonly access mode.
func NormalizeAccessMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), AccessReadOnly) {
		return AccessReadOnly
	}
	return AccessReadWrite
}

// NormalizeBoardCategory validates a Pinned Board item category.
func NormalizeBoardCategory(cat string) string {
	switch strings.ToLower(strings.TrimSpace(cat)) {
	case BoardCatArchitecture:
		return BoardCatArchitecture
	case BoardCatTodo:
		return BoardCatTodo
	default:
		return BoardCatContract
	}
}

// NormalizeRoomScope validates local/lan scope.
func NormalizeRoomScope(scope string) string {
	if strings.EqualFold(strings.TrimSpace(scope), ScopeLocal) {
		return ScopeLocal
	}
	return ScopeLAN
}

// NormalizeApprovalPolicy validates and defaults a room seat approval policy.
// Group chat seats default to PolicyAllowAll (full auto) unless explicitly set to smart_deny or ask.
func NormalizeApprovalPolicy(policy string) string {
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case PolicySmartDeny:
		return PolicySmartDeny
	case PolicyAsk:
		return PolicyAsk
	default:
		return PolicyAllowAll
	}
}

// ParseMentions extracts deduplicated lowercase @handles from message content,
// ignoring handles inside Markdown fenced code blocks or inline code spans.
func ParseMentions(content string) []string {
	stripped := fencedCodeRe.ReplaceAllString(content, " ")
	stripped = inlineCodeRe.ReplaceAllString(stripped, " ")
	matches := mentionRe.FindAllStringSubmatch(stripped, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		h := NormalizeHandle(m[1])
		if h == "" {
			continue
		}
		if _, dup := seen[h]; dup {
			continue
		}
		seen[h] = struct{}{}
		out = append(out, h)
	}
	return out
}

const (
	MaxRoomImagesPerMessage = 4
	MaxRoomFilesPerMessage  = 12
	MaxRoomImageBytes       = 10 * 1024 * 1024 // 10 MiB decoded per image
	MaxRoomFileBytes        = 4 * 1024 * 1024  // 4 MiB decoded per portable non-image file
)

// ImageExtFromMIME maps whitelisted image MIME types to file extensions.
func ImageExtFromMIME(mime string) string {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	default:
		return ""
	}
}

// ImageMIMEFromExt maps image file extensions to MIME types.
func ImageMIMEFromExt(ext string) string {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	default:
		return ""
	}
}

func sanitizeRelPath(raw string) string {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	s = strings.TrimPrefix(s, "./")
	if s == "" || strings.HasPrefix(s, "/") || strings.Contains(s, ":") {
		return ""
	}
	cleaned := filepath.ToSlash(filepath.Clean(s))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return ""
	}
	return cleaned
}

// SanitizeRoomAttachments validates and normalizes inbound message attachments,
// enforcing strict image/file MIME/size/count caps and preventing local path disclosure.
func SanitizeRoomAttachments(atts []RoomAttachment, stripLocal bool) ([]RoomAttachment, error) {
	if len(atts) == 0 {
		return nil, nil
	}
	out := make([]RoomAttachment, 0, len(atts))
	imageCount := 0
	fileCount := 0
	for i, att := range atts {
		kind := strings.ToLower(strings.TrimSpace(att.Kind))
		if kind == "" {
			if att.IsDir {
				kind = "folder"
			} else {
				kind = "text"
			}
		}
		name := strings.TrimSpace(att.Name)
		if name != "" {
			name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
		}
		relPath := sanitizeRelPath(att.RelPath)
		localPath := strings.TrimSpace(att.LocalPath)
		if stripLocal {
			localPath = ""
		}

		switch kind {
		case "image":
			imageCount++
			if imageCount > MaxRoomImagesPerMessage {
				return nil, fmt.Errorf("lanroom: at most %d images allowed per message", MaxRoomImagesPerMessage)
			}
			mime := strings.ToLower(strings.TrimSpace(att.MIMEType))
			rawB64 := strings.TrimSpace(att.Content)
			if idx := strings.Index(rawB64, ","); idx >= 0 && strings.HasPrefix(strings.ToLower(rawB64[:idx]), "data:") {
				header := rawB64[:idx]
				if mime == "" {
					if semi := strings.Index(header, ";"); semi > 5 {
						mime = strings.ToLower(strings.TrimSpace(header[5:semi]))
					}
				}
				rawB64 = strings.TrimSpace(rawB64[idx+1:])
			}
			if mime == "image/jpg" {
				mime = "image/jpeg"
			}
			ext := ImageExtFromMIME(mime)
			if ext == "" {
				return nil, fmt.Errorf("lanroom: unsupported image mime_type %q", att.MIMEType)
			}
			if rawB64 == "" {
				return nil, errors.New("lanroom: image attachment content is empty")
			}
			if len(rawB64) > (MaxRoomImageBytes*4/3)+16 {
				return nil, fmt.Errorf("lanroom: image %q exceeds 10MB size limit", name)
			}
			decoded, err := base64.StdEncoding.DecodeString(rawB64)
			if err != nil {
				return nil, fmt.Errorf("lanroom: invalid base64 image payload: %w", err)
			}
			if len(decoded) == 0 || len(decoded) > MaxRoomImageBytes {
				return nil, fmt.Errorf("lanroom: image %q exceeds 10MB size limit", name)
			}
			if name == "" || name == "." || name == "/" {
				name = fmt.Sprintf("image_%d%s", i+1, ext)
			}
			out = append(out, RoomAttachment{
				Kind:     "image",
				Name:     name,
				MIMEType: mime,
				RelPath:  relPath,
				Content:  rawB64,
			})
		case "file":
			fileCount++
			if fileCount > MaxRoomFilesPerMessage {
				return nil, fmt.Errorf("lanroom: at most %d files/folders allowed per message", MaxRoomFilesPerMessage)
			}
			rawB64 := strings.TrimSpace(att.Content)
			if rawB64 != "" {
				if len(rawB64) > (MaxRoomFileBytes*4/3)+16 {
					return nil, fmt.Errorf("lanroom: file %q exceeds 4MB portable size limit", name)
				}
				decoded, err := base64.StdEncoding.DecodeString(rawB64)
				if err != nil {
					return nil, fmt.Errorf("lanroom: invalid base64 file payload: %w", err)
				}
				if len(decoded) > MaxRoomFileBytes {
					return nil, fmt.Errorf("lanroom: file %q exceeds 4MB portable size limit", name)
				}
			}
			if name == "" && relPath != "" {
				name = filepath.Base(relPath)
			}
			if name == "" && localPath != "" {
				name = filepath.Base(localPath)
			}
			if name == "" || name == "." || name == "/" {
				name = fmt.Sprintf("file_%d", i+1)
			}
			out = append(out, RoomAttachment{
				Kind:      "file",
				Name:      name,
				MIMEType:  strings.TrimSpace(att.MIMEType),
				RelPath:   relPath,
				LocalPath: localPath,
				Content:   rawB64,
			})
		case "folder":
			fileCount++
			if fileCount > MaxRoomFilesPerMessage {
				return nil, fmt.Errorf("lanroom: at most %d files/folders allowed per message", MaxRoomFilesPerMessage)
			}
			if name == "" && relPath != "" {
				name = filepath.Base(relPath)
			}
			if name == "" && localPath != "" {
				name = filepath.Base(localPath)
			}
			if name == "" || name == "." || name == "/" {
				name = fmt.Sprintf("folder_%d", i+1)
			}
			out = append(out, RoomAttachment{
				Kind:      "folder",
				Name:      name,
				RelPath:   relPath,
				LocalPath: localPath,
				IsDir:     true,
			})
		default:
			out = append(out, RoomAttachment{
				Kind:     kind,
				Name:     name,
				MIMEType: strings.TrimSpace(att.MIMEType),
				RelPath:  relPath,
				Content:  att.Content,
			})
		}
	}
	return out, nil
}
