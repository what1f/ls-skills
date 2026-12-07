package fetch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/what1f/ls-skills/tools/webx/cli/internal/config"
	"github.com/what1f/ls-skills/tools/webx/cli/internal/health"
	"github.com/what1f/ls-skills/tools/webx/cli/internal/providers"
)

// Options controls a web fetch request.
type Options struct {
	URL          string
	MaxChars     int
	Offset       int
	Objective    string
	Raw          bool
	Provider     string // "auto" (default), "local", or specific remote provider ID
	NoFallback   bool
	NoCache      bool
	AllowPrivate bool
	Timeout      time.Duration
}

// Response is the structured fetch output.
type Response struct {
	URL              string   `json:"url"`
	FinalURL         string   `json:"final_url"`
	Title            string   `json:"title,omitempty"`
	Author           string   `json:"author,omitempty"`
	PublishedAt      string   `json:"published_at,omitempty"`
	Source           string   `json:"source"`
	Content          string   `json:"content"`
	TotalChars       int      `json:"total_chars"`
	Offset           int      `json:"offset"`
	ReturnedChars    int      `json:"returned_chars"`
	NextOffset       *int     `json:"next_offset,omitempty"`
	Truncated        bool     `json:"truncated"`
	FromCache        bool     `json:"from_cache"`
	ObjectiveApplied bool     `json:"objective_applied,omitempty"`
	Warnings         []string `json:"warnings,omitempty"`
	ElapsedMs        int64    `json:"elapsed_ms"`
}

// Engine executes web fetches with SSRF protection, site parsers, local extraction, remote fallback, and caching.
type Engine struct {
	Cfg      *config.Config
	Health   *health.Store
	Registry *providers.Registry
	Cache    *PageCache
	// Optional HTTP client override for tests.
	LocalClient *http.Client
}

// Fetch retrieves and extracts content from opts.URL.
func (e *Engine) Fetch(ctx context.Context, opts Options) (*Response, error) {
	started := time.Now()
	u, err := ValidateURL(opts.URL)
	if err != nil {
		return nil, err
	}

	maxChars := opts.MaxChars
	if maxChars <= 0 {
		maxChars = 16000
	}
	if opts.Offset < 0 {
		opts.Offset = 0
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 25 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	providerMode := strings.ToLower(strings.TrimSpace(opts.Provider))
	if providerMode == "" {
		providerMode = "auto"
	}

	cacheKey := fmt.Sprintf("v1:%s:%v:%s", u.String(), opts.Raw, providerMode)
	if !opts.NoCache && opts.Objective == "" {
		if cached, ok := e.Cache.Get(cacheKey); ok {
			return buildResponse(opts.URL, cached, opts.Offset, maxChars, "", false, true, nil, started), nil
		}
	}

	// Check SSRF upfront before contacting local or remote services.
	if !opts.AllowPrivate {
		if err := CheckHostAllowed(ctx, u.Hostname(), false); err != nil {
			return nil, err
		}
	}

	localClient := e.LocalClient
	if localClient == nil {
		localClient = NewSafeClient(opts.AllowPrivate, timeout)
	}

	var page *CachedPage
	var warnings []string
	var localErr error

	// Explicit remote provider requested.
	if providerMode != "auto" && providerMode != "local" {
		id, ok := config.CanonicalProvider(providerMode)
		if !ok {
			return nil, fmt.Errorf("unknown fetch provider %q", opts.Provider)
		}
		fp, ok := e.Registry.Fetch(id)
		if !ok {
			return nil, fmt.Errorf("provider %q does not support fetch", id)
		}
		spec, _ := config.LookupSpec(id)
		if !spec.SupportsFree && !e.Cfg.HasExplicitCredential(id) {
			return nil, fmt.Errorf("provider %q requires configuration (%s)", id, strings.Join(spec.EnvVars, " or "))
		}
		res, err := fp.Fetch(ctx, e.Cfg, providers.FetchRequest{
			URL:       u.String(),
			MaxChars:  maxChars,
			Objective: opts.Objective,
			NoCache:   opts.NoCache,
		})
		if err != nil {
			return nil, err
		}
		page = &CachedPage{
			URL:         u.String(),
			FinalURL:    res.FinalURL,
			Title:       res.Title,
			PublishedAt: res.PublishedAt,
			Source:      res.Provider,
			Content:     res.Content,
		}
		if opts.Objective == "" {
			e.Cache.Put(cacheKey, page)
		}
		return buildResponse(opts.URL, page, opts.Offset, maxChars, opts.Objective, opts.Objective != "", false, warnings, started), nil
	}

	// 1. Dedicated site parsers (skip when --raw).
	if !opts.Raw {
		if siteRes, err := TrySiteParser(ctx, localClient, u, e.Cfg.GitHub.Token, e.Cache); err == nil && siteRes != nil && strings.TrimSpace(siteRes.Content) != "" {
			page = &CachedPage{
				URL:         u.String(),
				FinalURL:    siteRes.FinalURL,
				Title:       siteRes.Title,
				Author:      siteRes.Author,
				PublishedAt: siteRes.PublishedAt,
				Source:      siteRes.Source,
				Content:     siteRes.Content,
				ETag:        siteRes.ETag,
			}
			if siteRes.Source == "github-api" && siteRes.ETag != "" {
				e.Cache.Put("gh:"+u.Scheme+"://"+u.Host+u.Path, page)
			}
		}
	}

	// 2. Local direct HTTP + Defuddle extraction.
	if page == nil {
		dl, err := Download(ctx, localClient, u.String(), nil)
		if err != nil {
			localErr = err
		} else if dl.Status >= 400 {
			localErr = FormatHTTPStatusError(dl.Status, u.String())
		} else if !dl.IsTextual() {
			return nil, fmt.Errorf("unsupported binary content type %q", dl.MimeType)
		} else if opts.Raw || !dl.IsHTML() {
			page = &CachedPage{
				URL:      u.String(),
				FinalURL: dl.FinalURL,
				Source:   "local-raw",
				Content:  dl.Text,
			}
		} else {
			doc, err := ExtractHTML(dl.Text, dl.FinalURL)
			if err != nil {
				localErr = err
			} else if !LooksBlockedOrThin(doc.Title, doc.Markdown) || opts.NoFallback || providerMode == "local" {
				page = &CachedPage{
					URL:         u.String(),
					FinalURL:    dl.FinalURL,
					Title:       doc.Title,
					Author:      doc.Author,
					PublishedAt: doc.PublishedAt,
					Source:      doc.Parser,
					Content:     doc.Markdown,
				}
			} else {
				localErr = fmt.Errorf("local extraction returned blocked or thin content (%d chars)", len([]rune(doc.Markdown)))
				// Keep thin page as last resort if all remote fallbacks fail.
				page = &CachedPage{
					URL:         u.String(),
					FinalURL:    dl.FinalURL,
					Title:       doc.Title,
					Author:      doc.Author,
					PublishedAt: doc.PublishedAt,
					Source:      doc.Parser,
					Content:     doc.Markdown,
				}
			}
		}
	}

	// 3. Automatic remote fallback chain when local fetch failed or hit anti-bot/JS shell.
	if localErr != nil && !opts.NoFallback && providerMode != "local" && !opts.Raw && !opts.AllowPrivate {
		chain := e.Cfg.FetchFallbackChain()
		var remotePage *CachedPage
		for _, id := range chain {
			if ctx.Err() != nil {
				break
			}
			if cd := e.Health.Cooldown("fetch:" + id); cd != nil {
				continue
			}
			fp, ok := e.Registry.Fetch(id)
			if !ok {
				continue
			}
			rctx, rcancel := context.WithTimeout(ctx, 15*time.Second)
			res, err := fp.Fetch(rctx, e.Cfg, providers.FetchRequest{
				URL:       u.String(),
				MaxChars:  maxChars,
				Objective: opts.Objective,
				NoCache:   opts.NoCache,
			})
			rcancel()
			if err != nil {
				var perr *providers.ProviderError
				if errors.As(err, &perr) && (perr.Status == 429 || perr.Status == 402 || perr.Status >= 500 || perr.Timeout) {
					e.Health.RecordFailure("fetch:"+id, health.FailureServer, perr.ShortReason(), e.Cfg.UseKeyless(id), perr.RetryAfter)
				}
				continue
			}
			if !LooksBlockedOrThin(res.Title, res.Content) {
				e.Health.RecordSuccess("fetch:" + id)
				remotePage = &CachedPage{
					URL:         u.String(),
					FinalURL:    res.FinalURL,
					Title:       res.Title,
					PublishedAt: res.PublishedAt,
					Source:      res.Provider,
					Content:     res.Content,
				}
				warnings = append(warnings, fmt.Sprintf("local fetch fell back to %s (%v)", id, localErr))
				break
			}
		}
		if remotePage != nil {
			page = remotePage
		} else if page == nil {
			return nil, localErr
		} else {
			warnings = append(warnings, fmt.Sprintf("remote fallback unavailable; returning local content (%v)", localErr))
		}
	}

	if page == nil {
		return nil, localErr
	}

	if opts.Objective == "" {
		e.Cache.Put(cacheKey, page)
	}
	return buildResponse(opts.URL, page, opts.Offset, maxChars, opts.Objective, false, false, warnings, started), nil
}

func buildResponse(rawURL string, page *CachedPage, offset, maxChars int, objective string, remoteObjApplied, fromCache bool, warnings []string, started time.Time) *Response {
	content := page.Content
	objApplied := remoteObjApplied

	if objective != "" && !remoteObjApplied {
		if extracted, ok := ExtractByObjective(content, objective, maxChars); ok {
			content = extracted
			objApplied = true
		}
	}

	runes := []rune(content)
	total := len(runes)
	if offset > total {
		offset = total
	}
	end := offset + maxChars
	truncated := false
	var nextOffset *int
	if end < total {
		truncated = true
		n := end
		nextOffset = &n
	} else {
		end = total
	}
	sliced := string(runes[offset:end])

	finalURL := page.FinalURL
	if finalURL == "" {
		finalURL = rawURL
	}

	return &Response{
		URL:              rawURL,
		FinalURL:         finalURL,
		Title:            page.Title,
		Author:           page.Author,
		PublishedAt:      page.PublishedAt,
		Source:           page.Source,
		Content:          sliced,
		TotalChars:       total,
		Offset:           offset,
		ReturnedChars:    len([]rune(sliced)),
		NextOffset:       nextOffset,
		Truncated:        truncated,
		FromCache:        fromCache,
		ObjectiveApplied: objApplied,
		Warnings:         warnings,
		ElapsedMs:        time.Since(started).Milliseconds(),
	}
}
