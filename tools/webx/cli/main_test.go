package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/what1f/ls-skills/packages/go/clikit"
	"github.com/what1f/ls-skills/tools/webx/cli/internal/config"
	"github.com/what1f/ls-skills/tools/webx/cli/internal/fetch"
	"github.com/what1f/ls-skills/tools/webx/cli/internal/health"
	"github.com/what1f/ls-skills/tools/webx/cli/internal/providers"
)

func isolateEnv(t *testing.T) (string, string) {
	t.Helper()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.json")
	cacheDir := filepath.Join(tmp, "cache")
	t.Setenv("WEBX_CONFIG", cfgPath)
	t.Setenv("WEBX_CACHE_DIR", cacheDir)
	for _, k := range []string{
		"EXA_API_KEY", "KEENABLE_API_KEY", "ANYSEARCH_API_KEY", "PARALLEL_API_KEY",
		"TAVILY_API_KEY", "BRAVE_API_KEY", "BRAVE_SEARCH_API_KEY",
		"FIRECRAWL_API_KEY", "FIRECRAWL_API_URL", "PERPLEXITY_API_KEY",
		"WEBX_DEEPSEEK_API_KEY", "DEEPSEEK_API_KEY", "SEARXNG_URL", "SEARXNG_ENDPOINT", "JINA_API_KEY",
	} {
		t.Setenv(k, "")
	}
	return cfgPath, cacheDir
}

func TestVersionAndHelpContract(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := run([]string{"--help"}, &out, &errBuf, nil); code != clikit.ExitOK {
		t.Fatalf("--help exited %d", code)
	}
	if !strings.Contains(out.String(), "webx") {
		t.Fatalf("unexpected help output: %q", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := run([]string{"version", "--format", "json"}, &out, &errBuf, nil); code != clikit.ExitOK {
		t.Fatalf("version json exited %d: %s", code, errBuf.String())
	}
	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			Name string `json:"name"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out.Bytes(), &env); err != nil || !env.OK || env.Data.Name != "webx" {
		t.Fatalf("bad version json: %s (err=%v)", out.String(), err)
	}
}

func TestSearchFailoverPaidPriorityAndCircuitBreakerE2E(t *testing.T) {
	cfgPath, _ := isolateEnv(t)

	var tavilyCalls, deepseekCalls, exaCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/tavily/search":
			tavilyCalls.Add(1)
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"rate limit"}`))
		case "/deepseek/v1/tools/search":
			deepseekCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[{"title":"DeepSeek Hit","url":"https://go.dev/doc/go1.24","summary":"Go 1.24 Swiss Tables","date":"2026-11-01"}]}`))
		case "/exa/mcp":
			exaCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"Title: Exa Hit\nURL: https://example.com/exa\nHighlights:\nExa snippet"}]}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Configure both Tavily and DeepSeek keys -> keyed providers win over keyless Exa,
	// and when Tavily returns 429 it automatically falls back to DeepSeek and cools down.
	t.Setenv("TAVILY_API_KEY", "tvly-test")
	t.Setenv("WEBX_DEEPSEEK_API_KEY", "ds-test")
	_ = os.WriteFile(cfgPath, []byte(`{"search":{"mode":"failover"}}`), 0o600)

	reg := providers.NewRegistry(srv.Client())
	reg.RegisterSearch(&providers.TavilyProvider{Client: srv.Client(), Origin: srv.URL + "/tavily"})
	reg.RegisterSearch(&providers.DeepSeekProvider{Client: srv.Client(), Origin: srv.URL + "/deepseek"})
	reg.RegisterSearch(&providers.ExaProvider{Client: srv.Client(), MCPURL: srv.URL + "/exa/mcp"})

	var out, errBuf bytes.Buffer
	code := run([]string{"search", "go swiss tables", "--format", "json"}, &out, &errBuf, &deps{registry: reg})
	if code != clikit.ExitOK {
		t.Fatalf("search exited %d: stdout=%s stderr=%s", code, out.String(), errBuf.String())
	}

	var resp struct {
		OK   bool `json:"ok"`
		Data struct {
			ProvidersUsed []string        `json:"providers_used"`
			Hits          []providers.Hit `json:"hits"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil || !resp.OK {
		t.Fatalf("bad search json: %s (err=%v)", out.String(), err)
	}
	if len(resp.Data.ProvidersUsed) != 1 || resp.Data.ProvidersUsed[0] != "deepseek" {
		t.Fatalf("expected failover to deepseek, got %v", resp.Data.ProvidersUsed)
	}
	if len(resp.Data.Hits) != 1 || resp.Data.Hits[0].Title != "DeepSeek Hit" {
		t.Fatalf("unexpected hits: %+v", resp.Data.Hits)
	}
	if tavilyCalls.Load() != 1 || deepseekCalls.Load() != 1 || exaCalls.Load() != 0 {
		t.Fatalf("unexpected call counts tavily=%d deepseek=%d exa=%d", tavilyCalls.Load(), deepseekCalls.Load(), exaCalls.Load())
	}

	// Second call: Tavily should be skipped immediately due to persisted cooldown in health.json!
	out.Reset()
	errBuf.Reset()
	code = run([]string{"search", "go swiss tables", "--format", "json"}, &out, &errBuf, &deps{registry: reg})
	if code != clikit.ExitOK {
		t.Fatalf("second search exited %d: %s", code, errBuf.String())
	}
	if tavilyCalls.Load() != 1 || deepseekCalls.Load() != 2 {
		t.Fatalf("expected persisted circuit breaker to skip tavily, got tavily=%d deepseek=%d", tavilyCalls.Load(), deepseekCalls.Load())
	}
}

func TestSearchMergeModeConsensusAndDemotionE2E(t *testing.T) {
	_, _ = isolateEnv(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/exa/mcp":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"Title: CSDN Repost\nURL: https://blog.csdn.net/foo/123\nHighlights:\nrepost\n---\nTitle: Official Doc\nURL: https://go.dev/doc/go1.24\nHighlights:\nOfficial Go docs"}]}}`))
		case "/keenable/v1/search/public":
			_, _ = w.Write([]byte(`{"results":[{"title":"Official Doc","url":"https://go.dev/doc/go1.24?utm_source=test","snippet":"Detailed official Go 1.24 release notes snippet"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	reg := providers.NewRegistry(srv.Client())
	reg.RegisterSearch(&providers.ExaProvider{Client: srv.Client(), MCPURL: srv.URL + "/exa/mcp"})
	reg.RegisterSearch(&providers.KeenableProvider{Client: srv.Client(), Origin: srv.URL + "/keenable"})

	var out, errBuf bytes.Buffer
	code := run([]string{"search", "go 1.24", "--mode", "merge", "--merge-sources", "2", "--format", "json"}, &out, &errBuf, &deps{registry: reg})
	if code != clikit.ExitOK {
		t.Fatalf("merge search exited %d: %s %s", code, out.String(), errBuf.String())
	}
	var resp struct {
		OK   bool `json:"ok"`
		Data struct {
			Hits []providers.Hit `json:"hits"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil || !resp.OK {
		t.Fatalf("bad merge json: %s", out.String())
	}
	if len(resp.Data.Hits) != 2 {
		t.Fatalf("expected 2 deduplicated hits, got %d: %+v", len(resp.Data.Hits), resp.Data.Hits)
	}
	if resp.Data.Hits[0].URL != "https://go.dev/doc/go1.24" || len(resp.Data.Hits[0].Sources) != 2 {
		t.Fatalf("expected consensus official doc first with 2 sources, got %+v", resp.Data.Hits[0])
	}
}

func TestFetchLocalExtractPaginationAndRemoteFallbackE2E(t *testing.T) {
	_, _ = isolateEnv(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/article":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>Go WebX Guide</title><meta name="author" content="Alice"></head><body>
				<nav>Menu Home About</nav>
				<article>
					<h1>Go WebX Guide</h1>
					<p>First paragraph explains how webx searches across multiple providers with automatic failover and circuit breaking.</p>
					<p>Second paragraph focuses on TaskGroup cancellation and structured concurrency patterns in production systems.</p>
					<pre><code class="language-go">fmt.Println("hello webx")</code></pre>
				</article>
				<footer>Copyright 2026</footer>
			</body></html>`))
		case "/blocked":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`<html><head><title>Just a moment...</title></head><body>Checking your browser</body></html>`))
		case "/keenable/v1/fetch/public":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[{"url":"https://example.com/blocked","title":"Recovered Article","content":"This is the complete recovered article body extracted cleanly by the remote fallback provider with plenty of useful information for the agent to read."}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cfg, _, err := config.Load()
	if err != nil {
		t.Fatalf("config load: %v", err)
	}
	reg := providers.NewRegistry(srv.Client())
	reg.RegisterFetch(&providers.KeenableProvider{Client: srv.Client(), Origin: srv.URL + "/keenable"})

	engine := &fetch.Engine{
		Cfg:         cfg,
		Health:      health.NewStore(cfg.CacheDir),
		Registry:    reg,
		Cache:       fetch.NewPageCache(cfg.CacheDir, cfg.CacheDuration()),
		LocalClient: srv.Client(),
	}

	// 1. Local extraction + pagination + cache hit.
	var out, errBuf bytes.Buffer
	code := run([]string{"fetch", srv.URL + "/article", "--allow-private", "--max-chars", "80", "--format", "json"}, &out, &errBuf, &deps{localClient: engine})
	if code != clikit.ExitOK {
		t.Fatalf("fetch article exited %d: %s %s", code, out.String(), errBuf.String())
	}
	var f1 struct {
		OK   bool           `json:"ok"`
		Data fetch.Response `json:"data"`
	}
	if err := json.Unmarshal(out.Bytes(), &f1); err != nil || !f1.OK {
		t.Fatalf("bad fetch json: %s", out.String())
	}
	if f1.Data.Title != "Go WebX Guide" || !f1.Data.Truncated || f1.Data.NextOffset == nil {
		t.Fatalf("unexpected fetch response: %+v", f1.Data)
	}
	if strings.Contains(f1.Data.Content, "Menu Home") {
		t.Fatalf("nav boilerplate leaked into content: %q", f1.Data.Content)
	}

	// 2. Follow next offset from cache.
	out.Reset()
	errBuf.Reset()
	code = run([]string{"fetch", srv.URL + "/article", "--allow-private", "--offset", "80", "--format", "json"}, &out, &errBuf, &deps{localClient: engine})
	if code != clikit.ExitOK {
		t.Fatalf("fetch offset exited %d: %s", code, errBuf.String())
	}
	var f2 struct {
		OK   bool           `json:"ok"`
		Data fetch.Response `json:"data"`
	}
	if err := json.Unmarshal(out.Bytes(), &f2); err != nil || !f2.OK || !f2.Data.FromCache {
		t.Fatalf("expected cached page on offset follow-up: %s", out.String())
	}

	// 3. Config init preview vs --apply write contract.
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"config", "init", "--format", "json"}, &out, &errBuf, nil); code != clikit.ExitOK {
		t.Fatalf("config init preview failed: %s", errBuf.String())
	}
	if _, err := os.Stat(cfg.ConfigPath); !os.IsNotExist(err) {
		t.Fatalf("config init preview should not write file")
	}
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"config", "init", "--apply", "--format", "json"}, &out, &errBuf, nil); code != clikit.ExitOK {
		t.Fatalf("config init --apply failed: %s", errBuf.String())
	}
	if _, err := os.Stat(cfg.ConfigPath); err != nil {
		t.Fatalf("config init --apply did not write file: %v", err)
	}
}
