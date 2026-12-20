package lanroom

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	InviteSchemePrefix = "owl-room://"
	lanBeaconPort      = 18429
	lanBeaconTTL       = 20 * time.Second
)

// RoomInvite carries all connection coordinates required for a Peer to join a Host RoomHub.
type RoomInvite struct {
	RoomID      string `json:"room_id"`
	RoomName    string `json:"room_name"`
	HubURL      string `json:"hub_url"`
	JoinToken   string `json:"join_token"`
	HostName    string `json:"host_name,omitempty"`
	MaxAutoHops int    `json:"max_auto_hops,omitempty"`
}

// DiscoveredRoom represents a LAN-advertised room discovered via multicast/broadcast discovery.
// Note: join_token is NEVER broadcast in cleartext over LAN discovery beacons.
type DiscoveredRoom struct {
	RoomID      string `json:"room_id"`
	RoomName    string `json:"room_name"`
	HubURL      string `json:"hub_url"`
	HostName    string `json:"host_name,omitempty"`
	PeerCount   int    `json:"peer_count,omitempty"`
	LastSeenAt  int64  `json:"last_seen_at"`
}

// PeerDiscovery abstracts peer/room discovery so Phase 5B (invite links + LAN beacon)
// evolves seamlessly into Phase 5C (owl-registry online directory).
type PeerDiscovery interface {
	Name() string
	ResolveInvite(ctx context.Context, raw string) (*RoomInvite, error)
	ListDiscovered(ctx context.Context) ([]DiscoveredRoom, error)
}

// EncodeInviteLink encodes a RoomInvite into a shareable `owl-room://...` invite string.
func EncodeInviteLink(inv RoomInvite) (string, error) {
	if strings.TrimSpace(inv.RoomID) == "" || strings.TrimSpace(inv.HubURL) == "" || strings.TrimSpace(inv.JoinToken) == "" {
		return "", errors.New("lanroom: invite requires room_id, hub_url, and join_token")
	}
	raw, err := json.Marshal(inv)
	if err != nil {
		return "", err
	}
	return InviteSchemePrefix + base64.RawURLEncoding.EncodeToString(raw), nil
}

// ParseInviteLink decodes an `owl-room://...` invite link into RoomInvite.
func ParseInviteLink(raw string) (*RoomInvite, error) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, InviteSchemePrefix) {
		return nil, fmt.Errorf("lanroom: invite must start with %q", InviteSchemePrefix)
	}
	encoded := strings.TrimPrefix(trimmed, InviteSchemePrefix)
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("lanroom: invalid invite encoding: %w", err)
	}
	var inv RoomInvite
	if err := json.Unmarshal(data, &inv); err != nil {
		return nil, fmt.Errorf("lanroom: invalid invite payload: %w", err)
	}
	if strings.TrimSpace(inv.RoomID) == "" || strings.TrimSpace(inv.HubURL) == "" || strings.TrimSpace(inv.JoinToken) == "" {
		return nil, errors.New("lanroom: incomplete invite payload")
	}
	if inv.MaxAutoHops <= 0 {
		inv.MaxAutoHops = DefaultMaxAutoHops
	}
	return &inv, nil
}

// InviteDiscovery implements PeerDiscovery for invite links and optional lightweight LAN UDP beacons.
type InviteDiscovery struct {
	mu    sync.RWMutex
	rooms map[string]DiscoveredRoom
}

// NewInviteDiscovery creates a Phase 5B PeerDiscovery instance.
func NewInviteDiscovery() *InviteDiscovery {
	return &InviteDiscovery{
		rooms: make(map[string]DiscoveredRoom),
	}
}

func (d *InviteDiscovery) Name() string { return "lan_invite" }

func (d *InviteDiscovery) ResolveInvite(_ context.Context, raw string) (*RoomInvite, error) {
	return ParseInviteLink(raw)
}

func (d *InviteDiscovery) RecordDiscovered(room DiscoveredRoom) {
	if strings.TrimSpace(room.RoomID) == "" {
		return
	}
	room.LastSeenAt = time.Now().UnixMilli()
	d.mu.Lock()
	d.rooms[room.RoomID] = room
	d.mu.Unlock()
}

func (d *InviteDiscovery) ListDiscovered(_ context.Context) ([]DiscoveredRoom, error) {
	cutoff := time.Now().Add(-lanBeaconTTL).UnixMilli()
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]DiscoveredRoom, 0, len(d.rooms))
	for id, r := range d.rooms {
		if r.LastSeenAt < cutoff {
			delete(d.rooms, id)
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// BroadcastLANBeacon sends a single non-sensitive UDP LAN announcement (no join_token).
// Errors are intentionally ignored in restricted network/sandbox environments.
func BroadcastLANBeacon(room DiscoveredRoom) {
	raw, err := json.Marshal(room)
	if err != nil {
		return
	}
	addr, err := net.ResolveUDPAddr("udp4", fmt.Sprintf("255.255.255.255:%d", lanBeaconPort))
	if err != nil {
		return
	}
	conn, err := net.DialUDP("udp4", nil, addr)
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
	_, _ = conn.Write(raw)
}
