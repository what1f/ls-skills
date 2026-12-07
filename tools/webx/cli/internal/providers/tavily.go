package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/what1f/ls-skills/tools/webx/cli/internal/config"
)

const defaultTavilyOrigin = "https://api.tavily.com"

// TavilyProvider implements Tavily REST search and extract.
type TavilyProvider struct {
	Client *http.Client
	Origin string
}

func (p *TavilyProvider) ID() string { return "tavily" }

func (p *TavilyProvider) origin() string {
	if p.Origin != "" {
		return strings.TrimRight(p.Origin, "/")
	}
	return defaultTavilyOrigin
}

func (p *TavilyProvider) Search(ctx context.Context, cfg *config.Config, req SearchRequest) (*SearchResult, error) {
	key := strings.TrimSpace(cfg.Provider("tavily").APIKey)
	if key == "" {
		return nil, &ProviderError{Provider: "tavily", Status: 401, Message: "TAVILY_API_KEY is not set"}
	}
	bodyMap := map[string]any{
		"query":        req.Query,
		"max_results":  min(max(req.Limit, 1), 20),
		"search_depth": "basic",
	}
	if len(req.Domains) > 0 {
		bodyMap["include_domains"] = req.Domains
	}
	if len(req.ExcludeDomains) > 0 {
		bodyMap["exclude_domains"] = req.ExcludeDomains
	}
	if req.Recency != "" {
		bodyMap["time_range"] = req.Recency
	}

	rawReq, _ := json.Marshal(bodyMap)
	status, hdr, body, err := doRequest(ctx, p.Client, "tavily", http.MethodPost, p.origin()+"/search", map[string]string{
		"Content-Type":  "application/json",
		"Accept":        "application/json",
		"Authorization": "Bearer " + key,
	}, rawReq)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, httpStatusError("tavily", status, hdr, body)
	}

	var parsed struct {
		Results []struct {
			Title         string `json:"title"`
			URL           string `json:"url"`
			Content       string `json:"content"`
			PublishedDate string `json:"published_date"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, &ProviderError{Provider: "tavily", Message: "invalid JSON response"}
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
			Snippet:     truncateSnippet(r.Content, 800),
			PublishedAt: normalizeDateTag(r.PublishedDate),
			Sources:     []string{"tavily"},
		})
	}
	return &SearchResult{Provider: "tavily", Hits: hits}, nil
}

func (p *TavilyProvider) Fetch(ctx context.Context, cfg *config.Config, req FetchRequest) (*FetchResult, error) {
	key := strings.TrimSpace(cfg.Provider("tavily").APIKey)
	if key == "" {
		return nil, &ProviderError{Provider: "tavily", Status: 401, Message: "TAVILY_API_KEY is not set"}
	}
	rawReq, _ := json.Marshal(map[string]any{"urls": []string{req.URL}})
	status, hdr, body, err := doRequest(ctx, p.Client, "tavily", http.MethodPost, p.origin()+"/extract", map[string]string{
		"Content-Type":  "application/json",
		"Accept":        "application/json",
		"Authorization": "Bearer " + key,
	}, rawReq)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, httpStatusError("tavily", status, hdr, body)
	}

	var parsed struct {
		Results []struct {
			URL        string `json:"url"`
			Title      string `json:"title"`
			RawContent string `json:"raw_content"`
			Content    string `json:"content"`
		} `json:"results"`
		FailedResults []struct {
			Error string `json:"error"`
		} `json:"failed_results"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, &ProviderError{Provider: "tavily", Message: "invalid JSON response"}
	}
	if len(parsed.Results) == 0 {
		msg := "empty extract content"
		if len(parsed.FailedResults) > 0 && parsed.FailedResults[0].Error != "" {
			msg = parsed.FailedResults[0].Error
		}
		return nil, &ProviderError{Provider: "tavily", Message: msg}
	}
	item := parsed.Results[0]
	text := strings.TrimSpace(item.RawContent)
	if text == "" {
		text = strings.TrimSpace(item.Content)
	}
	if text == "" {
		return nil, &ProviderError{Provider: "tavily", Message: "empty extract content"}
	}
	finalURL := item.URL
	if finalURL == "" {
		finalURL = req.URL
	}
	return &FetchResult{
		Provider: "tavily",
		Title:    strings.TrimSpace(item.Title),
		FinalURL: finalURL,
		Content:  text,
	}, nil
}
