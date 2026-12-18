package market

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/owl-agent/owl/pkg/sdk"
)

type stubCatalogProvider struct {
	id          string
	name        string
	items       []sdk.MarketItem
	lastQuery   sdk.MarketQuery
	searchCount int
}

func (s *stubCatalogProvider) ID() string   { return s.id }
func (s *stubCatalogProvider) Name() string { return s.name }

func (s *stubCatalogProvider) SearchPage(_ context.Context, q sdk.MarketQuery) (*sdk.MarketSearchResult, error) {
	s.lastQuery = q
	s.searchCount++
	filtered := make([]sdk.MarketItem, 0, len(s.items))
	for _, it := range s.items {
		if q.Kind != "" && !strings.EqualFold(it.Kind, q.Kind) {
			continue
		}
		if q.Query != "" && !strings.Contains(strings.ToLower(it.DisplayName+" "+it.Description), strings.ToLower(q.Query)) {
			continue
		}
		filtered = append(filtered, it)
	}
	return SliceMarketItems(filtered, q.Page, q.PageSize), nil
}

func (s *stubCatalogProvider) GetItem(_ context.Context, itemID string) (*sdk.MarketItem, error) {
	for _, it := range s.items {
		if it.ID == itemID {
			cp := it
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("%w: %s", sdk.ErrNotFound, itemID)
}

func TestRegistryMultiPluginSourcesFilterPaginationAndDispose(t *testing.T) {
	ctx := context.Background()
	reg := NewRegistry(nil)

	makeItems := func(prefix string, count int) []sdk.MarketItem {
		out := make([]sdk.MarketItem, 0, count)
		for i := 1; i <= count; i++ {
			kind := "skill"
			if i%2 == 0 {
				kind = "mcp"
			}
			out = append(out, sdk.MarketItem{
				ID:          fmt.Sprintf("%s:item-%02d", prefix, i),
				Kind:        kind,
				Name:        fmt.Sprintf("%s-item-%02d", prefix, i),
				DisplayName: fmt.Sprintf("%s Item %02d", prefix, i),
				Description: "Sample item from " + prefix,
				Version:     "1.0.0",
			})
		}
		return out
	}

	hubA := &stubCatalogProvider{id: "skillhub-a", name: "SkillHub A", items: makeItems("skillhub-a", 8)}
	hubB := &stubCatalogProvider{id: "skillhub-b", name: "SkillHub B", items: makeItems("skillhub-b", 6)}
	hubC := &stubCatalogProvider{id: "skillhub-c", name: "SkillHub C", items: makeItems("skillhub-c", 4)}

	dispA := reg.RegisterProvider(hubA, "plugin.a")
	dispB := reg.RegisterProvider(hubB, "plugin.b")
	dispC := reg.RegisterProvider(hubC, "plugin.c")

	// All 3 plugin sources appear in ListSources.
	sources, err := reg.ListSources(ctx)
	if err != nil {
		t.Fatalf("ListSources: %v", err)
	}
	if len(sources) != 3 {
		t.Fatalf("expected 3 plugin sources, got %d: %+v", len(sources), sources)
	}

	// Combined search with pagination across all 3 plugins (18 items total, page_size=5).
	page1, err := reg.SearchPage(ctx, sdk.MarketQuery{Page: 1, PageSize: 5})
	if err != nil {
		t.Fatalf("SearchPage all p1: %v", err)
	}
	if page1.Total != 18 || len(page1.Items) != 5 || !page1.HasMore {
		t.Fatalf("unexpected combined page1: total=%d len=%d hasMore=%v", page1.Total, len(page1.Items), page1.HasMore)
	}

	// Source-filtered search routes ONLY to SkillHub B with native pagination!
	prevACount := hubA.searchCount
	pageB2, err := reg.SearchPage(ctx, sdk.MarketQuery{SourceID: "skillhub-b", Page: 2, PageSize: 4})
	if err != nil {
		t.Fatalf("SearchPage source B p2: %v", err)
	}
	if hubA.searchCount != prevACount {
		t.Fatalf("expected SkillHub A not to be queried when filtering source_id=skillhub-b")
	}
	if pageB2.Total != 6 || len(pageB2.Items) != 2 || pageB2.HasMore || hubB.lastQuery.Page != 2 || hubB.lastQuery.PageSize != 4 {
		t.Fatalf("unexpected filtered pageB2: %+v lastQuery=%+v", pageB2, hubB.lastQuery)
	}

	// GetItem routes to the owning plugin.
	item, err := reg.GetItem(ctx, "skillhub-c:item-03")
	if err != nil || item == nil || item.SourceID != "skillhub-c" {
		t.Fatalf("GetItem failed: item=%+v err=%v", item, err)
	}

	// Disposing plugin B removes its source cleanly (zero residue).
	_ = dispB()
	_ = dispB() // idempotent
	sourcesAfter, _ := reg.ListSources(ctx)
	if len(sourcesAfter) != 2 {
		t.Fatalf("expected 2 sources after disposing B, got %d", len(sourcesAfter))
	}

	_ = dispA()
	_ = dispC()
}
