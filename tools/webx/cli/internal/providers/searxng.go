package providers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/what1f/ls-skills/tools/webx/cli/internal/config"
)

// SearXNGProvider implements self-hosted SearXNG JSON search.
type SearXNGProvider struct {
	Client *http.Client
}

func (p *SearXNGProvider) ID() string { return "searxng" }

func (p *SearXNGProvider) Search(ctx context.Context, cfg *config.Config, req SearchRequest) (*SearchResult, error) {
	pc := cfg.Provider("searxng")
	rawBase := strings.TrimSpace(pc.URL)
	if rawBase == "" {
		return nil, &ProviderError{Provider: "searxng", Status: 401, Message: "SEARXNG_URL is not set"}
	}
	if !strings.HasSuffix(rawBase, "/") {
		rawBase += "/"
	}
	base, err := url.Parse(rawBase)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") {
		return nil, &ProviderError{Provider: "searxng", Message: "invalid SEARXNG_URL"}
	}

	// Move any embedded URL credentials to Authorization header.
	var urlUser, urlPass string
	if base.User != nil {
		urlUser = base.User.Username()
		urlPass, _ = base.User.Password()
		base.User = nil
	}
	endpoint, _ := base.Parse("search")
	q := endpoint.Query()
	q.Set("q", appendExcludeSites(buildDomainQuery(req.Query, req.Domains), req.ExcludeDomains))
	q.Set("format", "json")
	q.Set("safesearch", "0")
	if req.Recency != "" {
		q.Set("time_range", req.Recency)
	}
	endpoint.RawQuery = q.Encode()

	hdrs := map[string]string{"Accept": "application/json"}
	switch {
	case strings.TrimSpace(pc.Token) != "":
		hdrs["Authorization"] = "Bearer " + strings.TrimSpace(pc.Token)
	case pc.BasicUsername != "" && pc.BasicPassword != "":
		cred := base64.StdEncoding.EncodeToString([]byte(pc.BasicUsername + ":" + pc.BasicPassword))
		hdrs["Authorization"] = "Basic " + cred
	case urlUser != "" || urlPass != "":
		cred := base64.StdEncoding.EncodeToString([]byte(urlUser + ":" + urlPass))
		hdrs["Authorization"] = "Basic " + cred
	}

	status, hdr, body, err := doRequest(ctx, p.Client, "searxng", http.MethodGet, endpoint.String(), hdrs, nil)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, httpStatusError("searxng", status, hdr, body)
	}

	var parsed struct {
		Results []struct {
			Title         string `json:"title"`
			URL           string `json:"url"`
			Content       string `json:"content"`
			PublishedDate string `json:"publishedDate"`
			PubDate       string `json:"pubdate"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, &ProviderError{Provider: "searxng", Message: "invalid JSON response"}
	}
	hits := make([]Hit, 0, len(parsed.Results))
	for _, r := range parsed.Results {
		u := validHTTPURL(r.URL)
		if u == "" {
			continue
		}
		pub := normalizeDateTag(r.PublishedDate)
		if pub == "" {
			pub = normalizeDateTag(r.PubDate)
		}
		title := strings.TrimSpace(r.Title)
		if title == "" {
			title = u
		}
		hits = append(hits, Hit{
			Title:       title,
			URL:         u,
			Snippet:     truncateSnippet(r.Content, 800),
			PublishedAt: pub,
			Sources:     []string{"searxng"},
		})
		if req.Limit > 0 && len(hits) >= req.Limit {
			break
		}
	}
	return &SearchResult{Provider: "searxng", Hits: hits}, nil
}
