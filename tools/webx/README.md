[中文](README.zh-CN.md)

# webx

A single-binary Go CLI for multi-provider web search and clean Markdown web fetching, built for AI agents and terminal workflows.

## Features

- **Zero-config free search pool** — works out of the box with `exa → keenable → anysearch → parallel` (ordered by empirical quality and latency).
- **Automatic keyed priority & failover** — configure any paid/keyed API (`tavily`, `brave`, `exa`, `parallel`, `firecrawl`, `perplexity`, `deepseek`, `keenable`, `searxng`) and it automatically takes precedence over the free pool, falling back seamlessly on rate limits, quotas, or errors.
- **Cross-process circuit breaker** — persists short cooldowns in `$XDG_CACHE_HOME/webx/health.json` so subsequent CLI invocations skip rate-limited or failing providers immediately.
- **Optional parallel merge** — pass `--mode merge` to query multiple top providers concurrently and consensus-rank deduplicated results.
- **Local-first clean web fetch** — SSRF-safe HTTP fetching, GBK/UTF-8 decoding, dedicated parsers for X/Twitter, GitHub (Issue/PR/Release/Blob with `#L10-L40` & ETag), arXiv, and WeChat, pure-Go HTML-to-Markdown extraction, automatic remote fallback on anti-bot/JS shells, 10-minute pagination cache (`--offset`), and local BM25 passage extraction (`--objective`).

## Install

```sh
curl -fsSL https://raw.githubusercontent.com/what1f/ls-skills/main/install.sh | sh -s -- webx
```

## Usage

```sh
# Search (failover by default)
webx search "go 1.24 swiss tables"
webx search "mcp stdio" --site github.com --exclude-site csdn.net --recency month
webx search "rust async runtime" --mode merge --format json
webx search "claude code" --provider exa,keenable

# Fetch clean Markdown
webx fetch "https://go.dev/doc/go1.24"
webx fetch "https://docs.python.org/3/library/asyncio.html" --objective "TaskGroup"
webx fetch "https://docs.python.org/3/library/asyncio.html" --offset 16000
webx fetch "https://api.github.com/repos/golang/go" --raw

# Inspect providers and configuration
webx providers
webx config show
webx config init          # preview starter config.json
webx config init --apply  # write ~/.config/webx/config.json
```

## Configuration

Config file path: `$XDG_CONFIG_HOME/webx/config.json` (or `$WEBX_CONFIG`). Environment variables always take precedence over keys in `config.json`:

| Provider | Environment Variables | Capabilities | Notes |
| --- | --- | --- | --- |
| `exa` | `EXA_API_KEY` | search | Keyless MCP by default; key upgrades to REST API |
| `keenable` | `KEENABLE_API_KEY` | search, fetch | Keyless REST by default; free key lifts quota |
| `anysearch` | `ANYSEARCH_API_KEY` | search, fetch | Keyless REST by default; free key gives 1k/day |
| `parallel` | `PARALLEL_API_KEY` | search, fetch | Keyless MCP by default; key upgrades to REST API |
| `tavily` | `TAVILY_API_KEY` | search, fetch | Auto-prioritized when key is set |
| `brave` | `BRAVE_API_KEY` / `BRAVE_SEARCH_API_KEY` | search | Independent index, fast |
| `firecrawl` | `FIRECRAWL_API_KEY` / `FIRECRAWL_API_URL` | search, fetch | Cloud key or self-hosted URL |
| `perplexity` | `PERPLEXITY_API_KEY` / `PERPLEXITY_BASE_URL` | search | Perplexity Search API (`/search`) |
| `deepseek` | `WEBX_DEEPSEEK_API_KEY` (`DEEPSEEK_API_KEY`) | search, fetch | Paid; `WEBX_DEEPSEEK_API_KEY` or config joins default pool; generic `DEEPSEEK_API_KEY` works with `--provider deepseek` |
| `searxng` | `SEARXNG_URL`, `SEARXNG_TOKEN` | search | Self-hosted instance |
| `jina` | `JINA_API_KEY` | fetch | Keyless `r.jina.ai` fallback reader |
