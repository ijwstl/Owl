package marketdefault

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

func openTestDB(t *testing.T) *storage.DB {
	t.Helper()
	db, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "market_test.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestBuiltinCatalogQualityAndFiltering(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	mkt := NewDefaultMarket(db)

	if mkt.ID() != ProviderID || mkt.Name() != ProviderName {
		t.Fatalf("unexpected provider identity: id=%q name=%q", mkt.ID(), mkt.Name())
	}

	sources, err := mkt.ListSources(ctx)
	if err != nil {
		t.Fatalf("ListSources: %v", err)
	}
	if len(sources) != 1 || sources[0].ID != BuiltinSourceID || !sources[0].Builtin || !sources[0].Enabled {
		t.Fatalf("expected built-in source %q, got %+v", BuiltinSourceID, sources)
	}

	allItems, err := mkt.Search(ctx, sdk.MarketQuery{})
	if err != nil {
		t.Fatalf("Search all: %v", err)
	}

	skillCount := 0
	mcpCount := 0
	for _, item := range allItems {
		if item.SourceID != BuiltinSourceID {
			t.Fatalf("expected source %q, got %q", BuiltinSourceID, item.SourceID)
		}
		switch item.Kind {
		case "skill":
			skillCount++
			if item.SkillTemplate == nil || item.SkillTemplate.Slug == "" || !strings.HasPrefix(item.SkillTemplate.Content, "---\n") {
				t.Fatalf("invalid skill template for %q: %+v", item.ID, item.SkillTemplate)
			}
		case "mcp":
			mcpCount++
			if item.MCPTemplate == nil || item.MCPTemplate.URL == "" {
				t.Fatalf("invalid network mcp template for %q: %+v", item.ID, item.MCPTemplate)
			}
			if item.MCPTemplate.Transport != "sse" && item.MCPTemplate.Transport != "http" {
				t.Fatalf("built-in MCP %q must be network-only (sse/http), got transport=%q", item.ID, item.MCPTemplate.Transport)
			}
			if item.MCPTemplate.Command != "" {
				t.Fatalf("built-in MCP %q must NOT declare stdio command, got %q", item.ID, item.MCPTemplate.Command)
			}
		default:
			t.Fatalf("unexpected item kind %q", item.Kind)
		}
	}
	if skillCount < 4 {
		t.Fatalf("expected at least 4 practical built-in skills (PPT/Word/Excel/PDF), got %d", skillCount)
	}
	if mcpCount < 6 {
		t.Fatalf("expected at least 6 curated network MCP templates, got %d", mcpCount)
	}

	// Kind filter: skill only.
	skillsOnly, err := mkt.Search(ctx, sdk.MarketQuery{Kind: "skill"})
	if err != nil || len(skillsOnly) != skillCount {
		t.Fatalf("Search skill kind: got %d (want %d), err=%v", len(skillsOnly), skillCount, err)
	}

	// Kind filter: mcp only.
	mcpOnly, err := mkt.Search(ctx, sdk.MarketQuery{Kind: "mcp"})
	if err != nil || len(mcpOnly) != mcpCount {
		t.Fatalf("Search mcp kind: got %d (want %d), err=%v", len(mcpOnly), mcpCount, err)
	}

	// Keyword filter (multi-token across description/tags).
	pptHits, err := mkt.Search(ctx, sdk.MarketQuery{Query: "office ppt", Kind: "skill"})
	if err != nil || len(pptHits) != 1 || pptHits[0].Name != "markdown-slides" {
		t.Fatalf("expected markdown-slides hit, got %+v err=%v", pptHits, err)
	}

	sseHits, err := mkt.Search(ctx, sdk.MarketQuery{Query: "sse", Kind: "mcp"})
	if err != nil || len(sseHits) < 4 {
		t.Fatalf("expected at least 4 sse MCP templates, got %+v err=%v", sseHits, err)
	}

	// GetItem for built-in item + deep copy verification.
	item, err := mkt.GetItem(ctx, "builtin:mcp:jina-reader")
	if err != nil || item.MCPTemplate == nil || item.MCPTemplate.Transport != "sse" {
		t.Fatalf("GetItem builtin:mcp:jina-reader failed: item=%+v err=%v", item, err)
	}
	item.MCPTemplate.Headers["Authorization"] = "MUTATED"
	freshItem, err := mkt.GetItem(ctx, "builtin:mcp:jina-reader")
	if err != nil || freshItem.MCPTemplate.Headers["Authorization"] == "MUTATED" {
		t.Fatalf("expected BuiltinCatalog deep copy protection, got %+v", freshItem.MCPTemplate.Headers)
	}

	// GetItem for nonexistent item.
	if _, err := mkt.GetItem(ctx, "does-not-exist"); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("expected sdk.ErrNotFound, got %v", err)
	}

	// Built-in source cannot be removed.
	if err := mkt.RemoveSource(ctx, BuiltinSourceID); err == nil {
		t.Fatal("expected error when attempting to remove built-in source")
	}
}

func TestRemoteSourcesAndGracefulFallback(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	mkt := NewDefaultMarket(db)

	// 1. Remote HTTP JSON source using {"items": [...]} envelope.
	envelopeFeed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"items": []sdk.MarketItem{
				{
					ID:          "community:skill:sql-tuning",
					Kind:        "skill",
					Name:        "sql-tuning",
					DisplayName: "SQLite Query Tuning",
					Description: "Optimize WAL SQLite indexes and query plans.",
					Author:      "Community",
					Version:     "1.2.0",
					Tags:        []string{"sqlite", "performance", "database"},
					SkillTemplate: &sdk.MarketSkillTemplate{
						Slug:    "sql-tuning",
						Content: "---\nname: sql-tuning\ndescription: Tune SQLite queries\n---\n# SQLite Tuning\nUse EXPLAIN QUERY PLAN.",
					},
				},
			},
		})
	}))
	defer envelopeFeed.Close()

	// 2. Remote Git raw source using plain [...] JSON array.
	arrayFeed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]sdk.MarketItem{
			{
				ID:          "community:mcp:postgres-ro",
				Kind:        "mcp",
				Name:        "postgres-ro",
				DisplayName: "Postgres Read-Only MCP",
				Description: "Inspect PostgreSQL schemas over Streamable HTTP.",
				Author:      "DB Team",
				Version:     "0.9.0",
				Tags:        []string{"postgres", "sql", "database"},
				MCPTemplate: &sdk.MarketMCPTemplate{
					Name:        "postgres-ro",
					Transport:   "http",
					URL:         "https://mcp.example.internal/postgres",
					RiskLevel:   sdk.RiskLevel("L1_auto"),
					RequiresBin: "",
				},
			},
		})
	}))
	defer arrayFeed.Close()

	// 3. Broken remote feed returning HTTP 503.
	brokenFeed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream unavailable", http.StatusServiceUnavailable)
	}))
	defer brokenFeed.Close()

	src1, err := mkt.AddSource(ctx, sdk.MarketSource{
		Name: "Community Envelope Registry",
		Kind: "http_json",
		URL:  envelopeFeed.URL,
	})
	if err != nil {
		t.Fatalf("AddSource src1: %v", err)
	}

	src2, err := mkt.AddSource(ctx, sdk.MarketSource{
		Name: "Git Raw Array Registry",
		Kind: "git_raw",
		URL:  arrayFeed.URL,
	})
	if err != nil {
		t.Fatalf("AddSource src2: %v", err)
	}

	srcBroken, err := mkt.AddSource(ctx, sdk.MarketSource{
		Name: "Down Registry",
		Kind: "http_json",
		URL:  brokenFeed.URL,
	})
	if err != nil {
		t.Fatalf("AddSource srcBroken: %v", err)
	}

	srcDeadPort, err := mkt.AddSource(ctx, sdk.MarketSource{
		Name: "Unreachable Port Registry",
		Kind: "http_json",
		URL:  "http://127.0.0.1:1/catalog.json",
	})
	if err != nil {
		t.Fatalf("AddSource srcDeadPort: %v", err)
	}

	// Verify persistence across a new DefaultMarket instance on the same DB.
	mkt2 := NewDefaultMarket(db)
	sources, err := mkt2.ListSources(ctx)
	if err != nil {
		t.Fatalf("mkt2.ListSources: %v", err)
	}
	if len(sources) != 5 {
		t.Fatalf("expected 5 sources (builtin + 4 custom), got %d", len(sources))
	}

	// Search must gracefully skip broken/unreachable feeds and return built-in + healthy remote items.
	dbItems, err := mkt2.Search(ctx, sdk.MarketQuery{Query: "database"})
	if err != nil {
		t.Fatalf("Search database across mixed healthy/broken sources failed: %v", err)
	}
	if len(dbItems) != 2 {
		t.Fatalf("expected 2 remote database items despite broken feeds, got %d: %+v", len(dbItems), dbItems)
	}

	// Built-in items must still be intact alongside failing remote sources.
	allItems, err := mkt2.Search(ctx, sdk.MarketQuery{})
	if err != nil {
		t.Fatalf("Search all with broken feeds failed: %v", err)
	}
	if len(allItems) != len(BuiltinCatalog())+2 {
		t.Fatalf("expected %d total items (builtin + 2 healthy remote), got %d", len(BuiltinCatalog())+2, len(allItems))
	}

	// Filter by specific remote SourceID.
	src2Items, err := mkt2.Search(ctx, sdk.MarketQuery{SourceID: src2.ID})
	if err != nil || len(src2Items) != 1 || src2Items[0].ID != "community:mcp:postgres-ro" {
		t.Fatalf("Search by src2.ID unexpected: items=%+v err=%v", src2Items, err)
	}
	if src2Items[0].MCPTemplate.RiskLevel != sdk.RiskL1Auto {
		t.Fatalf("expected normalized RiskL1Auto from L1_auto, got %q", src2Items[0].MCPTemplate.RiskLevel)
	}

	// GetItem retrieves remote item by ID ready for installation.
	remoteSkill, err := mkt2.GetItem(ctx, "community:skill:sql-tuning")
	if err != nil || remoteSkill.SourceID != src1.ID || remoteSkill.SkillTemplate == nil {
		t.Fatalf("GetItem remote skill failed: item=%+v err=%v", remoteSkill, err)
	}

	// Remove custom sources cleanly and verify their items disappear.
	for _, id := range []string{src1.ID, src2.ID, srcBroken.ID, srcDeadPort.ID} {
		if err := mkt2.RemoveSource(ctx, id); err != nil {
			t.Fatalf("RemoveSource %s: %v", id, err)
		}
	}
	if err := mkt2.RemoveSource(ctx, src1.ID); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("expected sdk.ErrNotFound removing already-deleted source, got %v", err)
	}

	remainingSources, err := mkt2.ListSources(ctx)
	if err != nil || len(remainingSources) != 1 || remainingSources[0].ID != BuiltinSourceID {
		t.Fatalf("expected only built-in source after removal, got %+v err=%v", remainingSources, err)
	}
	if _, err := mkt2.GetItem(ctx, "community:skill:sql-tuning"); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("expected removed remote item to return ErrNotFound, got %v", err)
	}
}
