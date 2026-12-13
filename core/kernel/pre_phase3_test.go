package kernel

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/owl-agent/owl/core/schedule"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

func TestPrePhase3PinSearchProvenanceSchedulesAndAnalytics(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	k, err := New(ctx, Options{
		DataDir:     dataDir,
		SecretStore: storage.NewMemorySecretStore(),
	})
	if err != nil {
		t.Fatalf("kernel.New: %v", err)
	}
	defer func() { _ = k.Close() }()

	mw := NewHTTPMiddleware(k)(http.NotFoundHandler())
	reqJSON := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatalf("encode body: %v", err)
			}
		}
		req := httptest.NewRequest(method, path, &buf)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)
		return rec
	}

	// 1. Create two sessions, append assistant & user events, verify pinning sort & full-text search.
	s1, err := k.Sessions.CreateSession(ctx, session.CreateSessionInput{Title: "Alpha Architecture"})
	if err != nil {
		t.Fatalf("CreateSession s1: %v", err)
	}
	time.Sleep(5 * time.Millisecond)
	s2, err := k.Sessions.CreateSession(ctx, session.CreateSessionInput{Title: "Beta Discussion"})
	if err != nil {
		t.Fatalf("CreateSession s2: %v", err)
	}

	if _, err := k.Sessions.AppendEvent(ctx, s1.ID, "run-1", session.DefaultChannelDesktop, sdk.EventUserMessage, session.UserMessagePayload{
		Content: "Please inspect our PostgreSQL sharding migration plan carefully.",
	}); err != nil {
		t.Fatalf("AppendEvent user: %v", err)
	}
	if _, err := k.Sessions.AppendEvent(ctx, s1.ID, "run-1", session.DefaultChannelDesktop, sdk.EventAssistantMessage, session.AssistantMessagePayload{
		Content:            "The PostgreSQL sharding plan uses consistent hashing across 16 shards.",
		Model:              "gpt-4.1",
		ProviderID:         "openai",
		PromptTokens:       1200,
		CachedPromptTokens: 600,
		OutputTokens:       300,
		FirstTokenMs:       180,
		TokensPerSec:       85.5,
	}); err != nil {
		t.Fatalf("AppendEvent assistant: %v", err)
	}

	// Pin s1 via HTTP PATCH /api/v1/sessions/:id/pin and verify s1 sorts ahead of newer s2.
	pinRec := reqJSON(http.MethodPatch, "/api/v1/sessions/"+s1.ID+"/pin", map[string]any{"pinned": true})
	if pinRec.Code != http.StatusOK {
		t.Fatalf("pin status = %d, body = %s", pinRec.Code, pinRec.Body.String())
	}
	listRec := reqJSON(http.MethodGet, "/api/v1/sessions", nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list sessions status = %d", listRec.Code)
	}
	var listed []sdk.Session
	if err := json.Unmarshal(listRec.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode sessions: %v", err)
	}
	if len(listed) < 2 || listed[0].ID != s1.ID || !listed[0].Pinned || listed[1].ID != s2.ID {
		t.Fatalf("expected pinned session %s ahead of %s, got %+v", s1.ID, s2.ID, listed)
	}

	// Full-text content search matches message body even when keyword is not in the title.
	searchRec := reqJSON(http.MethodGet, "/api/v1/sessions/search?q=consistent+hashing", nil)
	if searchRec.Code != http.StatusOK {
		t.Fatalf("search status = %d, body = %s", searchRec.Code, searchRec.Body.String())
	}
	var hits []session.SessionSearchHit
	if err := json.Unmarshal(searchRec.Body.Bytes(), &hits); err != nil {
		t.Fatalf("decode search hits: %v", err)
	}
	if len(hits) != 1 || hits[0].Session.ID != s1.ID || hits[0].MatchType != "content" || !strings.Contains(hits[0].Snippet, "consistent hashing") {
		t.Fatalf("unexpected content search hits: %+v", hits)
	}

	// 2. Market installation provenance + duplicate install prevention (HTTP 409) + force_update.
	itemsRec := reqJSON(http.MethodGet, "/api/v1/market/items?kind=skill", nil)
	if itemsRec.Code != http.StatusOK {
		t.Fatalf("market items status = %d", itemsRec.Code)
	}
	var marketItems []sdk.MarketItem
	if err := json.Unmarshal(itemsRec.Body.Bytes(), &marketItems); err != nil || len(marketItems) == 0 {
		t.Fatalf("expected default market skills, err=%v len=%d", err, len(marketItems))
	}
	targetSkillItem := marketItems[0]

	install1 := reqJSON(http.MethodPost, "/api/v1/market/install", map[string]any{
		"item_id": targetSkillItem.ID,
		"scope":   "global",
	})
	if install1.Code != http.StatusCreated {
		t.Fatalf("first market install status = %d, body = %s", install1.Code, install1.Body.String())
	}
	var res1 MarketInstallResult
	if err := json.Unmarshal(install1.Body.Bytes(), &res1); err != nil {
		t.Fatalf("decode install1: %v", err)
	}
	if res1.Skill == nil || res1.Skill.SourceItemID != targetSkillItem.ID || res1.Skill.Version == "" || res1.Skill.SourceID == "" {
		t.Fatalf("expected skill provenance populated, got %+v", res1.Skill)
	}

	// Reinstalling the exact same version without force_update must return 409 Conflict.
	installDup := reqJSON(http.MethodPost, "/api/v1/market/install", map[string]any{
		"item_id": targetSkillItem.ID,
		"scope":   "global",
	})
	if installDup.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on duplicate install, got %d body=%s", installDup.Code, installDup.Body.String())
	}

	// Explicit force_update must succeed and mark Updated=true.
	installUpdate := reqJSON(http.MethodPost, "/api/v1/market/install", map[string]any{
		"item_id":      targetSkillItem.ID,
		"scope":        "global",
		"force_update": true,
	})
	if installUpdate.Code != http.StatusCreated {
		t.Fatalf("expected 201 on force_update, got %d body=%s", installUpdate.Code, installUpdate.Body.String())
	}

	// 3. Scheduled Tasks REST API + Agent Tools Registration.
	for _, toolName := range []string{
		schedule.ToolNameScheduleCreate,
		schedule.ToolNameScheduleList,
		schedule.ToolNameScheduleUpdate,
		schedule.ToolNameScheduleDelete,
	} {
		if _, ok := k.Tools.Get(toolName); !ok {
			t.Fatalf("expected built-in schedule tool %q registered", toolName)
		}
	}

	createSched := reqJSON(http.MethodPost, "/api/v1/schedules", map[string]any{
		"name":        "Morning Digest",
		"kind":        "cron",
		"cron_expr":   "0 9 * * 1-5",
		"prompt":      "Summarize today's notes",
		"target_mode": "chat",
	})
	if createSched.Code != http.StatusCreated {
		t.Fatalf("create schedule status = %d, body = %s", createSched.Code, createSched.Body.String())
	}
	var createdTask schedule.Task
	if err := json.Unmarshal(createSched.Body.Bytes(), &createdTask); err != nil {
		t.Fatalf("decode schedule: %v", err)
	}
	if createdTask.ID == "" || createdTask.NextRunAt == 0 || !createdTask.Enabled {
		t.Fatalf("unexpected created schedule: %+v", createdTask)
	}

	// 4. Usage Analytics & Tray Snapshot accurately aggregate token metrics and schedule counts.
	usageRec := reqJSON(http.MethodGet, "/api/v1/analytics/usage?range=7d", nil)
	if usageRec.Code != http.StatusOK {
		t.Fatalf("analytics usage status = %d, body = %s", usageRec.Code, usageRec.Body.String())
	}
	var usage UsageSummary
	if err := json.Unmarshal(usageRec.Body.Bytes(), &usage); err != nil {
		t.Fatalf("decode usage: %v", err)
	}
	if usage.TotalTokens != 1500 || usage.TotalPromptTokens != 1200 || usage.TotalCachedTokens != 600 || usage.TotalOutputTokens != 300 {
		t.Fatalf("unexpected usage totals: %+v", usage)
	}
	if usage.EnabledSchedules != 1 || len(usage.ByModel) != 1 || usage.ByModel[0].Model != "gpt-4.1" {
		t.Fatalf("unexpected model/schedule breakdown: %+v", usage)
	}

	trayRec := reqJSON(http.MethodGet, "/api/v1/analytics/tray", nil)
	if trayRec.Code != http.StatusOK {
		t.Fatalf("analytics tray status = %d", trayRec.Code)
	}
	var snap TraySnapshot
	if err := json.Unmarshal(trayRec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode tray snapshot: %v", err)
	}
	if snap.TotalTokens != 1500 || snap.TodayTokens != 1500 || snap.TotalSessions != 2 || snap.EnabledSchedules != 1 {
		t.Fatalf("unexpected tray snapshot: %+v", snap)
	}
}
