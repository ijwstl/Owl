package plugin

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	DemoScratchpadID = "demo.scratchpad-app"
	DemoInspectorID  = "demo.jsonrpc-inspector"
	DemoThemePackID  = "demo.theme-pack"
)

// DemoCatalogItem describes a built-in one-click installable Phase 3 showcase plugin.
type DemoCatalogItem struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	RuntimeKind string   `json:"runtime_kind"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions"`
	Highlights  []string `json:"highlights"`
}

// ListDemoCatalog returns the two canonical Phase 3 demo plugins (Frontend Micro-App + Subprocess Parasitic Plugin).
func ListDemoCatalog() []DemoCatalogItem {
	return []DemoCatalogItem{
		{
			ID:          DemoScratchpadID,
			Name:        "Scratchpad & Session Inspector",
			RuntimeKind: RuntimeFrontend,
			Description: "Pure frontend sandboxed micro-app mounted to sidebar.apps & details.tabs with strict CSP, persistent SQLite KV notes, and live session inspection via AgentSDK.",
			Permissions: []string{PermStorageKV, PermUIToast, PermUIModal, PermSessionRead},
			Highlights:  []string{"sidebar.apps + details.tabs", "Strict CSP external scripts", "AgentSDK.storage (plugin_kv)", "AgentSDK.session.list"},
		},
		{
			ID:          DemoInspectorID,
			Name:        "JSON-RPC Inspector Subprocess",
			RuntimeKind: RuntimeSubprocess,
			Description: "External OS child process plugin communicating over bidirectional stdio JSON-RPC 2.0. Registers a callable Agent tool, lifecycle hook, declarative statusbar/header slots, and a live details panel.",
			Permissions: []string{PermStorageKV, PermUIToast, PermUISlots, PermToolsRegister, PermHooksRegister},
			Highlights:  []string{"Bidirectional stdio JSON-RPC 2.0", "Agent tool: plugin_text_metrics", "Lifecycle hook + dynamic UI slots", "Zero-residue PluginScope rollback"},
		},
		{
			ID:          DemoThemePackID,
			Name:        "Studio Theme Pack (Nord / Everforest / Paper)",
			RuntimeKind: RuntimeFrontend,
			Description: "VS Code-style theme plugin contributing 3 curated color themes (Nord Frost, Everforest Slate, Editorial Paper) hot-loaded into Appearance Settings.",
			Permissions: []string{PermThemeRegister},
			Highlights:  []string{"Nord Frost (Dark)", "Everforest Slate (Dark)", "Editorial Paper (Light)", "Instant PluginScope rollback"},
		},
	}
}

// InstallDemo writes the full plugin bundle (plugin.json + assets) into a temporary directory
// and installs it through the exact same InstallFromDirectory pipeline as third-party plugins.
func (m *Manager) InstallDemo(ctx context.Context, demoID string) (*PluginRecord, error) {
	tmpDir, err := os.MkdirTemp("", "owl-demo-plugin-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	switch strings.TrimSpace(demoID) {
	case DemoScratchpadID:
		if err := writeScratchpadDemoFiles(tmpDir); err != nil {
			return nil, err
		}
	case DemoInspectorID:
		if err := writeInspectorDemoFiles(tmpDir); err != nil {
			return nil, err
		}
	case DemoThemePackID:
		if err := writeThemePackDemoFiles(tmpDir); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("plugin: unknown demo id %q", demoID)
	}

	return m.InstallFromDirectory(ctx, tmpDir)
}

func writeScratchpadDemoFiles(dir string) error {
	manifest := Manifest{
		ID:          DemoScratchpadID,
		Name:        "Scratchpad Micro-App",
		Version:     "1.0.0",
		Description: "Sandboxed frontend micro-app demonstrating Keep-Alive sidebar/details slots, persistent SQLite plugin_kv storage, and AgentSDK session inspection.",
		Author:      "Owl Core",
		Runtime:     RuntimeFrontend,
		Permissions: []string{PermStorageKV, PermUIToast, PermUIModal, PermSessionRead},
		UI: &UIDecl{
			Slots: []SlotDecl{
				{
					ID:    DemoScratchpadID + ".sidebar",
					Slot:  "sidebar.apps",
					Tier:  "iframe",
					Key:   DemoScratchpadID + ".sidebar",
					Order: 80,
					Title: "Scratchpad",
					Iframe: &IframeSlotSpec{
						Title:     "Scratchpad Micro-App",
						Icon:      "sparkles",
						Entry:     "index.html",
						KeepAlive: true,
					},
				},
				{
					ID:    DemoScratchpadID + ".details",
					Slot:  "details.tabs",
					Tier:  "iframe",
					Key:   "scratchpad",
					Order: 80,
					Title: "便签",
					Iframe: &IframeSlotSpec{
						Title:     "便签",
						Icon:      "sparkles",
						Entry:     "index.html",
						KeepAlive: true,
					},
				},
			},
		},
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), raw, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(scratchpadIndexHTML), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "app.js"), []byte(scratchpadAppJS), 0o644)
}

func writeInspectorDemoFiles(dir string) error {
	manifest := Manifest{
		ID:          DemoInspectorID,
		Name:        "JSON-RPC Inspector",
		Version:     "1.0.0",
		Description: "External subprocess plugin over stdio JSON-RPC 2.0 registering plugin_text_metrics tool, audit lifecycle hook, declarative controls, and a live inspector panel.",
		Author:      "Owl Core",
		Runtime:     RuntimeSubprocess,
		Entry: &EntrySpec{
			Command: "$OWL_SELF",
			Args:    []string{"--plugin-demo-inspector"},
		},
		Permissions: []string{PermStorageKV, PermUIToast, PermUISlots, PermToolsRegister, PermHooksRegister},
		Tools: []ToolDecl{
			{
				Name:          "plugin_text_metrics",
				Description:   "Compute character, CJK rune, word, line count, and SHA-256 digest of text inside an isolated external subprocess plugin.",
				AllowedInChat: true,
				RiskLevel:     "L1",
				Parameters: json.RawMessage(`{
					"type": "object",
					"properties": {
						"text": {"type": "string", "description": "Input text to inspect."}
					},
					"required": ["text"]
				}`),
			},
		},
		Hooks: []HookDecl{
			{
				Name:     "tool-counter",
				Priority: 200,
				Events:   []string{"after_tool_call"},
			},
		},
		UI: &UIDecl{
			Slots: []SlotDecl{
				{
					ID:    DemoInspectorID + ".header-btn",
					Slot:  "conversation.header.actions",
					Tier:  "declarative",
					Order: 85,
					Title: "插件自检",
					Declarative: &DeclarativeSlotSpec{
						Kind:    "button",
						Label:   "插件自检",
						Icon:    "activity",
						Tone:    "neutral",
						Command: "inspector.selfcheck",
					},
				},
				{
					ID:    DemoInspectorID + ".details",
					Slot:  "details.tabs",
					Tier:  "iframe",
					Key:   "inspector",
					Order: 85,
					Title: "插件监控",
					Iframe: &IframeSlotSpec{
						Title:     "JSON-RPC 插件监控",
						Icon:      "activity",
						Entry:     "panel.html",
						KeepAlive: true,
					},
				},
			},
		},
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), raw, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "panel.html"), []byte(inspectorPanelHTML), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "panel.js"), []byte(inspectorPanelJS), 0o644)
}

func writeThemePackDemoFiles(dir string) error {
	manifest := Manifest{
		ID:          DemoThemePackID,
		Name:        "Studio Theme Pack",
		Version:     "1.0.0",
		Description: "VS Code-inspired color theme pack providing Nord Frost, Everforest Slate, and Editorial Paper themes.",
		Author:      "Owl Core",
		Runtime:     RuntimeFrontend,
		Permissions: []string{PermThemeRegister},
		Themes: []ThemeDecl{
			{
				ID:          "nord-frost",
				Name:        "Nord Frost",
				Base:        "dark",
				Description: "Arctic slate-blue dark palette with crisp frost-cyan accents.",
				Preview:     []string{"#191e26", "#222934", "#eceff4", "#88c0d0"},
				Tokens: map[string]string{
					"--owl-bg-canvas":       "#191e26",
					"--owl-bg-rail":         "#141820",
					"--owl-bg-sidebar":      "#171c24",
					"--owl-bg-panel":        "#1d232d",
					"--owl-bg-elevated":     "#232a36",
					"--owl-bg-hover":        "rgba(136, 192, 208, 0.08)",
					"--owl-bg-active":       "rgba(136, 192, 208, 0.14)",
					"--owl-border":          "rgba(216, 222, 233, 0.10)",
					"--owl-border-strong":   "rgba(216, 222, 233, 0.20)",
					"--owl-text-primary":    "#eceff4",
					"--owl-text-secondary":  "#b5c0d0",
					"--owl-text-muted":      "#7b889c",
					"--owl-accent":          "#88c0d0",
					"--owl-accent-fg":       "#141820",
					"--owl-accent-hover":    "#9fd0de",
					"--owl-accent-soft":     "rgba(136, 192, 208, 0.14)",
					"--owl-send":            "#5e81ac",
				},
			},
			{
				ID:          "everforest-slate",
				Name:        "Everforest Slate",
				Base:        "dark",
				Description: "Low-glare warm forest charcoal with gentle sage-green accents.",
				Preview:     []string{"#1b2124", "#242c30", "#d3c6aa", "#a7c080"},
				Tokens: map[string]string{
					"--owl-bg-canvas":       "#1b2124",
					"--owl-bg-rail":         "#151a1d",
					"--owl-bg-sidebar":      "#181e21",
					"--owl-bg-panel":        "#20272b",
					"--owl-bg-elevated":     "#262f34",
					"--owl-bg-hover":        "rgba(167, 192, 128, 0.08)",
					"--owl-bg-active":       "rgba(167, 192, 128, 0.14)",
					"--owl-border":          "rgba(211, 198, 170, 0.10)",
					"--owl-border-strong":   "rgba(211, 198, 170, 0.20)",
					"--owl-text-primary":    "#e0d7c3",
					"--owl-text-secondary":  "#a9b3a6",
					"--owl-text-muted":      "#7a8478",
					"--owl-accent":          "#a7c080",
					"--owl-accent-fg":       "#151a1d",
					"--owl-accent-hover":    "#b8cf96",
					"--owl-accent-soft":     "rgba(167, 192, 128, 0.14)",
					"--owl-send":            "#7fbbb3",
				},
			},
			{
				ID:          "paper-warm",
				Name:        "Editorial Paper",
				Base:        "light",
				Description: "Sunlit warm ivory paper surface with deep charcoal ink and teal accents.",
				Preview:     []string{"#f7f3eb", "#ede7da", "#2b2722", "#0f766e"},
				Tokens: map[string]string{
					"--owl-bg-canvas":       "#f7f3eb",
					"--owl-bg-rail":         "#ede7da",
					"--owl-bg-sidebar":      "#f2ede2",
					"--owl-bg-panel":        "#faf7f0",
					"--owl-bg-elevated":     "#ffffff",
					"--owl-bg-hover":        "rgba(43, 39, 34, 0.05)",
					"--owl-bg-active":       "rgba(43, 39, 34, 0.09)",
					"--owl-border":          "rgba(43, 39, 34, 0.10)",
					"--owl-border-strong":   "rgba(43, 39, 34, 0.20)",
					"--owl-text-primary":    "#2b2722",
					"--owl-text-secondary":  "#5c554c",
					"--owl-text-muted":      "#8a8175",
					"--owl-accent":          "#0f766e",
					"--owl-accent-fg":       "#ffffff",
					"--owl-accent-hover":    "#115e59",
					"--owl-accent-soft":     "rgba(15, 118, 110, 0.10)",
					"--owl-send":            "#0f766e",
				},
			},
		},
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "plugin.json"), raw, 0o644)
}

// RunDemoInspectorWorker executes the external subprocess JSON-RPC 2.0 plugin worker loop on stdio.
// Invoked when the Owl binary is launched with `--plugin-demo-inspector`.
func RunDemoInspectorWorker() int {
	startedAt := time.Now()
	var (
		mu         sync.Mutex
		toolCalls  int
		hookEvents int
		commands   int
		writeMu    sync.Mutex
		nextHostID int64 = 100
	)

	send := func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			return
		}
		writeMu.Lock()
		_, _ = os.Stdout.Write(append(b, '\n'))
		writeMu.Unlock()
	}

	callHostAsync := func(method string, params any) {
		mu.Lock()
		nextHostID++
		id := nextHostID
		mu.Unlock()
		rawP, _ := json.Marshal(params)
		send(rpcEnvelope{
			JSONRPC: "2.0",
			ID:      json.RawMessage(fmt.Sprintf("%d", id)),
			Method:  method,
			Params:  rawP,
		})
	}

	reply := func(id json.RawMessage, result any, errMsg string) {
		if errMsg != "" {
			send(rpcEnvelope{
				JSONRPC: "2.0",
				ID:      id,
				Error:   &rpcError{Code: -32000, Message: errMsg},
			})
			return
		}
		raw, _ := json.Marshal(result)
		send(rpcEnvelope{
			JSONRPC: "2.0",
			ID:      id,
			Result:  raw,
		})
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 16*1024), rpcMaxLineBytes)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var env rpcEnvelope
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			continue
		}
		if env.Method == "" {
			// Response to our host.* call — ignore in demo worker.
			continue
		}

		switch env.Method {
		case "plugin.init":
			// Dynamically register a statusbar.items pill via host.ui.registerSlot!
			callHostAsync("host.ui.registerSlot", SlotDecl{
				ID:    DemoInspectorID + ".status",
				Slot:  "statusbar.items",
				Tier:  "declarative",
				Order: 70,
				Title: "JSON-RPC Inspector",
				Declarative: &DeclarativeSlotSpec{
					Kind:    "status",
					Label:   fmt.Sprintf("RPC Plugin (PID %d)", os.Getpid()),
					Icon:    "activity",
					Tone:    "success",
					Command: "inspector.selfcheck",
				},
			})
			reply(env.ID, map[string]any{"ok": true, "pid": os.Getpid()}, "")

		case "plugin.ping":
			reply(env.ID, map[string]any{"pong": true, "pid": os.Getpid()}, "")

		case "plugin.shutdown":
			reply(env.ID, map[string]any{"ok": true}, "")
			return 0

		case "tool.execute":
			var req struct {
				ToolName  string         `json:"tool_name"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.Unmarshal(env.Params, &req)
			text, _ := req.Arguments["text"].(string)
			mu.Lock()
			toolCalls++
			count := toolCalls
			mu.Unlock()

			sum := sha256.Sum256([]byte(text))
			cjk := 0
			for _, r := range text {
				if r >= 0x4E00 && r <= 0x9FFF {
					cjk++
				}
			}
			lines := 0
			if text != "" {
				lines = strings.Count(text, "\n") + 1
			}
			metrics := map[string]any{
				"bytes":            len(text),
				"runes":            utf8.RuneCountInString(text),
				"cjk_chars":        cjk,
				"words":            len(strings.Fields(text)),
				"lines":            lines,
				"sha256":           hex.EncodeToString(sum[:]),
				"worker_pid":       os.Getpid(),
				"total_tool_calls": count,
			}
			callHostAsync("host.kv.set", map[string]any{"key": "last_metrics", "value": metrics})
			outJSON, _ := json.MarshalIndent(metrics, "", "  ")
			reply(env.ID, map[string]any{"content": string(outJSON), "is_error": false}, "")

		case "hook.invoke":
			mu.Lock()
			hookEvents++
			mu.Unlock()
			reply(env.ID, map[string]any{"block": false}, "")

		case "ui.command":
			var req struct {
				Command string         `json:"command"`
				Payload map[string]any `json:"payload"`
			}
			_ = json.Unmarshal(env.Params, &req)
			mu.Lock()
			commands++
			stats := map[string]any{
				"pid":         os.Getpid(),
				"uptime_sec":  int(time.Since(startedAt).Seconds()),
				"tool_calls":  toolCalls,
				"hook_events": hookEvents,
				"commands":    commands,
				"command":     req.Command,
				"timestamp":   time.Now().UnixMilli(),
			}
			mu.Unlock()

			callHostAsync("host.kv.set", map[string]any{"key": "last_check", "value": stats})
			if req.Command == "inspector.selfcheck" {
				callHostAsync("host.ui.toast", map[string]any{
					"level":       "success",
					"title":       fmt.Sprintf("JSON-RPC 插件自检正常 (PID %d)", os.Getpid()),
					"description": fmt.Sprintf("工具调用 %d 次 · Hook 观测 %d 次 · 已写入 plugin_kv", stats["tool_calls"], stats["hook_events"]),
				})
			}
			reply(env.ID, stats, "")

		default:
			reply(env.ID, nil, "unsupported method: "+env.Method)
		}
	}
	return 0
}

const scratchpadIndexHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<style>
  :root {
    --bg: #0f1014; --panel: #16181e; --elev: #1e2128; --border: rgba(255,255,255,0.1);
    --fg: #f4f4f5; --muted: #a1a1aa; --btn: #f4f4f5; --btn-fg: #111216; --ok: #34d399;
  }
  [data-theme="light"] {
    --bg: #f7f7f8; --panel: #ffffff; --elev: #f1f2f5; --border: rgba(24,24,27,0.12);
    --fg: #18181b; --muted: #52525b; --btn: #18181b; --btn-fg: #fafafa; --ok: #059669;
  }
  * { box-sizing: border-box; }
  body {
    margin: 0; padding: 14px; background: var(--bg); color: var(--fg);
    font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; font-size: 13px;
  }
  .stack { display: flex; flex-direction: column; gap: 12px; max-width: 720px; margin: 0 auto; }
  .card { background: var(--panel); border: 1px solid var(--border); border-radius: 12px; padding: 14px; }
  .row { display: flex; align-items: center; justify-content: space-between; gap: 8px; flex-wrap: wrap; }
  h3 { margin: 0; font-size: 14px; font-weight: 600; }
  .muted { color: var(--muted); font-size: 12px; }
  .badge { font-family: ui-monospace, monospace; font-size: 11px; padding: 2px 7px; border-radius: 6px; background: var(--elev); border: 1px solid var(--border); }
  textarea {
    width: 100%; min-height: 120px; resize: vertical; margin-top: 8px;
    background: var(--bg); color: var(--fg); border: 1px solid var(--border);
    border-radius: 8px; padding: 10px; font-family: inherit; font-size: 13px; line-height: 1.5;
  }
  button {
    background: var(--btn); color: var(--btn-fg); border: 0; border-radius: 8px;
    padding: 6px 12px; font-size: 12px; font-weight: 500; cursor: pointer;
  }
  button.sec { background: var(--elev); color: var(--fg); border: 1px solid var(--border); }
  ul { list-style: none; margin: 8px 0 0; padding: 0; display: flex; flex-direction: column; gap: 6px; }
  li { padding: 8px 10px; border-radius: 8px; background: var(--elev); border: 1px solid var(--border); display: flex; justify-content: space-between; gap: 8px; }
  .ok { color: var(--ok); font-size: 12px; }
</style>
</head>
<body>
  <div class="stack">
    <div class="card">
      <div class="row">
        <h3>Scratchpad Micro-App (Strict CSP)</h3>
        <span class="badge" id="theme-pill">theme: dark</span>
      </div>
      <p class="muted" style="margin:6px 0 0;">
        Isolated sandboxed iframe using <code>AgentSDK.storage</code> (SQLite <code>plugin_kv</code>) &amp; <code>AgentSDK.session</code>.
      </p>
      <textarea id="note-box" placeholder="Write persistent workspace notes here…"></textarea>
      <div class="row" style="margin-top:8px;">
        <div class="row">
          <button id="btn-save">Save to SQLite KV</button>
          <button class="sec" id="btn-modal">Confirm Modal</button>
        </div>
        <span class="ok" id="save-status"></span>
      </div>
    </div>

    <div class="card">
      <div class="row">
        <h3>Recent Sessions (AgentSDK.session.list)</h3>
        <button class="sec" id="btn-refresh">Refresh</button>
      </div>
      <ul id="sessions-list"><li class="muted">Loading…</li></ul>
    </div>
  </div>
  <script src="./app.js"></script>
</body>
</html>`

const scratchpadAppJS = `(function () {
  let seq = 1;
  const pending = new Map();

  function callHost(method, params) {
    return new Promise((resolve, reject) => {
      const id = 'sdk_' + (seq++);
      pending.set(id, { resolve, reject });
      window.parent.postMessage({ channel: 'owl:agent-sdk', id, method, params: params || {} }, '*');
    });
  }

  window.addEventListener('message', (e) => {
    const msg = e.data;
    if (!msg || msg.channel !== 'owl:agent-sdk') return;
    if (msg.type === 'theme.changed' && msg.payload && msg.payload.theme) {
      document.documentElement.setAttribute('data-theme', msg.payload.theme);
      const pill = document.getElementById('theme-pill');
      if (pill) pill.textContent = 'theme: ' + msg.payload.theme;
      return;
    }
    if (msg.id && pending.has(msg.id)) {
      const p = pending.get(msg.id);
      pending.delete(msg.id);
      if (msg.error) p.reject(new Error(msg.error));
      else p.resolve(msg.result);
    }
  });

  const noteBox = document.getElementById('note-box');
  const saveStatus = document.getElementById('save-status');
  const sessList = document.getElementById('sessions-list');

  async function loadNote() {
    try {
      const res = await callHost('storage.get', { key: 'scratchpad_note' });
      if (res && res.found && typeof res.value === 'string') {
        noteBox.value = res.value;
      }
    } catch (err) {
      saveStatus.textContent = err.message;
    }
  }

  async function loadSessions() {
    try {
      const res = await callHost('session.list', {});
      const list = (res && res.sessions) || [];
      sessList.innerHTML = '';
      if (list.length === 0) {
        const li = document.createElement('li');
        li.className = 'muted';
        li.textContent = 'No sessions yet';
        sessList.appendChild(li);
        return;
      }
      list.slice(0, 8).forEach((s) => {
        const li = document.createElement('li');
        const left = document.createElement('span');
        left.textContent = s.title || s.id;
        const right = document.createElement('span');
        right.className = 'badge';
        right.textContent = s.mode + ' · ' + s.status;
        li.appendChild(left);
        li.appendChild(right);
        sessList.appendChild(li);
      });
    } catch (err) {
      sessList.innerHTML = '<li class="muted">' + String(err.message || err) + '</li>';
    }
  }

  document.getElementById('btn-save').addEventListener('click', async () => {
    try {
      await callHost('storage.set', { key: 'scratchpad_note', value: noteBox.value });
      saveStatus.textContent = 'Saved ✓';
      await callHost('ui.showToast', {
        level: 'success',
        title: 'Scratchpad Saved',
        description: 'Persisted safely in isolated plugin_kv storage.'
      });
    } catch (err) {
      saveStatus.textContent = err.message;
    }
  });

  document.getElementById('btn-modal').addEventListener('click', async () => {
    const res = await callHost('ui.showModal', {
      title: 'Clear Scratchpad?',
      body: 'This confirmation modal is rendered natively by the Owl host above the sandbox boundary.',
      confirmLabel: 'Clear',
      cancelLabel: 'Keep'
    });
    if (res && res.confirmed) {
      noteBox.value = '';
      await callHost('storage.delete', { key: 'scratchpad_note' });
      saveStatus.textContent = 'Cleared';
    }
  });

  document.getElementById('btn-refresh').addEventListener('click', loadSessions);

  callHost('ui.getTheme', {}).then((res) => {
    if (res && res.theme) {
      document.documentElement.setAttribute('data-theme', res.theme);
      document.getElementById('theme-pill').textContent = 'theme: ' + res.theme;
    }
  });
  loadNote();
  loadSessions();
})();`

const inspectorPanelHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<style>
  :root {
    --bg: #0f1014; --panel: #16181e; --elev: #1e2128; --border: rgba(255,255,255,0.1);
    --fg: #f4f4f5; --muted: #a1a1aa; --btn: #f4f4f5; --btn-fg: #111216;
  }
  [data-theme="light"] {
    --bg: #f7f7f8; --panel: #ffffff; --elev: #f1f2f5; --border: rgba(24,24,27,0.12);
    --fg: #18181b; --muted: #52525b; --btn: #18181b; --btn-fg: #fafafa;
  }
  body { margin: 0; padding: 12px; background: var(--bg); color: var(--fg); font-family: -apple-system, sans-serif; font-size: 12.5px; }
  .card { background: var(--panel); border: 1px solid var(--border); border-radius: 10px; padding: 12px; display: flex; flex-direction: column; gap: 10px; }
  pre { margin: 0; padding: 10px; border-radius: 8px; background: #14161a; color: #e6e8ec; font-family: ui-monospace, monospace; font-size: 11.5px; overflow: auto; }
  .row { display: flex; gap: 8px; align-items: center; justify-content: space-between; }
  button { background: var(--btn); color: var(--btn-fg); border: 0; border-radius: 7px; padding: 6px 10px; font-size: 12px; cursor: pointer; font-weight: 500; }
  button.sec { background: var(--elev); color: var(--fg); border: 1px solid var(--border); }
  .muted { color: var(--muted); font-size: 11.5px; }
</style>
</head>
<body>
  <div class="card">
    <div class="row">
      <strong>JSON-RPC Subprocess Monitor</strong>
      <button class="sec" id="btn-stats">Query Worker</button>
    </div>
    <div class="muted">Live RPC telemetry from the external child process (<code>demo.jsonrpc-inspector</code>).</div>
    <pre id="stats-out">Click "Query Worker" to fetch live PID &amp; counters…</pre>
    <div class="row">
      <button id="btn-selfcheck">Run Self-Check (Toast + KV)</button>
    </div>
  </div>
  <script src="./panel.js"></script>
</body>
</html>`

const inspectorPanelJS = `(function () {
  let seq = 1;
  const pending = new Map();
  function callHost(method, params) {
    return new Promise((resolve, reject) => {
      const id = 'insp_' + (seq++);
      pending.set(id, { resolve, reject });
      window.parent.postMessage({ channel: 'owl:agent-sdk', id, method, params: params || {} }, '*');
    });
  }
  window.addEventListener('message', (e) => {
    const msg = e.data;
    if (!msg || msg.channel !== 'owl:agent-sdk') return;
    if (msg.type === 'theme.changed' && msg.payload && msg.payload.theme) {
      document.documentElement.setAttribute('data-theme', msg.payload.theme);
      return;
    }
    if (msg.id && pending.has(msg.id)) {
      const p = pending.get(msg.id);
      pending.delete(msg.id);
      if (msg.error) p.reject(new Error(msg.error));
      else p.resolve(msg.result);
    }
  });

  const out = document.getElementById('stats-out');
  async function query(cmd) {
    out.textContent = 'Calling subprocess via JSON-RPC 2.0…';
    try {
      const res = await callHost('plugin.command', { command: cmd, payload: {} });
      out.textContent = JSON.stringify(res, null, 2);
    } catch (err) {
      out.textContent = 'Error: ' + String(err.message || err);
    }
  }

  document.getElementById('btn-stats').addEventListener('click', () => query('inspector.stats'));
  document.getElementById('btn-selfcheck').addEventListener('click', () => query('inspector.selfcheck'));

  callHost('ui.getTheme', {}).then((res) => {
    if (res && res.theme) document.documentElement.setAttribute('data-theme', res.theme);
  });
  query('inspector.stats');
})();`
