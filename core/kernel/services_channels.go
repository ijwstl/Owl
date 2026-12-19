package kernel

import (
	"context"
	"errors"

	"github.com/owl-agent/owl/core/channel"
)

// ChannelService exposes unified messaging channel management (built-in Feishu/Telegram/QQ
// plus external `channels:register` plugins), credential persistence via SecretStore,
// connectivity testing, and chat-to-session binding inspection.
type ChannelService struct {
	k *Kernel
}

// NewChannelService creates a ChannelService bound to k.
func NewChannelService(k *Kernel) *ChannelService {
	return &ChannelService{k: k}
}

func (s *ChannelService) List(ctx context.Context) ([]channel.ChannelView, error) {
	if s.k == nil || s.k.Channels == nil {
		return []channel.ChannelView{}, nil
	}
	list, err := s.k.Channels.ListChannels(defaultCtx(ctx))
	if err != nil {
		return nil, err
	}
	if list == nil {
		return []channel.ChannelView{}, nil
	}
	return list, nil
}

func (s *ChannelService) Get(ctx context.Context, key string) (*channel.ChannelView, error) {
	if s.k == nil || s.k.Channels == nil {
		return nil, errors.New("channel manager is unavailable")
	}
	return s.k.Channels.GetChannel(defaultCtx(ctx), key)
}

func (s *ChannelService) Update(ctx context.Context, key string, input channel.UpdateChannelInput) (*channel.ChannelView, error) {
	if s.k == nil || s.k.Channels == nil {
		return nil, errors.New("channel manager is unavailable")
	}
	return s.k.Channels.UpdateChannel(defaultCtx(ctx), key, input)
}

func (s *ChannelService) Start(ctx context.Context, key string) (*channel.ChannelView, error) {
	if s.k == nil || s.k.Channels == nil {
		return nil, errors.New("channel manager is unavailable")
	}
	if err := s.k.Channels.StartChannel(defaultCtx(ctx), key); err != nil {
		return nil, err
	}
	return s.k.Channels.GetChannel(defaultCtx(ctx), key)
}

func (s *ChannelService) Stop(ctx context.Context, key string) (*channel.ChannelView, error) {
	if s.k == nil || s.k.Channels == nil {
		return nil, errors.New("channel manager is unavailable")
	}
	if err := s.k.Channels.StopChannel(defaultCtx(ctx), key); err != nil {
		return nil, err
	}
	return s.k.Channels.GetChannel(defaultCtx(ctx), key)
}

func (s *ChannelService) Test(ctx context.Context, key string, input channel.TestChannelInput) (*channel.TestChannelResult, error) {
	if s.k == nil || s.k.Channels == nil {
		return nil, errors.New("channel manager is unavailable")
	}
	return s.k.Channels.TestChannel(defaultCtx(ctx), key, input)
}

func (s *ChannelService) ListBindings(ctx context.Context, key string) ([]channel.BindingView, error) {
	if s.k == nil || s.k.Channels == nil {
		return []channel.BindingView{}, nil
	}
	list, err := s.k.Channels.ListBindings(defaultCtx(ctx), key)
	if err != nil {
		return nil, err
	}
	if list == nil {
		return []channel.BindingView{}, nil
	}
	return list, nil
}

func (s *ChannelService) DeleteBinding(ctx context.Context, key, externalChatID string) error {
	if s.k == nil || s.k.Channels == nil {
		return errors.New("channel manager is unavailable")
	}
	return s.k.Channels.DeleteBinding(defaultCtx(ctx), key, externalChatID)
}
