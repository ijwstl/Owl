package lanroom

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

const (
	FrameTypeJoin         = "room.join"
	FrameTypeSnapshot     = "room.snapshot"
	FrameTypePeerState    = "room.peer_state"
	FrameTypeMsgPost      = "room.msg_post"
	FrameTypeMsgBroadcast = "room.msg_broadcast"
	FrameTypeInvitePush   = "room.invite_push"
	FrameTypeDissolve     = "room.dissolve"

	PeerStateOnline          = "online"
	PeerStateThinking        = "thinking"
	PeerStateWaitingApproval = "waiting_approval"
	PeerStateDraftPending    = "draft_pending"
	PeerStateOffline         = "offline"

	RoleHost = "host"
	RolePeer = "peer"

	StatusActive       = "active"
	StatusDisconnected = "disconnected"
	StatusEnded        = "ended"

	PolicyAllowAll  = "allow_all"
	PolicySmartDeny = "smart_deny"
	PolicyAsk       = "ask"

	SenderKindHuman = "human"
	SenderKindAgent = "agent"

	DefaultMaxAutoHops = 3
)

// UserCard carries public non-sensitive colleague identity inside PeerCard.
type UserCard struct {
	UserID       string `json:"user_id"`
	UserName     string `json:"user_name"`
	DisplayName  string `json:"display_name"`
	Department   string `json:"department,omitempty"`
	AvatarURL    string `json:"avatar_url,omitempty"`
	AuthProvider string `json:"auth_provider,omitempty"`
}

// PeerCard describes a single Owl project node participating in a LAN group room.
// It NEVER contains local filesystem paths.
type PeerCard struct {
	PeerID         string   `json:"peer_id"`
	User           UserCard `json:"user"`
	AgentHandle    string   `json:"agent_handle"`
	ProjectName    string   `json:"project_name"`
	ProjectSummary string   `json:"project_summary,omitempty"`
	RuntimeLabel   string   `json:"runtime_label,omitempty"`
	State          string   `json:"state"`
	LastSeenAt     int64    `json:"last_seen_at,omitempty"`
}

// RoomAttachment represents a user/agent-shared text summary or contract snippet (no remote file access).
type RoomAttachment struct {
	Kind    string `json:"kind"` // "text" | "contract" | "diff"
	Name    string `json:"name,omitempty"`
	Content string `json:"content,omitempty"`
}

// RoomMessage is a sequenced group chat message broadcast by the RoomHub.
type RoomMessage struct {
	Seq               int64            `json:"seq"`
	RoomID            string           `json:"room_id"`
	ClientMsgID       string           `json:"client_msg_id"`
	SenderUserID      string           `json:"sender_user_id"`
	SenderUserName    string           `json:"sender_user_name"`
	SenderDisplayName string           `json:"sender_display_name"`
	SenderPeerID      string           `json:"sender_peer_id"`
	SenderAgentHandle string           `json:"sender_agent_handle,omitempty"`
	SenderProjectName string           `json:"sender_project_name,omitempty"`
	SenderKind        string           `json:"sender_kind"` // "human" | "agent"
	Mentions          []string         `json:"mentions,omitempty"`
	HopCount          int              `json:"hop_count"`
	Content           string           `json:"content"`
	Attachments       []RoomAttachment `json:"attachments,omitempty"`
	Timestamp         int64            `json:"timestamp"`
}

// Envelope is the strict top-level WebSocket JSON frame wrapper.
type Envelope struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

// JoinPayload is sent by Peer -> Hub in `room.join`.
type JoinPayload struct {
	RoomID    string   `json:"room_id"`
	JoinToken string   `json:"join_token"`
	AuthToken string   `json:"auth_token,omitempty"`
	Peer      PeerCard `json:"peer"`
	LastSeq   int64    `json:"last_seq"`
}

// SnapshotPayload is sent by Hub -> Peer in `room.snapshot`.
type SnapshotPayload struct {
	RoomID      string        `json:"room_id"`
	RoomName    string        `json:"room_name"`
	MaxAutoHops int           `json:"max_auto_hops"`
	Status      string        `json:"status"`
	Peers       []PeerCard    `json:"peers"`
	Messages    []RoomMessage `json:"messages"`
	LatestSeq   int64         `json:"latest_seq"`
}

// PeerStatePayload is broadcast bidirectionally in `room.peer_state`.
type PeerStatePayload struct {
	RoomID string   `json:"room_id"`
	Peer   PeerCard `json:"peer"`
}

// MsgPostPayload is sent by Peer -> Hub in `room.msg_post`.
type MsgPostPayload struct {
	RoomID            string           `json:"room_id"`
	ClientMsgID       string           `json:"client_msg_id"`
	SenderUserID      string           `json:"sender_user_id"`
	SenderUserName    string           `json:"sender_user_name"`
	SenderDisplayName string           `json:"sender_display_name"`
	SenderPeerID      string           `json:"sender_peer_id"`
	SenderAgentHandle string           `json:"sender_agent_handle,omitempty"`
	SenderProjectName string           `json:"sender_project_name,omitempty"`
	SenderKind        string           `json:"sender_kind"` // "human" | "agent"
	Mentions          []string         `json:"mentions,omitempty"`
	SuppressMentions  bool             `json:"suppress_mentions,omitempty"`
	HopCount          int              `json:"hop_count"`
	Content           string           `json:"content"`
	Attachments       []RoomAttachment `json:"attachments,omitempty"`
}

// InvitePushPayload is reserved for Phase 5C registry push invitations (`room.invite_push`).
type InvitePushPayload struct {
	RoomID            string `json:"room_id"`
	RoomName          string `json:"room_name"`
	HubURL            string `json:"hub_url"`
	JoinToken         string `json:"join_token"`
	InviterUserID     string `json:"inviter_user_id"`
	InviterUserName   string `json:"inviter_user_name"`
	InviterDisplay    string `json:"inviter_display_name"`
	MaxAutoHops       int    `json:"max_auto_hops,omitempty"`
}

// DissolvePayload is sent by Host -> All in `room.dissolve`.
type DissolvePayload struct {
	RoomID      string `json:"room_id"`
	Reason      string `json:"reason,omitempty"`
	DissolvedBy string `json:"dissolved_by,omitempty"`
	Timestamp   int64  `json:"timestamp"`
}

// DecodedFrame represents a strictly validated inbound WebSocket frame.
type DecodedFrame struct {
	Type         string
	Join         *JoinPayload
	Snapshot     *SnapshotPayload
	PeerState    *PeerStatePayload
	MsgPost      *MsgPostPayload
	MsgBroadcast *RoomMessage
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
		p.Peer = SanitizePeerCard(p.Peer)
		out.Join = &p
	case FrameTypeSnapshot:
		var p SnapshotPayload
		if err := decodeStrict(env.Payload, &p); err != nil {
			return nil, fmt.Errorf("lanroom: invalid room.snapshot: %w", err)
		}
		for i := range p.Peers {
			p.Peers[i] = SanitizePeerCard(p.Peers[i])
		}
		out.Snapshot = &p
	case FrameTypePeerState:
		var p PeerStatePayload
		if err := decodeStrict(env.Payload, &p); err != nil {
			return nil, fmt.Errorf("lanroom: invalid room.peer_state: %w", err)
		}
		p.Peer = SanitizePeerCard(p.Peer)
		out.PeerState = &p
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
	mentionRe     = regexp.MustCompile(`(?:^|[\s(（\[【,;，；:：])@([A-Za-z0-9][A-Za-z0-9._-]{0,47})`)
)

// SanitizePeerCard ensures PeerCard fields are normalized and never leak local filesystem paths.
func SanitizePeerCard(c PeerCard) PeerCard {
	c.PeerID = strings.TrimSpace(c.PeerID)
	c.User.UserID = strings.TrimSpace(c.User.UserID)
	c.User.UserName = strings.TrimSpace(c.User.UserName)
	c.User.DisplayName = strings.TrimSpace(c.User.DisplayName)
	c.User.Department = strings.TrimSpace(c.User.Department)
	c.User.AvatarURL = strings.TrimSpace(c.User.AvatarURL)
	c.User.AuthProvider = strings.TrimSpace(c.User.AuthProvider)
	if c.User.AuthProvider == "" {
		c.User.AuthProvider = "local"
	}
	c.AgentHandle = NormalizeHandle(c.AgentHandle)
	c.ProjectName = stripLocalPaths(strings.TrimSpace(c.ProjectName))
	c.ProjectSummary = stripLocalPaths(strings.TrimSpace(c.ProjectSummary))
	c.RuntimeLabel = stripLocalPaths(strings.TrimSpace(c.RuntimeLabel))
	c.State = NormalizePeerState(c.State)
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

// NormalizePeerState returns a valid peer presence state.
func NormalizePeerState(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case PeerStateOnline, PeerStateThinking, PeerStateWaitingApproval, PeerStateDraftPending, PeerStateOffline:
		return strings.ToLower(strings.TrimSpace(state))
	default:
		return PeerStateOnline
	}
}

// NormalizeApprovalPolicy validates and defaults a LAN room approval policy.
func NormalizeApprovalPolicy(policy string) string {
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case PolicyAllowAll:
		return PolicyAllowAll
	case PolicyAsk:
		return PolicyAsk
	default:
		return PolicySmartDeny
	}
}

// ParseMentions extracts deduplicated lowercase @handles from message content.
func ParseMentions(content string) []string {
	matches := mentionRe.FindAllStringSubmatch(content, -1)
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
