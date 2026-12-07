package config

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

const AppName = "webx"

// Tier controls whether a dual-mode provider uses its keyed API, keyless free endpoint, or auto-detects.
type Tier string

const (
	TierAuto Tier = "auto"
	TierPaid Tier = "paid"
	TierFree Tier = "free"
)

// SearchMode controls how search providers are executed.
type SearchMode string

const (
	ModeFailover SearchMode = "failover"
	ModeMerge    SearchMode = "merge"
)

// DefaultPriorityKeyed is the built-in priority for configured keyed / self-hosted search providers.
var DefaultPriorityKeyed = []string{
	"tavily",
	"brave",
	"exa",
	"parallel",
	"firecrawl",
	"perplexity",
	"deepseek",
	"keenable",
	"searxng",
	"anysearch",
}

// DefaultPriorityFree is the built-in priority for keyless free search providers,
// ordered by empirical quality, latency, and stability.
var DefaultPriorityFree = []string{
	"exa",
	"keenable",
	"anysearch",
	"parallel",
}

// DefaultFetchFallbackKeyed is the built-in remote fetch fallback order for keyed providers.
var DefaultFetchFallbackKeyed = []string{
	"firecrawl",
	"tavily",
	"parallel",
	"keenable",
	"deepseek",
	"anysearch",
	"jina",
}

// DefaultFetchFallbackFree is the built-in remote fetch fallback order for keyless providers.
var DefaultFetchFallbackFree = []string{
	"keenable",
	"parallel",
	"anysearch",
	"jina",
}

// ProviderSpec describes static metadata for a supported provider.
type ProviderSpec struct {
	ID             string   `json:"id"`
	Aliases        []string `json:"aliases"`
	SupportsSearch bool     `json:"supports_search"`
	SupportsFetch  bool     `json:"supports_fetch"`
	SupportsFree   bool     `json:"supports_free"`
	PaidOnly       bool     `json:"paid_only"`
	EnvVars        []string `json:"env_vars"`
	SignupURL      string   `json:"signup_url,omitempty"`
	Note           string   `json:"note"`
}

// Catalog lists all supported providers.
var Catalog = []ProviderSpec{
	{
		ID:             "exa",
		Aliases:        []string{"exa"},
		SupportsSearch: true,
		SupportsFetch:  false,
		SupportsFree:   true,
		EnvVars:        []string{"EXA_API_KEY"},
		SignupURL:      "https://dashboard.exa.ai/api-keys",
		Note:           "Keyless MCP (mcp.exa.ai); EXA_API_KEY switches to native REST /search",
	},
	{
		ID:             "keenable",
		Aliases:        []string{"keenable", "kn"},
		SupportsSearch: true,
		SupportsFetch:  true,
		SupportsFree:   true,
		EnvVars:        []string{"KEENABLE_API_KEY"},
		SignupURL:      "https://app.keenable.ai/console",
		Note:           "Keyless REST /v1/search/public & /v1/fetch/public; optional free key lifts quota to 100k/mo",
	},
	{
		ID:             "anysearch",
		Aliases:        []string{"anysearch", "as"},
		SupportsSearch: true,
		SupportsFetch:  true,
		SupportsFree:   true,
		EnvVars:        []string{"ANYSEARCH_API_KEY"},
		SignupURL:      "https://www.anysearch.com/console/api-keys",
		Note:           "Keyless REST /v1/search & /v1/extract; optional free key gives 1k/day",
	},
	{
		ID:             "parallel",
		Aliases:        []string{"parallel", "pl"},
		SupportsSearch: true,
		SupportsFetch:  true,
		SupportsFree:   true,
		EnvVars:        []string{"PARALLEL_API_KEY"},
		SignupURL:      "https://platform.parallel.ai/",
		Note:           "Keyless MCP (search.parallel.ai); PARALLEL_API_KEY switches to native REST",
	},
	{
		ID:             "tavily",
		Aliases:        []string{"tavily", "tvly"},
		SupportsSearch: true,
		SupportsFetch:  true,
		SupportsFree:   false,
		EnvVars:        []string{"TAVILY_API_KEY"},
		SignupURL:      "https://app.tavily.com/home",
		Note:           "Keyed REST /search & /extract (1,000 credits/mo free tier)",
	},
	{
		ID:             "brave",
		Aliases:        []string{"brave", "brave-free"},
		SupportsSearch: true,
		SupportsFetch:  false,
		SupportsFree:   false,
		EnvVars:        []string{"BRAVE_API_KEY", "BRAVE_SEARCH_API_KEY"},
		SignupURL:      "https://brave.com/search/api/",
		Note:           "Independent web index; fast news & general search",
	},
	{
		ID:             "firecrawl",
		Aliases:        []string{"firecrawl", "fc"},
		SupportsSearch: true,
		SupportsFetch:  true,
		SupportsFree:   false,
		EnvVars:        []string{"FIRECRAWL_API_KEY", "FIRECRAWL_API_URL"},
		SignupURL:      "https://firecrawl.dev",
		Note:           "Keyed cloud or self-hosted /v2/search & /v2/scrape (JS rendering)",
	},
	{
		ID:             "perplexity",
		Aliases:        []string{"perplexity", "pplx"},
		SupportsSearch: true,
		SupportsFetch:  false,
		SupportsFree:   false,
		EnvVars:        []string{"PERPLEXITY_API_KEY", "PERPLEXITY_BASE_URL"},
		SignupURL:      "https://www.perplexity.ai/account/api",
		Note:           "Perplexity Search API (/search)",
	},
	{
		ID:             "deepseek",
		Aliases:        []string{"deepseek", "ds"},
		SupportsSearch: true,
		SupportsFetch:  true,
		SupportsFree:   false,
		PaidOnly:       true,
		EnvVars:        []string{"WEBX_DEEPSEEK_API_KEY", "DEEPSEEK_API_KEY"},
		SignupURL:      "https://platform.deepseek.com/api_keys",
		Note:           "Paid DeepSeek Search/Fetch API; joins default pool with WEBX_DEEPSEEK_API_KEY or config key (generic DEEPSEEK_API_KEY works with --provider deepseek)",
	},
	{
		ID:             "searxng",
		Aliases:        []string{"searxng", "sxng"},
		SupportsSearch: true,
		SupportsFetch:  false,
		SupportsFree:   false,
		EnvVars:        []string{"SEARXNG_URL", "SEARXNG_ENDPOINT", "SEARXNG_TOKEN"},
		Note:           "Self-hosted SearXNG JSON search endpoint",
	},
	{
		ID:             "jina",
		Aliases:        []string{"jina"},
		SupportsSearch: false,
		SupportsFetch:  true,
		SupportsFree:   true,
		EnvVars:        []string{"JINA_API_KEY"},
		SignupURL:      "https://jina.ai/reader/",
		Note:           "Keyless r.jina.ai Markdown reader fallback (optional JINA_API_KEY for higher rate limits)",
	},
}

// Config is the resolved runtime configuration.
type Config struct {
	ConfigPath string                    `yaml:"-" json:"config_path"`
	CacheDir   string                    `yaml:"-" json:"cache_dir"`
	Search     SearchConfig              `yaml:"search" json:"search"`
	Fetch      FetchConfig               `yaml:"fetch" json:"fetch"`
	Providers  map[string]ProviderConfig `yaml:"providers" json:"providers"`
	GitHub     GitHubConfig              `yaml:"github,omitempty" json:"github,omitempty"`
}

// SearchConfig holds search routing and ranking settings.
type SearchConfig struct {
	Mode              SearchMode `yaml:"mode" json:"mode"`
	MergeSources      int        `yaml:"merge_sources" json:"merge_sources"`
	AllowFreeFallback *bool      `yaml:"allow_free_fallback" json:"allow_free_fallback"`
	Priority          []string   `yaml:"priority" json:"priority"`
	Disabled          []string   `yaml:"disabled" json:"disabled"`
	Rank              RankConfig `yaml:"rank" json:"rank"`
}

// RankConfig controls result post-ranking host rules.
type RankConfig struct {
	UseDefaultDemotions *bool    `yaml:"use_default_demotions" json:"use_default_demotions"`
	DemoteHosts         []string `yaml:"demote_hosts" json:"demote_hosts"`
	PreferHosts         []string `yaml:"prefer_hosts" json:"prefer_hosts"`
}

// FetchConfig controls web fetch behavior.
type FetchConfig struct {
	FallbackPriority    []string `yaml:"fallback_priority" json:"fallback_priority"`
	AllowRemoteFallback *bool    `yaml:"allow_remote_fallback" json:"allow_remote_fallback"`
	CacheTTL            string   `yaml:"cache_ttl" json:"cache_ttl"`
}

// ProviderConfig holds per-provider credentials and overrides.
type ProviderConfig struct {
	APIKey        string `yaml:"api_key,omitempty" json:"-"`
	BaseURL       string `yaml:"base_url,omitempty" json:"base_url,omitempty"`
	URL           string `yaml:"url,omitempty" json:"url,omitempty"`
	Token         string `yaml:"token,omitempty" json:"-"`
	BasicUsername string `yaml:"basic_username,omitempty" json:"-"`
	BasicPassword string `yaml:"basic_password,omitempty" json:"-"`
	Tier          Tier   `yaml:"tier,omitempty" json:"tier,omitempty"`

	// Runtime metadata (not persisted).
	KeySource string `yaml:"-" json:"key_source,omitempty"` // "explicit", "env", "env-generic", "config", ""
}

// GitHubConfig controls optional GitHub API authentication for fetch.
type GitHubConfig struct {
	Token string `yaml:"token,omitempty" json:"-"`
}

func boolPtr(b bool) *bool { return &b }

// DefaultConfig returns a clean default configuration.
func DefaultConfig() *Config {
	return &Config{
		ConfigPath: DefaultConfigPath(),
		CacheDir:   DefaultCacheDir(),
		Search: SearchConfig{
			Mode:              ModeFailover,
			MergeSources:      2,
			AllowFreeFallback: boolPtr(true),
			Priority:          []string{},
			Disabled:          []string{},
			Rank: RankConfig{
				UseDefaultDemotions: boolPtr(true),
				DemoteHosts:         []string{},
				PreferHosts:         []string{},
			},
		},
		Fetch: FetchConfig{
			FallbackPriority:    []string{},
			AllowRemoteFallback: boolPtr(true),
			CacheTTL:            "10m",
		},
		Providers: map[string]ProviderConfig{},
	}
}

// DefaultConfigPath returns $WEBX_CONFIG or $XDG_CONFIG_HOME/webx/config.yaml.
func DefaultConfigPath() string {
	if p := strings.TrimSpace(os.Getenv("WEBX_CONFIG")); p != "" {
		return p
	}
	base := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if base == "" {
		if home, err := os.UserHomeDir(); err == nil {
			base = filepath.Join(home, ".config")
		} else {
			base = "."
		}
	}
	return filepath.Join(base, AppName, "config.yaml")
}

// DefaultCacheDir returns $WEBX_CACHE_DIR or $XDG_CACHE_HOME/webx.
func DefaultCacheDir() string {
	if p := strings.TrimSpace(os.Getenv("WEBX_CACHE_DIR")); p != "" {
		return p
	}
	base := strings.TrimSpace(os.Getenv("XDG_CACHE_HOME"))
	if base == "" {
		if home, err := os.UserHomeDir(); err == nil {
			base = filepath.Join(home, ".cache")
		} else {
			base = os.TempDir()
		}
	}
	return filepath.Join(base, AppName)
}

// Load reads config from disk (if present) and overlays environment variables.
func Load() (*Config, []string, error) {
	cfg := DefaultConfig()
	var warnings []string

	data, err := os.ReadFile(cfg.ConfigPath)
	if err != nil {
		if !os.IsNotExist(err) {
			warnings = append(warnings, fmt.Sprintf("cannot read config %s: %v (using defaults)", cfg.ConfigPath, err))
		}
	} else if len(strings.TrimSpace(string(data))) > 0 {
		if err := yaml.Unmarshal(data, cfg); err != nil {
			return nil, nil, fmt.Errorf("invalid config YAML in %s: %w", cfg.ConfigPath, err)
		}
	}

	if cfg.Providers == nil {
		cfg.Providers = map[string]ProviderConfig{}
	}
	if cfg.Search.Mode == "" {
		cfg.Search.Mode = ModeFailover
	}
	if cfg.Search.MergeSources <= 0 {
		cfg.Search.MergeSources = 2
	}
	if cfg.Search.AllowFreeFallback == nil {
		cfg.Search.AllowFreeFallback = boolPtr(true)
	}
	if cfg.Search.Rank.UseDefaultDemotions == nil {
		cfg.Search.Rank.UseDefaultDemotions = boolPtr(true)
	}
	if cfg.Fetch.AllowRemoteFallback == nil {
		cfg.Fetch.AllowRemoteFallback = boolPtr(true)
	}
	if strings.TrimSpace(cfg.Fetch.CacheTTL) == "" {
		cfg.Fetch.CacheTTL = "10m"
	}

	cfg.Search.Priority = normalizeProviderList(cfg.Search.Priority)
	cfg.Search.Disabled = normalizeProviderList(cfg.Search.Disabled)
	cfg.Fetch.FallbackPriority = normalizeProviderList(cfg.Fetch.FallbackPriority)
	cfg.Search.Rank.DemoteHosts = normalizeHosts(cfg.Search.Rank.DemoteHosts)
	cfg.Search.Rank.PreferHosts = normalizeHosts(cfg.Search.Rank.PreferHosts)

	applyEnvOverrides(cfg)
	return cfg, warnings, nil
}

func applyEnvOverrides(cfg *Config) {
	setKey := func(id string, envNames ...string) {
		p := cfg.Providers[id]
		if p.APIKey != "" {
			p.KeySource = "config"
		}
		for _, env := range envNames {
			if v := strings.TrimSpace(os.Getenv(env)); v != "" {
				p.APIKey = v
				p.KeySource = "env"
				break
			}
		}
		cfg.Providers[id] = p
	}

	setKey("exa", "EXA_API_KEY")
	setKey("keenable", "KEENABLE_API_KEY")
	setKey("anysearch", "ANYSEARCH_API_KEY")
	setKey("parallel", "PARALLEL_API_KEY")
	setKey("tavily", "TAVILY_API_KEY")
	setKey("brave", "BRAVE_API_KEY", "BRAVE_SEARCH_API_KEY")
	setKey("firecrawl", "FIRECRAWL_API_KEY")
	setKey("perplexity", "PERPLEXITY_API_KEY")
	setKey("jina", "JINA_API_KEY")

	// Firecrawl self-hosted base URL
	if v := strings.TrimSpace(os.Getenv("FIRECRAWL_API_URL")); v != "" {
		p := cfg.Providers["firecrawl"]
		p.BaseURL = v
		if p.KeySource == "" {
			p.KeySource = "env"
		}
		cfg.Providers["firecrawl"] = p
	}

	// Perplexity base URL override
	if v := strings.TrimSpace(os.Getenv("PERPLEXITY_BASE_URL")); v != "" {
		p := cfg.Providers["perplexity"]
		p.BaseURL = v
		cfg.Providers["perplexity"] = p
	}

	// DeepSeek: explicit WEBX_DEEPSEEK_API_KEY or config joins default keyed pool;
	// generic DEEPSEEK_API_KEY is honored on explicit --provider deepseek so chat users aren't billed unexpectedly.
	{
		p := cfg.Providers["deepseek"]
		explicitEnv := strings.TrimSpace(os.Getenv("WEBX_DEEPSEEK_API_KEY"))
		genericEnv := strings.TrimSpace(os.Getenv("DEEPSEEK_API_KEY"))
		switch {
		case explicitEnv != "":
			p.APIKey = explicitEnv
			p.KeySource = "explicit"
		case strings.TrimSpace(p.APIKey) != "":
			p.KeySource = "config"
		case genericEnv != "":
			p.APIKey = genericEnv
			p.KeySource = "env-generic"
		}
		cfg.Providers["deepseek"] = p
	}

	// SearXNG endpoint and auth
	{
		p := cfg.Providers["searxng"]
		if p.URL == "" && p.BaseURL != "" {
			p.URL = p.BaseURL
		}
		if p.URL != "" {
			p.KeySource = "config"
		}
		for _, env := range []string{"SEARXNG_URL", "SEARXNG_ENDPOINT"} {
			if v := strings.TrimSpace(os.Getenv(env)); v != "" {
				p.URL = v
				p.KeySource = "env"
				break
			}
		}
		if v := strings.TrimSpace(os.Getenv("SEARXNG_TOKEN")); v != "" {
			p.Token = v
		}
		if v := strings.TrimSpace(os.Getenv("SEARXNG_BASIC_USERNAME")); v != "" {
			p.BasicUsername = v
		}
		if v := strings.TrimSpace(os.Getenv("SEARXNG_BASIC_PASSWORD")); v != "" {
			p.BasicPassword = v
		}
		cfg.Providers["searxng"] = p
	}

	// GitHub token for structured fetch
	for _, env := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			cfg.GitHub.Token = v
			break
		}
	}
}

// CanonicalProvider resolves a provider name or alias to its canonical ID.
func CanonicalProvider(name string) (string, bool) {
	q := strings.ToLower(strings.TrimSpace(name))
	for _, spec := range Catalog {
		if spec.ID == q || slices.Contains(spec.Aliases, q) {
			return spec.ID, true
		}
	}
	return "", false
}

// LookupSpec returns metadata for a canonical provider ID.
func LookupSpec(id string) (ProviderSpec, bool) {
	for _, spec := range Catalog {
		if spec.ID == id {
			return spec, true
		}
	}
	return ProviderSpec{}, false
}

func normalizeProviderList(in []string) []string {
	out := make([]string, 0, len(in))
	for _, raw := range in {
		if id, ok := CanonicalProvider(raw); ok && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

func normalizeHosts(in []string) []string {
	out := make([]string, 0, len(in))
	for _, raw := range in {
		h := strings.ToLower(strings.TrimSpace(raw))
		h = strings.TrimPrefix(h, "https://")
		h = strings.TrimPrefix(h, "http://")
		h = strings.TrimPrefix(h, "*.")
		h = strings.TrimPrefix(h, "www.")
		if idx := strings.IndexByte(h, '/'); idx >= 0 {
			h = h[:idx]
		}
		if h != "" && !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	return out
}

// AllowFreeFallback reports whether keyless fallback is enabled.
func (c *Config) AllowFreeFallback() bool {
	return c.Search.AllowFreeFallback == nil || *c.Search.AllowFreeFallback
}

// UseDefaultDemotions reports whether built-in content-farm demotions are enabled.
func (c *Config) UseDefaultDemotions() bool {
	return c.Search.Rank.UseDefaultDemotions == nil || *c.Search.Rank.UseDefaultDemotions
}

// AllowRemoteFetchFallback reports whether remote fetch extractors may run on local failure.
func (c *Config) AllowRemoteFetchFallback() bool {
	return c.Fetch.AllowRemoteFallback == nil || *c.Fetch.AllowRemoteFallback
}

// CacheDuration returns the parsed fetch cache TTL.
func (c *Config) CacheDuration() time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(c.Fetch.CacheTTL)); err == nil && d >= 0 {
		return d
	}
	return 10 * time.Minute
}

// IsDisabled returns true if the provider is listed in search.disabled.
func (c *Config) IsDisabled(id string) bool {
	return slices.Contains(c.Search.Disabled, id)
}

// Provider returns the ProviderConfig for id.
func (c *Config) Provider(id string) ProviderConfig {
	if c.Providers == nil {
		return ProviderConfig{}
	}
	return c.Providers[id]
}

// HasKeyedAccess reports whether provider id has credentials/endpoint configured for keyed/self-hosted mode
// in default automatic routing.
func (c *Config) HasKeyedAccess(id string) bool {
	p := c.Provider(id)
	if p.Tier == TierFree {
		return false
	}
	switch id {
	case "searxng":
		return strings.TrimSpace(p.URL) != ""
	case "firecrawl":
		return strings.TrimSpace(p.APIKey) != "" || strings.TrimSpace(p.BaseURL) != ""
	case "deepseek":
		return p.APIKey != "" && (p.KeySource == "explicit" || p.KeySource == "config")
	default:
		return strings.TrimSpace(p.APIKey) != ""
	}
}

// HasExplicitCredential reports whether provider id can run when explicitly requested via --provider.
func (c *Config) HasExplicitCredential(id string) bool {
	p := c.Provider(id)
	switch id {
	case "searxng":
		return strings.TrimSpace(p.URL) != ""
	case "firecrawl":
		return strings.TrimSpace(p.APIKey) != "" || strings.TrimSpace(p.BaseURL) != ""
	default:
		return strings.TrimSpace(p.APIKey) != ""
	}
}

// UseKeyless reports whether provider id should run in keyless free mode right now.
func (c *Config) UseKeyless(id string) bool {
	spec, ok := LookupSpec(id)
	if !ok || !spec.SupportsFree {
		return false
	}
	p := c.Provider(id)
	switch p.Tier {
	case TierFree:
		return true
	case TierPaid:
		return false
	default:
		return !c.HasKeyedAccess(id)
	}
}

// SearchChain returns the ordered list of search provider IDs for automatic routing:
//   - If search.priority is non-empty, respects that exact order (skipping disabled or unconfigured keyed-only sources).
//   - Otherwise, places all configured keyed/self-hosted providers first (in DefaultPriorityKeyed order),
//     followed by keyless free providers (in DefaultPriorityFree order, if allow_free_fallback is true).
func (c *Config) SearchChain() []string {
	var chain []string
	addIfEligible := func(id string, allowFree bool) {
		if c.IsDisabled(id) || slices.Contains(chain, id) {
			return
		}
		spec, ok := LookupSpec(id)
		if !ok || !spec.SupportsSearch {
			return
		}
		if c.HasKeyedAccess(id) {
			chain = append(chain, id)
			return
		}
		if allowFree && spec.SupportsFree && c.Provider(id).Tier != TierPaid {
			chain = append(chain, id)
		}
	}

	if len(c.Search.Priority) > 0 {
		for _, id := range c.Search.Priority {
			addIfEligible(id, true)
		}
		return chain
	}

	hasKeyed := false
	for _, id := range DefaultPriorityKeyed {
		if c.HasKeyedAccess(id) && !c.IsDisabled(id) {
			hasKeyed = true
			addIfEligible(id, false)
		}
	}

	if !hasKeyed || c.AllowFreeFallback() {
		for _, id := range DefaultPriorityFree {
			addIfEligible(id, true)
		}
	}
	return chain
}

// FetchFallbackChain returns the ordered list of remote fetch providers for fallback extraction.
func (c *Config) FetchFallbackChain() []string {
	if !c.AllowRemoteFetchFallback() {
		return nil
	}
	var chain []string
	addIfEligible := func(id string, allowFree bool) {
		if c.IsDisabled(id) || slices.Contains(chain, id) {
			return
		}
		spec, ok := LookupSpec(id)
		if !ok || !spec.SupportsFetch {
			return
		}
		if c.HasKeyedAccess(id) {
			chain = append(chain, id)
			return
		}
		if allowFree && spec.SupportsFree && c.Provider(id).Tier != TierPaid {
			chain = append(chain, id)
		}
	}

	if len(c.Fetch.FallbackPriority) > 0 {
		for _, id := range c.Fetch.FallbackPriority {
			addIfEligible(id, true)
		}
		return chain
	}

	for _, id := range DefaultFetchFallbackKeyed {
		if c.HasKeyedAccess(id) {
			addIfEligible(id, false)
		}
	}
	for _, id := range DefaultFetchFallbackFree {
		addIfEligible(id, true)
	}
	return chain
}

// TemplateYAML returns a commented starter config.yaml for `webx config init`.
func TemplateYAML() string {
	return `# webx configuration
# Environment variables (e.g. TAVILY_API_KEY, BRAVE_API_KEY, EXA_API_KEY) override values here.

search:
  # failover (default): try providers in priority order and stop on first success.
  # merge: query top merge_sources healthy providers in parallel and consensus-rank.
  mode: failover
  merge_sources: 2
  # Allow falling back to keyless free providers if all keyed providers fail.
  allow_free_fallback: true
  # Leave empty for automatic tiered order (configured keyed providers first, then free pool:
  # exa -> keenable -> anysearch -> parallel). Specify an explicit list to override order.
  priority: []
  # Providers to disable completely.
  disabled: []
  rank:
    use_default_demotions: true
    demote_hosts: []
    prefer_hosts: []

fetch:
  allow_remote_fallback: true
  fallback_priority: []
  cache_ttl: 10m

providers:
  tavily:
    api_key: ""
  brave:
    api_key: ""
  exa:
    api_key: ""
    tier: auto # auto | paid | free
  parallel:
    api_key: ""
    tier: auto
  firecrawl:
    api_key: ""
    base_url: "" # optional self-hosted Firecrawl URL
  perplexity:
    api_key: ""
    base_url: ""
  deepseek:
    api_key: "" # paid DeepSeek Search/Fetch API (or set WEBX_DEEPSEEK_API_KEY)
  keenable:
    api_key: ""
    tier: auto
  anysearch:
    api_key: ""
    tier: auto
  searxng:
    url: ""
    token: ""
  jina:
    api_key: ""
`
}
