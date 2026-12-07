package search

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/what1f/ls-skills/tools/webx/cli/internal/config"
	"github.com/what1f/ls-skills/tools/webx/cli/internal/health"
	"github.com/what1f/ls-skills/tools/webx/cli/internal/providers"
)

// Options controls a search invocation.
type Options struct {
	Query          string
	Limit          int
	Recency        string
	Domains        []string
	ExcludeDomains []string
	Providers      []string // explicit override; empty = automatic tiered routing
	Mode           config.SearchMode
	MergeSources   int
	Timeout        time.Duration
}

// Attempt records one provider execution attempt for transparency/debugging.
type Attempt struct {
	Provider  string `json:"provider"`
	Mode      string `json:"mode"` // "keyed" or "free"
	OK        bool   `json:"ok"`
	Hits      int    `json:"hits"`
	ElapsedMs int64  `json:"elapsed_ms"`
	Error     string `json:"error,omitempty"`
}

// Response is the final aggregated search output.
type Response struct {
	Query         string          `json:"query"`
	Mode          string          `json:"mode"`
	ProvidersUsed []string        `json:"providers_used"`
	Hits          []providers.Hit `json:"hits"`
	Attempts      []Attempt       `json:"attempts"`
	Warnings      []string        `json:"warnings,omitempty"`
	ElapsedMs     int64           `json:"elapsed_ms"`
}

// Engine executes searches with priority failover, optional parallel merge, and circuit breaking.
type Engine struct {
	Cfg      *config.Config
	Health   *health.Store
	Registry *providers.Registry
}

// Search runs the query according to Options and Config.
func (e *Engine) Search(ctx context.Context, opts Options) (*Response, error) {
	started := time.Now()
	pq := ParseQuery(opts.Query, opts.Domains, opts.ExcludeDomains)
	if pq.Keywords == "" && len(pq.Domains) == 0 {
		return nil, fmt.Errorf("empty search query")
	}

	limit := opts.Limit
	if limit <= 0 {
		limit = 10
	}
	if limit > 30 {
		limit = 30
	}

	mode := opts.Mode
	if mode == "" {
		mode = e.Cfg.Search.Mode
	}
	if mode == "" {
		mode = config.ModeFailover
	}

	candidates, explicit, err := e.resolveCandidates(opts.Providers)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("no search providers enabled (check config search.priority / search.disabled or run `webx providers`)")
	}

	// Filter cooling-down providers when we have multiple candidates.
	var warnings []string
	var healthy []string
	var cooling []string
	for _, id := range candidates {
		if cd := e.Health.Cooldown(id); cd != nil {
			cooling = append(cooling, id)
			if explicit && len(candidates) == 1 {
				warnings = append(warnings, fmt.Sprintf("%s is %s; trying anyway because requested explicitly", id, cd.Describe()))
				healthy = append(healthy, id)
			}
		} else {
			healthy = append(healthy, id)
		}
	}
	ordered := healthy
	if len(ordered) == 0 {
		// Everyone is cooling down: try full chain instead of failing immediately.
		ordered = candidates
		warnings = append(warnings, "all candidate providers are cooling down; probing in priority order")
	} else if len(cooling) > 0 && !explicit {
		ordered = append(ordered, cooling...)
	}

	overallTimeout := opts.Timeout
	if overallTimeout <= 0 {
		overallTimeout = 20 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, overallTimeout)
	defer cancel()

	req := providers.SearchRequest{
		Query:          pq.Keywords,
		RawQuery:       pq.Raw,
		Limit:          limit,
		Recency:        opts.Recency,
		Domains:        pq.Domains,
		ExcludeDomains: pq.ExcludeDomains,
	}
	if req.Query == "" {
		req.Query = pq.Raw
	}

	rankOpts := RankOptions{
		Query:               pq.Keywords,
		Recency:             opts.Recency,
		Domains:             pq.Domains,
		ExcludeDomains:      pq.ExcludeDomains,
		PathFilters:         pq.PathFilters,
		ExcludePathFilters:  pq.ExcludePathFilters,
		UseDefaultDemotions: e.Cfg.UseDefaultDemotions(),
		DemoteHosts:         e.Cfg.Search.Rank.DemoteHosts,
		PreferHosts:         e.Cfg.Search.Rank.PreferHosts,
	}

	var attempts []Attempt
	var providersUsed []string
	var finalHits []providers.Hit

	if mode == config.ModeMerge && len(ordered) > 1 {
		mergeN := opts.MergeSources
		if mergeN <= 0 {
			mergeN = e.Cfg.Search.MergeSources
		}
		if mergeN < 2 {
			mergeN = 2
		}
		if explicit && len(opts.Providers) > 1 {
			mergeN = len(ordered)
		}
		if mergeN > len(ordered) {
			mergeN = len(ordered)
		}

		// Run top-N concurrently, then fall back sequentially to any remaining providers if all fail.
		primary := ordered[:mergeN]
		rest := ordered[mergeN:]

		batches, primAttempts, primWarnings := e.runParallel(ctx, primary, req, rankOpts)
		attempts = append(attempts, primAttempts...)
		warnings = append(warnings, primWarnings...)

		var nonEmpty [][]providers.Hit
		for i, b := range batches {
			if len(b) > 0 {
				nonEmpty = append(nonEmpty, b)
				providersUsed = append(providersUsed, primary[i])
			}
		}
		if len(nonEmpty) > 0 {
			finalHits = RankHits(MergeHits(nonEmpty), rankOpts)
		} else if len(rest) > 0 {
			hits, used, fbAttempts, fbWarnings := e.runFailover(ctx, rest, req, rankOpts)
			attempts = append(attempts, fbAttempts...)
			warnings = append(warnings, fbWarnings...)
			if used != "" {
				providersUsed = []string{used}
				finalHits = hits
			}
		}
	} else {
		hits, used, foAttempts, foWarnings := e.runFailover(ctx, ordered, req, rankOpts)
		attempts = append(attempts, foAttempts...)
		warnings = append(warnings, foWarnings...)
		if used != "" {
			providersUsed = []string{used}
			finalHits = hits
		}
	}

	if len(finalHits) > limit {
		finalHits = finalHits[:limit]
	}
	if finalHits == nil {
		finalHits = []providers.Hit{}
	}
	if providersUsed == nil {
		providersUsed = []string{}
	}

	if len(providersUsed) == 0 && len(attempts) > 0 {
		// All attempts failed (not just empty results).
		allErrored := true
		var lastErr string
		for _, a := range attempts {
			if a.OK {
				allErrored = false
				break
			}
			lastErr = fmt.Sprintf("%s: %s", a.Provider, a.Error)
		}
		if allErrored {
			return &Response{
				Query:         pq.Raw,
				Mode:          string(mode),
				ProvidersUsed: []string{},
				Hits:          []providers.Hit{},
				Attempts:      attempts,
				Warnings:      warnings,
				ElapsedMs:     time.Since(started).Milliseconds(),
			}, fmt.Errorf("all search providers failed (last error: %s)", lastErr)
		}
	}

	return &Response{
		Query:         pq.Raw,
		Mode:          string(mode),
		ProvidersUsed: providersUsed,
		Hits:          finalHits,
		Attempts:      attempts,
		Warnings:      warnings,
		ElapsedMs:     time.Since(started).Milliseconds(),
	}, nil
}

func (e *Engine) resolveCandidates(explicit []string) ([]string, bool, error) {
	if len(explicit) == 0 {
		return e.Cfg.SearchChain(), false, nil
	}
	var out []string
	for _, raw := range explicit {
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			id, ok := config.CanonicalProvider(part)
			if !ok {
				return nil, true, fmt.Errorf("unknown provider %q (run `webx providers` to see available providers)", part)
			}
			spec, _ := config.LookupSpec(id)
			if !spec.SupportsSearch {
				return nil, true, fmt.Errorf("provider %q does not support search", id)
			}
			if !spec.SupportsFree && !e.Cfg.HasExplicitCredential(id) {
				return nil, true, fmt.Errorf("provider %q requires configuration (%s)", id, strings.Join(spec.EnvVars, " or "))
			}
			out = append(out, id)
		}
	}
	return out, true, nil
}

func (e *Engine) runFailover(ctx context.Context, ids []string, req providers.SearchRequest, rankOpts RankOptions) ([]providers.Hit, string, []Attempt, []string) {
	var attempts []Attempt
	var warnings []string

	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		hits, att, warn := e.callOne(ctx, id, req, rankOpts)
		attempts = append(attempts, att)
		if warn != "" {
			warnings = append(warnings, warn)
		}
		if att.OK && len(hits) > 0 {
			return hits, id, attempts, warnings
		}
		if att.OK && len(hits) == 0 {
			// Empty hits: if there are more providers, try the next one; if last, return empty OK.
			continue
		}
	}
	// If at least one succeeded with 0 hits, return empty result cleanly.
	for _, a := range attempts {
		if a.OK {
			return []providers.Hit{}, a.Provider, attempts, warnings
		}
	}
	return nil, "", attempts, warnings
}

func (e *Engine) runParallel(ctx context.Context, ids []string, req providers.SearchRequest, rankOpts RankOptions) ([][]providers.Hit, []Attempt, []string) {
	batches := make([][]providers.Hit, len(ids))
	attempts := make([]Attempt, len(ids))
	warns := make([]string, len(ids))

	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func(idx int, pid string) {
			defer wg.Done()
			hits, att, warn := e.callOne(ctx, pid, req, rankOpts)
			batches[idx] = hits
			attempts[idx] = att
			warns[idx] = warn
		}(i, id)
	}
	wg.Wait()

	var warnings []string
	for _, w := range warns {
		if w != "" {
			warnings = append(warnings, w)
		}
	}
	return batches, attempts, warnings
}

func (e *Engine) callOne(ctx context.Context, id string, req providers.SearchRequest, rankOpts RankOptions) ([]providers.Hit, Attempt, string) {
	p, ok := e.Registry.Search(id)
	if !ok {
		return nil, Attempt{Provider: id, Error: "provider not registered"}, ""
	}

	keyless := e.Cfg.UseKeyless(id)
	modeLabel := "keyed"
	if keyless {
		modeLabel = "free"
	}

	perTimeout := 12 * time.Second
	if keyless {
		perTimeout = 8 * time.Second
	}
	pctx, cancel := context.WithTimeout(ctx, perTimeout)
	defer cancel()

	t0 := time.Now()
	res, err := p.Search(pctx, e.Cfg, req)
	elapsed := time.Since(t0).Milliseconds()

	if err != nil {
		var perr *providers.ProviderError
		var warn string
		if errors.As(err, &perr) {
			kind := classifyError(perr)
			e.Health.RecordFailure(id, kind, perr.ShortReason(), keyless, perr.RetryAfter)
			if kind == health.FailureAuth {
				warn = fmt.Sprintf("%s auth failed (%s); falling back to next provider", id, perr.Message)
			}
		} else if errors.Is(err, context.DeadlineExceeded) {
			e.Health.RecordFailure(id, health.FailureTimeout, "timeout", keyless, 0)
		} else if !errors.Is(err, context.Canceled) {
			e.Health.RecordFailure(id, health.FailureNetwork, "network error", keyless, 0)
		}
		return nil, Attempt{
			Provider:  id,
			Mode:      modeLabel,
			OK:        false,
			ElapsedMs: elapsed,
			Error:     err.Error(),
		}, warn
	}

	e.Health.RecordSuccess(id)
	cleaned := PostprocessHits(res.Hits, rankOpts)
	ranked := RankHits(cleaned, rankOpts)
	return ranked, Attempt{
		Provider:  id,
		Mode:      modeLabel,
		OK:        true,
		Hits:      len(ranked),
		ElapsedMs: elapsed,
	}, ""
}

func classifyError(perr *providers.ProviderError) health.FailureKind {
	switch {
	case perr.Status == 429:
		return health.FailureRateLimit
	case perr.Status == 402:
		return health.FailureQuota
	case perr.Status == 401 || perr.Status == 403:
		return health.FailureAuth
	case perr.Status >= 500:
		return health.FailureServer
	case perr.Timeout:
		return health.FailureTimeout
	case perr.Network:
		return health.FailureNetwork
	default:
		return health.FailureNone
	}
}
