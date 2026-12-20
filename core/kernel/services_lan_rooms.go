package kernel

import (
	"context"
	"errors"

	"github.com/owl-agent/owl/core/lanroom"
	"github.com/owl-agent/owl/pkg/sdk"
)

// UserService exposes local user profile read/update backed by Owl's unified `users` table.
type UserService struct {
	k *Kernel
}

// NewUserService constructs a UserService bound to k.
func NewUserService(k *Kernel) *UserService {
	return &UserService{k: k}
}

// GetProfile returns the currently active local user identity (is_local = 1).
func (s *UserService) GetProfile(ctx context.Context) (*sdk.UserProfile, error) {
	if s.k.DB == nil {
		return nil, errors.New("user service: database not initialized")
	}
	return s.k.DB.GetLocalUser(defaultCtx(ctx))
}

// UpdateProfile updates the active local user's display_name, user_name, email, department, and avatar_url.
func (s *UserService) UpdateProfile(ctx context.Context, profile sdk.UserProfile) (*sdk.UserProfile, error) {
	if s.k.DB == nil {
		return nil, errors.New("user service: database not initialized")
	}
	ctx = defaultCtx(ctx)
	current, err := s.k.DB.GetLocalUser(ctx)
	if err != nil {
		return nil, err
	}
	profile.UserID = current.UserID
	if profile.AuthProvider == "" {
		profile.AuthProvider = current.AuthProvider
	}
	profile.ExternalSubject = current.ExternalSubject
	profile.CreatedAt = current.CreatedAt
	return s.k.DB.UpsertLocalUser(ctx, profile)
}

// LANRoomService exposes Host/Peer LAN group chat room lifecycle, messaging, and draft confirmation APIs.
type LANRoomService struct {
	k *Kernel
}

// NewLANRoomService constructs a LANRoomService bound to k.
func NewLANRoomService(k *Kernel) *LANRoomService {
	return &LANRoomService{k: k}
}

func (s *LANRoomService) List(ctx context.Context) ([]lanroom.RoomRecord, error) {
	if s.k.LANRooms == nil {
		return []lanroom.RoomRecord{}, nil
	}
	return s.k.LANRooms.ListRooms(defaultCtx(ctx))
}

func (s *LANRoomService) Get(ctx context.Context, roomID string) (*lanroom.RoomDetailView, error) {
	if s.k.LANRooms == nil {
		return nil, errors.New("lan room manager not initialized")
	}
	return s.k.LANRooms.GetRoomDetail(defaultCtx(ctx), roomID)
}

func (s *LANRoomService) GetBySession(ctx context.Context, sessionID string) (*lanroom.RoomDetailView, error) {
	if s.k.LANRooms == nil {
		return nil, errors.New("lan room manager not initialized")
	}
	room, err := s.k.LANRooms.GetRoomBySessionID(defaultCtx(ctx), sessionID)
	if err != nil {
		return nil, err
	}
	return s.k.LANRooms.GetRoomDetail(defaultCtx(ctx), room.RoomID)
}

func (s *LANRoomService) Create(ctx context.Context, in lanroom.CreateRoomInput) (*lanroom.RoomDetailView, error) {
	if s.k.LANRooms == nil {
		return nil, errors.New("lan room manager not initialized")
	}
	return s.k.LANRooms.CreateRoom(defaultCtx(ctx), in)
}

func (s *LANRoomService) Join(ctx context.Context, in lanroom.JoinRoomInput) (*lanroom.RoomDetailView, error) {
	if s.k.LANRooms == nil {
		return nil, errors.New("lan room manager not initialized")
	}
	return s.k.LANRooms.JoinRoom(defaultCtx(ctx), in)
}

func (s *LANRoomService) UpdatePolicy(ctx context.Context, roomID, policy string, maxAutoHops *int) (*lanroom.RoomDetailView, error) {
	if s.k.LANRooms == nil {
		return nil, errors.New("lan room manager not initialized")
	}
	return s.k.LANRooms.UpdatePolicy(defaultCtx(ctx), roomID, policy, maxAutoHops)
}

func (s *LANRoomService) Dissolve(ctx context.Context, roomID, reason string) (*lanroom.RoomDetailView, error) {
	if s.k.LANRooms == nil {
		return nil, errors.New("lan room manager not initialized")
	}
	return s.k.LANRooms.DissolveRoom(defaultCtx(ctx), roomID, reason)
}

func (s *LANRoomService) Leave(ctx context.Context, roomID string) (*lanroom.RoomDetailView, error) {
	if s.k.LANRooms == nil {
		return nil, errors.New("lan room manager not initialized")
	}
	return s.k.LANRooms.LeaveRoom(defaultCtx(ctx), roomID)
}

func (s *LANRoomService) PostMessage(ctx context.Context, roomID, content string, attachments []lanroom.RoomAttachment) error {
	if s.k.LANRooms == nil {
		return errors.New("lan room manager not initialized")
	}
	return s.k.LANRooms.PostHumanMessage(defaultCtx(ctx), roomID, content, attachments)
}

func (s *LANRoomService) SendDraft(ctx context.Context, roomID, draftID, editedContent string) error {
	if s.k.LANRooms == nil {
		return errors.New("lan room manager not initialized")
	}
	return s.k.LANRooms.SendDraft(defaultCtx(ctx), roomID, draftID, editedContent)
}

func (s *LANRoomService) DiscardDraft(ctx context.Context, roomID, draftID string) error {
	if s.k.LANRooms == nil {
		return errors.New("lan room manager not initialized")
	}
	return s.k.LANRooms.DiscardDraft(defaultCtx(ctx), roomID, draftID)
}

func (s *LANRoomService) DecideTask(ctx context.Context, roomID, taskID string, approve bool) error {
	if s.k.LANRooms == nil {
		return errors.New("lan room manager not initialized")
	}
	return s.k.LANRooms.DecideTask(defaultCtx(ctx), roomID, taskID, approve)
}
