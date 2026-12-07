package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/what1f/ls-skills/tools/webx/cli/internal/config"
)

const defaultFirecrawlOrigin = "https://api.firecrawl.dev"

// FirecrawlProvider implements Firecrawl v2 REST search and scrape (keyed cloud or self-hosted).
type FirecrawlProvider struct {
	Client *http.Client
	Origin string
}

func (p *FirecrawlProvider) ID() string { return "firecrawl" }

func (p *FirecrawlProvider) endpoint(cfg *config.Config, path string) (string, map[string]string, error) {
	pc := cfg.Provider("firecrawl")
	base := strings.TrimRight(strings.TrimSpace(p.Origin), "/")
	if base == "" {
		base = strings.TrimRight(strings.TrimSpace(pc.BaseURL), "/")
	}
	if base == "" {
		base = defaultFirecrawlOrigin
	}
	key := strings.TrimSpace(pc.APIKey)
	if key == "" && base == defaultFirecrawlOrigin {
		return "", nil, &ProviderError{Provider: "firecrawl", Status: 401, Message: "FIRECRAWL_API_KEY or FIRECRAWL_API_URL is not set"}
	}
	hdrs := map[string]string{
		"Content-Type": "application/json",
		"Accept":       "application/json",
	}
	if key != "" {
		hdrs["Authorization"] = "Bearer " + key
	}
	return base + path, hdrs, nil
}

func (p *FirecrawlProvider) Search(ctx context.Context, cfg *config.Config, req SearchRequest) (*SearchResult, error) {
	endpoint, hdrs, err := p.endpoint(cfg, "/v2/search")
	if err != nil {
		return nil, err
	}
	q := appendExcludeSites(buildDomainQuery(req.Query, req.Domains), req.ExcludeDomains)
	bodyMap := map[string]any{
		"query": q,
		"limit": min(max(req.Limit, 1), 20),
	}
	switch req.Recency {
	case "day":
		bodyMap["tbs"] = "qdr:d"
	case "week":
		bodyMap["tbs"] = "qdr:w"
	case "month":
		bodyMap["tbs"] = "qdr:m"
	case "year":
		bodyMap["tbs"] = "qdr:y"
	}
	rawReq, _ := json.Marshal(bodyMap)
	status, hdr, body, err := doRequest(ctx, p.Client, "firecrawl", http.MethodPost, endpoint, hdrs, rawReq)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, httpStatusError("firecrawl", status, hdr, body)
	}

	var parsed struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, &ProviderError{Provider: "firecrawl", Message: "invalid JSON response"}
	}

	type fcItem struct {
		Title       string `json:"title"`
		URL         string `json:"url"`
		Description string `json:"description"`
		Markdown    string `json:"markdown"`
	}
	var items []fcItem
	// v2 may return {"data":{"web":[...]}} or {"data":[...]}.
	var wrapped struct {
		Web []fcItem `json:"web"`
	}
	if json.Unmarshal(parsed.Data, &wrapped) == nil && len(wrapped.Web) > 0 {
		items = wrapped.Web
	} else {
		_ = json.Unmarshal(parsed.Data, &items)
	}

	hits := make([]Hit, 0, len(items))
	for _, r := range items {
		u := validHTTPURL(r.URL)
		if u == "" {
			continue
		}
		snip := r.Description
		if strings.TrimSpace(snip) == "" {
			snip = r.Markdown
		}
		title := strings.TrimSpace(r.Title)
		if title == "" {
			title = u
		}
		hits = append(hits, Hit{
			Title:   title,
			URL:     u,
			Snippet: truncateSnippet(snip, 800),
			Sources: []string{"firecrawl"},
		})
	}
	return &SearchResult{Provider: "firecrawl", Hits: hits}, nil
}

func (p *FirecrawlProvider) Fetch(ctx context.Context, cfg *config.Config, req FetchRequest) (*FetchResult, error) {
	endpoint, hdrs, err := p.endpoint(cfg, "/v2/scrape")
	if err != nil {
		return nil, err
	}
	rawReq, _ := json.Marshal(map[string]any{
		"url":     req.URL,
		"formats": []string{"markdown"},
	})
	status, hdr, body, err := doRequest(ctx, p.Client, "firecrawl", http.MethodPost, endpoint, hdrs, rawReq)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, httpStatusError("firecrawl", status, hdr, body)
	}

	var parsed struct {
		Data struct {
			Markdown string `json:"markdown"`
			Metadata struct {
				Title     string `json:"title"`
				SourceURL string `json:"sourceURL"`
				URL       string `json:"url"`
			} `json:"metadata"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, &ProviderError{Provider: "firecrawl", Message: "invalid JSON response"}
	}
	content := strings.TrimSpace(parsed.Data.Markdown)
	if content == "" {
		return nil, &ProviderError{Provider: "firecrawl", Message: "empty scrape content"}
	}
	finalURL := parsed.Data.Metadata.URL
	if finalURL == "" {
		finalURL = parsed.Data.Metadata.SourceURL
	}
	if finalURL == "" {
		finalURL = req.URL
	}
	return &FetchResult{
		Provider: "firecrawl",
		Title:    strings.TrimSpace(parsed.Data.Metadata.Title),
		FinalURL: finalURL,
		Content:  content,
	}, nil
}
