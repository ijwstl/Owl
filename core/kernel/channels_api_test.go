package kernel

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/owl-agent/owl/core/channel"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/pkg/sdk"
)

type channelTestSecrets struct {
	mu   sync.RWMutex
	data map[string]string
}

func (s *channelTestSecrets) Get(key string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.data[key]
	if !ok {
		return "", sdk.ErrNotFound
	}
	return v, nil
}
func (s *channelTestSecrets) Set(key, val string) error {
	s.mu.Lock()
	s.data[key] = val
	s.mu.Unlock()
	return nil
}
func (s *channelTestSecrets) Delete(key string) error {
	s.mu.Lock()
	delete(s.data, key)
	s.mu.Unlock()
	return nil
}

func TestChannelsRESTEndpointsAndSecretIsolation(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	secrets := &channelTestSecrets{data: make(map[string]string)}

	k, err := New(ctx, Options{
		DataDir:     dataDir,
		SecretStore: secrets,
	})
	if err != nil {
		t.Fatalf("kernel.New failed: %v", err)
	}
	t.Cleanup(func() { _ = k.Close() })

	mw := NewHTTPMiddleware(k)(http.NotFoundHandler())

	// 1. GET /api/v1/channels returns all 3 built-in pure-Go channels (feishu, telegram, qq).
	req := httptest.NewRequest(http.MethodGet, "/api/v1/channels", nil)
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/channels status=%d body=%s", rec.Code, rec.Body.String())
	}
	var list []channel.ChannelView
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode channels list: %v", err)
	}
	keys := map[string]bool{}
	for _, ch := range list {
		keys[ch.Descriptor.Key] = true
	}
	for _, want := range []string{"feishu", "telegram", "qq"} {
		if !keys[want] {
			t.Fatalf("expected built-in channel %q in GET /api/v1/channels, got %+v", want, keys)
		}
	}

	// 2. PUT /api/v1/channels/feishu saves credentials into SecretStore (disabled so no live network call)
	//    and NEVER leaks app_secret into API response or config.json.
	updateBody := map[string]any{
		"enabled": false,
		"policy": map[string]any{
			"dm_policy":       "allowlist",
			"group_policy":    "open",
			"require_mention": true,
			"allow_from":      []string{"ou_admin_1"},
		},
		"display": map[string]any{
			"streaming_enabled": true,
			"show_tool_calls":   true,
		},
		"options": map[string]any{
			"app_id": "cli_demo_app",
			"domain": "feishu",
		},
		"secrets": map[string]string{
			"app_secret": "SECRET_FEISHU_VALUE_XYZ",
		},
	}
	rawBody, _ := json.Marshal(updateBody)
	req = httptest.NewRequest(http.MethodPut, "/api/v1/channels/feishu", bytes.NewReader(rawBody))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/channels/feishu status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "SECRET_FEISHU_VALUE_XYZ") {
		t.Fatalf("app_secret leaked in HTTP response: %s", rec.Body.String())
	}
	var updated channel.ChannelView
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated feishu view: %v", err)
	}
	if !updated.SecretsSet["app_secret"] || updated.Options["app_id"] != "cli_demo_app" || updated.Policy.DMPolicy != "allowlist" {
		t.Fatalf("unexpected updated feishu view: %+v", updated)
	}

	// Verify config.json never contains the secret.
	cfgBytes, err := os.ReadFile(filepath.Join(dataDir, "config.json"))
	if err != nil {
		t.Fatalf("read config.json: %v", err)
	}
	if strings.Contains(string(cfgBytes), "SECRET_FEISHU_VALUE_XYZ") {
		t.Fatalf("app_secret leaked into config.json")
	}

	// 3. Seed a channel binding and verify GET & DELETE /api/v1/channels/feishu/bindings.
	sess, err := k.Sessions.CreateSession(ctx, session.CreateSessionInput{
		Mode:  sdk.SessionModeChat,
		Title: "Feishu Test Chat",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if err := k.Gateway.BindChannel(ctx, "channel:feishu", "oc_room_1", sess.ID, "ou_admin_1"); err != nil {
		t.Fatalf("BindChannel: %v", err)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/channels/feishu/bindings", nil)
	rec = httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET bindings status=%d body=%s", rec.Code, rec.Body.String())
	}
	var bindings []channel.BindingView
	if err := json.Unmarshal(rec.Body.Bytes(), &bindings); err != nil {
		t.Fatalf("decode bindings: %v", err)
	}
	if len(bindings) != 1 || bindings[0].ExternalChatID != "oc_room_1" || bindings[0].SessionTitle != "Feishu Test Chat" {
		t.Fatalf("unexpected bindings response: %+v", bindings)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/channels/feishu/bindings?external_chat_id=oc_room_1", nil)
	rec = httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE binding status=%d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/channels/feishu/bindings", nil)
	rec = httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	var afterBindings []channel.BindingView
	_ = json.Unmarshal(rec.Body.Bytes(), &afterBindings)
	if len(afterBindings) != 0 {
		t.Fatalf("expected 0 bindings after DELETE, got %d", len(afterBindings))
	}
}
