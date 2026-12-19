package plugin

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/owl-agent/owl/core/hook"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/tools"
	"github.com/owl-agent/owl/pkg/sdk"
)

// TestHelperChannelPluginWorker runs a genuine subprocess channel plugin using the test binary.
func TestHelperChannelPluginWorker(t *testing.T) {
	if os.Getenv("OWL_TEST_HELPER_CHANNEL_WORKER") != "1" {
		return
	}
	os.Exit(runTestChannelWorker())
}

func runTestChannelWorker() int {
	var writeMu sync.Mutex
	sendRaw := func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			return
		}
		writeMu.Lock()
		_, _ = os.Stdout.Write(append(b, '\n'))
		writeMu.Unlock()
	}

	var outSeq int
	callHost := func(method string, params any) {
		outSeq++
		sendRaw(map[string]any{
			"jsonrpc": "2.0",
			"id":      fmt.Sprintf("ch-%d", outSeq),
			"method":  method,
			"params":  params,
		})
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg struct {
			ID     any             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &msg); err != nil || msg.Method == "" {
			continue
		}
		switch msg.Method {
		case "plugin.init":
			sendRaw(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"ok": true}})
		case "channel.start":
			callHost("host.channel.state", map[string]any{
				"state":    "connected",
				"bot_id":   "ext-bot-1",
				"bot_name": "DiscordSubprocBot",
			})
			callHost("host.channel.emit", map[string]any{
				"event_id":         "ext-evt-1",
				"external_chat_id": "chan-42",
				"chat_type":        "group",
				"sender_id":        "u-99",
				"mentioned":        true,
				"kind":             "message",
				"text":             "hello from external channel plugin",
			})
			sendRaw(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result":  map[string]any{"bot_id": "ext-bot-1", "bot_name": "DiscordSubprocBot"},
			})
		case "channel.send":
			sendRaw(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"ok": true}})
		case "channel.test":
			sendRaw(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"bot_name": "DiscordSubprocBot"}})
		case "channel.stop":
			sendRaw(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"ok": true}})
		case "plugin.shutdown":
			sendRaw(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"ok": true}})
			return 0
		default:
			sendRaw(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32601, "message": "method not found"}})
		}
	}
	return 0
}

func TestChannelPluginManifestValidation(t *testing.T) {
	// 1. Declaring channel without channels:register permission must fail.
	m := &Manifest{
		ID:          "com.test.discord",
		Name:        "Discord",
		Version:     "1.0.0",
		Runtime:     RuntimeSubprocess,
		Permissions: []string{},
		Entry:       &EntrySpec{Command: "echo"},
		Channel:     &ChannelDecl{ChannelKey: "discord", Name: "Discord"},
	}
	if err := m.Validate(); err == nil {
		t.Fatal("expected validation error when channels:register permission is missing")
	}

	// 2. Frontend runtime declaring channel must fail.
	m2 := &Manifest{
		ID:          "com.test.discord",
		Name:        "Discord",
		Version:     "1.0.0",
		Runtime:     RuntimeFrontend,
		Permissions: []string{PermChannelsRegister},
		Channel:     &ChannelDecl{ChannelKey: "discord"},
	}
	if err := m2.Validate(); err == nil {
		t.Fatal("expected validation error when frontend plugin declares channel")
	}

	// 2b. Reserved key "desktop" must fail.
	m3 := &Manifest{
		ID:          "com.test.desktop",
		Name:        "Desktop Override",
		Version:     "1.0.0",
		Runtime:     RuntimeSubprocess,
		Permissions: []string{PermChannelsRegister},
		Entry:       &EntrySpec{Command: "echo"},
		Channel:     &ChannelDecl{ChannelKey: "desktop"},
	}
	if err := m3.Validate(); err == nil {
		t.Fatal("expected validation error when channel_key is reserved 'desktop'")
	}

	// 3. Valid channels:register manifest passes.
	m.Permissions = []string{PermChannelsRegister}
	if err := m.Validate(); err != nil {
		t.Fatalf("expected valid channel plugin manifest, got: %v", err)
	}
}

func TestSubprocessChannelPluginLifecycleAndBidirectionalRPC(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	dataDir := filepath.Join(tmpDir, "data")
	pluginsDir := filepath.Join(tmpDir, "plugins")
	srcDir := filepath.Join(tmpDir, "src-channel-plugin")
	_ = os.MkdirAll(srcDir, 0o755)

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	manifest := Manifest{
		ID:          "com.test.discord-channel",
		Name:        "Discord Channel",
		Version:     "1.0.0",
		Runtime:     RuntimeSubprocess,
		Permissions: []string{PermChannelsRegister},
		Entry: &EntrySpec{
			Command: exe,
			Args:    []string{"-test.run=^TestHelperChannelPluginWorker$"},
			Env:     map[string]string{"OWL_TEST_HELPER_CHANNEL_WORKER": "1"},
		},
		Channel: &ChannelDecl{
			ChannelKey:   "discord",
			Name:         "Discord",
			Capabilities: []string{"streaming", "approval_card"},
			SecretFields: []string{"bot_token"},
		},
	}
	rawM, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(filepath.Join(srcDir, "plugin.json"), rawM, 0o644); err != nil {
		t.Fatalf("write plugin.json: %v", err)
	}

	db, err := storage.Open(ctx, filepath.Join(dataDir, "owl.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	var (
		regMu       sync.Mutex
		registered  *ChannelRegistration
		disposedCnt int
	)

	mgr := NewManager(Deps{
		AppCtx:     ctx,
		DB:         db,
		PluginsDir: pluginsDir,
		DataDir:    dataDir,
		ToolReg:    tools.NewRegistry(),
		HookPipe:   hook.NewPipeline(),
		ChannelRegistrar: func(reg ChannelRegistration) (sdk.DisposeFunc, error) {
			regMu.Lock()
			cp := reg
			registered = &cp
			regMu.Unlock()
			return func() error {
				regMu.Lock()
				disposedCnt++
				regMu.Unlock()
				return nil
			}, nil
		},
	})
	t.Cleanup(func() { _ = mgr.Close() })

	rec, err := mgr.InstallFromDirectory(ctx, srcDir)
	if err != nil {
		t.Fatalf("InstallFromDirectory failed: %v", err)
	}
	if rec.RegisteredChannel != "channel:discord" {
		t.Fatalf("expected RegisteredChannel=channel:discord, got %q", rec.RegisteredChannel)
	}

	regMu.Lock()
	reg := registered
	regMu.Unlock()
	if reg == nil || reg.Adapter == nil || reg.Adapter.ID() != "channel:discord" {
		t.Fatalf("expected ChannelRegistrar called with channel:discord adapter, got %+v", reg)
	}

	// Start the bridged subprocess adapter and verify host.channel.emit + host.channel.state + channel.send + channel.test!
	inboundCh := make(chan sdk.ChannelEvent, 2)
	statusCh := make(chan sdk.ChannelStatusSnapshot, 4)
	if cb, ok := reg.Adapter.(sdk.StatusCallbackChannelAdapter); ok {
		cb.SetStatusHandler(func(snap sdk.ChannelStatusSnapshot) {
			statusCh <- snap
		})
	}
	if err := reg.Adapter.Start(ctx, func(evt sdk.ChannelEvent) {
		inboundCh <- evt
	}); err != nil {
		t.Fatalf("adapter.Start failed: %v", err)
	}

	select {
	case evt := <-inboundCh:
		if evt.ChannelID != "channel:discord" || evt.ExternalChatID != "chan-42" || evt.Text != "hello from external channel plugin" {
			t.Fatalf("unexpected inbound event from subprocess plugin: %+v", evt)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for host.channel.emit event")
	}

	if err := reg.Adapter.SendMessage(ctx, sdk.OutboundMessage{
		ChannelID:      "channel:discord",
		ExternalChatID: "chan-42",
		Text:           "reply from owl",
	}); err != nil {
		t.Fatalf("adapter.SendMessage failed: %v", err)
	}

	if testable, ok := reg.Adapter.(sdk.TestableChannelAdapter); ok {
		details, err := testable.TestConnection(ctx)
		if err != nil || details["bot_name"] != "DiscordSubprocBot" {
			t.Fatalf("unexpected TestConnection result: %+v err=%v", details, err)
		}
	} else {
		t.Fatal("subprocess adapter must implement TestableChannelAdapter")
	}

	// Disabling plugin must trigger PluginScope LIFO dispose of the registered channel!
	if _, err := mgr.Disable(ctx, rec.ID); err != nil {
		t.Fatalf("Disable failed: %v", err)
	}
	regMu.Lock()
	dc := disposedCnt
	regMu.Unlock()
	if dc != 1 {
		t.Fatalf("expected channel dispose called exactly once on Disable, got %d", dc)
	}
}
