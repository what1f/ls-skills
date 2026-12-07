package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/what1f/ls-skills/tools/webx/cli/internal/config"
)

const defaultBraveURL = "https://api.search.brave.com/res/v1/web/search"

// BraveProvider implements Brave Search REST API.
type BraveProvider struct {
	Client   *http.Client
	Endpoint string
}

func (p *BraveProvider) ID() string { return "brave" }

func (p *BraveProvider) Search(ctx context.Context, cfg *config.Config, req SearchRequest) (*SearchResult, error) {
	key := strings.TrimSpace(cfg.Provider("brave").APIKey)
	if key == "" {
		return nil, &ProviderError{Provider: "brave", Status: 401, Message: "BRAVE_API_KEY is not set"}
	}
	endpoint := p.Endpoint
	if endpoint == "" {
		endpoint = defaultBraveURL
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, &ProviderError{Provider: "brave", Message: err.Error()}
	}
	q := u.Query()
	q.Set("q", appendExcludeSites(buildDomainQuery(req.Query, req.Domains), req.ExcludeDomains))
	q.Set("count", strconv.Itoa(min(max(req.Limit, 1), 20)))
	switch req.Recency {
	case "day":
		q.Set("freshness", "pd")
	case "week":
		q.Set("freshness", "pw")
	case "month":
		q.Set("freshness", "pm")
	case "year":
		q.Set("freshness", "py")
	}
	u.RawQuery = q.Encode()

	status, hdr, body, err := doRequest(ctx, p.Client, "brave", http.MethodGet, u.String(), map[string]string{
		"Accept":               "application/json",
		"X-Subscription-Token": key,
	}, nil)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, httpStatusError("brave", status, hdr, body)
	}

	var parsed struct {
		Web struct {
			Results []struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Description string `json:"description"`
				PageAge     string `json:"page_age"`
			} `json:"results"`
		} `json:"web"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, &ProviderError{Provider: "brave", Message: "invalid JSON response"}
	}

	hits := make([]Hit, 0, len(parsed.Web.Results))
	for _, r := range parsed.Web.Results {
		ru := validHTTPURL(r.URL)
		if ru == "" {
			continue
		}
		title := strings.TrimSpace(r.Title)
		if title == "" {
			title = ru
		}
		hits = append(hits, Hit{
			Title:       title,
			URL:         ru,
			Snippet:     truncateSnippet(r.Description, 800),
			PublishedAt: normalizeDateTag(r.PageAge),
			Sources:     []string{"brave"},
		})
	}
	return &SearchResult{Provider: "brave", Hits: hits}, nil
}
