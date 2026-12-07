package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/what1f/ls-skills/tools/webx/cli/internal/config"
)

const defaultPerplexityOrigin = "https://api.perplexity.ai"

// PerplexityProvider implements Perplexity's Search API (/search).
type PerplexityProvider struct {
	Client *http.Client
	Origin string
}

func (p *PerplexityProvider) ID() string { return "perplexity" }

func (p *PerplexityProvider) Search(ctx context.Context, cfg *config.Config, req SearchRequest) (*SearchResult, error) {
	pc := cfg.Provider("perplexity")
	key := strings.TrimSpace(pc.APIKey)
	if key == "" {
		return nil, &ProviderError{Provider: "perplexity", Status: 401, Message: "PERPLEXITY_API_KEY is not set"}
	}
	base := strings.TrimRight(strings.TrimSpace(p.Origin), "/")
	if base == "" {
		base = strings.TrimRight(strings.TrimSpace(pc.BaseURL), "/")
	}
	if base == "" {
		base = defaultPerplexityOrigin
	}

	bodyMap := map[string]any{
		"query":       req.Query,
		"max_results": min(max(req.Limit, 1), 20),
	}
	if len(req.Domains) > 0 {
		bodyMap["search_domain_filter"] = req.Domains
	}
	if req.Recency != "" {
		bodyMap["search_recency_filter"] = req.Recency
	}

	rawReq, _ := json.Marshal(bodyMap)
	status, hdr, body, err := doRequest(ctx, p.Client, "perplexity", http.MethodPost, base+"/search", map[string]string{
		"Content-Type":  "application/json",
		"Accept":        "application/json",
		"Authorization": "Bearer " + key,
	}, rawReq)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, httpStatusError("perplexity", status, hdr, body)
	}

	var parsed struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Snippet string `json:"snippet"`
			Date    string `json:"date"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, &ProviderError{Provider: "perplexity", Message: "invalid JSON response"}
	}
	hits := make([]Hit, 0, len(parsed.Results))
	for _, r := range parsed.Results {
		u := validHTTPURL(r.URL)
		if u == "" {
			continue
		}
		title := strings.TrimSpace(r.Title)
		if title == "" {
			title = u
		}
		hits = append(hits, Hit{
			Title:       title,
			URL:         u,
			Snippet:     truncateSnippet(r.Snippet, 800),
			PublishedAt: normalizeDateTag(r.Date),
			Sources:     []string{"perplexity"},
		})
	}
	return &SearchResult{Provider: "perplexity", Hits: hits}, nil
}
