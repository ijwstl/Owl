package channelfeishu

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
	"github.com/owl-agent/owl/core/channel"
	"github.com/owl-agent/owl/pkg/sdk"
)

func TestPBBP2FrameEncodeDecodeAndReassembly(t *testing.T) {
	orig := &wsFrame{
		SeqID:           42,
		LogID:           1001,
		Service:         7,
		Method:          frameMethodData,
		Headers:         []wsHeader{{Key: "type", Value: frameTypeEvent}, {Key: "message_id", Value: "m-1"}},
		PayloadEncoding: "utf-8",
		PayloadType:     "application/json",
		Payload:         []byte(`{"hello":"world"}`),
		LogIDNew:        "log-new-1",
	}
	raw := encodeWSFrame(orig)
	got, err := decodeWSFrame(raw)
	if err != nil {
		t.Fatalf("decodeWSFrame failed: %v", err)
	}
	if got.SeqID != 42 || got.LogID != 1001 || got.Service != 7 || got.Method != frameMethodData {
		t.Fatalf("unexpected decoded scalar fields: %+v", got)
	}
	if got.getHeader("type") != frameTypeEvent || got.getHeader("message_id") != "m-1" {
		t.Fatalf("unexpected headers: %+v", got.Headers)
	}
	if string(got.Payload) != `{"hello":"world"}` || got.LogIDNew != "log-new-1" {
		t.Fatalf("unexpected payload/logIDNew: %q / %q", string(got.Payload), got.LogIDNew)
	}

	// Test multi-part frame reassembly out of order.
	comb := newFrameCombiner()
	part1 := &wsFrame{
		Headers: []wsHeader{
			{Key: "message_id", Value: "msg-chunk"},
			{Key: "sum", Value: "2"},
			{Key: "seq", Value: "1"},
		},
		Payload: []byte("world"),
	}
	if merged, ok := comb.Combine(part1); ok || merged != nil {
		t.Fatalf("expected incomplete before all parts arrive, got ok=%v payload=%q", ok, string(merged))
	}
	part0 := &wsFrame{
		Headers: []wsHeader{
			{Key: "message_id", Value: "msg-chunk"},
			{Key: "sum", Value: "2"},
			{Key: "seq", Value: "0"},
		},
		Payload: []byte("hello "),
	}
	merged, ok := comb.Combine(part0)
	if !ok || string(merged) != "hello world" {
		t.Fatalf("expected ('hello world', true), got (%q, %v)", string(merged), ok)
	}
}

func TestFeishuAdapterLifecycleEventsStreamingAndApprovals(t *testing.T) {
	var (
		mu             sync.Mutex
		sentMessages   []map[string]any
		patchedMsgs    []string
		cardkitCreates int
		cardkitUpdates int
		cardkitCloses  int
		wsAckFrames    []*wsFrame
	)

	wsConnected := make(chan struct{}, 1)
	wsAcked := make(chan struct{}, 4)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":                0,
				"msg":                 "ok",
				"tenant_access_token": "tok-feishu-123",
				"expire":              7200,
			})
			return

		case r.URL.Path == "/open-apis/bot/v3/info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"bot": map[string]any{
					"app_name": "OwlFeishuBot",
					"open_id":  "ou_bot_001",
				},
			})
			return

		case r.URL.Path == "/callback/ws/endpoint":
			wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?service_id=9"
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"URL": wsURL,
					"ClientConfig": map[string]any{
						"PingInterval": 60,
					},
				},
			})
			return

		case r.URL.Path == "/ws":
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = conn.Close(websocket.StatusNormalClosure, "bye") }()

			select {
			case wsConnected <- struct{}{}:
			default:
			}

			// 1. Push an inbound im.message.receive_v1 event frame.
			msgEvent := map[string]any{
				"schema": "2.0",
				"header": map[string]any{
					"event_id":   "evt-1",
					"event_type": "im.message.receive_v1",
				},
				"event": map[string]any{
					"sender": map[string]any{
						"sender_type": "user",
						"sender_id": map[string]any{
							"open_id": "ou_user_1",
						},
					},
					"message": map[string]any{
						"message_id":   "om_in_1",
						"chat_id":      "oc_group_1",
						"chat_type":    "group",
						"message_type": "text",
						"content":      `{"text":"@_user_1 hello owl"}`,
						"mentions": []map[string]any{
							{
								"key": "@_user_1",
								"id":  map[string]any{"open_id": "ou_bot_001"},
							},
						},
					},
				},
			}
			msgPayload, _ := json.Marshal(msgEvent)
			frame1 := &wsFrame{
				SeqID:   1,
				Service: 9,
				Method:  frameMethodData,
				Headers: []wsHeader{
					{Key: "type", Value: frameTypeEvent},
					{Key: "message_id", Value: "ws-msg-1"},
				},
				Payload: msgPayload,
			}
			_ = conn.Write(r.Context(), websocket.MessageBinary, encodeWSFrame(frame1))

			// 2. Push a card.action.trigger approval callback frame.
			cardEvent := map[string]any{
				"schema": "2.0",
				"header": map[string]any{
					"event_id":   "evt-card-1",
					"event_type": "card.action.trigger",
				},
				"event": map[string]any{
					"operator": map[string]any{"open_id": "ou_user_1"},
					"context": map[string]any{
						"open_message_id": "om_card_1",
						"open_chat_id":    "oc_group_1",
					},
					"action": map[string]any{
						"value": map[string]any{
							"type":             approvalActionType,
							"approval_id":      "apr-100",
							"action":           "approve",
							"external_chat_id": "oc_group_1",
						},
					},
				},
			}
			cardPayload, _ := json.Marshal(cardEvent)
			frame2 := &wsFrame{
				SeqID:   2,
				Service: 9,
				Method:  frameMethodData,
				Headers: []wsHeader{
					{Key: "type", Value: frameTypeCard},
					{Key: "message_id", Value: "ws-card-1"},
				},
				Payload: cardPayload,
			}
			_ = conn.Write(r.Context(), websocket.MessageBinary, encodeWSFrame(frame2))

			// Read ACKs until client closes.
			for {
				_, data, readErr := conn.Read(r.Context())
				if readErr != nil {
					return
				}
				if ack, decErr := decodeWSFrame(data); decErr == nil && ack.Method == frameMethodData {
					mu.Lock()
					wsAckFrames = append(wsAckFrames, ack)
					mu.Unlock()
					select {
					case wsAcked <- struct{}{}:
					default:
					}
				}
			}

		case r.Method == http.MethodPost && r.URL.Path == "/open-apis/im/v1/messages":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			sentMessages = append(sentMessages, body)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"message_id": "om_sent_1"},
			})
			return

		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages/"):
			mu.Lock()
			patchedMsgs = append(patchedMsgs, r.URL.Path)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
			return

		case r.Method == http.MethodPost && r.URL.Path == "/open-apis/cardkit/v1/cards":
			mu.Lock()
			cardkitCreates++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"card_id": "ck_card_1"},
			})
			return

		case r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/open-apis/cardkit/v1/cards/") && strings.HasSuffix(r.URL.Path, "/content"):
			mu.Lock()
			cardkitUpdates++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
			return

		case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/settings"):
			mu.Lock()
			cardkitCloses++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	adp := NewAdapter(Config{
		AppID:            "cli_test_app",
		AppSecret:        "sec_test",
		Domain:           srv.URL,
		StreamingEnabled: true,
		HTTPClient:       srv.Client(),
	})

	// 1. TestConnection probe.
	ctx := context.Background()
	details, err := adp.TestConnection(ctx)
	if err != nil {
		t.Fatalf("TestConnection failed: %v", err)
	}
	if details["bot_name"] != "OwlFeishuBot" || details["bot_open_id"] != "ou_bot_001" {
		t.Fatalf("unexpected TestConnection details: %+v", details)
	}

	// 2. Start and receive WS events.
	eventsCh := make(chan sdk.ChannelEvent, 4)
	if err := adp.Start(ctx, func(evt sdk.ChannelEvent) {
		eventsCh <- evt
	}); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer func() { _ = adp.Stop(context.Background()) }()

	select {
	case <-wsConnected:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for feishu WS connection")
	}

	var gotMsg, gotCard sdk.ChannelEvent
	for i := 0; i < 2; i++ {
		select {
		case evt := <-eventsCh:
			if evt.Kind == channel.EventKindMessage {
				gotMsg = evt
			} else if evt.Kind == channel.EventKindApprovalAction {
				gotCard = evt
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for inbound event #%d", i+1)
		}
	}

	if gotMsg.Text != "hello owl" || !gotMsg.Mentioned || gotMsg.ChatType != "group" || gotMsg.ExternalChatID != "oc_group_1:ou_user_1" || gotMsg.Metadata["feishu_receive_id"] != "oc_group_1" {
		t.Fatalf("unexpected inbound message event: %+v", gotMsg)
	}
	var cardAct channel.ApprovalActionPayload
	if err := json.Unmarshal(gotCard.Payload, &cardAct); err != nil {
		t.Fatalf("unmarshal card approval payload failed: %v", err)
	}
	if cardAct.ApprovalID != "apr-100" || !cardAct.Approved || cardAct.AllowSession {
		t.Fatalf("unexpected inbound card approval payload: %+v", cardAct)
	}

	// Verify ACKs returned to WS server.
	for i := 0; i < 2; i++ {
		select {
		case <-wsAcked:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for WS ACK frames")
		}
	}

	// 3. Test CardKit streaming start -> delta -> end.
	if err := adp.SendStreamChunk(ctx, sdk.ChannelStreamChunk{
		RunID:              "run-1",
		ExternalChatID:     "oc_group_1",
		Phase:              "start",
		ContentDelta:       "Hello ",
		AccumulatedContent: "Hello ",
	}); err != nil {
		t.Fatalf("SendStreamChunk(start) failed: %v", err)
	}
	if err := adp.SendStreamChunk(ctx, sdk.ChannelStreamChunk{
		RunID:              "run-1",
		ExternalChatID:     "oc_group_1",
		Phase:              "delta",
		ContentDelta:       "Feishu",
		AccumulatedContent: "Hello Feishu",
	}); err != nil {
		t.Fatalf("SendStreamChunk(delta) failed: %v", err)
	}
	if err := adp.SendStreamChunk(ctx, sdk.ChannelStreamChunk{
		RunID:              "run-1",
		ExternalChatID:     "oc_group_1",
		Phase:              "end",
		AccumulatedContent: "Hello Feishu!",
	}); err != nil {
		t.Fatalf("SendStreamChunk(final) failed: %v", err)
	}

	// 4. Test Approval card send & in-place PATCH resolve + interactive command card.
	cmdPayload, _ := json.Marshal(channel.CommandReplyPayload{
		Buttons: [][]channel.CommandButton{
			{{Label: "1. Dev Chat", Command: "/switch sess-1", Style: "primary"}},
		},
	})
	if err := adp.SendMessage(ctx, sdk.OutboundMessage{
		ExternalChatID: "oc_group_1",
		EventType:      channel.OutboundEventCommandReply,
		Text:           "Recent sessions (1):",
		Payload:        cmdPayload,
	}); err != nil {
		t.Fatalf("SendMessage(command card) failed: %v", err)
	}

	req := sdk.ApprovalRequest{
		ID:             "apr-200",
		ToolName:       "shell_exec",
		RiskLevel:      sdk.RiskL3Always,
		ExternalChatID: "oc_group_1",
		Args:           json.RawMessage(`{"cmd":"rm -rf /tmp/demo"}`),
	}
	if err := adp.SendApprovalCard(ctx, req); err != nil {
		t.Fatalf("SendApprovalCard failed: %v", err)
	}
	if err := adp.ResolveApprovalCard(ctx, req, sdk.ApprovalResolution{
		ApprovalID: "apr-200",
		Status:     sdk.ApprovalApproved,
		OperatorID: "ou_user_1",
	}); err != nil {
		t.Fatalf("ResolveApprovalCard failed: %v", err)
	}

	// Verify owl_command card action callback emits inbound slash command event.
	cmdActPayload, _ := json.Marshal(map[string]any{
		"header": map[string]any{"event_id": "evt-cmd-card-1"},
		"event": map[string]any{
			"operator": map[string]any{"open_id": "ou_user_1"},
			"context": map[string]any{
				"open_message_id": "om_cmd_card_1",
				"open_chat_id":    "oc_group_1",
			},
			"action": map[string]any{
				"value": map[string]any{
					"type":             commandActionType,
					"command":          "/switch sess-1",
					"external_chat_id": "oc_group_1:ou_user_1",
				},
			},
		},
	})
	statusCode, _ := adp.handleCardActionPayload(ctx, cmdActPayload)
	if statusCode != http.StatusOK {
		t.Fatalf("expected 200 for command card action, got %d", statusCode)
	}
	select {
	case cmdEvt := <-eventsCh:
		if cmdEvt.Kind != channel.EventKindMessage || cmdEvt.Text != "/switch sess-1" || cmdEvt.ExternalChatID != "oc_group_1:ou_user_1" {
			t.Fatalf("unexpected feishu command callback event: %+v", cmdEvt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for feishu command card callback event")
	}

	mu.Lock()
	defer mu.Unlock()
	if cardkitCreates != 1 || cardkitUpdates < 1 || cardkitCloses != 1 {
		t.Fatalf("unexpected cardkit counts: create=%d update=%d close=%d", cardkitCreates, cardkitUpdates, cardkitCloses)
	}
	if len(patchedMsgs) != 1 || !strings.HasSuffix(patchedMsgs[0], "/om_sent_1") {
		t.Fatalf("expected 1 in-place approval PATCH on om_sent_1, got %v", patchedMsgs)
	}
	if len(sentMessages) < 3 {
		t.Fatalf("expected sent cardkit + command card + approval messages, got %d", len(sentMessages))
	}
}
