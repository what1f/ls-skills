package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/what1f/ls-skills/tools/webx/cli/internal/config"
)

const (
	defaultExaMCPURL  = "https://mcp.exa.ai/mcp"
	defaultExaRESTURL = "https://api.exa.ai/search"
)

// ExaProvider supports keyless MCP and keyed REST search.
type ExaProvider struct {
	Client  *http.Client
	MCPURL  string
	RESTURL string
}

func (p *ExaProvider) ID() string { return "exa" }

func (p *ExaProvider) Search(ctx context.Context, cfg *config.Config, req SearchRequest) (*SearchResult, error) {
	if !cfg.UseKeyless("exa") {
		if key := strings.TrimSpace(cfg.Provider("exa").APIKey); key != "" {
			return p.searchREST(ctx, key, req)
		}
	}
	return p.searchMCP(ctx, req)
}

func (p *ExaProvider) searchREST(ctx context.Context, apiKey string, req SearchRequest) (*SearchResult, error) {
	endpoint := p.RESTURL
	if endpoint == "" {
		endpoint = defaultExaRESTURL
	}
	bodyMap := map[string]any{
		"query":      req.Query,
		"numResults": req.Limit,
		"contents": map[string]any{
			"highlights": map[string]any{"maxCharacters": 800},
		},
	}
	if len(req.Domains) > 0 {
		bodyMap["includeDomains"] = req.Domains
	}
	if len(req.ExcludeDomains) > 0 {
		bodyMap["excludeDomains"] = req.ExcludeDomains
	}
	if after := recencyToISODate(req.Recency); after != "" {
		bodyMap["startPublishedDate"] = after + "T00:00:00.000Z"
	}

	rawReq, _ := json.Marshal(bodyMap)
	status, hdr, body, err := doRequest(ctx, p.Client, "exa", http.MethodPost, endpoint, map[string]string{
		"Content-Type": "application/json",
		"Accept":       "application/json",
		"x-api-key":    apiKey,
	}, rawReq)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, httpStatusError("exa", status, hdr, body)
	}

	var parsed struct {
		Results []struct {
			Title         string   `json:"title"`
			URL           string   `json:"url"`
			Text          string   `json:"text"`
			Highlights    []string `json:"highlights"`
			PublishedDate string   `json:"publishedDate"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, &ProviderError{Provider: "exa", Message: "invalid JSON response"}
	}
	hits := make([]Hit, 0, len(parsed.Results))
	for _, r := range parsed.Results {
		u := validHTTPURL(r.URL)
		if u == "" {
			continue
		}
		snip := r.Text
		if strings.TrimSpace(snip) == "" {
			snip = strings.Join(r.Highlights, " ")
		}
		title := strings.TrimSpace(r.Title)
		if title == "" {
			title = u
		}
		hits = append(hits, Hit{
			Title:       title,
			URL:         u,
			Snippet:     truncateSnippet(snip, 800),
			PublishedAt: normalizeDateTag(r.PublishedDate),
			Sources:     []string{"exa"},
		})
	}
	return &SearchResult{Provider: "exa", Hits: hits}, nil
}

func (p *ExaProvider) searchMCP(ctx context.Context, req SearchRequest) (*SearchResult, error) {
	endpoint := p.MCPURL
	if endpoint == "" {
		endpoint = defaultExaMCPURL
	}
	q := appendExcludeSites(buildDomainQuery(req.Query, req.Domains), req.ExcludeDomains)
	text, err := mcpCall(ctx, p.Client, "exa", endpoint, "web_search_exa", map[string]any{
		"query":      q,
		"numResults": req.Limit,
	})
	if err != nil {
		return nil, err
	}
	return &SearchResult{Provider: "exa", Hits: parseExaPayload(text)}, nil
}

func parseExaPayload(text string) []Hit {
	// First check if Exa returned JSON results.
	var j struct {
		Results []struct {
			Title         string   `json:"title"`
			URL           string   `json:"url"`
			Text          string   `json:"text"`
			Highlights    []string `json:"highlights"`
			PublishedDate string   `json:"publishedDate"`
		} `json:"results"`
	}
	if json.Unmarshal([]byte(text), &j) == nil && len(j.Results) > 0 {
		out := make([]Hit, 0, len(j.Results))
		for _, r := range j.Results {
			u := validHTTPURL(r.URL)
			if u == "" {
				continue
			}
			snip := r.Text
			if strings.TrimSpace(snip) == "" {
				snip = strings.Join(r.Highlights, " ")
			}
			out = append(out, Hit{
				Title:       strings.TrimSpace(r.Title),
				URL:         u,
				Snippet:     truncateSnippet(snip, 800),
				PublishedAt: normalizeDateTag(r.PublishedDate),
				Sources:     []string{"exa"},
			})
		}
		return out
	}

	// Parse Title:/URL:/Published:/Highlights: blocks.
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	blocks := strings.Split(normalized, "\nTitle: ")
	var hits []Hit
	for idx, raw := range blocks {
		block := raw
		if idx > 0 {
			block = "Title: " + raw
		}
		var title, rawURL, pub string
		var snipLines []string
		inBody := false
		for _, line := range strings.Split(block, "\n") {
			trimmed := strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(trimmed, "Title:"):
				title = strings.TrimSpace(strings.TrimPrefix(trimmed, "Title:"))
				inBody = false
			case strings.HasPrefix(trimmed, "URL:"):
				rawURL = strings.TrimSpace(strings.TrimPrefix(trimmed, "URL:"))
				inBody = false
			case strings.HasPrefix(trimmed, "Published Date:"):
				pub = strings.TrimSpace(strings.TrimPrefix(trimmed, "Published Date:"))
				inBody = false
			case strings.HasPrefix(trimmed, "Published:"):
				pub = strings.TrimSpace(strings.TrimPrefix(trimmed, "Published:"))
				inBody = false
			case strings.HasPrefix(trimmed, "Author:"):
				inBody = false
			case strings.HasPrefix(trimmed, "Highlights:"):
				inBody = true
				rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "Highlights:"))
				if rest != "" {
					snipLines = append(snipLines, rest)
				}
			case strings.HasPrefix(trimmed, "Text:"):
				inBody = true
				rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "Text:"))
				if rest != "" {
					snipLines = append(snipLines, rest)
				}
			case trimmed == "---":
				inBody = false
			default:
				if inBody && trimmed != "" {
					snipLines = append(snipLines, trimmed)
				}
			}
		}
		u := validHTTPURL(rawURL)
		if u == "" {
			continue
		}
		if title == "" || strings.EqualFold(title, "n/a") {
			title = u
		}
		hits = append(hits, Hit{
			Title:       title,
			URL:         u,
			Snippet:     truncateSnippet(strings.Join(snipLines, " "), 800),
			PublishedAt: normalizeDateTag(pub),
			Sources:     []string{"exa"},
		})
	}
	return hits
}
