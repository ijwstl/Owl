package marketdefault

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	defaultHTTPTimeout = 10 * time.Second
	maxFeedBodyBytes   = 10 * 1024 * 1024 // 10 MiB safety cap per remote catalog feed
)

// Option configures optional dependencies on DefaultMarket.
type Option func(*DefaultMarket)

// WithHTTPClient overrides the default 10s HTTP client used to fetch remote marketplace feeds.
func WithHTTPClient(client *http.Client) Option {
	return func(m *DefaultMarket) {
		if client != nil {
			m.httpClient = client
		}
	}
}

// DefaultMarket implements sdk.MarketProvider using Owl's curated built-in open-source catalog
// combined with user-configured remote HTTP JSON / Git raw feeds persisted in SQLite.
type DefaultMarket struct {
	db         *storage.DB
	httpClient *http.Client

	// Fallback in-memory custom sources when db is nil (primarily for lightweight unit usage).
	mu        sync.RWMutex
	memSource []sdk.MarketSource
}

var _ sdk.MarketProvider = (*DefaultMarket)(nil)

// NewDefaultMarket creates the default open-source MarketProvider backed by SQLite market_sources.
func NewDefaultMarket(db *storage.DB, opts ...Option) *DefaultMarket {
	m := &DefaultMarket{
		db: db,
		httpClient: &http.Client{
			Timeout: defaultHTTPTimeout,
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

// ID returns "market-default".
func (m *DefaultMarket) ID() string {
	return ProviderID
}

// Name returns "Owl Open-Source Marketplace".
func (m *DefaultMarket) Name() string {
	return ProviderName
}

// ListSources returns the built-in open-source catalog source followed by all persisted custom sources.
func (m *DefaultMarket) ListSources(ctx context.Context) ([]sdk.MarketSource, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	builtin := sdk.MarketSource{
		ID:      BuiltinSourceID,
		Name:    BuiltinSourceName,
		Kind:    "builtin",
		URL:     "",
		Enabled: true,
		Builtin: true,
	}

	if m.db == nil {
		m.mu.RLock()
		out := make([]sdk.MarketSource, 0, 1+len(m.memSource))
		out = append(out, builtin)
		out = append(out, m.memSource...)
		m.mu.RUnlock()
		return out, nil
	}

	rows, err := m.db.Reader().QueryContext(ctx, `
		SELECT id, name, kind, url, enabled, created_at, updated_at
		FROM market_sources
		ORDER BY created_at ASC, name ASC, id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("market-default: list sources: %w", err)
	}
	defer func() { _ = rows.Close() }()

	custom := make([]sdk.MarketSource, 0)
	for rows.Next() {
		var (
			src     sdk.MarketSource
			enabled int
		)
		if err := rows.Scan(&src.ID, &src.Name, &src.Kind, &src.URL, &enabled, &src.CreatedAt, &src.UpdatedAt); err != nil {
			return nil, fmt.Errorf("market-default: scan source: %w", err)
		}
		src.Enabled = enabled != 0
		if src.ID == BuiltinSourceID {
			builtin.Enabled = src.Enabled
			builtin.CreatedAt = src.CreatedAt
			builtin.UpdatedAt = src.UpdatedAt
			continue
		}
		src.Builtin = false
		custom = append(custom, src)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("market-default: iterate sources: %w", err)
	}

	out := make([]sdk.MarketSource, 0, 1+len(custom))
	out = append(out, builtin)
	out = append(out, custom...)
	return out, nil
}

// AddSource validates and persists a custom HTTP JSON or Git raw marketplace source.
func (m *DefaultMarket) AddSource(ctx context.Context, src sdk.MarketSource) (*sdk.MarketSource, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	src.ID = strings.TrimSpace(src.ID)
	src.Name = strings.TrimSpace(src.Name)
	src.Kind = strings.ToLower(strings.TrimSpace(src.Kind))
	src.URL = strings.TrimSpace(src.URL)

	if src.ID == BuiltinSourceID {
		return nil, errors.New("market-default: built-in source id is reserved")
	}
	if src.Name == "" {
		return nil, errors.New("market-default: source name must not be empty")
	}
	if src.Kind == "" {
		src.Kind = "http_json"
	}
	if src.Kind != "http_json" && src.Kind != "git_raw" {
		return nil, fmt.Errorf("market-default: invalid source kind %q (must be \"http_json\" or \"git_raw\")", src.Kind)
	}
	if src.URL == "" {
		return nil, errors.New("market-default: source url must not be empty")
	}
	parsed, err := url.Parse(src.URL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("market-default: invalid source url %q", src.URL)
	}

	if src.ID == "" {
		src.ID = storage.NewID()
	}
	now := time.Now().UnixMilli()
	src.Enabled = true
	src.Builtin = false
	src.CreatedAt = now
	src.UpdatedAt = now

	if m.db == nil {
		m.mu.Lock()
		for _, existing := range m.memSource {
			if existing.ID == src.ID {
				m.mu.Unlock()
				return nil, fmt.Errorf("market-default: source %q already exists", src.ID)
			}
		}
		m.memSource = append(m.memSource, src)
		m.mu.Unlock()
		res := src
		return &res, nil
	}

	_, err = m.db.Writer().ExecContext(ctx, `
		INSERT INTO market_sources (id, name, kind, url, enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, src.ID, src.Name, src.Kind, src.URL, 1, src.CreatedAt, src.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("market-default: insert source %q: %w", src.Name, err)
	}

	res := src
	return &res, nil
}

// RemoveSource removes a user-configured marketplace source. The built-in source cannot be removed.
func (m *DefaultMarket) RemoveSource(ctx context.Context, id string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: empty market source id", sdk.ErrNotFound)
	}
	if id == BuiltinSourceID {
		return errors.New("market-default: built-in open-source catalog cannot be removed")
	}

	if m.db == nil {
		m.mu.Lock()
		defer m.mu.Unlock()
		for i, src := range m.memSource {
			if src.ID == id {
				m.memSource = append(m.memSource[:i], m.memSource[i+1:]...)
				return nil
			}
		}
		return fmt.Errorf("%w: market source %s", sdk.ErrNotFound, id)
	}

	res, err := m.db.Writer().ExecContext(ctx, `DELETE FROM market_sources WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("market-default: delete source %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("market-default: delete rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: market source %s", sdk.ErrNotFound, id)
	}
	return nil
}

// SetSourceEnabled toggles a persisted custom source on or off.
func (m *DefaultMarket) SetSourceEnabled(ctx context.Context, id string, enabled bool) (*sdk.MarketSource, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("%w: empty market source id", sdk.ErrNotFound)
	}
	if id == BuiltinSourceID {
		return nil, errors.New("market-default: built-in open-source catalog is always enabled")
	}

	now := time.Now().UnixMilli()
	if m.db == nil {
		m.mu.Lock()
		defer m.mu.Unlock()
		for i := range m.memSource {
			if m.memSource[i].ID == id {
				m.memSource[i].Enabled = enabled
				m.memSource[i].UpdatedAt = now
				cp := m.memSource[i]
				return &cp, nil
			}
		}
		return nil, fmt.Errorf("%w: market source %s", sdk.ErrNotFound, id)
	}

	en := 0
	if enabled {
		en = 1
	}
	res, err := m.db.Writer().ExecContext(ctx, `
		UPDATE market_sources SET enabled = ?, updated_at = ? WHERE id = ?
	`, en, now, id)
	if err != nil {
		return nil, fmt.Errorf("market-default: update source enabled %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("market-default: update rows affected: %w", err)
	}
	if affected == 0 {
		return nil, fmt.Errorf("%w: market source %s", sdk.ErrNotFound, id)
	}

	sources, err := m.ListSources(ctx)
	if err != nil {
		return nil, err
	}
	for i := range sources {
		if sources[i].ID == id {
			cp := sources[i]
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("%w: market source %s", sdk.ErrNotFound, id)
}

// Search queries all enabled sources (curated built-in catalog + configured remote HTTP/Git feeds),
// gracefully skipping unreachable remote feeds without affecting healthy sources.
func (m *DefaultMarket) Search(ctx context.Context, q sdk.MarketQuery) ([]sdk.MarketItem, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	sources, err := m.ListSources(ctx)
	if err != nil {
		return nil, err
	}

	filterSourceID := strings.TrimSpace(q.SourceID)
	filterKind := strings.ToLower(strings.TrimSpace(q.Kind))
	queryTokens := tokenizeQuery(q.Query)

	activeSources := make([]sdk.MarketSource, 0, len(sources))
	for _, src := range sources {
		if !src.Enabled {
			continue
		}
		if filterSourceID != "" && src.ID != filterSourceID {
			continue
		}
		activeSources = append(activeSources, src)
	}

	allItems := m.collectItemsFromSources(ctx, activeSources)

	seen := make(map[string]struct{}, len(allItems))
	matched := make([]sdk.MarketItem, 0, len(allItems))
	for _, item := range allItems {
		if _, dup := seen[item.ID]; dup {
			continue
		}
		if filterKind != "" && strings.ToLower(item.Kind) != filterKind {
			continue
		}
		if len(queryTokens) > 0 && !matchesQueryTokens(item, queryTokens) {
			continue
		}
		seen[item.ID] = struct{}{}
		matched = append(matched, item)
	}

	sort.Slice(matched, func(i, j int) bool {
		iBuiltin := matched[i].SourceID == BuiltinSourceID
		jBuiltin := matched[j].SourceID == BuiltinSourceID
		if iBuiltin != jBuiltin {
			return iBuiltin
		}
		if matched[i].Kind != matched[j].Kind {
			return matched[i].Kind < matched[j].Kind
		}
		if matched[i].DisplayName != matched[j].DisplayName {
			return matched[i].DisplayName < matched[j].DisplayName
		}
		return matched[i].ID < matched[j].ID
	})

	return matched, nil
}

// GetItem retrieves an exact MarketItem by ID from either the built-in catalog or enabled remote feeds.
func (m *DefaultMarket) GetItem(ctx context.Context, itemID string) (*sdk.MarketItem, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	itemID = strings.TrimSpace(itemID)
	if itemID == "" {
		return nil, fmt.Errorf("%w: empty market item id", sdk.ErrNotFound)
	}

	// Fast path: check curated built-in catalog without performing network requests.
	for _, item := range BuiltinCatalog() {
		if item.ID == itemID {
			cp := item
			return &cp, nil
		}
	}

	sources, err := m.ListSources(ctx)
	if err != nil {
		return nil, err
	}

	remoteSources := make([]sdk.MarketSource, 0, len(sources))
	for _, src := range sources {
		if !src.Enabled || src.ID == BuiltinSourceID {
			continue
		}
		remoteSources = append(remoteSources, src)
	}

	if len(remoteSources) == 0 {
		return nil, fmt.Errorf("%w: market item %s", sdk.ErrNotFound, itemID)
	}

	items := m.collectItemsFromSources(ctx, remoteSources)
	for _, item := range items {
		if item.ID == itemID {
			cp := item
			return &cp, nil
		}
	}

	return nil, fmt.Errorf("%w: market item %s", sdk.ErrNotFound, itemID)
}

func (m *DefaultMarket) collectItemsFromSources(ctx context.Context, sources []sdk.MarketSource) []sdk.MarketItem {
	if len(sources) == 0 {
		return nil
	}

	buckets := make([][]sdk.MarketItem, len(sources))
	var wg sync.WaitGroup

	for i, src := range sources {
		if src.ID == BuiltinSourceID || src.Kind == "builtin" {
			buckets[i] = BuiltinCatalog()
			continue
		}

		wg.Add(1)
		go func(idx int, s sdk.MarketSource) {
			defer wg.Done()
			fetched, err := m.fetchRemoteFeed(ctx, s)
			if err != nil {
				// Gracefully skip unreachable or malformed remote sources.
				return
			}
			buckets[idx] = fetched
		}(i, src)
	}

	wg.Wait()

	total := 0
	for _, b := range buckets {
		total += len(b)
	}
	out := make([]sdk.MarketItem, 0, total)
	for _, b := range buckets {
		out = append(out, b...)
	}
	return out
}

func (m *DefaultMarket) fetchRemoteFeed(ctx context.Context, src sdk.MarketSource) ([]sdk.MarketItem, error) {
	reqCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		reqCtx, cancel = context.WithTimeout(ctx, defaultHTTPTimeout)
		defer cancel()
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, src.URL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Owl-Marketplace/0.2")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("remote feed %q returned http %d", src.Name, resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxFeedBodyBytes))
	if err != nil {
		return nil, err
	}

	parsed, err := decodeMarketFeedJSON(raw)
	if err != nil {
		return nil, err
	}

	valid := make([]sdk.MarketItem, 0, len(parsed))
	for _, item := range parsed {
		normalized, ok := normalizeRemoteItem(item, src)
		if !ok {
			continue
		}
		valid = append(valid, normalized)
	}
	return valid, nil
}

func decodeMarketFeedJSON(raw []byte) ([]sdk.MarketItem, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}

	if trimmed[0] == '[' {
		var list []sdk.MarketItem
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, fmt.Errorf("decode market item array: %w", err)
		}
		return list, nil
	}

	var envelope struct {
		Items []sdk.MarketItem `json:"items"`
	}
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return nil, fmt.Errorf("decode market feed envelope: %w", err)
	}
	return envelope.Items, nil
}

func normalizeRemoteItem(in sdk.MarketItem, src sdk.MarketSource) (sdk.MarketItem, bool) {
	item := cloneMarketItem(in)
	item.Kind = strings.ToLower(strings.TrimSpace(item.Kind))
	item.Name = strings.TrimSpace(item.Name)
	item.DisplayName = strings.TrimSpace(item.DisplayName)
	item.Description = strings.TrimSpace(item.Description)
	item.ID = strings.TrimSpace(item.ID)
	item.SourceID = src.ID
	item.SourceName = src.Name

	if item.Name == "" {
		if item.SkillTemplate != nil && strings.TrimSpace(item.SkillTemplate.Slug) != "" {
			item.Name = strings.TrimSpace(item.SkillTemplate.Slug)
		} else if item.MCPTemplate != nil && strings.TrimSpace(item.MCPTemplate.Name) != "" {
			item.Name = strings.TrimSpace(item.MCPTemplate.Name)
		}
	}
	if item.Name == "" {
		return sdk.MarketItem{}, false
	}
	if item.DisplayName == "" {
		item.DisplayName = item.Name
	}
	if item.ID == "" {
		item.ID = fmt.Sprintf("%s:%s:%s", src.ID, item.Kind, item.Name)
	}

	switch item.Kind {
	case "skill":
		if item.SkillTemplate == nil || strings.TrimSpace(item.SkillTemplate.Content) == "" {
			return sdk.MarketItem{}, false
		}
		if strings.TrimSpace(item.SkillTemplate.Slug) == "" {
			item.SkillTemplate.Slug = item.Name
		}
	case "mcp":
		if item.MCPTemplate == nil {
			return sdk.MarketItem{}, false
		}
		item.MCPTemplate.Transport = strings.ToLower(strings.TrimSpace(item.MCPTemplate.Transport))
		if item.MCPTemplate.Name == "" {
			item.MCPTemplate.Name = item.Name
		}
		switch item.MCPTemplate.Transport {
		case "stdio":
			if strings.TrimSpace(item.MCPTemplate.Command) == "" {
				return sdk.MarketItem{}, false
			}
		case "http", "sse":
			if strings.TrimSpace(item.MCPTemplate.URL) == "" {
				return sdk.MarketItem{}, false
			}
		default:
			return sdk.MarketItem{}, false
		}
		item.MCPTemplate.RiskLevel = normalizeMarketRiskLevel(item.MCPTemplate.RiskLevel)
	default:
		return sdk.MarketItem{}, false
	}

	return item, true
}

func normalizeMarketRiskLevel(r sdk.RiskLevel) sdk.RiskLevel {
	switch strings.TrimSpace(string(r)) {
	case string(sdk.RiskL1Auto), "L1_auto", "l1", "l1_auto":
		return sdk.RiskL1Auto
	case string(sdk.RiskL3Always), "L3_always", "l3", "l3_always":
		return sdk.RiskL3Always
	default:
		return sdk.RiskL2Session
	}
}

func tokenizeQuery(raw string) []string {
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(raw)))
	if len(fields) == 0 {
		return nil
	}
	return fields
}

func matchesQueryTokens(item sdk.MarketItem, tokens []string) bool {
	var b strings.Builder
	b.WriteString(strings.ToLower(item.ID))
	b.WriteByte(' ')
	b.WriteString(strings.ToLower(item.Name))
	b.WriteByte(' ')
	b.WriteString(strings.ToLower(item.DisplayName))
	b.WriteByte(' ')
	b.WriteString(strings.ToLower(item.Description))
	b.WriteByte(' ')
	b.WriteString(strings.ToLower(item.Author))
	for _, tag := range item.Tags {
		b.WriteByte(' ')
		b.WriteString(strings.ToLower(tag))
	}
	if item.MCPTemplate != nil {
		b.WriteByte(' ')
		b.WriteString(strings.ToLower(item.MCPTemplate.Command))
		b.WriteByte(' ')
		b.WriteString(strings.ToLower(item.MCPTemplate.RequiresBin))
	}
	if item.SkillTemplate != nil {
		b.WriteByte(' ')
		b.WriteString(strings.ToLower(item.SkillTemplate.Slug))
	}
	haystack := b.String()

	for _, tok := range tokens {
		if !strings.Contains(haystack, tok) {
			return false
		}
	}
	return true
}
