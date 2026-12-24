package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/owl-agent/owl/pkg/sdk"
)

func TestWebSearchToolSuccessAndFormatting(t *testing.T) {
	var receivedReq anySearchRequest
	var receivedAuth string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST, got %s", r.Method)
		}
		receivedAuth = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&receivedReq); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"code": 0,
			"message": "success",
			"data": {
				"results": [
					{
						"title": "Go Release History",
						"url": "https://go.dev/doc/devel/release",
						"snippet": "Go 1.26 is released.",
						"published_at": "2026-08-01"
					},
					{
						"title": "Owl Repo",
						"url": "https://github.com/ijwstl/Owl",
						"content": "Local-first Go AI Agent desktop workbench."
					}
				],
				"metadata": {"total_results": 2, "search_time_ms": 120}
			}
		}`))
	}))
	defer srv.Close()

	t.Setenv("ANYSEARCH_API_KEY", "test-free-key")

	tool := NewWebSearchToolWithEndpoint(nil, srv.URL)
	if !tool.AllowedInChat() {
		t.Fatal("expected web_search to be allowed in pure Chat mode")
	}
	risk, _, err := tool.EvaluateRisk(context.Background(), sdk.ToolExecContext{}, json.RawMessage(`{"query":"golang release"}`))
	if err != nil || risk != sdk.RiskL1Auto {
		t.Fatalf("expected RiskL1Auto, got %v err=%v", risk, err)
	}

	res, err := tool.Execute(context.Background(), sdk.ToolExecContext{}, json.RawMessage(`{"query":"golang release","max_results":3}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.IsError {
		t.Fatalf("expected success result, got error: %s", res.Content)
	}
	if receivedReq.Query != "golang release" || receivedReq.MaxResults != 3 {
		t.Fatalf("unexpected request payload: %+v", receivedReq)
	}
	if receivedAuth != "Bearer test-free-key" {
		t.Fatalf("expected Authorization Bearer header, got %q", receivedAuth)
	}
	if !strings.Contains(res.Content, "Go Release History") ||
		!strings.Contains(res.Content, "https://go.dev/doc/devel/release") ||
		!strings.Contains(res.Content, "Local-first Go AI Agent desktop workbench.") {
		t.Fatalf("unexpected formatted content:\n%s", res.Content)
	}
}

func TestWebSearchToolRateLimitAndEmptyQuery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	tool := NewWebSearchToolWithEndpoint(nil, srv.URL)

	emptyRes, err := tool.Execute(context.Background(), sdk.ToolExecContext{}, json.RawMessage(`{"query":"  "}`))
	if err != nil || !emptyRes.IsError {
		t.Fatalf("expected IsError for empty query, got %+v err=%v", emptyRes, err)
	}

	rlRes, err := tool.Execute(context.Background(), sdk.ToolExecContext{}, json.RawMessage(`{"query":"test"}`))
	if err != nil || !rlRes.IsError || !strings.Contains(rlRes.Content, "ANYSEARCH_API_KEY") {
		t.Fatalf("expected helpful rate-limit message, got %+v err=%v", rlRes, err)
	}
}
