package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/what1f/ls-skills/tools/webx/cli/internal/config"
)

const defaultKeenableOrigin = "https://api.keenable.ai"

// KeenableProvider implements Keenable keyless and keyed REST search and fetch.
type KeenableProvider struct {
	Client *http.Client
	Origin string
}

func (p *KeenableProvider) ID() string { return "keenable" }

func (p *KeenableProvider) origin() string {
	if p.Origin != "" {
		return strings.TrimRight(p.Origin, "/")
	}
	return defaultKeenableOrigin
}

func (p *KeenableProvider) headers(cfg *config.Config) (map[string]string, bool) {
	h := map[string]string{
		"Content-Type":     "application/json",
		"Accept":           "application/json",
		"X-Keenable-Title": config.AppName,
	}
	if !cfg.UseKeyless("keenable") {
		if key := strings.TrimSpace(cfg.Provider("keenable").APIKey); key != "" {
			h["x-api-key"] = key
			return h, true
		}
	}
	return h, false
}

func (p *KeenableProvider) Search(ctx context.Context, cfg *config.Config, req SearchRequest) (*SearchResult, error) {
	hdrs, hasKey := p.headers(cfg)
	endpoint := p.origin() + "/v1/search/public"
	if hasKey {
		endpoint = p.origin() + "/v1/search"
	}

	q := req.Query
	if len(req.Domains) > 1 {
		q = buildDomainQuery(q, req.Domains)
	}
	bodyMap := map[string]any{
		"query":              q,
		"max_results":        req.Limit,
		"snippet_max_length": 800,
	}
	if len(req.Domains) == 1 {
		bodyMap["site"] = req.Domains[0]
	}
	if after := recencyToISODate(req.Recency); after != "" {
		bodyMap["published_after"] = after
	}

	rawReq, _ := json.Marshal(bodyMap)
	status, hdr, body, err := doRequest(ctx, p.Client, "keenable", http.MethodPost, endpoint, hdrs, rawReq)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, httpStatusError("keenable", status, hdr, body)
	}

	var parsed struct {
		Results []struct {
			Title       string `json:"title"`
			URL         string `json:"url"`
			Snippet     string `json:"snippet"`
			Description string `json:"description"`
			PublishedAt string `json:"published_at"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, &ProviderError{Provider: "keenable", Message: "invalid JSON response"}
	}

	hits := make([]Hit, 0, len(parsed.Results))
	for _, r := range parsed.Results {
		u := validHTTPURL(r.URL)
		if u == "" {
			continue
		}
		snip := r.Snippet
		if strings.TrimSpace(snip) == "" {
			snip = r.Description
		}
		title := strings.TrimSpace(r.Title)
		if title == "" {
			title = u
		}
		hits = append(hits, Hit{
			Title:       title,
			URL:         u,
			Snippet:     truncateSnippet(snip, 800),
			PublishedAt: normalizeDateTag(r.PublishedAt),
			Sources:     []string{"keenable"},
		})
	}
	return &SearchResult{Provider: "keenable", Hits: hits}, nil
}

func (p *KeenableProvider) Fetch(ctx context.Context, cfg *config.Config, req FetchRequest) (*FetchResult, error) {
	hdrs, hasKey := p.headers(cfg)
	endpoint := p.origin() + "/v1/fetch/public"
	if hasKey {
		endpoint = p.origin() + "/v1/fetch"
	}

	maxChars := req.MaxChars
	if maxChars <= 0 {
		maxChars = 20000
	}
	contentOpt := map[string]any{"max_chars": maxChars}
	if req.Objective != "" {
		contentOpt["prompt"] = req.Objective
	}
	rawReq, _ := json.Marshal(map[string]any{
		"urls":    []string{req.URL},
		"content": contentOpt,
	})
	status, hdr, body, err := doRequest(ctx, p.Client, "keenable", http.MethodPost, endpoint, hdrs, rawReq)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, httpStatusError("keenable", status, hdr, body)
	}

	var parsed struct {
		Results []struct {
			URL         string `json:"url"`
			Title       string `json:"title"`
			Content     string `json:"content"`
			Markdown    string `json:"markdown"`
			PublishedAt string `json:"published_at"`
			Error       string `json:"error"`
		} `json:"results"`
		URL     string `json:"url"`
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, &ProviderError{Provider: "keenable", Message: "invalid JSON response"}
	}
	if len(parsed.Results) > 0 {
		item := parsed.Results[0]
		if item.Error != "" {
			return nil, &ProviderError{Provider: "keenable", Message: item.Error}
		}
		text := strings.TrimSpace(item.Content)
		if text == "" {
			text = strings.TrimSpace(item.Markdown)
		}
		if text == "" {
			return nil, &ProviderError{Provider: "keenable", Message: "empty fetch content"}
		}
		finalURL := item.URL
		if finalURL == "" {
			finalURL = req.URL
		}
		return &FetchResult{
			Provider:    "keenable",
			Title:       strings.TrimSpace(item.Title),
			FinalURL:    finalURL,
			Content:     text,
			PublishedAt: normalizeDateTag(item.PublishedAt),
		}, nil
	}
	if text := strings.TrimSpace(parsed.Content); text != "" {
		finalURL := parsed.URL
		if finalURL == "" {
			finalURL = req.URL
		}
		return &FetchResult{
			Provider: "keenable",
			Title:    strings.TrimSpace(parsed.Title),
			FinalURL: finalURL,
			Content:  text,
		}, nil
	}
	return nil, &ProviderError{Provider: "keenable", Message: "empty fetch content"}
}
