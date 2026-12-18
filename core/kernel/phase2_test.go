package kernel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/owl-agent/owl/core/kernel"
	"github.com/owl-agent/owl/core/memory"
	"github.com/owl-agent/owl/core/retrieval"
	"github.com/owl-agent/owl/core/skill"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

func TestKernelPhase2SkillsMCPMarketCapabilitiesAndHybridRetrieval(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	wsDirA := t.TempDir()
	wsDirB := t.TempDir()

	// 1. Mock Streamable HTTP MCP server exposing one workspace-scoped tool.
	mcpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Mcp-Session-Id", "sess-phase2")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": "2025-03-26",
					"capabilities":    map[string]any{"tools": map[string]any{}},
					"serverInfo":      map[string]any{"name": "mock-mcp", "version": "1.0.0"},
				},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{
							"name":        "deploy_status",
							"description": "Checks project deployment status",
							"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
						},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer mcpSrv.Close()

	// 2. Mock OpenAI-compatible Embeddings endpoint for hybrid RRF upgrade verification.
	embSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		data := make([]map[string]any, len(req.Input))
		for i := range req.Input {
			data[i] = map[string]any{
				"index":     i,
				"embedding": []float32{0.5, 0.5, 0.5, 0.5},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer embSrv.Close()

	// 3. Boot Kernel with isolated memory secret store.
	memSecrets := storage.NewMemorySecretStore()
	k, err := kernel.New(ctx, kernel.Options{
		DataDir:     dataDir,
		SecretStore: memSecrets,
	})
	if err != nil {
		t.Fatalf("kernel.New: %v", err)
	}
	defer func() { _ = k.Close() }()

	handler := kernel.NewHTTPMiddleware(k)(http.NotFoundHandler())
	apiSrv := httptest.NewServer(handler)
	defer apiSrv.Close()

	doJSON := func(method, path string, body any, wantStatus int, out any) {
		t.Helper()
		var reader *bytes.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal %s %s: %v", method, path, err)
			}
			reader = bytes.NewReader(raw)
		} else {
			reader = bytes.NewReader(nil)
		}
		req, err := http.NewRequestWithContext(ctx, method, apiSrv.URL+path, reader)
		if err != nil {
			t.Fatalf("new req: %v", err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("do %s %s: %v", method, path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != wantStatus {
			var buf bytes.Buffer
			_, _ = buf.ReadFrom(resp.Body)
			t.Fatalf("%s %s status = %d, want %d; body=%s", method, path, resp.StatusCode, wantStatus, buf.String())
		}
		if out != nil {
			if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
				t.Fatalf("decode %s %s: %v", method, path, err)
			}
		}
	}

	// Create two workspaces (A and B) and three sessions (chat, taskA, taskB).
	wsA, err := k.Workspaces.Create(ctx, "Alpha", "", []string{wsDirA})
	if err != nil {
		t.Fatalf("create wsA: %v", err)
	}
	wsB, err := k.Workspaces.Create(ctx, "Beta", "", []string{wsDirB})
	if err != nil {
		t.Fatalf("create wsB: %v", err)
	}

	var chatSess, sessA, sessB sdk.Session
	doJSON(http.MethodPost, "/api/v1/sessions", map[string]any{"mode": "chat", "title": "Chat"}, http.StatusCreated, &chatSess)
	doJSON(http.MethodPost, "/api/v1/sessions", map[string]any{"mode": "task", "workspace_id": wsA.ID, "title": "Task A"}, http.StatusCreated, &sessA)
	doJSON(http.MethodPost, "/api/v1/sessions", map[string]any{"mode": "task", "workspace_id": wsB.ID, "title": "Task B"}, http.StatusCreated, &sessB)

	// 4. Create a Global Skill and a Workspace-A Skill via HTTP API.
	var globalSkill skill.SkillRecord
	doJSON(http.MethodPost, "/api/v1/skills", map[string]any{
		"scope":       "global",
		"key":         "global-style",
		"name":        "Global Style",
		"description": "Global coding style rules",
		"body":        "Always write clear tests.",
	}, http.StatusCreated, &globalSkill)

	var wsASkill skill.SkillRecord
	doJSON(http.MethodPost, "/api/v1/skills", map[string]any{
		"scope":        "workspace",
		"workspace_id": wsA.ID,
		"key":          "alpha-release",
		"name":         "Alpha Release SOP",
		"description":  "Release checklist only for Alpha",
		"body":         "Run release checklist for Alpha.",
	}, http.StatusCreated, &wsASkill)

	// 5. Connect a Workspace-A scoped MCP server via HTTP API.
	var mcpView map[string]any
	doJSON(http.MethodPost, "/api/v1/mcp/servers", map[string]any{
		"scope":        "workspace",
		"workspace_id": wsA.ID,
		"name":         "alpha-deploy",
		"transport":    "http",
		"url":          mcpSrv.URL,
		"enabled":      true,
	}, http.StatusCreated, &mcpView)
	if mcpView["status"] != "connected" {
		t.Fatalf("expected alpha-deploy connected, got %+v", mcpView)
	}

	// 6. Verify strict Global vs Workspace isolation on /api/v1/sessions/{id}/capabilities & prompt-preview!
	var capsA, capsB, capsChat kernel.SessionCapabilities
	doJSON(http.MethodGet, "/api/v1/sessions/"+sessA.ID+"/capabilities", nil, http.StatusOK, &capsA)
	doJSON(http.MethodGet, "/api/v1/sessions/"+sessB.ID+"/capabilities", nil, http.StatusOK, &capsB)
	doJSON(http.MethodGet, "/api/v1/sessions/"+chatSess.ID+"/capabilities", nil, http.StatusOK, &capsChat)

	hasSkill := func(list []skill.SkillRecord, key string) bool {
		for _, s := range list {
			if s.Key == key {
				return true
			}
		}
		return false
	}
	hasTool := func(list []sdk.ToolMetadata, name string) bool {
		for _, tm := range list {
			if tm.Name == name {
				return true
			}
		}
		return false
	}

	if !hasSkill(capsA.Skills, "global-style") || !hasSkill(capsA.Skills, "alpha-release") {
		t.Fatalf("Session A should have both global-style and alpha-release skills, got %+v", capsA.Skills)
	}
	if !hasSkill(capsB.Skills, "global-style") || hasSkill(capsB.Skills, "alpha-release") {
		t.Fatalf("Session B must NOT see Alpha's project skill, got %+v", capsB.Skills)
	}
	if !hasSkill(capsChat.Skills, "global-style") || hasSkill(capsChat.Skills, "alpha-release") {
		t.Fatalf("Chat session should only see global skills, got %+v", capsChat.Skills)
	}

	mcpToolName := "mcp__alpha_deploy__deploy_status"
	if !hasTool(capsA.Tools, mcpToolName) {
		t.Fatalf("Session A should expose Workspace A MCP tool %s, got %+v", mcpToolName, capsA.Tools)
	}
	if hasTool(capsB.Tools, mcpToolName) || hasTool(capsChat.Tools, mcpToolName) {
		t.Fatalf("Workspace A MCP tool %s leaked into Session B or Chat!", mcpToolName)
	}

	// Verify P4 Available Skills appears in Prompt Preview for Session A.
	var previewA memory.ComposedPrompt
	doJSON(http.MethodGet, "/api/v1/sessions/"+sessA.ID+"/prompt-preview", nil, http.StatusOK, &previewA)
	if !strings.Contains(previewA.FullPrompt, "alpha-release") || !strings.Contains(previewA.FullPrompt, "global-style") {
		t.Fatalf("expected P4 prompt preview to include global & project skills, got:\n%s", previewA.FullPrompt)
	}

	// 7. Market search + one-click install of a curated skill into Workspace B.
	var items []sdk.MarketItem
	doJSON(http.MethodGet, "/api/v1/market/items?kind=skill", nil, http.StatusOK, &items)
	if len(items) == 0 {
		t.Fatalf("expected built-in market skills")
	}
	var installRes kernel.MarketInstallResult
	doJSON(http.MethodPost, "/api/v1/market/install", map[string]any{
		"item_id":      items[0].ID,
		"scope":        "workspace",
		"workspace_id": wsB.ID,
	}, http.StatusCreated, &installRes)
	if installRes.Kind != "skill" || installRes.Skill == nil {
		t.Fatalf("expected installed skill result, got %+v", installRes)
	}
	doJSON(http.MethodGet, "/api/v1/sessions/"+sessB.ID+"/capabilities", nil, http.StatusOK, &capsB)
	if !hasSkill(capsB.Skills, installRes.Skill.Key) {
		t.Fatalf("installed market skill %q did not appear immediately in Session B capabilities", installRes.Skill.Key)
	}

	// 8. Hybrid Retrieval: starts in bm25 mode, upgrades to hybrid_rrf after configuring Embedding model + reindex.
	if err := os.MkdirAll(filepath.Join(dataDir, "memory"), 0o700); err != nil {
		t.Fatalf("mkdir memory: %v", err)
	}
	doJSON(http.MethodPost, "/api/v1/memory/daily", map[string]any{
		"scope": "global",
		"date":  "2026-12-13",
		"entry": "Owl uses pure Go SQLite FTS5 and RRF vectors",
	}, http.StatusOK, nil)

	var statsBefore retrieval.RetrievalStats
	doJSON(http.MethodGet, "/api/v1/retrieval/stats", nil, http.StatusOK, &statsBefore)
	if statsBefore.Mode != "bm25" {
		t.Fatalf("expected initial retrieval mode bm25, got %+v", statsBefore)
	}

	// Configure Embedding provider & role via REST API.
	doJSON(http.MethodPost, "/api/v1/models/providers", map[string]any{
		"id":            "emb-mock",
		"name":          "Mock Emb",
		"protocol":      "openai_compatible",
		"base_url":      embSrv.URL,
		"default_model": "text-embedding-3-small",
		"enabled":       true,
	}, http.StatusOK, nil)
	doJSON(http.MethodPut, "/api/v1/models/providers/emb-mock/apikey", map[string]any{
		"api_key": "sk-test",
	}, http.StatusOK, nil)
	doJSON(http.MethodPut, "/api/v1/models/roles", map[string]any{
		"embedding_provider_id": "emb-mock",
		"embedding_model":       "text-embedding-3-small",
	}, http.StatusOK, nil)

	var reindexRes kernel.RetrievalReindexResult
	doJSON(http.MethodPost, "/api/v1/retrieval/reindex", nil, http.StatusOK, &reindexRes)
	if reindexRes.Stats.Mode != "hybrid_rrf" || reindexRes.Stats.EmbeddedChunks == 0 {
		t.Fatalf("expected upgraded hybrid_rrf stats with embedded chunks, got %+v", reindexRes)
	}

	// 9. Paginated Market Search (/api/v1/market/search) + Standard MCP JSON Import (/api/v1/mcp/import).
	var searchPage sdk.MarketSearchResult
	doJSON(http.MethodGet, "/api/v1/market/search?source_id=builtin-oss&page=1&page_size=3", nil, http.StatusOK, &searchPage)
	if searchPage.Page != 1 || searchPage.PageSize != 3 || len(searchPage.Items) != 3 || searchPage.Total < 3 {
		t.Fatalf("unexpected paginated market search result: %+v", searchPage)
	}

	var importRes map[string]any
	doJSON(http.MethodPost, "/api/v1/mcp/import", map[string]any{
		"scope":        "workspace",
		"workspace_id": wsB.ID,
		"raw_json":     `{"mcpServers":{"imported-http":{"url":"` + mcpSrv.URL + `"}}}`,
		"auto_connect": false,
	}, http.StatusCreated, &importRes)
	createdList, _ := importRes["created"].([]any)
	if len(createdList) != 1 {
		t.Fatalf("expected 1 imported MCP server, got %+v", importRes)
	}
}
