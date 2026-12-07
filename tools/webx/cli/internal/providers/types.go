package providers

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/what1f/ls-skills/tools/webx/cli/internal/config"
)

// Hit is a single normalized search result.
type Hit struct {
	Title       string   `json:"title"`
	URL         string   `json:"url"`
	Snippet     string   `json:"snippet"`
	PublishedAt string   `json:"published_at,omitempty"`
	Sources     []string `json:"sources,omitempty"`
}

// SearchRequest holds parameters passed to a search provider.
type SearchRequest struct {
	Query          string
	RawQuery       string
	Limit          int
	Recency        string
	Domains        []string
	ExcludeDomains []string
}

// SearchResult is returned by a single search provider.
type SearchResult struct {
	Provider string
	Hits     []Hit
}

// FetchRequest holds parameters for remote page extraction.
type FetchRequest struct {
	URL       string
	MaxChars  int
	Objective string
	NoCache   bool
}

// FetchResult is returned by a remote page extractor.
type FetchResult struct {
	Provider    string
	Title       string
	FinalURL    string
	Content     string
	PublishedAt string
}

// ProviderError carries structured failure info for failover and circuit breaking.
type ProviderError struct {
	Provider   string
	Status     int
	Message    string
	RetryAfter time.Duration
	Timeout    bool
	Network    bool
}

func (e *ProviderError) Error() string {
	if e.Status > 0 {
		return fmt.Sprintf("%s HTTP %d: %s", e.Provider, e.Status, e.Message)
	}
	return fmt.Sprintf("%s: %s", e.Provider, e.Message)
}

// ShortReason returns a compact label suitable for cooldown logs.
func (e *ProviderError) ShortReason() string {
	switch {
	case e.Status == 429:
		return "HTTP 429 rate limited"
	case e.Status == 402:
		return "HTTP 402 quota exhausted"
	case e.Status == 401 || e.Status == 403:
		return fmt.Sprintf("HTTP %d auth error", e.Status)
	case e.Status >= 500:
		return fmt.Sprintf("HTTP %d", e.Status)
	case e.Timeout:
		return "timeout"
	case e.Network:
		return "network error"
	default:
		return "error"
	}
}

// SearchProvider implements web search.
type SearchProvider interface {
	ID() string
	Search(ctx context.Context, cfg *config.Config, req SearchRequest) (*SearchResult, error)
}

// FetchProvider implements remote web page extraction.
type FetchProvider interface {
	ID() string
	Fetch(ctx context.Context, cfg *config.Config, req FetchRequest) (*FetchResult, error)
}

// Registry holds all registered search and fetch providers.
type Registry struct {
	client *http.Client
	search map[string]SearchProvider
	fetch  map[string]FetchProvider
}

// NewRegistry creates a registry with all built-in providers.
func NewRegistry(client *http.Client) *Registry {
	if client == nil {
		client = &http.Client{
			Timeout: 30 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return fmt.Errorf("too many redirects")
				}
				return nil
			},
		}
	}
	r := &Registry{
		client: client,
		search: map[string]SearchProvider{},
		fetch:  map[string]FetchProvider{},
	}

	exa := &ExaProvider{Client: client}
	keenable := &KeenableProvider{Client: client}
	anysearch := &AnySearchProvider{Client: client}
	parallel := &ParallelProvider{Client: client}
	tavily := &TavilyProvider{Client: client}
	brave := &BraveProvider{Client: client}
	firecrawl := &FirecrawlProvider{Client: client}
	perplexity := &PerplexityProvider{Client: client}
	deepseek := &DeepSeekProvider{Client: client}
	searxng := &SearXNGProvider{Client: client}
	jina := &JinaProvider{Client: client}

	for _, sp := range []SearchProvider{exa, keenable, anysearch, parallel, tavily, brave, firecrawl, perplexity, deepseek, searxng} {
		r.search[sp.ID()] = sp
	}
	for _, fp := range []FetchProvider{keenable, anysearch, parallel, tavily, firecrawl, deepseek, jina} {
		r.fetch[fp.ID()] = fp
	}
	return r
}

// RegisterSearch registers or overrides a search provider (useful for testing).
func (r *Registry) RegisterSearch(p SearchProvider) { r.search[p.ID()] = p }

// RegisterFetch registers or overrides a fetch provider (useful for testing).
func (r *Registry) RegisterFetch(p FetchProvider) { r.fetch[p.ID()] = p }

// Search looks up a search provider by ID.
func (r *Registry) Search(id string) (SearchProvider, bool) {
	p, ok := r.search[id]
	return p, ok
}

// Fetch looks up a fetch provider by ID.
func (r *Registry) Fetch(id string) (FetchProvider, bool) {
	p, ok := r.fetch[id]
	return p, ok
}
