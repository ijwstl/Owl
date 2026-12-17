package kernel

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/owl-agent/owl/core/jobs"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/pkg/sdk"
)

func TestJobPromotePrompt_SSEAndHTTPDecisionEndToEnd(t *testing.T) {
	ctx := context.Background()
	k, err := New(ctx, Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("boot kernel: %v", err)
	}
	defer func() { _ = k.Close() }()

	sess, err := k.Sessions.CreateSession(ctx, session.CreateSessionInput{
		Mode:  sdk.SessionModeChat,
		Title: "sse-promote-test",
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	ts := httptest.NewServer(NewHTTPMiddleware(k)(nil))
	defer ts.Close()

	// Connect a real SSE client to /api/v1/events
	sseCtx, sseCancel := context.WithCancel(ctx)
	defer sseCancel()

	req, err := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/api/v1/events", nil)
	if err != nil {
		t.Fatalf("new sse req: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("connect sse: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	promptCh := make(chan jobs.PromotePrompt, 4)
	go func() {
		scanner := bufio.NewScanner(resp.Body)
		var eventName string
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "event: ") {
				eventName = strings.TrimSpace(strings.TrimPrefix(line, "event: "))
			} else if strings.HasPrefix(line, "data: ") && eventName == "session.job_promote_prompt" {
				raw := strings.TrimPrefix(line, "data: ")
				var envelope struct {
					Type    string             `json:"type"`
					Payload jobs.PromotePrompt `json:"payload"`
				}
				if uerr := json.Unmarshal([]byte(raw), &envelope); uerr == nil {
					promptCh <- envelope.Payload
				}
				eventName = ""
			}
		}
	}()

	// Give SSE subscription a moment to attach.
	time.Sleep(80 * time.Millisecond)

	// Run a 3.6s shell command with 3s syncWait:
	// minSilentWait = 2s -> prompt arrives at t=2s for the remaining 1s.
	type runRes struct {
		out   string
		code  int
		jobID string
		err   error
	}
	doneCh := make(chan runRes, 1)
	go func() {
		out, code, jobID, rerr := k.Jobs.RunOrPromote(
			ctx,
			sdk.ToolExecContext{SessionID: sess.ID, RunID: "run-sse-1"},
			"sleep 3.6 && echo sse-blocked-ok",
			"",
			3*time.Second,
			15*time.Second,
		)
		doneCh <- runRes{out: out, code: code, jobID: jobID, err: rerr}
	}()

	// Expect Active=true prompt via SSE around t=2s
	var first jobs.PromotePrompt
	select {
	case first = <-promptCh:
	case <-time.After(3500 * time.Millisecond):
		t.Fatalf("timed out waiting for session.job_promote_prompt SSE event")
	}
	if !first.Active || first.JobID == "" || first.SessionID != sess.ID {
		t.Fatalf("unexpected active prompt: %+v", first)
	}

	// Submit block_wait via HTTP API
	body, _ := json.Marshal(map[string]any{"action": jobs.PromoteActionBlockWait})
	decResp, err := http.Post(ts.URL+"/api/v1/jobs/"+first.JobID+"/promote-decision", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST promote-decision failed: %v", err)
	}
	_ = decResp.Body.Close()
	if decResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from promote-decision, got %d", decResp.StatusCode)
	}

	// Expect Active=false dismiss prompt via SSE
	select {
	case second := <-promptCh:
		if second.Active || second.JobID != first.JobID {
			t.Fatalf("expected active=false dismiss for %s, got %+v", first.JobID, second)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for dismiss SSE event")
	}

	// Command should complete synchronously without promoting to background
	select {
	case res := <-doneCh:
		if res.err != nil {
			t.Fatalf("RunOrPromote returned error: %v", res.err)
		}
		if res.jobID != "" {
			t.Fatalf("expected synchronous completion after block_wait, got jobID=%s", res.jobID)
		}
		if res.code != 0 || !strings.Contains(res.out, "sse-blocked-ok") {
			t.Fatalf("unexpected output: code=%d out=%q", res.code, res.out)
		}
	case <-time.After(6 * time.Second):
		t.Fatalf("timed out waiting for blocked command completion")
	}
}
