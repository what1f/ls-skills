package providers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/what1f/ls-skills/tools/webx/cli/internal/config"
)

const (
	defaultParallelMCPURL        = "https://search.parallel.ai/mcp"
	defaultParallelRESTSearchURL = "https://api.parallel.ai/v1beta/search"
	defaultParallelRESTExtract   = "https://api.parallel.ai/v1beta/extract"
	parallelBetaHeader           = "search-extract-2025-10-10"
)

var parallelSessionID = func() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}()

// ParallelProvider supports keyless MCP and keyed REST search and extract.
type ParallelProvider struct {
	Client         *http.Client
	MCPURL         string
	RESTSearchURL  string
	RESTExtractURL string
}

func (p *ParallelProvider) ID() string { return "parallel" }

func (p *ParallelProvider) Search(ctx context.Context, cfg *config.Config, req SearchRequest) (*SearchResult, error) {
	if !cfg.UseKeyless("parallel") {
		if key := strings.TrimSpace(cfg.Provider("parallel").APIKey); key != "" {
			return p.searchREST(ctx, key, req)
		}
	}
	return p.searchMCP(ctx, req)
}

func (p *ParallelProvider) searchREST(ctx context.Context, apiKey string, req SearchRequest) (*SearchResult, error) {
	endpoint := p.RESTSearchURL
	if endpoint == "" {
		endpoint = defaultParallelRESTSearchURL
	}
	q := appendExcludeSites(buildDomainQuery(req.Query, req.Domains), req.ExcludeDomains)
	bodyMap := map[string]any{
		"objective":      q,
		"search_queries": []string{q},
		"max_results":    req.Limit,
	}
	if len(req.Domains) > 0 || len(req.ExcludeDomains) > 0 {
		sp := map[string]any{}
		if len(req.Domains) > 0 {
			sp["include_domains"] = req.Domains
		}
		if len(req.ExcludeDomains) > 0 {
			sp["exclude_domains"] = req.ExcludeDomains
		}
		bodyMap["source_policy"] = sp
	}
	rawReq, _ := json.Marshal(bodyMap)
	status, hdr, body, err := doRequest(ctx, p.Client, "parallel", http.MethodPost, endpoint, map[string]string{
		"Content-Type":  "application/json",
		"Accept":        "application/json",
		"x-api-key":     apiKey,
		"parallel-beta": parallelBetaHeader,
	}, rawReq)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, httpStatusError("parallel", status, hdr, body)
	}
	return parseParallelSearchJSON(body, req.Limit)
}

func (p *ParallelProvider) searchMCP(ctx context.Context, req SearchRequest) (*SearchResult, error) {
	endpoint := p.MCPURL
	if endpoint == "" {
		endpoint = defaultParallelMCPURL
	}
	q := appendExcludeSites(buildDomainQuery(req.Query, req.Domains), req.ExcludeDomains)
	text, err := mcpCall(ctx, p.Client, "parallel", endpoint, "web_search", map[string]any{
		"objective":      q,
		"search_queries": []string{q},
		"session_id":     parallelSessionID,
	})
	if err != nil {
		return nil, err
	}
	return parseParallelSearchJSON([]byte(text), req.Limit)
}

func parseParallelSearchJSON(data []byte, limit int) (*SearchResult, error) {
	var parsed struct {
		Results []struct {
			Title       string   `json:"title"`
			URL         string   `json:"url"`
			Excerpts    []string `json:"excerpts"`
			PublishDate string   `json:"publish_date"`
		} `json:"results"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, &ProviderError{Provider: "parallel", Message: "invalid JSON response"}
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
			Snippet:     truncateSnippet(strings.Join(r.Excerpts, " "), 800),
			PublishedAt: normalizeDateTag(r.PublishDate),
			Sources:     []string{"parallel"},
		})
		if limit > 0 && len(hits) >= limit {
			break
		}
	}
	return &SearchResult{Provider: "parallel", Hits: hits}, nil
}

func (p *ParallelProvider) Fetch(ctx context.Context, cfg *config.Config, req FetchRequest) (*FetchResult, error) {
	obj := req.Objective
	if obj == "" {
		obj = "Full page content"
	}
	if !cfg.UseKeyless("parallel") {
		if key := strings.TrimSpace(cfg.Provider("parallel").APIKey); key != "" {
			endpoint := p.RESTExtractURL
			if endpoint == "" {
				endpoint = defaultParallelRESTExtract
			}
			rawReq, _ := json.Marshal(map[string]any{
				"urls":         []string{req.URL},
				"objective":    obj,
				"excerpts":     req.Objective != "",
				"full_content": req.Objective == "",
			})
			status, hdr, body, err := doRequest(ctx, p.Client, "parallel", http.MethodPost, endpoint, map[string]string{
				"Content-Type":  "application/json",
				"Accept":        "application/json",
				"x-api-key":     key,
				"parallel-beta": parallelBetaHeader,
			}, rawReq)
			if err != nil {
				return nil, err
			}
			if status >= 400 {
				return nil, httpStatusError("parallel", status, hdr, body)
			}
			return parseParallelFetchJSON(body, req.URL)
		}
	}

	endpoint := p.MCPURL
	if endpoint == "" {
		endpoint = defaultParallelMCPURL
	}
	text, err := mcpCall(ctx, p.Client, "parallel", endpoint, "web_fetch", map[string]any{
		"urls":       []string{req.URL},
		"objective":  obj,
		"session_id": parallelSessionID,
	})
	if err != nil {
		return nil, err
	}
	return parseParallelFetchJSON([]byte(text), req.URL)
}

func parseParallelFetchJSON(data []byte, fallbackURL string) (*FetchResult, error) {
	var parsed struct {
		Results []struct {
			URL         string   `json:"url"`
			Title       string   `json:"title"`
			FullContent string   `json:"full_content"`
			Content     string   `json:"content"`
			Excerpts    []string `json:"excerpts"`
		} `json:"results"`
		Errors []struct {
			ErrorType string `json:"error_type"`
			Content   string `json:"content"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, &ProviderError{Provider: "parallel", Message: "invalid fetch JSON"}
	}
	if len(parsed.Results) == 0 {
		msg := "empty extract result"
		if len(parsed.Errors) > 0 {
			msg = parsed.Errors[0].ErrorType
			if parsed.Errors[0].Content != "" {
				msg += ": " + parsed.Errors[0].Content
			}
		}
		return nil, &ProviderError{Provider: "parallel", Message: msg}
	}
	r := parsed.Results[0]
	content := strings.TrimSpace(r.FullContent)
	if content == "" {
		content = strings.TrimSpace(r.Content)
	}
	if content == "" {
		content = strings.TrimSpace(strings.Join(r.Excerpts, "\n\n"))
	}
	if content == "" {
		return nil, &ProviderError{Provider: "parallel", Message: "empty fetch content"}
	}
	finalURL := r.URL
	if finalURL == "" {
		finalURL = fallbackURL
	}
	return &FetchResult{
		Provider: "parallel",
		Title:    strings.TrimSpace(r.Title),
		FinalURL: finalURL,
		Content:  content,
	}, nil
}
