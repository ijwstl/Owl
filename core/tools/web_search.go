package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	defaultAnySearchEndpoint = "https://api.anysearch.com/v1/search"
	defaultWebSearchResults  = 5
	maxWebSearchResults      = 10
	webSearchTimeout         = 20 * time.Second
	maxWebSearchBodyBytes    = 2 * 1024 * 1024
	maxWebSearchSnippetRunes = 800
)

// WebSearchTool provides built-in real-time web search powered by AnySearch.
// It works out-of-the-box with AnySearch's free anonymous tier (no API key required)
// and automatically uses ANYSEARCH_API_KEY when set in the environment for higher free quota.
type WebSearchTool struct {
	cfgMgr   *config.Manager
	endpoint string
}

// NewWebSearchTool constructs the built-in web_search tool backed by AnySearch.
func NewWebSearchTool(cfgMgr *config.Manager) *WebSearchTool {
	ep := strings.TrimSpace(os.Getenv("ANYSEARCH_BASE_URL"))
	if ep == "" {
		ep = defaultAnySearchEndpoint
	}
	return &WebSearchTool{
		cfgMgr:   cfgMgr,
		endpoint: ep,
	}
}

// NewWebSearchToolWithEndpoint constructs a WebSearchTool pointing at a custom endpoint (primarily for testing).
func NewWebSearchToolWithEndpoint(cfgMgr *config.Manager, endpoint string) *WebSearchTool {
	return &WebSearchTool{
		cfgMgr:   cfgMgr,
		endpoint: strings.TrimSpace(endpoint),
	}
}

func (t *WebSearchTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name: "web_search",
		Description: "Search the live web using AnySearch (free built-in web search). " +
			"Returns relevant webpage titles, URLs, and text snippets/excerpts for up-to-date facts, documentation, news, and technical references.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"query": {
					"type": "string",
					"description": "Search query in natural language or keywords."
				},
				"max_results": {
					"type": "integer",
					"description": "Maximum number of results to return (1-10, default 5).",
					"minimum": 1,
					"maximum": 10
				},
				"tag": {
					"type": "string",
					"description": "Optional AnySearch vertical capability tag (for example academic.search or finance.quote)."
				}
			},
			"required": ["query"]
		}`),
	}
}

// AllowedInChat returns true so web_search works in both pure Chat and Project Task sessions.
func (t *WebSearchTool) AllowedInChat() bool { return true }

// EvaluateRisk marks web_search as L1 read-only auto-approved.
func (t *WebSearchTool) EvaluateRisk(_ context.Context, _ sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	var args struct {
		Query string `json:"query"`
	}
	_ = json.Unmarshal(rawArgs, &args)
	summary, _ := json.Marshal(map[string]any{
		"tool":  "web_search",
		"query": strings.TrimSpace(args.Query),
	})
	return sdk.RiskL1Auto, summary, nil
}

type anySearchRequest struct {
	Query      string `json:"query"`
	MaxResults int    `json:"max_results,omitempty"`
	Tag        string `json:"tag,omitempty"`
}

type anySearchResultItem struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Snippet     string `json:"snippet"`
	Content     string `json:"content"`
	PublishedAt string `json:"published_at"`
}

type anySearchResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		Results  []anySearchResultItem `json:"results"`
		Metadata struct {
			TotalResults int   `json:"total_results"`
			SearchTimeMs int64 `json:"search_time_ms"`
		} `json:"metadata"`
	} `json:"data"`
}

func (t *WebSearchTool) Execute(ctx context.Context, _ sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.ToolResult, error) {
	var args struct {
		Query      string `json:"query"`
		MaxResults int    `json:"max_results"`
		Tag        string `json:"tag"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return sdk.ToolResult{
			Content: fmt.Sprintf("web_search: invalid arguments: %v", err),
			IsError: true,
		}, nil
	}

	query := strings.TrimSpace(args.Query)
	if query == "" {
		return sdk.ToolResult{
			Content: "web_search: query must not be empty",
			IsError: true,
		}, nil
	}

	maxResults := args.MaxResults
	if maxResults <= 0 {
		maxResults = defaultWebSearchResults
	}
	if maxResults > maxWebSearchResults {
		maxResults = maxWebSearchResults
	}

	endpoint := t.endpoint
	if endpoint == "" {
		endpoint = defaultAnySearchEndpoint
	}

	reqBody, err := json.Marshal(anySearchRequest{
		Query:      query,
		MaxResults: maxResults,
		Tag:        strings.TrimSpace(args.Tag),
	})
	if err != nil {
		return sdk.ToolResult{}, fmt.Errorf("web_search: marshal request: %w", err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, webSearchTimeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(reqBody))
	if err != nil {
		return sdk.ToolResult{}, fmt.Errorf("web_search: create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("User-Agent", "Owl-Agent/1.0")
	if apiKey := strings.TrimSpace(os.Getenv("ANYSEARCH_API_KEY")); apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}

	client := t.buildHTTPClient()
	resp, err := client.Do(httpReq)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return sdk.ToolResult{}, err
		}
		return sdk.ToolResult{
			Content: fmt.Sprintf("web_search: request failed: %v", err),
			IsError: true,
		}, nil
	}
	defer func() { _ = resp.Body.Close() }()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxWebSearchBodyBytes))
	if err != nil {
		return sdk.ToolResult{
			Content: fmt.Sprintf("web_search: failed to read response: %v", err),
			IsError: true,
		}, nil
	}

	if resp.StatusCode == http.StatusTooManyRequests {
		return sdk.ToolResult{
			Content: "web_search: AnySearch anonymous rate limit reached (HTTP 429). Retry shortly or set ANYSEARCH_API_KEY for the free 1,000/day quota.",
			IsError: true,
		}, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(rawResp))
		if len(msg) > 300 {
			msg = msg[:300] + "…"
		}
		return sdk.ToolResult{
			Content: fmt.Sprintf("web_search: AnySearch returned HTTP %d: %s", resp.StatusCode, msg),
			IsError: true,
		}, nil
	}

	var parsed anySearchResponse
	if err := json.Unmarshal(rawResp, &parsed); err != nil {
		return sdk.ToolResult{
			Content: fmt.Sprintf("web_search: invalid JSON response: %v", err),
			IsError: true,
		}, nil
	}
	if parsed.Code != 0 {
		msg := strings.TrimSpace(parsed.Message)
		if msg == "" {
			msg = fmt.Sprintf("error code %d", parsed.Code)
		}
		return sdk.ToolResult{
			Content: fmt.Sprintf("web_search: AnySearch error (%d): %s", parsed.Code, msg),
			IsError: true,
		}, nil
	}

	results := parsed.Data.Results
	if len(results) == 0 {
		return sdk.ToolResult{
			Content: fmt.Sprintf("No web search results found for %q.", query),
		}, nil
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Web search results for %q (%d results", query, len(results)))
	if parsed.Data.Metadata.SearchTimeMs > 0 {
		sb.WriteString(fmt.Sprintf(", %dms", parsed.Data.Metadata.SearchTimeMs))
	}
	sb.WriteString("):\n\n")

	for i, item := range results {
		title := strings.TrimSpace(item.Title)
		if title == "" {
			title = item.URL
		}
		sb.WriteString(fmt.Sprintf("%d. **%s**\n", i+1, title))
		if u := strings.TrimSpace(item.URL); u != "" {
			sb.WriteString(fmt.Sprintf("   URL: %s\n", u))
		}
		if pub := strings.TrimSpace(item.PublishedAt); pub != "" {
			sb.WriteString(fmt.Sprintf("   Published: %s\n", pub))
		}
		excerpt := strings.TrimSpace(item.Content)
		if excerpt == "" {
			excerpt = strings.TrimSpace(item.Snippet)
		}
		if excerpt != "" {
			excerpt = truncateWebSearchRunes(excerpt, maxWebSearchSnippetRunes)
			sb.WriteString(fmt.Sprintf("   %s\n", excerpt))
		}
		sb.WriteByte('\n')
	}

	return sdk.ToolResult{
		Content: strings.TrimSpace(sb.String()),
	}, nil
}

func (t *WebSearchTool) buildHTTPClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if t.cfgMgr != nil {
		if cfg := t.cfgMgr.Current(); cfg != nil {
			if rawProxy := strings.TrimSpace(cfg.Models.ProxyURL); rawProxy != "" {
				if parsed, err := url.Parse(rawProxy); err == nil && parsed.Scheme != "" && parsed.Host != "" {
					tr.Proxy = http.ProxyURL(parsed)
				}
			}
		}
	}
	return &http.Client{
		Transport: tr,
		Timeout:   webSearchTimeout,
	}
}

func truncateWebSearchRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	if maxRunes <= 1 {
		return "…"
	}
	return string(r[:maxRunes-1]) + "…"
}
