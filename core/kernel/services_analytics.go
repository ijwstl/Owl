package kernel

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/owl-agent/owl/core/session"
)

// ModelUsageStat aggregates token and latency consumption for a single (provider, model) pair.
type ModelUsageStat struct {
	ProviderID      string  `json:"provider_id"`
	Model           string  `json:"model"`
	Requests        int     `json:"requests"`
	PromptTokens    int64   `json:"prompt_tokens"`
	CachedTokens    int64   `json:"cached_tokens"`
	OutputTokens    int64   `json:"output_tokens"`
	TotalTokens     int64   `json:"total_tokens"`
	CacheHitRate    float64 `json:"cache_hit_rate"`
	AvgTokensPerSec float64 `json:"avg_tokens_per_sec"`
	AvgFirstTokenMs int64   `json:"avg_first_token_ms"`
}

// ProviderUsageStat aggregates consumption by provider ID.
type ProviderUsageStat struct {
	ProviderID   string  `json:"provider_id"`
	Requests     int     `json:"requests"`
	PromptTokens int64   `json:"prompt_tokens"`
	CachedTokens int64   `json:"cached_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	TotalTokens  int64   `json:"total_tokens"`
	CacheHitRate float64 `json:"cache_hit_rate"`
}

// DailyUsagePoint represents a single calendar day's token usage for trend charts.
type DailyUsagePoint struct {
	Date         string `json:"date"`
	Requests     int    `json:"requests"`
	PromptTokens int64  `json:"prompt_tokens"`
	CachedTokens int64  `json:"cached_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	TotalTokens  int64  `json:"total_tokens"`
}

// WorkspaceUsageStat aggregates token consumption per project workspace (or direct chats).
type WorkspaceUsageStat struct {
	WorkspaceID   string `json:"workspace_id"`
	WorkspaceName string `json:"workspace_name"`
	Sessions      int    `json:"sessions"`
	Requests      int    `json:"requests"`
	PromptTokens  int64  `json:"prompt_tokens"`
	OutputTokens  int64  `json:"output_tokens"`
	TotalTokens   int64  `json:"total_tokens"`
}

// UsageSummary is the complete analytics payload powering Owl's built-in Usage Statistics panel.
type UsageSummary struct {
	Range             string               `json:"range"` // "today" | "7d" | "30d" | "all"
	GeneratedAt       int64                `json:"generated_at"`
	TotalRequests     int                  `json:"total_requests"`
	TotalPromptTokens int64                `json:"total_prompt_tokens"`
	TotalCachedTokens int64                `json:"total_cached_tokens"`
	TotalOutputTokens int64                `json:"total_output_tokens"`
	TotalTokens       int64                `json:"total_tokens"`
	CacheHitRate      float64              `json:"cache_hit_rate"`
	AvgTokensPerSec   float64              `json:"avg_tokens_per_sec"`
	AvgFirstTokenMs   int64                `json:"avg_first_token_ms"`
	TotalSessions     int                  `json:"total_sessions"`
	ActiveSessions    int                  `json:"active_sessions"`
	RunningSessions   int                  `json:"running_sessions"`
	PendingApprovals  int                  `json:"pending_approvals"`
	EnabledSchedules  int                  `json:"enabled_schedules"`
	ByModel           []ModelUsageStat     `json:"by_model"`
	ByProvider        []ProviderUsageStat  `json:"by_provider"`
	Daily             []DailyUsagePoint    `json:"daily"`
	ByWorkspace       []WorkspaceUsageStat `json:"by_workspace"`
}

// TraySessionItem summarizes a recent root session for the system tray popover activity tab.
type TraySessionItem struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	Status        string `json:"status"`
	WorkspaceName string `json:"workspace_name,omitempty"`
	UpdatedAt     int64  `json:"updated_at"`
}

// TraySnapshot provides real-time metrics for the macOS/Windows/Linux system tray popover.
type TraySnapshot struct {
	AppName            string            `json:"app_name"`
	TodayTokens        int64             `json:"today_tokens"`
	TodayPromptTokens  int64             `json:"today_prompt_tokens"`
	TodayOutputTokens  int64             `json:"today_output_tokens"`
	TotalTokens        int64             `json:"total_tokens"`
	TodayRequests      int               `json:"today_requests"`
	CacheHitRate       float64           `json:"cache_hit_rate"`
	AvgTokensPerSec    float64           `json:"avg_tokens_per_sec"`
	TotalSessions      int               `json:"total_sessions"`
	RunningSessions    int               `json:"running_sessions"`
	PendingApprovals   int               `json:"pending_approvals"`
	EnabledSchedules   int               `json:"enabled_schedules"`
	RunningJobs        int               `json:"running_jobs"`
	ConnectedMCPCount  int               `json:"connected_mcp_count"`
	TotalMCPCount      int               `json:"total_mcp_count"`
	EnabledSkillsCount int               `json:"enabled_skills_count"`
	WorkspaceCount     int               `json:"workspace_count"`
	DailyTrend         []DailyUsagePoint `json:"daily_trend,omitempty"`
	RecentSessions     []TraySessionItem `json:"recent_sessions,omitempty"`
}

// AnalyticsService aggregates model, token, cache, speed, and session usage statistics directly from SQLite.
type AnalyticsService struct {
	k *Kernel
}

// NewAnalyticsService creates an AnalyticsService bound to k.
func NewAnalyticsService(k *Kernel) *AnalyticsService {
	return &AnalyticsService{k: k}
}

func resolveRangeStartMs(rangeStr string, now time.Time) (string, int64) {
	switch strings.ToLower(strings.TrimSpace(rangeStr)) {
	case "today":
		y, m, d := now.Date()
		start := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
		return "today", start.UnixMilli()
	case "7d":
		y, m, d := now.AddDate(0, 0, -6).Date()
		start := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
		return "7d", start.UnixMilli()
	case "30d":
		y, m, d := now.AddDate(0, 0, -29).Date()
		start := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
		return "30d", start.UnixMilli()
	default:
		return "all", 0
	}
}

// GetUsageSummary computes live model & token consumption statistics for rangeStr ("today"|"7d"|"30d"|"all").
func (s *AnalyticsService) GetUsageSummary(ctx context.Context, rangeStr string) (*UsageSummary, error) {
	ctx = defaultCtx(ctx)
	now := time.Now()
	normRange, sinceMs := resolveRangeStartMs(rangeStr, now)

	summary := &UsageSummary{
		Range:       normRange,
		GeneratedAt: now.UnixMilli(),
		ByModel:     []ModelUsageStat{},
		ByProvider:  []ProviderUsageStat{},
		Daily:       []DailyUsagePoint{},
		ByWorkspace: []WorkspaceUsageStat{},
	}

	if s.k == nil || s.k.DB == nil {
		return summary, nil
	}

	// 1. Live operational counters (sessions, running, pending approvals, enabled schedules).
	_ = s.k.DB.Reader().QueryRowContext(ctx, `
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN status = 'running' THEN 1 ELSE 0 END), 0)
		FROM sessions
		WHERE parent_session_id IS NULL OR parent_session_id = ''
	`).Scan(&summary.TotalSessions, &summary.RunningSessions)

	_ = s.k.DB.Reader().QueryRowContext(ctx, `
		SELECT COUNT(*) FROM approvals WHERE status = 'pending'
	`).Scan(&summary.PendingApprovals)

	_ = s.k.DB.Reader().QueryRowContext(ctx, `
		SELECT COUNT(*) FROM scheduled_tasks WHERE enabled = 1
	`).Scan(&summary.EnabledSchedules)

	// 2. Load workspace names for clean labels.
	wsNames := make(map[string]string)
	if wsRows, err := s.k.DB.Reader().QueryContext(ctx, `SELECT id, name FROM workspaces`); err == nil {
		for wsRows.Next() {
			var id, name string
			if wsRows.Scan(&id, &name) == nil {
				wsNames[id] = name
			}
		}
		_ = wsRows.Close()
	}

	// 3. Scan assistant_message events in range (including child subagent turns mapped to their workspace).
	rows, err := s.k.DB.Reader().QueryContext(ctx, `
		SELECT e.session_id, COALESCE(s.workspace_id, ''), e.payload_json, e.created_at
		FROM session_events e
		LEFT JOIN sessions s ON s.id = e.session_id
		WHERE e.event_type = 'assistant_message'
		  AND (? = 0 OR e.created_at >= ?)
		ORDER BY e.created_at ASC
	`, sinceMs, sinceMs)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	type modelAcc struct {
		stat     ModelUsageStat
		tpsSum   float64
		tpsCount int
		ttftSum  int64
		ttftCnt  int
	}
	type wsAcc struct {
		stat       WorkspaceUsageStat
		sessionSet map[string]struct{}
	}

	modelMap := make(map[string]*modelAcc)
	providerMap := make(map[string]*ProviderUsageStat)
	dailyMap := make(map[string]*DailyUsagePoint)
	wsMap := make(map[string]*wsAcc)
	activeSessionSet := make(map[string]struct{})

	// Pre-populate continuous calendar buckets for 7d / 30d / today so charts have zero missing days.
	switch normRange {
	case "today":
		d := now.Format(dailyDateLayout)
		dailyMap[d] = &DailyUsagePoint{Date: d}
	case "7d":
		for i := 6; i >= 0; i-- {
			d := now.AddDate(0, 0, -i).Format(dailyDateLayout)
			dailyMap[d] = &DailyUsagePoint{Date: d}
		}
	case "30d":
		for i := 29; i >= 0; i-- {
			d := now.AddDate(0, 0, -i).Format(dailyDateLayout)
			dailyMap[d] = &DailyUsagePoint{Date: d}
		}
	}

	var (
		globalTPSSum   float64
		globalTPSCount int
		globalTTFTSum  int64
		globalTTFTCnt  int
	)

	for rows.Next() {
		var (
			sid       string
			wsID      sql.NullString
			raw       string
			createdAt int64
		)
		if scanErr := rows.Scan(&sid, &wsID, &raw, &createdAt); scanErr != nil {
			continue
		}
		var p session.AssistantMessagePayload
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			continue
		}
		promptTok := int64(p.PromptTokens)
		cachedTok := int64(p.CachedPromptTokens)
		outputTok := int64(p.OutputTokens)
		totalTok := promptTok + outputTok
		if totalTok == 0 && strings.TrimSpace(p.Model) == "" && strings.TrimSpace(p.Content) == "" {
			continue
		}

		activeSessionSet[sid] = struct{}{}
		summary.TotalRequests++
		summary.TotalPromptTokens += promptTok
		summary.TotalCachedTokens += cachedTok
		summary.TotalOutputTokens += outputTok
		summary.TotalTokens += totalTok

		if p.TokensPerSec > 0 {
			globalTPSSum += p.TokensPerSec
			globalTPSCount++
		}
		if p.FirstTokenMs > 0 {
			globalTTFTSum += p.FirstTokenMs
			globalTTFTCnt++
		}

		provID := strings.TrimSpace(p.ProviderID)
		if provID == "" {
			provID = "default"
		}
		modelName := strings.TrimSpace(p.Model)
		if modelName == "" {
			modelName = "unknown"
		}

		mKey := provID + "|" + modelName
		ma, ok := modelMap[mKey]
		if !ok {
			ma = &modelAcc{
				stat: ModelUsageStat{
					ProviderID: provID,
					Model:      modelName,
				},
			}
			modelMap[mKey] = ma
		}
		ma.stat.Requests++
		ma.stat.PromptTokens += promptTok
		ma.stat.CachedTokens += cachedTok
		ma.stat.OutputTokens += outputTok
		ma.stat.TotalTokens += totalTok
		if p.TokensPerSec > 0 {
			ma.tpsSum += p.TokensPerSec
			ma.tpsCount++
		}
		if p.FirstTokenMs > 0 {
			ma.ttftSum += p.FirstTokenMs
			ma.ttftCnt++
		}

		pa, ok := providerMap[provID]
		if !ok {
			pa = &ProviderUsageStat{ProviderID: provID}
			providerMap[provID] = pa
		}
		pa.Requests++
		pa.PromptTokens += promptTok
		pa.CachedTokens += cachedTok
		pa.OutputTokens += outputTok
		pa.TotalTokens += totalTok

		dayKey := time.UnixMilli(createdAt).In(now.Location()).Format(dailyDateLayout)
		dp, ok := dailyMap[dayKey]
		if !ok {
			dp = &DailyUsagePoint{Date: dayKey}
			dailyMap[dayKey] = dp
		}
		dp.Requests++
		dp.PromptTokens += promptTok
		dp.CachedTokens += cachedTok
		dp.OutputTokens += outputTok
		dp.TotalTokens += totalTok

		wsKey := strings.TrimSpace(wsID.String)
		wa, ok := wsMap[wsKey]
		if !ok {
			wsLabel := wsNames[wsKey]
			if wsKey == "" {
				wsLabel = ""
			} else if wsLabel == "" {
				wsLabel = wsKey
			}
			wa = &wsAcc{
				stat: WorkspaceUsageStat{
					WorkspaceID:   wsKey,
					WorkspaceName: wsLabel,
				},
				sessionSet: make(map[string]struct{}),
			}
			wsMap[wsKey] = wa
		}
		wa.sessionSet[sid] = struct{}{}
		wa.stat.Requests++
		wa.stat.PromptTokens += promptTok
		wa.stat.OutputTokens += outputTok
		wa.stat.TotalTokens += totalTok
	}

	summary.ActiveSessions = len(activeSessionSet)
	if summary.TotalPromptTokens > 0 {
		summary.CacheHitRate = clampRatio(float64(summary.TotalCachedTokens) / float64(summary.TotalPromptTokens))
	}
	if globalTPSCount > 0 {
		summary.AvgTokensPerSec = math.Round((globalTPSSum/float64(globalTPSCount))*10) / 10
	}
	if globalTTFTCnt > 0 {
		summary.AvgFirstTokenMs = globalTTFTSum / int64(globalTTFTCnt)
	}

	for _, ma := range modelMap {
		if ma.stat.PromptTokens > 0 {
			ma.stat.CacheHitRate = clampRatio(float64(ma.stat.CachedTokens) / float64(ma.stat.PromptTokens))
		}
		if ma.tpsCount > 0 {
			ma.stat.AvgTokensPerSec = math.Round((ma.tpsSum/float64(ma.tpsCount))*10) / 10
		}
		if ma.ttftCnt > 0 {
			ma.stat.AvgFirstTokenMs = ma.ttftSum / int64(ma.ttftCnt)
		}
		summary.ByModel = append(summary.ByModel, ma.stat)
	}
	sort.Slice(summary.ByModel, func(i, j int) bool {
		if summary.ByModel[i].TotalTokens != summary.ByModel[j].TotalTokens {
			return summary.ByModel[i].TotalTokens > summary.ByModel[j].TotalTokens
		}
		return summary.ByModel[i].Requests > summary.ByModel[j].Requests
	})

	for _, pa := range providerMap {
		if pa.PromptTokens > 0 {
			pa.CacheHitRate = clampRatio(float64(pa.CachedTokens) / float64(pa.PromptTokens))
		}
		summary.ByProvider = append(summary.ByProvider, *pa)
	}
	sort.Slice(summary.ByProvider, func(i, j int) bool {
		return summary.ByProvider[i].TotalTokens > summary.ByProvider[j].TotalTokens
	})

	for _, dp := range dailyMap {
		summary.Daily = append(summary.Daily, *dp)
	}
	sort.Slice(summary.Daily, func(i, j int) bool {
		return summary.Daily[i].Date < summary.Daily[j].Date
	})

	for _, wa := range wsMap {
		wa.stat.Sessions = len(wa.sessionSet)
		summary.ByWorkspace = append(summary.ByWorkspace, wa.stat)
	}
	sort.Slice(summary.ByWorkspace, func(i, j int) bool {
		return summary.ByWorkspace[i].TotalTokens > summary.ByWorkspace[j].TotalTokens
	})

	return summary, nil
}

// GetTraySnapshot returns a lightweight metrics snapshot for the native macOS/Windows/Linux system tray popover.
func (s *AnalyticsService) GetTraySnapshot(ctx context.Context) (*TraySnapshot, error) {
	ctx = defaultCtx(ctx)
	today, err := s.GetUsageSummary(ctx, "today")
	if err != nil {
		return nil, err
	}
	week, err := s.GetUsageSummary(ctx, "7d")
	if err != nil {
		return nil, err
	}
	all, err := s.GetUsageSummary(ctx, "all")
	if err != nil {
		return nil, err
	}

	appName := "Owl"
	if s.k.Config != nil {
		if cfg := s.k.Config.Current(); cfg != nil && strings.TrimSpace(cfg.AppName) != "" {
			appName = cfg.AppName
		}
	}

	wsNames := make(map[string]string)
	wsCount := 0
	if s.k.Workspaces != nil {
		if wsList, werr := s.k.Workspaces.List(ctx); werr == nil {
			wsCount = len(wsList)
			for _, ws := range wsList {
				wsNames[ws.ID] = ws.Name
			}
		}
	}

	runningJobs := 0
	if s.k.Jobs != nil {
		if jobList, jerr := s.k.Jobs.ListBySession(ctx, ""); jerr == nil {
			for _, j := range jobList {
				if j.Status == "running" {
					runningJobs++
				}
			}
		}
	}

	connectedMCP := 0
	totalMCP := 0
	if s.k.MCP != nil {
		if servers, merr := s.k.MCP.ListServers(ctx, "", ""); merr == nil {
			totalMCP = len(servers)
			for _, srv := range servers {
				if srv.Status == "connected" {
					connectedMCP++
				}
			}
		}
	}

	enabledSkills := 0
	if s.k.Skills != nil {
		if skills, serr := s.k.Skills.ListSkills(ctx, "global", ""); serr == nil {
			for _, sk := range skills {
				if sk.Enabled {
					enabledSkills++
				}
			}
		}
	}

	recent := make([]TraySessionItem, 0, 5)
	if s.k.Sessions != nil {
		if list, lerr := s.k.Sessions.ListSessions(ctx, session.ListSessionsFilter{
			IncludeSubagents: false,
			Limit:            5,
		}); lerr == nil {
			for _, sess := range list {
				recent = append(recent, TraySessionItem{
					ID:            sess.ID,
					Title:         sess.Title,
					Status:        string(sess.Status),
					WorkspaceName: wsNames[sess.WorkspaceID],
					UpdatedAt:     sess.UpdatedAt,
				})
			}
		}
	}

	cacheRate := today.CacheHitRate
	if today.TotalPromptTokens == 0 {
		cacheRate = all.CacheHitRate
	}
	avgTps := today.AvgTokensPerSec
	if avgTps == 0 {
		avgTps = all.AvgTokensPerSec
	}

	return &TraySnapshot{
		AppName:            appName,
		TodayTokens:        today.TotalTokens,
		TodayPromptTokens:  today.TotalPromptTokens,
		TodayOutputTokens:  today.TotalOutputTokens,
		TotalTokens:        all.TotalTokens,
		TodayRequests:      today.TotalRequests,
		CacheHitRate:       cacheRate,
		AvgTokensPerSec:    avgTps,
		TotalSessions:      all.TotalSessions,
		RunningSessions:    all.RunningSessions,
		PendingApprovals:   all.PendingApprovals,
		EnabledSchedules:   all.EnabledSchedules,
		RunningJobs:        runningJobs,
		ConnectedMCPCount:  connectedMCP,
		TotalMCPCount:      totalMCP,
		EnabledSkillsCount: enabledSkills,
		WorkspaceCount:     wsCount,
		DailyTrend:         week.Daily,
		RecentSessions:     recent,
	}, nil
}

func clampRatio(r float64) float64 {
	if r < 0 {
		return 0
	}
	if r > 1 {
		return 1
	}
	return math.Round(r*1000) / 1000
}
