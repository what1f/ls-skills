package search

import (
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/what1f/ls-skills/tools/webx/cli/internal/providers"
)

// DefaultDemoteHosts lists low-signal scraper/repost farms demoted unless explicitly targeted.
var DefaultDemoteHosts = []string{
	"csdn.net",
	"jb51.net",
	"codenong.com",
	"iter01.com",
	"programmersought.com",
	"codeleading.com",
	"developpaper.com",
	"twblogs.net",
}

var shellTexts = map[string]struct{}{
	"loading":                                   {},
	"loading please wait":                       {},
	"please wait":                               {},
	"just a moment":                             {},
	"one moment please":                         {},
	"redirecting":                               {},
	"attention required cloudflare":             {},
	"checking your browser before accessing":    {},
	"checking if the site connection is secure": {},
	"verifying you are human this may take a few seconds": {},
	"enable javascript and cookies to continue":           {},
	"javascript is required":                              {},
	"请稍候":                                                 {},
	"加载中":                                                 {},
	"正在加载":                                                {},
}

// RankOptions controls hit filtering and ranking.
type RankOptions struct {
	Query               string
	Recency             string
	Domains             []string
	ExcludeDomains      []string
	PathFilters         []PathFilter
	ExcludePathFilters  []PathFilter
	UseDefaultDemotions bool
	DemoteHosts         []string
	PreferHosts         []string
	Now                 time.Time
}

// PostprocessHits sanitizes, filters, and enforces site rules on raw hits.
func PostprocessHits(hits []providers.Hit, opts RankOptions) []providers.Hit {
	out := make([]providers.Hit, 0, len(hits))
	for _, h := range hits {
		u, err := url.Parse(strings.TrimSpace(h.URL))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			continue
		}
		if len(opts.ExcludeDomains) > 0 && URLMatchesAnyDomain(h.URL, opts.ExcludeDomains) {
			continue
		}
		excludedByPath := false
		for _, pf := range opts.ExcludePathFilters {
			if URLMatchesPathFilter(h.URL, pf) {
				excludedByPath = true
				break
			}
		}
		if excludedByPath {
			continue
		}
		if len(opts.Domains) > 0 && !URLMatchesAnyDomain(h.URL, opts.Domains) {
			continue
		}
		h.URL = strings.TrimSpace(h.URL)
		h.Title = cleanWhitespace(h.Title)
		if h.Title == "" {
			h.Title = h.URL
		}
		h.Snippet = cleanWhitespace(h.Snippet)
		out = append(out, h)
	}
	return out
}

// MergeHits deduplicates hits across providers and boosts multi-source consensus hits.
func MergeHits(batches [][]providers.Hit) []providers.Hit {
	type merged struct {
		hit        providers.Hit
		score      float64
		firstOrder int
	}
	byKey := map[string]*merged{}
	order := 0

	for _, batch := range batches {
		for rankIdx, h := range batch {
			key := NormalizeURLForDedup(h.URL)
			rrf := 1.0 / float64(rankIdx+6)
			if existing, ok := byKey[key]; ok {
				existing.score += rrf + 0.15 // consensus bonus
				for _, src := range h.Sources {
					if !slices.Contains(existing.hit.Sources, src) {
						existing.hit.Sources = append(existing.hit.Sources, src)
					}
				}
				if len(h.Snippet) > len(existing.hit.Snippet) && !isShellText(h.Snippet) {
					existing.hit.Snippet = h.Snippet
				}
				if existing.hit.PublishedAt == "" && h.PublishedAt != "" {
					existing.hit.PublishedAt = h.PublishedAt
				}
				if isShellText(existing.hit.Title) && !isShellText(h.Title) {
					existing.hit.Title = h.Title
				}
			} else {
				cp := h
				cp.Sources = slices.Clone(h.Sources)
				byKey[key] = &merged{
					hit:        cp,
					score:      rrf,
					firstOrder: order,
				}
				order++
			}
		}
	}

	items := make([]*merged, 0, len(byKey))
	for _, m := range byKey {
		items = append(items, m)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if len(items[i].hit.Sources) != len(items[j].hit.Sources) {
			return len(items[i].hit.Sources) > len(items[j].hit.Sources)
		}
		if items[i].score != items[j].score {
			return items[i].score > items[j].score
		}
		return items[i].firstOrder < items[j].firstOrder
	})

	out := make([]providers.Hit, 0, len(items))
	for _, m := range items {
		out = append(out, m.hit)
	}
	return out
}

// RankHits applies stable tier-based re-ranking (recency buckets, demotions, preferences, shell penalty).
func RankHits(hits []providers.Hit, opts RankOptions) []providers.Hit {
	if len(hits) <= 1 {
		return hits
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	cutoff := recencyCutoff(opts.Recency, now)

	var demote []string
	if opts.UseDefaultDemotions {
		demote = append(demote, DefaultDemoteHosts...)
	}
	demote = append(demote, opts.DemoteHosts...)

	wantsLLMsTxt := strings.Contains(strings.ToLower(opts.Query), "llms")

	type entry struct {
		hit  providers.Hit
		tier int
		idx  int
	}
	entries := make([]entry, len(hits))
	for i, h := range hits {
		host := HostOf(h.URL)
		targeted := len(opts.Domains) > 0 && URLMatchesAnyDomain(h.URL, opts.Domains)
		preferred := matchesHostList(host, opts.PreferHosts)
		demoted := !targeted && !preferred && matchesHostList(host, demote)

		bucket := 0
		if cutoff != "" {
			date := datePrefix(h.PublishedAt)
			switch {
			case date == "":
				bucket = 1
			case date >= cutoff:
				bucket = 0
			default:
				bucket = 10 // stale tier
			}
		}

		tier := bucket
		if demoted {
			tier++
		}
		if preferred {
			tier--
		}
		for _, pf := range opts.PathFilters {
			if URLMatchesPathFilter(h.URL, pf) {
				tier--
				break
			}
		}
		if !wantsLLMsTxt && !targeted && isLLMsTxtURL(h.URL) {
			tier += 2
		}
		if isShellText(h.Title) {
			tier += 2
		} else if isShellText(h.Snippet) {
			tier++
		}

		entries[i] = entry{hit: h, tier: tier, idx: i}
	}

	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].tier != entries[j].tier {
			return entries[i].tier < entries[j].tier
		}
		return entries[i].idx < entries[j].idx
	})

	out := make([]providers.Hit, len(entries))
	for i, e := range entries {
		out[i] = e.hit
	}
	return out
}

func matchesHostList(host string, list []string) bool {
	if host == "" {
		return false
	}
	for _, d := range list {
		if MatchesDomain(host, d) {
			return true
		}
	}
	return false
}

func recencyCutoff(recency string, now time.Time) string {
	switch recency {
	case "day":
		return now.AddDate(0, 0, -1).Format("2006-01-02")
	case "week":
		return now.AddDate(0, 0, -7).Format("2006-01-02")
	case "month":
		return now.AddDate(0, 0, -30).Format("2006-01-02")
	case "year":
		return now.AddDate(0, 0, -365).Format("2006-01-02")
	default:
		return ""
	}
}

func datePrefix(s string) string {
	if len(s) >= 10 && s[4] == '-' && s[7] == '-' {
		return s[:10]
	}
	return ""
}

func isLLMsTxtURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	p := strings.ToLower(u.Path)
	return strings.HasSuffix(p, "/llms.txt") || strings.HasSuffix(p, "/llms-full.txt") || strings.HasSuffix(p, "/llms-small.txt")
}

func isShellText(s string) bool {
	norm := strings.ToLower(strings.TrimSpace(s))
	norm = strings.Trim(norm, ".!… ")
	if norm == "" {
		return false
	}
	_, ok := shellTexts[norm]
	return ok
}

func cleanWhitespace(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}
