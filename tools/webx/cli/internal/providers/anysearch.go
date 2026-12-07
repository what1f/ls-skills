package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/what1f/ls-skills/tools/webx/cli/internal/config"
)

const defaultAnySearchOrigin = "https://api.anysearch.com"

// AnySearchProvider implements AnySearch keyless and keyed REST search and extract.
type AnySearchProvider struct {
	Client *http.Client
	Origin string
}

func (p *AnySearchProvider) ID() string { return "anysearch" }

func (p *AnySearchProvider) origin() string {
	if p.Origin != "" {
		return strings.TrimRight(p.Origin, "/")
	}
	return defaultAnySearchOrigin
}

func (p *AnySearchProvider) headers(cfg *config.Config) (map[string]string, bool) {
	h := map[string]string{
		"Content-Type": "application/json",
		"Accept":       "application/json",
	}
	if !cfg.UseKeyless("anysearch") {
		if key := strings.TrimSpace(cfg.Provider("anysearch").APIKey); key != "" {
			h["Authorization"] = "Bearer " + key
			return h, true
		}
	}
	return h, false
}

// buildAnySearchError never logs raw response bodies on 402 because anonymous 402 responses may contain auto-generated credentials.
func buildAnySearchError(status int, hdr http.Header, keyed bool) error {
	reqID := strings.TrimSpace(hdr.Get("X-Request-ID"))
	if reqID == "" {
		reqID = "unknown"
	}
	var msg string
	switch status {
	case 402:
		if keyed {
			msg = fmt.Sprintf("quota exhausted (request_id=%s)", reqID)
		} else {
			msg = fmt.Sprintf("anonymous daily quota exhausted (request_id=%s; set ANYSEARCH_API_KEY for 1,000 req/day free)", reqID)
		}
	case 429:
		msg = fmt.Sprintf("rate limited (request_id=%s)", reqID)
	case 401, 403:
		msg = fmt.Sprintf("invalid or disabled ANYSEARCH_API_KEY (request_id=%s)", reqID)
	default:
		msg = fmt.Sprintf("request failed (request_id=%s)", reqID)
	}
	return &ProviderError{
		Provider:   "anysearch",
		Status:     status,
		Message:    msg,
		RetryAfter: parseRetryAfter(hdr),
	}
}

func (p *AnySearchProvider) Search(ctx context.Context, cfg *config.Config, req SearchRequest) (*SearchResult, error) {
	hdrs, keyed := p.headers(cfg)
	q := appendExcludeSites(buildDomainQuery(req.Query, req.Domains), req.ExcludeDomains)
	bodyMap := map[string]any{
		"query": q,
		"limit": req.Limit,
	}
	if req.Recency != "" {
		bodyMap["time_range"] = req.Recency
	}
	rawReq, _ := json.Marshal(bodyMap)
	status, hdr, body, err := doRequest(ctx, p.Client, "anysearch", http.MethodPost, p.origin()+"/v1/search", hdrs, rawReq)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, buildAnySearchError(status, hdr, keyed)
	}

	var parsed struct {
		Code      int    `json:"code"`
		RequestID string `json:"request_id"`
		Data      struct {
			Results []struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Snippet     string `json:"snippet"`
				Content     string `json:"content"`
				PublishedAt string `json:"published_at"`
				Date        string `json:"date"`
			} `json:"results"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, &ProviderError{Provider: "anysearch", Message: "invalid JSON response"}
	}
	if parsed.Code != 0 {
		return nil, &ProviderError{Provider: "anysearch", Message: fmt.Sprintf("API error code=%d", parsed.Code)}
	}

	hits := make([]Hit, 0, len(parsed.Data.Results))
	for _, r := range parsed.Data.Results {
		u := validHTTPURL(r.URL)
		if u == "" {
			continue
		}
		snip := r.Snippet
		if strings.TrimSpace(snip) == "" {
			snip = r.Content
		}
		pub := normalizeDateTag(r.PublishedAt)
		if pub == "" {
			pub = normalizeDateTag(r.Date)
		}
		title := strings.TrimSpace(r.Title)
		if title == "" {
			title = u
		}
		hits = append(hits, Hit{
			Title:       title,
			URL:         u,
			Snippet:     truncateSnippet(snip, 800),
			PublishedAt: pub,
			Sources:     []string{"anysearch"},
		})
	}
	return &SearchResult{Provider: "anysearch", Hits: hits}, nil
}

func (p *AnySearchProvider) Fetch(ctx context.Context, cfg *config.Config, req FetchRequest) (*FetchResult, error) {
	hdrs, keyed := p.headers(cfg)
	rawReq, _ := json.Marshal(map[string]any{
		"urls": []string{req.URL},
	})
	status, hdr, body, err := doRequest(ctx, p.Client, "anysearch", http.MethodPost, p.origin()+"/v1/extract", hdrs, rawReq)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, buildAnySearchError(status, hdr, keyed)
	}

	var parsed struct {
		Code int `json:"code"`
		Data struct {
			Results []struct {
				URL      string `json:"url"`
				Title    string `json:"title"`
				Content  string `json:"content"`
				Markdown string `json:"markdown"`
			} `json:"results"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, &ProviderError{Provider: "anysearch", Message: "invalid JSON response"}
	}
	if parsed.Code != 0 || len(parsed.Data.Results) == 0 {
		return nil, &ProviderError{Provider: "anysearch", Message: "empty extract result"}
	}
	item := parsed.Data.Results[0]
	text := strings.TrimSpace(item.Markdown)
	if text == "" {
		text = strings.TrimSpace(item.Content)
	}
	if text == "" {
		return nil, &ProviderError{Provider: "anysearch", Message: "empty extract content"}
	}
	finalURL := item.URL
	if finalURL == "" {
		finalURL = req.URL
	}
	return &FetchResult{
		Provider: "anysearch",
		Title:    strings.TrimSpace(item.Title),
		FinalURL: finalURL,
		Content:  text,
	}, nil
}
