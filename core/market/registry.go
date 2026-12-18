package market

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	DefaultPageSize      = 12
	MaxPageSize          = 100
	providerCallTimeout  = 12 * time.Second
	maxCombinedFetchSize = 200
)

type registeredProvider struct {
	id       string
	name     string
	pluginID string
	provider sdk.MarketCatalogProvider
	addedAt  int64
}

// Registry aggregates a primary MarketProvider (e.g. built-in open-source catalog + static feeds)
// with any number of dynamically registered pluggable MarketCatalogProviders (Go SDK or runtime
// subprocess market plugins), supporting source filtering, pagination, and zero-residue LIFO disposal.
type Registry struct {
	base sdk.MarketProvider

	mu        sync.RWMutex
	providers map[string]*registeredProvider
	onChange  func()
}

var (
	_ sdk.MarketProvider          = (*Registry)(nil)
	_ sdk.PaginatedMarketProvider = (*Registry)(nil)
)

// NewRegistry creates a multi-provider MarketRegistry wrapping base (which may be nil).
func NewRegistry(base sdk.MarketProvider) *Registry {
	return &Registry{
		base:      base,
		providers: make(map[string]*registeredProvider),
	}
}

// SetChangeHandler registers an optional callback invoked when plugin market providers are added or removed.
func (r *Registry) SetChangeHandler(fn func()) {
	r.mu.Lock()
	r.onChange = fn
	r.mu.Unlock()
}

func (r *Registry) emitChange() {
	r.mu.RLock()
	fn := r.onChange
	r.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

func (r *Registry) ID() string {
	return "market-registry"
}

func (r *Registry) Name() string {
	return "Owl Market Registry"
}

// RegisterProvider dynamically adds a MarketCatalogProvider (such as a market:provide subprocess plugin)
// and returns an idempotent DisposeFunc suitable for PluginScope LIFO cleanup.
func (r *Registry) RegisterProvider(provider sdk.MarketCatalogProvider, pluginID string) sdk.DisposeFunc {
	if provider == nil {
		return func() error { return nil }
	}
	id := strings.TrimSpace(provider.ID())
	if id == "" {
		id = strings.TrimSpace(pluginID)
	}
	if id == "" {
		return func() error { return nil }
	}
	name := strings.TrimSpace(provider.Name())
	if name == "" {
		name = id
	}

	entry := &registeredProvider{
		id:       id,
		name:     name,
		pluginID: strings.TrimSpace(pluginID),
		provider: provider,
		addedAt:  time.Now().UnixMilli(),
	}

	r.mu.Lock()
	r.providers[id] = entry
	r.mu.Unlock()
	r.emitChange()

	var once sync.Once
	return func() error {
		once.Do(func() {
			changed := false
			r.mu.Lock()
			if cur, ok := r.providers[id]; ok && cur == entry {
				delete(r.providers, id)
				changed = true
			}
			r.mu.Unlock()
			if changed {
				r.emitChange()
			}
		})
		return nil
	}
}

// ListSources returns sources from the base provider followed by all dynamically registered plugin markets.
func (r *Registry) ListSources(ctx context.Context) ([]sdk.MarketSource, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	out := make([]sdk.MarketSource, 0)
	if r.base != nil {
		baseSources, err := r.base.ListSources(ctx)
		if err != nil {
			return nil, err
		}
		out = append(out, baseSources...)
	}

	plugins := r.snapshotProviders()
	for _, p := range plugins {
		out = append(out, sdk.MarketSource{
			ID:        p.id,
			Name:      p.name,
			Kind:      "plugin",
			PluginID:  p.pluginID,
			Enabled:   true,
			Builtin:   false,
			CreatedAt: p.addedAt,
			UpdatedAt: p.addedAt,
		})
	}
	return out, nil
}

// AddSource delegates adding a static source to the base MarketProvider.
func (r *Registry) AddSource(ctx context.Context, src sdk.MarketSource) (*sdk.MarketSource, error) {
	if r.base == nil {
		return nil, errors.New("market: base provider does not support adding static sources")
	}
	res, err := r.base.AddSource(ctx, src)
	if err == nil {
		r.emitChange()
	}
	return res, err
}

// RemoveSource delegates removing a static source to the base MarketProvider.
func (r *Registry) RemoveSource(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	r.mu.RLock()
	_, isPlugin := r.providers[id]
	r.mu.RUnlock()
	if isPlugin {
		return errors.New("market: plugin market sources are managed from the Plugins page")
	}
	if r.base == nil {
		return fmt.Errorf("%w: market source %s", sdk.ErrNotFound, id)
	}
	err := r.base.RemoveSource(ctx, id)
	if err == nil {
		r.emitChange()
	}
	return err
}

// Search aggregates matching items across base and plugin providers (legacy unpaginated API).
func (r *Registry) Search(ctx context.Context, q sdk.MarketQuery) ([]sdk.MarketItem, error) {
	if q.Page <= 0 && q.PageSize <= 0 {
		q.Page = 1
		q.PageSize = maxCombinedFetchSize
	}
	res, err := r.SearchPage(ctx, q)
	if err != nil {
		return nil, err
	}
	if res == nil || res.Items == nil {
		return []sdk.MarketItem{}, nil
	}
	return res.Items, nil
}

// SearchPage performs source-filtered, paginated search across base and plugin market providers.
// When q.SourceID selects a specific plugin provider, pagination parameters are forwarded natively
// to that plugin's SearchPage implementation.
func (r *Registry) SearchPage(ctx context.Context, q sdk.MarketQuery) (*sdk.MarketSearchResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	page, pageSize := normalizePagination(q.Page, q.PageSize)
	sourceID := strings.TrimSpace(q.SourceID)
	tagFilter := strings.ToLower(strings.TrimSpace(q.Tag))
	kindFilter := strings.ToLower(strings.TrimSpace(q.Kind))

	// Case 1: Specific plugin provider selected -> native server-side pagination.
	if sourceID != "" {
		if rp := r.getProvider(sourceID); rp != nil {
			callCtx, cancel := withTimeoutIfNone(ctx, providerCallTimeout)
			defer cancel()

			subQ := sdk.MarketQuery{
				Query:    strings.TrimSpace(q.Query),
				Kind:     kindFilter,
				SourceID: sourceID,
				Tag:      tagFilter,
				Page:     page,
				PageSize: pageSize,
			}
			res, err := rp.provider.SearchPage(callCtx, subQ)
			if err != nil {
				return nil, fmt.Errorf("market plugin %q: %w", rp.id, err)
			}
			return normalizePluginPageResult(res, rp, page, pageSize), nil
		}

		// Case 2: Specific base provider source selected -> query base + slice.
		if r.base == nil {
			return &sdk.MarketSearchResult{
				Items:    []sdk.MarketItem{},
				Total:    0,
				Page:     page,
				PageSize: pageSize,
				HasMore:  false,
			}, nil
		}
		items, err := r.base.Search(ctx, sdk.MarketQuery{
			Query:    strings.TrimSpace(q.Query),
			Kind:     kindFilter,
			SourceID: sourceID,
			Tag:      tagFilter,
		})
		if err != nil {
			return nil, err
		}
		items = filterByTag(items, tagFilter)
		return SliceMarketItems(items, page, pageSize), nil
	}

	// Case 3: All sources combined -> fan out across base + all plugin providers concurrently.
	plugins := r.snapshotProviders()

	type bucket struct {
		items       []sdk.MarketItem
		remoteTotal int
		hasMore     bool
	}

	totalSources := len(plugins)
	baseIdx := -1
	if r.base != nil {
		baseIdx = 0
		totalSources++
	}
	buckets := make([]bucket, totalSources)

	var wg sync.WaitGroup
	if r.base != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			list, err := r.base.Search(ctx, sdk.MarketQuery{
				Query: strings.TrimSpace(q.Query),
				Kind:  kindFilter,
				Tag:   tagFilter,
			})
			if err != nil {
				return
			}
			list = filterByTag(list, tagFilter)
			buckets[baseIdx] = bucket{
				items:       list,
				remoteTotal: len(list),
			}
		}()
	}

	fetchSize := page * pageSize
	if fetchSize < 50 {
		fetchSize = 50
	}
	if fetchSize > maxCombinedFetchSize {
		fetchSize = maxCombinedFetchSize
	}

	offset := 0
	if baseIdx == 0 {
		offset = 1
	}
	for i, rp := range plugins {
		idx := offset + i
		p := rp
		wg.Add(1)
		go func() {
			defer wg.Done()
			callCtx, cancel := withTimeoutIfNone(ctx, providerCallTimeout)
			defer cancel()
			res, err := p.provider.SearchPage(callCtx, sdk.MarketQuery{
				Query:    strings.TrimSpace(q.Query),
				Kind:     kindFilter,
				SourceID: p.id,
				Tag:      tagFilter,
				Page:     1,
				PageSize: fetchSize,
			})
			if err != nil || res == nil {
				return
			}
			norm := normalizePluginPageResult(res, p, 1, fetchSize)
			items := filterByTag(norm.Items, tagFilter)
			if kindFilter != "" {
				items = filterByKind(items, kindFilter)
			}
			total := norm.Total
			if total < len(items) {
				total = len(items)
			}
			buckets[idx] = bucket{
				items:       items,
				remoteTotal: total,
				hasMore:     norm.HasMore,
			}
		}()
	}
	wg.Wait()

	seen := make(map[string]struct{})
	merged := make([]sdk.MarketItem, 0)
	extraRemoteCount := 0
	anyRemoteHasMore := false
	for _, b := range buckets {
		addedFromBucket := 0
		for _, item := range b.items {
			dedupKey := item.SourceID + "\x00" + item.ID
			if _, dup := seen[dedupKey]; dup {
				continue
			}
			seen[dedupKey] = struct{}{}
			merged = append(merged, item)
			addedFromBucket++
		}
		if b.remoteTotal > addedFromBucket {
			extraRemoteCount += b.remoteTotal - addedFromBucket
		}
		if b.hasMore {
			anyRemoteHasMore = true
		}
	}

	sort.Slice(merged, func(i, j int) bool {
		iBuiltin := merged[i].SourceID == "builtin-oss" || merged[i].SourceID == "builtin-default"
		jBuiltin := merged[j].SourceID == "builtin-oss" || merged[j].SourceID == "builtin-default"
		if iBuiltin != jBuiltin {
			return iBuiltin
		}
		if merged[i].SourceName != merged[j].SourceName {
			return merged[i].SourceName < merged[j].SourceName
		}
		if merged[i].Kind != merged[j].Kind {
			return merged[i].Kind < merged[j].Kind
		}
		if merged[i].DisplayName != merged[j].DisplayName {
			return merged[i].DisplayName < merged[j].DisplayName
		}
		return merged[i].ID < merged[j].ID
	})

	result := SliceMarketItems(merged, page, pageSize)
	if extraRemoteCount > 0 {
		result.Total = len(merged) + extraRemoteCount
		result.HasMore = result.HasMore || anyRemoteHasMore || (page*pageSize < result.Total)
	}
	return result, nil
}

// GetItem looks up a full MarketItem by ID across plugin providers and the base provider.
func (r *Registry) GetItem(ctx context.Context, itemID string) (*sdk.MarketItem, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	itemID = strings.TrimSpace(itemID)
	if itemID == "" {
		return nil, fmt.Errorf("%w: empty market item id", sdk.ErrNotFound)
	}

	plugins := r.snapshotProviders()

	// Fast path 1: check plugin whose ID prefixes itemID (e.g. "demo.market-hub:skill:foo").
	var hinted *registeredProvider
	for _, p := range plugins {
		if strings.HasPrefix(itemID, p.id+":") {
			hinted = p
			break
		}
	}
	if hinted != nil {
		callCtx, cancel := withTimeoutIfNone(ctx, providerCallTimeout)
		item, err := hinted.provider.GetItem(callCtx, itemID)
		cancel()
		if err == nil && item != nil {
			norm := normalizePluginItem(*item, hinted)
			return &norm, nil
		}
	}

	// Fast path 2: base provider (covers builtin-default + custom static feeds).
	if r.base != nil {
		if item, err := r.base.GetItem(ctx, itemID); err == nil && item != nil {
			return item, nil
		}
	}

	// Fallback: query remaining plugin providers.
	for _, p := range plugins {
		if hinted != nil && p.id == hinted.id {
			continue
		}
		callCtx, cancel := withTimeoutIfNone(ctx, providerCallTimeout)
		item, err := p.provider.GetItem(callCtx, itemID)
		cancel()
		if err == nil && item != nil {
			norm := normalizePluginItem(*item, p)
			return &norm, nil
		}
	}

	return nil, fmt.Errorf("%w: market item %s", sdk.ErrNotFound, itemID)
}

func (r *Registry) getProvider(id string) *registeredProvider {
	r.mu.RLock()
	p := r.providers[id]
	r.mu.RUnlock()
	return p
}

func (r *Registry) snapshotProviders() []*registeredProvider {
	r.mu.RLock()
	list := make([]*registeredProvider, 0, len(r.providers))
	for _, p := range r.providers {
		list = append(list, p)
	}
	r.mu.RUnlock()

	sort.Slice(list, func(i, j int) bool {
		if list[i].name != list[j].name {
			return list[i].name < list[j].name
		}
		return list[i].id < list[j].id
	})
	return list
}

// SliceMarketItems paginates an in-memory slice of MarketItems deterministically.
func SliceMarketItems(items []sdk.MarketItem, page, pageSize int) *sdk.MarketSearchResult {
	p, ps := normalizePagination(page, pageSize)
	total := len(items)
	start := (p - 1) * ps
	if start >= total {
		return &sdk.MarketSearchResult{
			Items:    []sdk.MarketItem{},
			Total:    total,
			Page:     p,
			PageSize: ps,
			HasMore:  false,
		}
	}
	end := start + ps
	if end > total {
		end = total
	}
	sliced := make([]sdk.MarketItem, end-start)
	copy(sliced, items[start:end])
	return &sdk.MarketSearchResult{
		Items:    sliced,
		Total:    total,
		Page:     p,
		PageSize: ps,
		HasMore:  end < total,
	}
}

func normalizePagination(page, pageSize int) (int, int) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = DefaultPageSize
	}
	if pageSize > MaxPageSize {
		pageSize = MaxPageSize
	}
	return page, pageSize
}

func normalizePluginPageResult(res *sdk.MarketSearchResult, rp *registeredProvider, page, pageSize int) *sdk.MarketSearchResult {
	if res == nil {
		return &sdk.MarketSearchResult{
			Items:    []sdk.MarketItem{},
			Total:    0,
			Page:     page,
			PageSize: pageSize,
			HasMore:  false,
		}
	}
	normItems := make([]sdk.MarketItem, 0, len(res.Items))
	for _, item := range res.Items {
		normItems = append(normItems, normalizePluginItem(item, rp))
	}
	outPage := res.Page
	if outPage <= 0 {
		outPage = page
	}
	outSize := res.PageSize
	if outSize <= 0 {
		outSize = pageSize
	}
	total := res.Total
	if total < len(normItems) {
		total = len(normItems)
	}
	hasMore := res.HasMore
	if !hasMore && total > outPage*outSize {
		hasMore = true
	}
	return &sdk.MarketSearchResult{
		Items:    normItems,
		Total:    total,
		Page:     outPage,
		PageSize: outSize,
		HasMore:  hasMore,
	}
}

func normalizePluginItem(item sdk.MarketItem, rp *registeredProvider) sdk.MarketItem {
	item.Kind = strings.ToLower(strings.TrimSpace(item.Kind))
	item.Name = strings.TrimSpace(item.Name)
	item.DisplayName = strings.TrimSpace(item.DisplayName)
	if item.DisplayName == "" {
		item.DisplayName = item.Name
	}
	item.SourceID = rp.id
	if strings.TrimSpace(item.SourceName) == "" {
		item.SourceName = rp.name
	}
	if strings.TrimSpace(item.ID) == "" {
		item.ID = fmt.Sprintf("%s:%s:%s", rp.id, item.Kind, item.Name)
	}
	return item
}

func filterByTag(items []sdk.MarketItem, tag string) []sdk.MarketItem {
	if tag == "" || len(items) == 0 {
		return items
	}
	out := make([]sdk.MarketItem, 0, len(items))
	for _, it := range items {
		for _, t := range it.Tags {
			if strings.EqualFold(strings.TrimSpace(t), tag) {
				out = append(out, it)
				break
			}
		}
	}
	return out
}

func filterByKind(items []sdk.MarketItem, kind string) []sdk.MarketItem {
	if kind == "" || len(items) == 0 {
		return items
	}
	out := make([]sdk.MarketItem, 0, len(items))
	for _, it := range items {
		if strings.EqualFold(strings.TrimSpace(it.Kind), kind) {
			out = append(out, it)
		}
	}
	return out
}

func withTimeoutIfNone(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}
