package search

import (
	"net/url"
	"slices"
	"strings"
)

// PathFilter represents a site:host/path prefix restriction.
type PathFilter struct {
	Host       string
	PathPrefix string
}

// ParsedQuery is a normalized search query with extracted site filters.
type ParsedQuery struct {
	Raw                string
	Keywords           string
	Domains            []string
	ExcludeDomains     []string
	PathFilters        []PathFilter
	ExcludePathFilters []PathFilter
}

// ParseQuery extracts inline site: and -site: directives and combines them with flag values.
func ParseQuery(raw string, extraDomains, extraExclude []string) ParsedQuery {
	pq := ParsedQuery{Raw: strings.TrimSpace(raw)}
	tokens := strings.Fields(pq.Raw)
	var kept []string

	addDomain := func(list *[]string, pathList *[]PathFilter, target string) {
		host, pathPrefix := splitSiteTarget(target)
		if host == "" {
			return
		}
		if pathPrefix != "" {
			pf := PathFilter{Host: host, PathPrefix: pathPrefix}
			if !slices.Contains(*pathList, pf) {
				*pathList = append(*pathList, pf)
			}
			// Positive site:host/path also constrains host.
			if list == &pq.Domains && !slices.Contains(*list, host) {
				*list = append(*list, host)
			}
			return
		}
		if !slices.Contains(*list, host) {
			*list = append(*list, host)
		}
	}

	for _, tok := range tokens {
		low := strings.ToLower(tok)
		switch {
		case strings.HasPrefix(low, "site:") && len(tok) > 5:
			addDomain(&pq.Domains, &pq.PathFilters, tok[5:])
		case strings.HasPrefix(low, "-site:") && len(tok) > 6:
			addDomain(&pq.ExcludeDomains, &pq.ExcludePathFilters, tok[6:])
		default:
			kept = append(kept, tok)
		}
	}

	for _, d := range extraDomains {
		addDomain(&pq.Domains, &pq.PathFilters, d)
	}
	for _, d := range extraExclude {
		addDomain(&pq.ExcludeDomains, &pq.ExcludePathFilters, d)
	}

	pq.Keywords = strings.TrimSpace(strings.Join(kept, " "))
	return pq
}

func splitSiteTarget(raw string) (host, pathPrefix string) {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, `"'`)
	if s == "" {
		return "", ""
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", ""
	}
	host = strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	if host == "" {
		return "", ""
	}
	p := strings.TrimRight(u.Path, "/")
	if p != "" && p != "/" {
		pathPrefix = p
	}
	return host, pathPrefix
}

// NormalizeRecency validates and normalizes a recency flag value.
func NormalizeRecency(v string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "":
		return "", true
	case "d", "day", "24h", "1d":
		return "day", true
	case "w", "week", "7d", "1w":
		return "week", true
	case "m", "month", "30d", "1m":
		return "month", true
	case "y", "year", "365d", "1y":
		return "year", true
	default:
		return "", false
	}
}

// MatchesDomain checks whether host equals or is a subdomain of domain.
func MatchesDomain(host, domain string) bool {
	h := strings.ToLower(strings.TrimPrefix(host, "www."))
	d := strings.ToLower(strings.TrimPrefix(domain, "www."))
	if h == "" || d == "" {
		return false
	}
	return h == d || strings.HasSuffix(h, "."+d)
}

// HostOf returns the normalized lowercase hostname (without www.) of a URL.
func HostOf(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
}

// URLMatchesAnyDomain checks whether rawURL matches any domain in list.
func URLMatchesAnyDomain(rawURL string, domains []string) bool {
	host := HostOf(rawURL)
	if host == "" {
		return false
	}
	for _, d := range domains {
		if MatchesDomain(host, d) {
			return true
		}
		// Treat x.com and twitter.com as interchangeable targets.
		if (d == "x.com" || d == "twitter.com") && (MatchesDomain(host, "x.com") || MatchesDomain(host, "twitter.com")) {
			return true
		}
	}
	return false
}

// URLMatchesPathFilter checks whether rawURL is under host/pathPrefix.
func URLMatchesPathFilter(rawURL string, pf PathFilter) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	if !MatchesDomain(host, pf.Host) {
		return false
	}
	path := strings.ToLower(u.Path)
	prefix := strings.ToLower(pf.PathPrefix)
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

// NormalizeURLForDedup strips tracking query params, fragments, and trailing slashes for deduplication.
func NormalizeURLForDedup(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return strings.TrimSpace(rawURL)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme == "http" {
		u.Scheme = "https"
	}
	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	if port := u.Port(); port != "" && port != "80" && port != "443" {
		u.Host = host + ":" + port
	} else {
		u.Host = host
	}
	u.Fragment = ""
	if u.Path != "/" {
		u.Path = strings.TrimRight(u.Path, "/")
	}
	if u.RawQuery != "" {
		q := u.Query()
		for key := range q {
			low := strings.ToLower(key)
			if strings.HasPrefix(low, "utm_") || low == "ref" || low == "fbclid" || low == "gclid" || low == "spm" || low == "nm_src" {
				q.Del(key)
			}
		}
		u.RawQuery = q.Encode()
	}
	return u.String()
}
