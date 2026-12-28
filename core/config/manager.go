package config

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/owl-agent/owl/pkg/sdk"
)

// Options configures the Manager's 5-stage configuration pipeline.
type Options struct {
	BrandLoader  sdk.ConfigLoader
	EnvLoader    sdk.ConfigLoader
	LocalLoader  sdk.ConfigLoader
	RemoteLoader sdk.ConfigLoader // Defaults to NoopRemoteConfigLoader
	LocalPath    string           // Target JSON file for persisted user updates
}

// Subscriber receives live EffectiveConfig snapshots whenever settings are updated.
type Subscriber func(cfg *EffectiveConfig)

// Manager orchestrates ordered config loading, lock enforcement, atomic live reads,
// and real-time subscriber notifications.
type Manager struct {
	opts Options

	mu          sync.Mutex
	current     atomic.Pointer[EffectiveConfig]
	localData   map[string]any
	lockedVals  map[string]any // Authoritative locked values from brand / remote
	lockedSet   map[string]struct{}
	subscribers map[int]Subscriber
	nextSubID   int
}

// NewManager creates a Manager with default loaders for omitted pipeline stages.
func NewManager(opts Options) *Manager {
	if opts.EnvLoader == nil {
		opts.EnvLoader = NewEnvConfigLoader()
	}
	if opts.LocalLoader == nil {
		opts.LocalLoader = NewLocalFileConfigLoader(opts.LocalPath)
	}
	if opts.RemoteLoader == nil {
		opts.RemoteLoader = NewNoopRemoteConfigLoader()
	}
	m := &Manager{
		opts:        opts,
		localData:   map[string]any{},
		lockedVals:  map[string]any{},
		lockedSet:   map[string]struct{}{},
		subscribers: map[int]Subscriber{},
	}
	m.current.Store(DefaultEffectiveConfig())
	return m
}

// Load runs the full 5-stage pipeline:
// BrandEmbedded -> Env -> LocalFile -> Remote(stub) -> LockPolicyEnforcer.
func (m *Manager) Load(ctx context.Context) (*EffectiveConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	baseMap, err := structToMap(DefaultEffectiveConfig())
	if err != nil {
		return nil, err
	}

	lockedSet := map[string]struct{}{}
	authoritative := map[string]any{}

	// Stage 1: Brand embedded defaults & enterprise locks.
	if m.opts.BrandLoader != nil {
		patch, err := m.opts.BrandLoader.Load(ctx)
		if err != nil {
			return nil, fmt.Errorf("load %s: %w", m.opts.BrandLoader.Name(), err)
		}
		if patch != nil {
			deepMerge(baseMap, patch.Data)
			deepMerge(authoritative, patch.Data)
			for _, p := range patch.LockedPaths {
				lockedSet[p] = struct{}{}
			}
		}
	}

	// Stage 2: Environment variables.
	if m.opts.EnvLoader != nil {
		patch, err := m.opts.EnvLoader.Load(ctx)
		if err != nil {
			return nil, fmt.Errorf("load %s: %w", m.opts.EnvLoader.Name(), err)
		}
		if patch != nil {
			deepMerge(baseMap, patch.Data)
		}
	}

	// Stage 3: Local user config file.
	localData := map[string]any{}
	if m.opts.LocalLoader != nil {
		patch, err := m.opts.LocalLoader.Load(ctx)
		if err != nil {
			return nil, fmt.Errorf("load %s: %w", m.opts.LocalLoader.Name(), err)
		}
		if patch != nil && patch.Data != nil {
			localData = cloneMap(patch.Data)
			deepMerge(baseMap, localData)
		}
	}

	// Stage 4: Remote policy loader (v1.0 NoopRemoteConfigLoader stub).
	if m.opts.RemoteLoader != nil {
		patch, err := m.opts.RemoteLoader.Load(ctx)
		if err != nil {
			return nil, fmt.Errorf("load %s: %w", m.opts.RemoteLoader.Name(), err)
		}
		if patch != nil {
			deepMerge(baseMap, patch.Data)
			deepMerge(authoritative, patch.Data)
			for _, p := range patch.LockedPaths {
				lockedSet[p] = struct{}{}
			}
		}
	}

	// Stage 5: LockPolicyEnforcer — re-apply authoritative values for every locked path.
	lockedPaths := make([]string, 0, len(lockedSet))
	for p := range lockedSet {
		lockedPaths = append(lockedPaths, p)
	}
	sort.Strings(lockedPaths)

	lockedVals := map[string]any{}
	for _, path := range lockedPaths {
		if val, ok := getNested(authoritative, path); ok {
			setNested(baseMap, path, cloneAny(val))
			lockedVals[path] = cloneAny(val)
		}
	}
	baseMap["locked_paths"] = lockedPaths

	eff, err := mapToEffectiveConfig(baseMap)
	if err != nil {
		return nil, err
	}

	m.localData = localData
	m.lockedSet = lockedSet
	m.lockedVals = lockedVals
	m.current.Store(eff)
	m.notifyLocked(eff)
	return eff.Clone(), nil
}

// Current returns a lock-free pointer to the latest EffectiveConfig snapshot.
// Callers must treat the returned struct as read-only.
func (m *Manager) Current() *EffectiveConfig {
	return m.current.Load()
}

// Subscribe registers a hot-reload listener and returns an unsubscribe function.
func (m *Manager) Subscribe(fn Subscriber) func() {
	m.mu.Lock()
	id := m.nextSubID
	m.nextSubID++
	m.subscribers[id] = fn
	m.mu.Unlock()

	return func() {
		m.mu.Lock()
		delete(m.subscribers, id)
		m.mu.Unlock()
	}
}

// Update validates against LockedPaths, merges patch into local config, persists it,
// atomically swaps the live snapshot, and notifies all hot-reload subscribers.
func (m *Manager) Update(_ context.Context, patch map[string]any) (*EffectiveConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	leafPaths := flattenLeafPaths("", patch)
	for _, lp := range leafPaths {
		if m.isPathLockedLocked(lp) {
			return nil, fmt.Errorf("%w: %s", sdk.ErrConfigLocked, lp)
		}
	}

	return m.applyLocalPatchLocked(patch)
}

// EnableModelVision turns on Capabilities.Vision for (providerID, modelID) and persists the
// updated provider configuration atomically. Returns (true, nil) when Vision flipped from false
// to true, or (false, nil) if already enabled, provider not found, or models.providers is locked.
func (m *Manager) EnableModelVision(_ context.Context, providerID, modelID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.isPathLockedLocked("models.providers") {
		return false, nil
	}

	cur := m.current.Load()
	if cur == nil {
		return false, nil
	}
	pid := strings.TrimSpace(providerID)
	mid := strings.TrimSpace(modelID)
	if pid == "" && mid == "" {
		return false, nil
	}

	cloned := cur.Clone()
	pIdx := -1
	if pid != "" {
		for i := range cloned.Models.Providers {
			if cloned.Models.Providers[i].ID == pid {
				pIdx = i
				break
			}
		}
	}
	if pIdx < 0 && mid != "" {
		for i := range cloned.Models.Providers {
			if _, ok := cloned.Models.Providers[i].FindModel(mid); ok {
				pIdx = i
				break
			}
		}
	}
	if pIdx < 0 {
		return false, nil
	}

	prov := &cloned.Models.Providers[pIdx]
	targetModel := mid
	if targetModel == "" {
		targetModel = strings.TrimSpace(prov.DefaultModel)
	}

	changed := false
	if targetModel != "" {
		foundIdx := -1
		for i := range prov.Models {
			if strings.EqualFold(strings.TrimSpace(prov.Models[i].ID), targetModel) {
				foundIdx = i
				break
			}
		}
		if foundIdx >= 0 {
			if prov.Models[foundIdx].Capabilities.Vision {
				return false, nil
			}
			prov.Models[foundIdx].Capabilities.Vision = true
			changed = true
		} else {
			if prov.Capabilities.Vision {
				return false, nil
			}
			prov.Models = append(prov.Models, ModelConfig{
				ID:      targetModel,
				Name:    targetModel,
				Enabled: true,
				Capabilities: sdk.ModelCapabilities{
					Vision:                true,
					MaxContext:            prov.Capabilities.MaxContext,
					MaxOutputTokens:       prov.Capabilities.MaxOutputTokens,
					ThinkingEffort:        prov.Capabilities.ThinkingEffort,
					ThinkingEffortOptions: prov.Capabilities.ThinkingEffortOptions,
				},
			})
			changed = true
		}
	} else {
		if prov.Capabilities.Vision {
			return false, nil
		}
		prov.Capabilities.Vision = true
		changed = true
	}

	if !changed {
		return false, nil
	}

	rawBytes, err := json.Marshal(cloned.Models.Providers)
	if err != nil {
		return false, err
	}
	var providersAny []any
	if err := json.Unmarshal(rawBytes, &providersAny); err != nil {
		return false, err
	}
	if _, err := m.applyLocalPatchLocked(map[string]any{
		"models": map[string]any{
			"providers": providersAny,
		},
	}); err != nil {
		return false, err
	}
	return true, nil
}

func (m *Manager) applyLocalPatchLocked(patch map[string]any) (*EffectiveConfig, error) {
	nextLocal := cloneMap(m.localData)
	deepMerge(nextLocal, patch)

	if m.opts.LocalPath != "" {
		if err := writeJSONAtomic(m.opts.LocalPath, nextLocal); err != nil {
			return nil, err
		}
	}

	// Reconstruct effective snapshot from current + patch + enforced locks.
	effMap, err := structToMap(m.current.Load())
	if err != nil {
		return nil, err
	}
	deepMerge(effMap, patch)

	lockedPaths := make([]string, 0, len(m.lockedSet))
	for p := range m.lockedSet {
		lockedPaths = append(lockedPaths, p)
	}
	sort.Strings(lockedPaths)
	for _, p := range lockedPaths {
		if val, ok := m.lockedVals[p]; ok {
			setNested(effMap, p, cloneAny(val))
		}
	}
	effMap["locked_paths"] = lockedPaths

	eff, err := mapToEffectiveConfig(effMap)
	if err != nil {
		return nil, err
	}

	m.localData = nextLocal
	m.current.Store(eff)
	m.notifyLocked(eff)
	return eff.Clone(), nil
}

func (m *Manager) isPathLockedLocked(target string) bool {
	for locked := range m.lockedSet {
		if target == locked ||
			strings.HasPrefix(target, locked+".") ||
			strings.HasPrefix(locked, target+".") {
			return true
		}
	}
	return false
}

func (m *Manager) notifyLocked(eff *EffectiveConfig) {
	subs := make([]Subscriber, 0, len(m.subscribers))
	for _, fn := range m.subscribers {
		subs = append(subs, fn)
	}
	for _, fn := range subs {
		fn(eff)
	}
}

func writeJSONAtomic(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("write temp config: %w", err)
	}
	return os.Rename(tmp, path)
}

func structToMap(v any) (map[string]any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func mapToEffectiveConfig(m map[string]any) (*EffectiveConfig, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	var cfg EffectiveConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func deepMerge(dst, src map[string]any) {
	for k, v := range src {
		if srcMap, ok := v.(map[string]any); ok {
			if dstMap, exists := dst[k].(map[string]any); exists {
				deepMerge(dstMap, srcMap)
				continue
			}
		}
		dst[k] = cloneAny(v)
	}
}

func cloneMap(src map[string]any) map[string]any {
	if src == nil {
		return map[string]any{}
	}
	raw, _ := json.Marshal(src)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		return map[string]any{}
	}
	return out
}

func cloneAny(v any) any {
	raw, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(raw, &out)
	return out
}

func getNested(m map[string]any, path string) (any, bool) {
	parts := strings.Split(path, ".")
	var cur any = m
	for _, p := range parts {
		cm, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		next, exists := cm[p]
		if !exists {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

func setNested(m map[string]any, path string, val any) {
	parts := strings.Split(path, ".")
	cur := m
	for i := 0; i < len(parts)-1; i++ {
		next, ok := cur[parts[i]].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[parts[i]] = next
		}
		cur = next
	}
	cur[parts[len(parts)-1]] = val
}

func deleteNested(m map[string]any, path string) {
	parts := strings.Split(path, ".")
	cur := m
	for i := 0; i < len(parts)-1; i++ {
		next, ok := cur[parts[i]].(map[string]any)
		if !ok {
			return
		}
		cur = next
	}
	delete(cur, parts[len(parts)-1])
}

func flattenLeafPaths(prefix string, m map[string]any) []string {
	var paths []string
	for k, v := range m {
		full := k
		if prefix != "" {
			full = prefix + "." + k
		}
		if sub, ok := v.(map[string]any); ok && len(sub) > 0 {
			paths = append(paths, flattenLeafPaths(full, sub)...)
		} else {
			paths = append(paths, full)
		}
	}
	sort.Strings(paths)
	return paths
}
