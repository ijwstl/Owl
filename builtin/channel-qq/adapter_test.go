package channelqq

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/owl-agent/owl/pkg/sdk"
)

func TestQQAdapterGatewayDispatchFallbackAndStreaming(t *testing.T) {
	var (
		mu              sync.Mutex
		c2cPosts        []map[string]any
		groupPosts      []map[string]any
		markdownRejects int
		sawIdentify     bool
	)

	wsReady := make(chan struct{}, 1)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "qq-tok-123",
				"expires_in":   "7200",
			})
			return

		case r.URL.Path == "/gateway":
			wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
			_ = json.NewEncoder(w).Encode(map[string]any{
				"url": wsURL,
			})
			return

		case r.URL.Path == "/ws":
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = conn.Close(websocket.StatusNormalClosure, "bye") }()

			// 1. Send OP_HELLO
			hello, _ := json.Marshal(map[string]any{
				"op": opHello,
				"d":  map[string]any{"heartbeat_interval": 60000},
			})
			_ = conn.Write(r.Context(), websocket.MessageText, hello)

			// 2. Read OP_IDENTIFY
			_, rawID, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var idPayload struct {
				Op int `json:"op"`
			}
			if json.Unmarshal(rawID, &idPayload) == nil && idPayload.Op == opIdentify {
				mu.Lock()
				sawIdentify = true
				mu.Unlock()
			}

			// 3. Send READY
			ready, _ := json.Marshal(map[string]any{
				"op": opDispatch,
				"s":  1,
				"t":  "READY",
				"d": map[string]any{
					"session_id": "qq-sess-1",
					"user":       map[string]any{"id": "bot-qq-1", "username": "OwlQQBot"},
				},
			})
			_ = conn.Write(r.Context(), websocket.MessageText, ready)
			select {
			case wsReady <- struct{}{}:
			default:
			}

			// 4. Dispatch C2C message + Group @ message.
			c2cEvt, _ := json.Marshal(map[string]any{
				"op": opDispatch,
				"s":  2,
				"t":  "C2C_MESSAGE_CREATE",
				"d": map[string]any{
					"id":      "qq_msg_c2c_1",
					"content": "hello from qq dm",
					"author":  map[string]any{"user_openid": "u_open_1"},
				},
			})
			_ = conn.Write(r.Context(), websocket.MessageText, c2cEvt)

			groupEvt, _ := json.Marshal(map[string]any{
				"op": opDispatch,
				"s":  3,
				"t":  "GROUP_AT_MESSAGE_CREATE",
				"d": map[string]any{
					"id":           "qq_msg_grp_1",
					"group_openid": "g_open_9",
					"content":      "<@!bot-qq-1> check build",
					"author":       map[string]any{"member_openid": "m_open_2"},
				},
			})
			_ = conn.Write(r.Context(), websocket.MessageText, groupEvt)

			// Keep reading until closed.
			for {
				if _, _, err := conn.Read(r.Context()); err != nil {
					return
				}
			}

		case r.Method == http.MethodPost && r.URL.Path == "/v2/users/u_open_1/messages":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			// Simulate QQ bot without markdown permission rejecting msg_type=2 once so fallback path is verified!
			if mt, ok := body["msg_type"].(float64); ok && int(mt) == 2 {
				markdownRejects++
				mu.Unlock()
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 40054005, "message": "markdown not allowed"})
				return
			}
			c2cPosts = append(c2cPosts, body)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "qq_stream_1"})
			return

		case r.Method == http.MethodPost && r.URL.Path == "/v2/groups/g_open_9/messages":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			groupPosts = append(groupPosts, body)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "qq_grp_reply_1"})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	adp := NewAdapter(Config{
		AppID:            "102030",
		ClientSecret:     "qq_sec_xyz",
		APIBase:          srv.URL,
		TokenURL:         srv.URL + "/token",
		MarkdownEnabled:  true,
		StreamingEnabled: true,
		HTTPClient:       srv.Client(),
	})

	ctx := context.Background()
	details, err := adp.TestConnection(ctx)
	if err != nil {
		t.Fatalf("TestConnection failed: %v", err)
	}
	if details["app_id"] != "102030" {
		t.Fatalf("unexpected details: %+v", details)
	}

	eventsCh := make(chan sdk.ChannelEvent, 4)
	if err := adp.Start(ctx, func(evt sdk.ChannelEvent) {
		eventsCh <- evt
	}); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer func() { _ = adp.Stop(context.Background()) }()

	select {
	case <-wsReady:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for QQ gateway READY")
	}

	var gotC2C, gotGroup sdk.ChannelEvent
	for i := 0; i < 2; i++ {
		select {
		case evt := <-eventsCh:
			if evt.ChatType == "dm" {
				gotC2C = evt
			} else if evt.ChatType == "group" {
				gotGroup = evt
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for QQ inbound event #%d", i+1)
		}
	}

	if gotC2C.ExternalChatID != "c2c:u_open_1" || gotC2C.Text != "hello from qq dm" || gotC2C.MessageID != "qq_msg_c2c_1" {
		t.Fatalf("unexpected C2C event: %+v", gotC2C)
	}
	if gotGroup.ExternalChatID != "group:g_open_9" || gotGroup.Text != "check build" || !gotGroup.Mentioned {
		t.Fatalf("unexpected Group event: %+v", gotGroup)
	}

	// Outbound C2C message: should attempt markdown (rejected by mock) and gracefully fall back to plaintext!
	if err := adp.SendMessage(ctx, sdk.OutboundMessage{
		ExternalChatID:   "c2c:u_open_1",
		ReplyToMessageID: "qq_msg_c2c_1",
		Text:             "Hello **QQ**",
	}); err != nil {
		t.Fatalf("SendMessage(c2c fallback) failed: %v", err)
	}

	// Outbound C2C streaming (start + final end with stream_msg_id).
	if err := adp.SendStreamChunk(ctx, sdk.ChannelStreamChunk{
		RunID:              "run-qq-1",
		ExternalChatID:     "c2c:u_open_1",
		ReplyToMessageID:   "qq_msg_c2c_1",
		Phase:              "start",
		ContentDelta:       "Part 1",
		AccumulatedContent: "Part 1",
	}); err != nil {
		t.Fatalf("SendStreamChunk(start) failed: %v", err)
	}
	if err := adp.SendStreamChunk(ctx, sdk.ChannelStreamChunk{
		RunID:              "run-qq-1",
		ExternalChatID:     "c2c:u_open_1",
		ReplyToMessageID:   "qq_msg_c2c_1",
		Phase:              "end",
		AccumulatedContent: "Part 1 + Part 2",
	}); err != nil {
		t.Fatalf("SendStreamChunk(final) failed: %v", err)
	}

	// Outbound Group approval prompt (uses /approve fallback guidance).
	if err := adp.SendApprovalCard(ctx, sdk.ApprovalRequest{
		ID:               "apr-qq-1",
		ToolName:         "shell_exec",
		RiskLevel:        sdk.RiskL3Always,
		ExternalChatID:   "group:g_open_9",
		ReplyToMessageID: "qq_msg_grp_1",
	}); err != nil {
		t.Fatalf("SendApprovalCard(group) failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if !sawIdentify {
		t.Fatal("expected QQ client to send OP_IDENTIFY")
	}
	if markdownRejects != 1 {
		t.Fatalf("expected 1 markdown reject triggering plaintext fallback, got %d", markdownRejects)
	}
	if len(c2cPosts) != 3 { // 1 plaintext fallback + 2 streaming frames
		t.Fatalf("expected 3 accepted C2C POSTs, got %d: %+v", len(c2cPosts), c2cPosts)
	}
	if len(groupPosts) != 1 {
		t.Fatalf("expected 1 Group approval POST, got %d", len(groupPosts))
	}
	// Verify second stream chunk propagated id="qq_stream_1" and state=10 (finished).
	streamObj, _ := c2cPosts[2]["stream"].(map[string]any)
	if streamObj["id"] != "qq_stream_1" || int(streamObj["state"].(float64)) != 10 {
		t.Fatalf("expected final stream chunk with id=qq_stream_1 state=10, got %+v", streamObj)
	}
}
