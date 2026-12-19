package channeltelegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/owl-agent/owl/core/channel"
	"github.com/owl-agent/owl/pkg/sdk"
)

func TestTelegramMarkdownToHTMLAndUTF16Chunking(t *testing.T) {
	md := "Hi **Owl** <script>alert(1)</script> see `x < y` and [Docs](https://example.com) and:\n```go\nfmt.Println(1 < 2)\n```"
	out := markdownToTelegramHTML(md)
	if !strings.Contains(out, "<b>Owl</b>") {
		t.Fatalf("expected bold HTML tag, got: %s", out)
	}
	if strings.Contains(out, "<script>") || !strings.Contains(out, "&lt;script&gt;") {
		t.Fatalf("expected escaped script tag, got: %s", out)
	}
	if !strings.Contains(out, "<code>x &lt; y</code>") {
		t.Fatalf("expected inline code block, got: %s", out)
	}
	if !strings.Contains(out, `<a href="https://example.com">Docs</a>`) {
		t.Fatalf("expected anchor link, got: %s", out)
	}
	if !strings.Contains(out, `<pre><code class="language-go">fmt.Println(1 &lt; 2)</code></pre>`) {
		t.Fatalf("expected fenced code block, got: %s", out)
	}

	// Surrogate-pair emoji takes 2 UTF-16 code units.
	emojiText := strings.Repeat("🦉", 15) // 30 UTF-16 units
	chunks := chunkTelegramText(emojiText, 10)
	if len(chunks) != 3 {
		t.Fatalf("expected 3 UTF-16 chunks, got %d: %+v", len(chunks), chunks)
	}
	for i, c := range chunks {
		if utf16Len(c) > 10 {
			t.Fatalf("chunk %d exceeds 10 UTF-16 units: %d", i, utf16Len(c))
		}
	}

	// Verify buildTelegramStreamPayload renders actual thinking inside <blockquote expandable>
	// and never injects "Thinking" when reasoning is empty.
	hNoThink, _ := buildTelegramStreamPayload("Plain **reply**", "", true)
	if strings.Contains(hNoThink, "Thinking") || !strings.Contains(hNoThink, "<b>reply</b>") {
		t.Fatalf("unexpected HTML without reasoning: %s", hNoThink)
	}
	hOnlyThink, _ := buildTelegramStreamPayload("", "Step 1: inspect files", false)
	if !strings.Contains(hOnlyThink, "<blockquote expandable>") || !strings.Contains(hOnlyThink, "Step 1: inspect files") {
		t.Fatalf("expected live reasoning in expandable blockquote, got: %s", hOnlyThink)
	}
	hFinalThink, _ := buildTelegramStreamPayload("Done!", "Checked 3 files", true)
	if !strings.Contains(hFinalThink, "<blockquote expandable>") || !strings.Contains(hFinalThink, "Checked 3 files") || !strings.Contains(hFinalThink, "Done!") {
		t.Fatalf("expected preserved collapsible reasoning + final content, got: %s", hFinalThink)
	}
}

func TestTelegramAdapterPollingTopicsStreamingAndApprovals(t *testing.T) {
	var (
		mu             sync.Mutex
		pollCalls      atomic.Int32
		sentCalls      []map[string]any
		editCalls      []map[string]any
		typingCalls    int
		callbackAnswer int
		setCommandsCnt int
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		method := strings.TrimPrefix(r.URL.Path, "/botTEST_TOKEN/")

		switch method {
		case "getMe":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"result": map[string]any{
					"id":         99001,
					"is_bot":     true,
					"first_name": "OwlBot",
					"username":   "owl_ai_bot",
				},
			})
			return

		case "getUpdates":
			n := pollCalls.Add(1)
			if n == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok": true,
					"result": []map[string]any{
						{
							"update_id": 1001,
							"message": map[string]any{
								"message_id":        55,
								"message_thread_id": 77,
								"date":              time.Now().Unix(),
								"chat": map[string]any{
									"id":    -100123456,
									"type":  "supergroup",
									"title": "Dev Team",
								},
								"from": map[string]any{
									"id":         4242,
									"first_name": "Alice",
									"username":   "alice",
								},
								"text": "@owl_ai_bot summarize repo",
								"entities": []map[string]any{
									{"type": "mention", "offset": 0, "length": 11},
								},
							},
						},
						{
							"update_id": 1002,
							"callback_query": map[string]any{
								"id":   "cbq-1",
								"data": "owl_ap:s:apr-77",
								"from": map[string]any{
									"id":         4242,
									"first_name": "Alice",
								},
								"message": map[string]any{
									"message_id": 88,
									"chat":       map[string]any{"id": -100123456, "type": "supergroup"},
								},
							},
						},
						{
							"update_id": 1003,
							"callback_query": map[string]any{
								"id":   "cbq-cmd-1",
								"data": "owl_cmd:/switch sess-2",
								"from": map[string]any{
									"id":         4242,
									"first_name": "Alice",
								},
								"message": map[string]any{
									"message_id":        89,
									"message_thread_id": 77,
									"chat":              map[string]any{"id": -100123456, "type": "supergroup"},
								},
							},
						},
					},
				})
				return
			}
			// Subsequent long poll waits briefly or until cancelled.
			select {
			case <-r.Context().Done():
			case <-time.After(150 * time.Millisecond):
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": []any{}})
			}
			return

		case "setMyCommands":
			mu.Lock()
			setCommandsCnt++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
			return

		case "answerCallbackQuery":
			mu.Lock()
			callbackAnswer++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
			return

		case "sendChatAction":
			mu.Lock()
			typingCalls++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
			return

		case "sendMessage":
			mu.Lock()
			sentCalls = append(sentCalls, body)
			id := int64(500 + len(sentCalls))
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"result": map[string]any{
					"message_id": id,
				},
			})
			return

		case "editMessageText":
			mu.Lock()
			editCalls = append(editCalls, body)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"result": map[string]any{
					"message_id": body["message_id"],
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	adp := NewAdapter(Config{
		BotToken:         "TEST_TOKEN",
		BaseURL:          srv.URL,
		ShowTyping:       true,
		StreamingEnabled: true,
		HTTPClient:       srv.Client(),
	})

	ctx := context.Background()
	details, err := adp.TestConnection(ctx)
	if err != nil {
		t.Fatalf("TestConnection failed: %v", err)
	}
	if details["bot_username"] != "owl_ai_bot" {
		t.Fatalf("unexpected bot details: %+v", details)
	}

	eventsCh := make(chan sdk.ChannelEvent, 4)
	if err := adp.Start(ctx, func(evt sdk.ChannelEvent) {
		eventsCh <- evt
	}); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer func() { _ = adp.Stop(context.Background()) }()

	var gotMsg, gotCB, gotCmdCB sdk.ChannelEvent
	for i := 0; i < 3; i++ {
		select {
		case evt := <-eventsCh:
			if evt.Kind == channel.EventKindApprovalAction {
				gotCB = evt
			} else if evt.Kind == channel.EventKindMessage && strings.HasPrefix(evt.Text, "/switch") {
				gotCmdCB = evt
			} else if evt.Kind == channel.EventKindMessage {
				gotMsg = evt
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for telegram event #%d", i+1)
		}
	}

	// Verify Forum Topic composite chat ID, mention stripping, and sender metadata.
	if gotMsg.ExternalChatID != "-100123456:77" || gotMsg.ThreadID != "77" || !gotMsg.Mentioned || gotMsg.Text != "summarize repo" {
		t.Fatalf("unexpected telegram message event: %+v", gotMsg)
	}
	if gotCmdCB.ExternalChatID != "-100123456:77" || gotCmdCB.Text != "/switch sess-2" || !gotCmdCB.Mentioned {
		t.Fatalf("unexpected telegram command callback event: %+v", gotCmdCB)
	}
	var cbAct channel.ApprovalActionPayload
	if err := json.Unmarshal(gotCB.Payload, &cbAct); err != nil {
		t.Fatalf("unmarshal telegram callback payload failed: %v", err)
	}
	if cbAct.ApprovalID != "apr-77" || !cbAct.Approved || !cbAct.AllowSession {
		t.Fatalf("unexpected telegram callback payload: %+v", cbAct)
	}

	// Typing indicator with topic thread.
	if err := adp.SendTyping(ctx, sdk.ChannelTarget{ExternalChatID: "-100123456:77"}); err != nil {
		t.Fatalf("SendTyping failed: %v", err)
	}

	// Streaming message start + final edit.
	if err := adp.SendStreamChunk(ctx, sdk.ChannelStreamChunk{
		RunID:              "run-tg-1",
		ExternalChatID:     "-100123456:77",
		Phase:              "start",
		ContentDelta:       "Thinking...",
		AccumulatedContent: "Thinking...",
	}); err != nil {
		t.Fatalf("SendStreamChunk(start) failed: %v", err)
	}
	if err := adp.SendStreamChunk(ctx, sdk.ChannelStreamChunk{
		RunID:              "run-tg-1",
		ExternalChatID:     "-100123456:77",
		Phase:              "end",
		AccumulatedContent: "Final **answer**!",
	}); err != nil {
		t.Fatalf("SendStreamChunk(final) failed: %v", err)
	}

	// InlineKeyboard approval card + in-place edit resolution.
	req := sdk.ApprovalRequest{
		ID:             "apr-99",
		ToolName:       "fs_write",
		RiskLevel:      sdk.RiskL2Session,
		ExternalChatID: "-100123456:77",
	}
	if err := adp.SendApprovalCard(ctx, req); err != nil {
		t.Fatalf("SendApprovalCard failed: %v", err)
	}
	if err := adp.ResolveApprovalCard(ctx, req, sdk.ApprovalResolution{
		ApprovalID:   "apr-99",
		Status:       sdk.ApprovalRejected,
		RejectReason: "not now",
	}); err != nil {
		t.Fatalf("ResolveApprovalCard failed: %v", err)
	}

	// Interactive command reply with InlineKeyboard buttons.
	cmdPayload, _ := json.Marshal(channel.CommandReplyPayload{
		Buttons: [][]channel.CommandButton{
			{{Label: "1. Owl Session", Command: "/switch sess-1"}},
		},
	})
	if err := adp.SendMessage(ctx, sdk.OutboundMessage{
		ExternalChatID: "-100123456:77",
		EventType:      channel.OutboundEventCommandReply,
		Text:           "Recent sessions (1):",
		Payload:        cmdPayload,
	}); err != nil {
		t.Fatalf("SendMessage(command buttons) failed: %v", err)
	}

	// Wait briefly for async setMyCommands registration.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := setCommandsCnt
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	mu.Lock()
	defer mu.Unlock()
	if setCommandsCnt != 1 {
		t.Fatalf("expected 1 setMyCommands call on Start, got %d", setCommandsCnt)
	}
	if typingCalls != 1 {
		t.Fatalf("expected 1 sendChatAction call, got %d", typingCalls)
	}
	if callbackAnswer != 2 {
		t.Fatalf("expected 2 answerCallbackQuery calls (approval + command), got %d", callbackAnswer)
	}
	if len(sentCalls) < 3 {
		t.Fatalf("expected at least 3 sendMessage calls (stream + approval + command buttons), got %d", len(sentCalls))
	}
	lastSent := sentCalls[len(sentCalls)-1]
	if lastSent["reply_markup"] == nil {
		t.Fatalf("expected inline_keyboard reply_markup on command reply, got %+v", lastSent)
	}
	if len(editCalls) < 2 {
		t.Fatalf("expected at least 2 editMessageText calls (stream final + approval resolve), got %d", len(editCalls))
	}
}
