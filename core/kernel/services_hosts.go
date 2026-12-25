package kernel

import (
	"context"
	"errors"

	"github.com/owl-agent/owl/core/hosts"
)

// HostService exposes LAN remote-control server settings, paired remote host management,
// and safe cross-platform directory browsing for remote project creation.
type HostService struct {
	k *Kernel
}

// NewHostService constructs a HostService bound to k.
func NewHostService(k *Kernel) *HostService {
	return &HostService{k: k}
}

func (s *HostService) GetLocalServerStatus(ctx context.Context) hosts.LocalServerStatus {
	if s.k == nil || s.k.Hosts == nil {
		return hosts.LocalServerStatus{}
	}
	st := s.k.Hosts.LocalServerStatus()
	if hosts.IsRemoteRequest(ctx) {
		return st.Sanitized()
	}
	return st
}

func (s *HostService) UpdateLocalServer(ctx context.Context, cfg hosts.LocalServerConfig) (hosts.LocalServerStatus, error) {
	if hosts.IsRemoteRequest(ctx) {
		return hosts.LocalServerStatus{}, hosts.ErrNestedProxyForbidden
	}
	if s.k == nil || s.k.Hosts == nil {
		return hosts.LocalServerStatus{}, errors.New("host manager not initialized")
	}
	return s.k.Hosts.UpdateLocalServer(defaultCtx(ctx), cfg)
}

func (s *HostService) RotateLocalToken(ctx context.Context) (hosts.LocalServerStatus, error) {
	if hosts.IsRemoteRequest(ctx) {
		return hosts.LocalServerStatus{}, hosts.ErrNestedProxyForbidden
	}
	if s.k == nil || s.k.Hosts == nil {
		return hosts.LocalServerStatus{}, errors.New("host manager not initialized")
	}
	return s.k.Hosts.RotateLocalToken(defaultCtx(ctx))
}

func (s *HostService) List(ctx context.Context) ([]hosts.RemoteHostView, error) {
	if hosts.IsRemoteRequest(ctx) {
		return nil, hosts.ErrNestedProxyForbidden
	}
	if s.k == nil || s.k.Hosts == nil {
		return []hosts.RemoteHostView{}, nil
	}
	return s.k.Hosts.List(defaultCtx(ctx))
}

func (s *HostService) Get(ctx context.Context, id string) (*hosts.RemoteHostView, error) {
	if hosts.IsRemoteRequest(ctx) {
		return nil, hosts.ErrNestedProxyForbidden
	}
	if s.k == nil || s.k.Hosts == nil {
		return nil, hosts.ErrHostNotFound
	}
	return s.k.Hosts.Get(defaultCtx(ctx), id)
}

func (s *HostService) Create(ctx context.Context, in hosts.CreateRemoteHostInput) (*hosts.RemoteHostView, error) {
	if hosts.IsRemoteRequest(ctx) {
		return nil, hosts.ErrNestedProxyForbidden
	}
	if s.k == nil || s.k.Hosts == nil {
		return nil, errors.New("host manager not initialized")
	}
	return s.k.Hosts.Create(defaultCtx(ctx), in)
}

func (s *HostService) Update(ctx context.Context, id string, in hosts.UpdateRemoteHostInput) (*hosts.RemoteHostView, error) {
	if hosts.IsRemoteRequest(ctx) {
		return nil, hosts.ErrNestedProxyForbidden
	}
	if s.k == nil || s.k.Hosts == nil {
		return nil, errors.New("host manager not initialized")
	}
	return s.k.Hosts.Update(defaultCtx(ctx), id, in)
}

func (s *HostService) Delete(ctx context.Context, id string) error {
	if hosts.IsRemoteRequest(ctx) {
		return hosts.ErrNestedProxyForbidden
	}
	if s.k == nil || s.k.Hosts == nil {
		return hosts.ErrHostNotFound
	}
	return s.k.Hosts.Delete(defaultCtx(ctx), id)
}

func (s *HostService) Probe(ctx context.Context, id string) (*hosts.RemoteHostView, error) {
	if hosts.IsRemoteRequest(ctx) {
		return nil, hosts.ErrNestedProxyForbidden
	}
	if s.k == nil || s.k.Hosts == nil {
		return nil, hosts.ErrHostNotFound
	}
	return s.k.Hosts.Probe(defaultCtx(ctx), id)
}

// BrowseDirectories safely lists child directories on this machine (local or via remote proxy).
func (s *HostService) BrowseDirectories(rawPath string) (*hosts.DirBrowseResult, error) {
	return hosts.BrowseDirectories(rawPath)
}
