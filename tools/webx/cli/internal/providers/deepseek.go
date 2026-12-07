package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/what1f/ls-skills/tools/webx/cli/internal/config"
)

const (
	defaultDeepSeekOrigin = "https://api.deepseek.com"
	deepseekMaxQueryRunes = 128
	deepseekMaxURLChars   = 8192
)

// DeepSeekProvider implements DeepSeek's Search and Fetch tools API (/v1/tools/search & /v1/tools/fetch).
type DeepSeekProvider struct {
	Client *http.Client
	Origin string
}

func (p *DeepSeekProvider) ID() string { return "deepseek" }

func (p *DeepSeekProvider) origin() string {
	if p.Origin != "" {
		return strings.TrimRight(p.Origin, "/")
	}
	return defaultDeepSeekOrigin
}

func buildDeepSeekQuery(req SearchRequest) string {
	var ops []string
	if len(req.Domains) == 1 {
		ops = append(ops, "site:"+req.Domains[0])
	} else if len(req.Domains) > 1 {
		parts := make([]string, len(req.Domains))
		for i, d := range req.Domains {
			parts[i] = "site:" + d
		}
		ops = append(ops, "("+strings.Join(parts, " OR ")+")")
	}
	for _, d := range req.ExcludeDomains {
		ops = append(ops, "-site:"+d)
	}
	if after := recencyToISODate(req.Recency); after != "" {
		ops = append(ops, "after:"+after)
	}

	text := strings.Join(strings.Fields(strings.TrimSpace(req.Query)), " ")
	opsText := strings.Join(ops, " ")
	textRunes := []rune(text)
	opsRunes := []rune(opsText)

	budget := deepseekMaxQueryRunes
	if len(opsRunes) > 0 {
		budget -= len(opsRunes) + 1
	}
	if budget < min(16, len(textRunes)) {
		opsText = ""
		budget = deepseekMaxQueryRunes
	}
	if len(textRunes) > budget {
		text = strings.TrimSpace(string(textRunes[:budget]))
	}
	if opsText != "" {
		return strings.TrimSpace(text + " " + opsText)
	}
	return text
}

func deepSeekStatusError(status int, hdr http.Header, body []byte) error {
	switch status {
	case 401:
		return &ProviderError{Provider: "deepseek", Status: 401, Message: "invalid API key"}
	case 402:
		return &ProviderError{Provider: "deepseek", Status: 402, Message: "insufficient DeepSeek balance"}
	case 429:
		return &ProviderError{Provider: "deepseek", Status: 429, Message: "rate limited", RetryAfter: parseRetryAfter(hdr)}
	default:
		return httpStatusError("deepseek", status, hdr, body)
	}
}

func (p *DeepSeekProvider) Search(ctx context.Context, cfg *config.Config, req SearchRequest) (*SearchResult, error) {
	key := strings.TrimSpace(cfg.Provider("deepseek").APIKey)
	if key == "" {
		return nil, &ProviderError{Provider: "deepseek", Status: 401, Message: "WEBX_DEEPSEEK_API_KEY is not set"}
	}
	q := buildDeepSeekQuery(req)
	if q == "" {
		return nil, &ProviderError{Provider: "deepseek", Message: "empty query"}
	}
	rawReq, _ := json.Marshal(map[string]any{
		"query":        q,
		"count":        min(max(req.Limit, 1), 50),
		"need_content": false,
	})
	status, hdr, body, err := doRequest(ctx, p.Client, "deepseek", http.MethodPost, p.origin()+"/v1/tools/search", map[string]string{
		"Content-Type":  "application/json",
		"Accept":        "application/json",
		"Authorization": "Bearer " + key,
	}, rawReq)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, deepSeekStatusError(status, hdr, body)
	}

	var parsed struct {
		Results []struct {
			Title    string `json:"title"`
			SiteName string `json:"site_name"`
			URL      string `json:"url"`
			Summary  string `json:"summary"`
			Snippet  string `json:"snippet"`
			Date     string `json:"date"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, &ProviderError{Provider: "deepseek", Message: "invalid JSON response"}
	}
	hits := make([]Hit, 0, len(parsed.Results))
	for _, r := range parsed.Results {
		u := validHTTPURL(r.URL)
		if u == "" {
			continue
		}
		title := strings.TrimSpace(r.Title)
		if title == "" {
			title = strings.TrimSpace(r.SiteName)
		}
		if title == "" {
			title = u
		}
		snip := r.Summary
		if strings.TrimSpace(snip) == "" {
			snip = r.Snippet
		}
		hits = append(hits, Hit{
			Title:       title,
			URL:         u,
			Snippet:     truncateSnippet(snip, 800),
			PublishedAt: normalizeDateTag(r.Date),
			Sources:     []string{"deepseek"},
		})
	}
	return &SearchResult{Provider: "deepseek", Hits: hits}, nil
}

func (p *DeepSeekProvider) Fetch(ctx context.Context, cfg *config.Config, req FetchRequest) (*FetchResult, error) {
	key := strings.TrimSpace(cfg.Provider("deepseek").APIKey)
	if key == "" {
		return nil, &ProviderError{Provider: "deepseek", Status: 401, Message: "WEBX_DEEPSEEK_API_KEY is not set"}
	}
	if len(req.URL) > deepseekMaxURLChars {
		return nil, &ProviderError{Provider: "deepseek", Message: "URL exceeds 8192 characters"}
	}
	u, err := url.Parse(req.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, &ProviderError{Provider: "deepseek", Message: "invalid URL"}
	}
	if u.User != nil {
		return nil, &ProviderError{Provider: "deepseek", Message: "URLs with credentials are not allowed"}
	}

	rawReq, _ := json.Marshal(map[string]any{"url": req.URL})
	status, hdr, body, err := doRequest(ctx, p.Client, "deepseek", http.MethodPost, p.origin()+"/v1/tools/fetch", map[string]string{
		"Content-Type":  "application/json",
		"Accept":        "application/json",
		"Authorization": "Bearer " + key,
	}, rawReq)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, deepSeekStatusError(status, hdr, body)
	}

	var parsed struct {
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, &ProviderError{Provider: "deepseek", Message: "invalid JSON response"}
	}
	content := strings.TrimSpace(parsed.Content)
	if content == "" {
		return nil, &ProviderError{Provider: "deepseek", Message: "empty fetch content"}
	}
	return &FetchResult{
		Provider: "deepseek",
		Title:    strings.TrimSpace(parsed.Title),
		FinalURL: req.URL,
		Content:  content,
	}, nil
}
