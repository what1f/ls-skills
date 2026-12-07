// Command webx provides multi-provider web search (with priority failover, circuit breaking,
// and optional merge) and clean local-first web page fetching for humans and AI agents.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/what1f/ls-skills/packages/go/clikit"
	"github.com/what1f/ls-skills/tools/webx/cli/internal/config"
	"github.com/what1f/ls-skills/tools/webx/cli/internal/fetch"
	"github.com/what1f/ls-skills/tools/webx/cli/internal/health"
	"github.com/what1f/ls-skills/tools/webx/cli/internal/providers"
	"github.com/what1f/ls-skills/tools/webx/cli/internal/search"
)

const name = "webx"

const usage = `webx - Multi-provider web search and clean web page extraction.

Usage:
  webx <command> [flags]

Commands:
  search      Search the web with tiered priority failover or parallel merge
  fetch       Fetch a URL and extract clean Markdown (local-first + fallback)
  providers   Show provider status, effective priority order, and credentials
  config      Inspect effective config or initialize config.json
  version     Print version information

Flags:
  -h, --help   Show help
  --version    Print version

Run 'webx <command> --help' for command flags.
`

type stringSlice []string

func (s *stringSlice) String() string { return strings.Join(*s, ",") }
func (s *stringSlice) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			*s = append(*s, part)
		}
	}
	return nil
}

// deps allows tests to inject custom providers or local HTTP clients.
type deps struct {
	registry    *providers.Registry
	localClient *fetch.Engine
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, nil)) }

func run(args []string, stdout, stderr io.Writer, d *deps) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return clikit.ExitUsage
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch cmd, rest := args[0], args[1:]; cmd {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return clikit.ExitOK
	case "--version":
		fmt.Fprintln(stdout, clikit.Build(name))
		return clikit.ExitOK
	case "version":
		return clikit.RunVersion(name, rest, stdout, stderr)
	case "search":
		return runSearch(ctx, rest, stdout, stderr, d)
	case "fetch":
		return runFetch(ctx, rest, stdout, stderr, d)
	case "providers":
		return runProviders(rest, stdout, stderr)
	case "config":
		return runConfig(rest, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n%s", cmd, usage)
		return clikit.ExitUsage
	}
}

func runSearch(ctx context.Context, args []string, stdout, stderr io.Writer, d *deps) int {
	fs := clikit.NewFlagSet(name, "search", "Search the web with automatic priority failover or parallel merge.", "[flags] <query...>")
	limit := fs.Int("limit", 10, "maximum results to return (1-30)")
	recency := fs.String("recency", "", "time filter: day, week, month, or year")
	mode := fs.String("mode", "", "routing mode: failover (default) or merge")
	mergeN := fs.Int("merge-sources", 0, "number of concurrent providers in merge mode")
	timeoutSec := fs.Int("timeout", 20, "overall search timeout in seconds")
	var sites, excludeSites, providerList stringSlice
	fs.Var(&sites, "site", "restrict results to domain (repeatable)")
	fs.Var(&excludeSites, "exclude-site", "exclude domain from results (repeatable)")
	fs.Var(&providerList, "provider", "override provider(s), comma-separated or repeatable")

	reordered := reorderFlags(args, map[string]bool{
		"format": true, "limit": true, "recency": true, "mode": true,
		"merge-sources": true, "timeout": true, "site": true,
		"exclude-site": true, "provider": true,
	}, map[string]bool{})

	format, code, done := fs.Parse(reordered, stdout, stderr)
	if done {
		return code
	}

	query := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if query == "" {
		return clikit.Fail(stdout, stderr, format, clikit.Usagef("search requires a query (see --help)"))
	}
	normRecency, ok := search.NormalizeRecency(*recency)
	if !ok {
		return clikit.Fail(stdout, stderr, format, clikit.Usagef("invalid --recency %q (want day, week, month, or year)", *recency))
	}
	var searchMode config.SearchMode
	if *mode != "" {
		switch config.SearchMode(strings.ToLower(strings.TrimSpace(*mode))) {
		case config.ModeFailover:
			searchMode = config.ModeFailover
		case config.ModeMerge:
			searchMode = config.ModeMerge
		default:
			return clikit.Fail(stdout, stderr, format, clikit.Usagef("invalid --mode %q (want failover or merge)", *mode))
		}
	}

	cfg, cfgWarns, err := config.Load()
	if err != nil {
		return clikit.Fail(stdout, stderr, format, err)
	}
	reg := providers.NewRegistry(nil)
	if d != nil && d.registry != nil {
		reg = d.registry
	}
	engine := &search.Engine{
		Cfg:      cfg,
		Health:   health.NewStore(cfg.CacheDir),
		Registry: reg,
	}

	resp, err := engine.Search(ctx, search.Options{
		Query:          query,
		Limit:          *limit,
		Recency:        normRecency,
		Domains:        sites,
		ExcludeDomains: excludeSites,
		Providers:      providerList,
		Mode:           searchMode,
		MergeSources:   *mergeN,
		Timeout:        time.Duration(*timeoutSec) * time.Second,
	})
	if err != nil {
		return clikit.Fail(stdout, stderr, format, err)
	}
	resp.Warnings = append(cfgWarns, resp.Warnings...)

	if format == clikit.FormatJSON {
		_ = clikit.WriteOK(stdout, resp)
		return clikit.ExitOK
	}

	printSearchText(stdout, stderr, resp)
	return clikit.ExitOK
}

func printSearchText(stdout, stderr io.Writer, resp *search.Response) {
	for _, w := range resp.Warnings {
		fmt.Fprintf(stderr, "warning: %s\n", w)
	}
	if len(resp.Hits) == 0 {
		fmt.Fprintf(stdout, "No results for %q\n", resp.Query)
		return
	}
	for i, h := range resp.Hits {
		fmt.Fprintf(stdout, "%d. %s\n", i+1, h.Title)
		meta := h.URL
		if h.PublishedAt != "" {
			meta += " (" + h.PublishedAt + ")"
		}
		fmt.Fprintf(stdout, "   %s\n", meta)
		if h.Snippet != "" {
			fmt.Fprintf(stdout, "   %s\n", h.Snippet)
		}
		fmt.Fprintln(stdout)
	}
	fmt.Fprintf(stderr, "[webx: %d hits via %s (%s) in %dms]\n",
		len(resp.Hits), strings.Join(resp.ProvidersUsed, ","), resp.Mode, resp.ElapsedMs)
}

func runFetch(ctx context.Context, args []string, stdout, stderr io.Writer, d *deps) int {
	fs := clikit.NewFlagSet(name, "fetch", "Fetch a URL and return clean Markdown (local-first with remote anti-bot fallback).", "[flags] <url>")
	maxChars := fs.Int("max-chars", 16000, "maximum characters to return")
	offset := fs.Int("offset", 0, "character offset for pagination")
	objective := fs.String("objective", "", "extract only passages relevant to this question/topic")
	raw := fs.Bool("raw", false, "return raw response text without HTML-to-Markdown conversion")
	provider := fs.String("provider", "auto", "extractor: auto, local, or remote provider id")
	noFallback := fs.Bool("no-fallback", false, "disable automatic remote fallback on anti-bot/JS pages")
	noCache := fs.Bool("no-cache", false, "bypass local page cache")
	allowPrivate := fs.Bool("allow-private", false, "allow fetching private/localhost URLs")
	timeoutSec := fs.Int("timeout", 25, "fetch timeout in seconds")

	reordered := reorderFlags(args, map[string]bool{
		"format": true, "max-chars": true, "offset": true, "objective": true,
		"provider": true, "timeout": true,
	}, map[string]bool{
		"raw": true, "no-fallback": true, "no-cache": true, "allow-private": true,
	})

	format, code, done := fs.Parse(reordered, stdout, stderr)
	if done {
		return code
	}
	if fs.NArg() != 1 {
		return clikit.Fail(stdout, stderr, format, clikit.Usagef("fetch requires exactly one URL (see --help)"))
	}
	targetURL := fs.Arg(0)

	cfg, cfgWarns, err := config.Load()
	if err != nil {
		return clikit.Fail(stdout, stderr, format, err)
	}

	var engine *fetch.Engine
	if d != nil && d.localClient != nil {
		engine = d.localClient
	} else {
		reg := providers.NewRegistry(nil)
		if d != nil && d.registry != nil {
			reg = d.registry
		}
		engine = &fetch.Engine{
			Cfg:      cfg,
			Health:   health.NewStore(cfg.CacheDir),
			Registry: reg,
			Cache:    fetch.NewPageCache(cfg.CacheDir, cfg.CacheDuration()),
		}
	}

	resp, err := engine.Fetch(ctx, fetch.Options{
		URL:          targetURL,
		MaxChars:     *maxChars,
		Offset:       *offset,
		Objective:    *objective,
		Raw:          *raw,
		Provider:     *provider,
		NoFallback:   *noFallback,
		NoCache:      *noCache,
		AllowPrivate: *allowPrivate,
		Timeout:      time.Duration(*timeoutSec) * time.Second,
	})
	if err != nil {
		return clikit.Fail(stdout, stderr, format, err)
	}
	resp.Warnings = append(cfgWarns, resp.Warnings...)

	if format == clikit.FormatJSON {
		_ = clikit.WriteOK(stdout, resp)
		return clikit.ExitOK
	}

	printFetchText(stdout, stderr, resp)
	return clikit.ExitOK
}

func printFetchText(stdout, stderr io.Writer, resp *fetch.Response) {
	for _, w := range resp.Warnings {
		fmt.Fprintf(stderr, "warning: %s\n", w)
	}
	if resp.Title != "" {
		fmt.Fprintf(stdout, "Title: %s\n", resp.Title)
	}
	fmt.Fprintf(stdout, "URL: %s\n", resp.FinalURL)
	if resp.Author != "" {
		fmt.Fprintf(stdout, "Author: %s\n", resp.Author)
	}
	if resp.PublishedAt != "" {
		fmt.Fprintf(stdout, "Published: %s\n", resp.PublishedAt)
	}
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, resp.Content)

	end := resp.Offset + resp.ReturnedChars
	footer := fmt.Sprintf("[webx: source=%s chars=%d-%d/%d", resp.Source, resp.Offset, end, resp.TotalChars)
	if resp.NextOffset != nil {
		footer += fmt.Sprintf(" next=--offset %d", *resp.NextOffset)
	}
	if resp.FromCache {
		footer += " cached"
	}
	if resp.ObjectiveApplied {
		footer += " objective=applied"
	}
	footer += fmt.Sprintf(" %dms]", resp.ElapsedMs)
	fmt.Fprintln(stderr, footer)
}

func runProviders(args []string, stdout, stderr io.Writer) int {
	fs := clikit.NewFlagSet(name, "providers", "List search and fetch providers with status and active priority.", "[flags]")
	format, code, done := fs.Parse(args, stdout, stderr)
	if done {
		return code
	}
	if fs.NArg() > 0 {
		return clikit.Fail(stdout, stderr, format, clikit.Usagef("providers takes no positional arguments"))
	}
	cfg, _, err := config.Load()
	if err != nil {
		return clikit.Fail(stdout, stderr, format, err)
	}
	store := health.NewStore(cfg.CacheDir)
	searchChain := cfg.SearchChain()
	fetchChain := cfg.FetchFallbackChain()

	type providerStatus struct {
		ID             string   `json:"id"`
		Status         string   `json:"status"`
		Mode           string   `json:"mode"`
		SearchPriority int      `json:"search_priority,omitempty"`
		FetchPriority  int      `json:"fetch_priority,omitempty"`
		SupportsSearch bool     `json:"supports_search"`
		SupportsFetch  bool     `json:"supports_fetch"`
		EnvVars        []string `json:"env_vars"`
		SignupURL      string   `json:"signup_url,omitempty"`
		Cooldown       string   `json:"cooldown,omitempty"`
		Note           string   `json:"note"`
	}

	items := make([]providerStatus, 0, len(config.Catalog))
	for _, spec := range config.Catalog {
		sIdx := slices.Index(searchChain, spec.ID) + 1
		fIdx := slices.Index(fetchChain, spec.ID) + 1
		cd := store.Cooldown(spec.ID)

		var status, modeLabel string
		switch {
		case cfg.IsDisabled(spec.ID):
			status = "disabled"
			modeLabel = "off"
		case cfg.HasKeyedAccess(spec.ID):
			status = "ready"
			modeLabel = "keyed"
		case spec.ID == "deepseek" && cfg.HasExplicitCredential(spec.ID):
			status = "on-demand"
			modeLabel = "keyed"
		case spec.SupportsFree && cfg.Provider(spec.ID).Tier != config.TierPaid:
			status = "ready"
			modeLabel = "free"
		default:
			status = "unconfigured"
			modeLabel = "off"
		}
		cdText := ""
		if cd != nil {
			status = "cooling_down"
			cdText = cd.Describe()
		}

		items = append(items, providerStatus{
			ID:             spec.ID,
			Status:         status,
			Mode:           modeLabel,
			SearchPriority: sIdx,
			FetchPriority:  fIdx,
			SupportsSearch: spec.SupportsSearch,
			SupportsFetch:  spec.SupportsFetch,
			EnvVars:        spec.EnvVars,
			SignupURL:      spec.SignupURL,
			Cooldown:       cdText,
			Note:           spec.Note,
		})
	}

	if format == clikit.FormatJSON {
		_ = clikit.WriteOK(stdout, map[string]any{
			"config_path":          cfg.ConfigPath,
			"search_mode":          cfg.Search.Mode,
			"search_chain":         searchChain,
			"fetch_fallback_chain": fetchChain,
			"providers":            items,
		})
		return clikit.ExitOK
	}

	fmt.Fprintf(stdout, "Config: %s\n", cfg.ConfigPath)
	fmt.Fprintf(stdout, "Search order (%s): %s\n", cfg.Search.Mode, strings.Join(searchChain, " -> "))
	fmt.Fprintf(stdout, "Fetch fallback: %s\n\n", strings.Join(fetchChain, " -> "))
	for _, p := range items {
		caps := []string{}
		if p.SupportsSearch {
			caps = append(caps, "search")
		}
		if p.SupportsFetch {
			caps = append(caps, "fetch")
		}
		prio := "-"
		if p.SearchPriority > 0 {
			prio = fmt.Sprintf("#%d", p.SearchPriority)
		}
		state := p.Status
		if p.Mode != "off" && p.Status == "ready" {
			state = fmt.Sprintf("ready (%s)", p.Mode)
		}
		if p.Cooldown != "" {
			state = p.Cooldown
		}
		fmt.Fprintf(stdout, "%-11s %-4s %-18s [%s]  env=%s\n",
			p.ID, prio, state, strings.Join(caps, ","), strings.Join(p.EnvVars, ","))
	}
	return clikit.ExitOK
}

func runConfig(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(stdout, `Manage webx configuration.

Usage:
  webx config show [--format text|json]
  webx config init [--apply] [--force] [--format text|json]
`)
		return clikit.ExitOK
	}

	switch sub, rest := args[0], args[1:]; sub {
	case "show":
		fs := clikit.NewFlagSet(name, "config show", "Show effective configuration (without printing secret values).", "[flags]")
		format, code, done := fs.Parse(rest, stdout, stderr)
		if done {
			return code
		}
		cfg, _, err := config.Load()
		if err != nil {
			return clikit.Fail(stdout, stderr, format, err)
		}
		configuredKeys := []string{}
		for _, spec := range config.Catalog {
			if cfg.HasExplicitCredential(spec.ID) {
				configuredKeys = append(configuredKeys, spec.ID)
			}
		}
		out := map[string]any{
			"config_path":            cfg.ConfigPath,
			"cache_dir":              cfg.CacheDir,
			"search_mode":            cfg.Search.Mode,
			"merge_sources":          cfg.Search.MergeSources,
			"allow_free_fallback":    cfg.AllowFreeFallback(),
			"search_chain":           cfg.SearchChain(),
			"fetch_fallback_chain":   cfg.FetchFallbackChain(),
			"configured_credentials": configuredKeys,
			"disabled":               cfg.Search.Disabled,
		}
		if format == clikit.FormatJSON {
			_ = clikit.WriteOK(stdout, out)
			return clikit.ExitOK
		}
		fmt.Fprintf(stdout, "Config path: %s\n", cfg.ConfigPath)
		fmt.Fprintf(stdout, "Cache dir:   %s\n", cfg.CacheDir)
		fmt.Fprintf(stdout, "Search mode: %s (merge_sources=%d, allow_free_fallback=%v)\n",
			cfg.Search.Mode, cfg.Search.MergeSources, cfg.AllowFreeFallback())
		fmt.Fprintf(stdout, "Search chain:         %s\n", strings.Join(cfg.SearchChain(), " -> "))
		fmt.Fprintf(stdout, "Fetch fallback chain: %s\n", strings.Join(cfg.FetchFallbackChain(), " -> "))
		fmt.Fprintf(stdout, "Configured keys:      %s\n", strings.Join(configuredKeys, ", "))
		return clikit.ExitOK

	case "init":
		fs := clikit.NewFlagSet(name, "config init", "Preview or write a starter config.json.", "[flags]")
		apply := fs.Bool("apply", false, "write config file to disk (default previews only)")
		force := fs.Bool("force", false, "overwrite existing config file when --apply is set")
		format, code, done := fs.Parse(rest, stdout, stderr)
		if done {
			return code
		}
		target := config.DefaultConfigPath()
		tmpl := config.TemplateJSON()

		if !*apply {
			if format == clikit.FormatJSON {
				_ = clikit.WriteOK(stdout, map[string]any{
					"dry_run": true,
					"path":    target,
					"content": tmpl,
				})
			} else {
				fmt.Fprintf(stderr, "Preview (pass --apply to write %s):\n\n", target)
				fmt.Fprint(stdout, tmpl)
			}
			return clikit.ExitOK
		}

		if !*force {
			if _, err := os.Stat(target); err == nil {
				return clikit.Fail(stdout, stderr, format, &clikit.Error{
					Code:    "exists",
					Message: fmt.Sprintf("config already exists at %s (pass --force to overwrite)", target),
					Exit:    clikit.ExitFailure,
				})
			}
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return clikit.Fail(stdout, stderr, format, err)
		}
		if err := os.WriteFile(target, []byte(tmpl), 0o600); err != nil {
			return clikit.Fail(stdout, stderr, format, err)
		}
		if format == clikit.FormatJSON {
			_ = clikit.WriteOK(stdout, map[string]any{"written": true, "path": target})
		} else {
			fmt.Fprintf(stdout, "Wrote %s\n", target)
		}
		return clikit.ExitOK

	default:
		return clikit.Fail(stdout, stderr, clikit.FormatText, clikit.Usagef("unknown config subcommand %q (want show or init)", sub))
	}
}

// reorderFlags moves known flags ahead of positional arguments so `webx search "query" --format json`
// works reliably with Go's standard flag.FlagSet. Anything after `--` stays positional.
func reorderFlags(args []string, valueFlags, boolFlags map[string]bool) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i:]...)
			break
		}
		if a == "-h" || a == "--help" || a == "-help" {
			flags = append(flags, a)
			continue
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			trimmed := strings.TrimLeft(a, "-")
			flagName, _, hasEq := strings.Cut(trimmed, "=")
			if valueFlags[flagName] {
				flags = append(flags, a)
				if !hasEq && i+1 < len(args) {
					i++
					flags = append(flags, args[i])
				}
				continue
			}
			if boolFlags[flagName] {
				flags = append(flags, a)
				continue
			}
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}
