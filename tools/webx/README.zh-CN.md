[English](README.md)

# webx

面向 AI Agent 与终端工作流的单二进制 Go CLI，提供多源聚合搜索（优先级排序、自动降级切换、付费 Key 自动优先、跨进程熔断）与本地优先的干净网页抓取。

## 核心能力

- **免 Key 开箱即用**：内置高质量免费搜索池，按实测效果与稳定性默认按 `exa → keenable → anysearch → parallel` 顺序执行。
- **配 Key 自动优先 + 自动降级**：配置任意付费或高配额 Key（`tavily`、`brave`、`exa`、`parallel`、`firecrawl`、`perplexity`、`deepseek`、`keenable`、`searxng`）后，自动排在免费池之前；遇限流、配额耗尽或超时无缝切下一个源。
- **跨进程熔断冷却**：在 `$XDG_CACHE_HOME/webx/health.json` 持久记录短时冷却状态，避免多次 CLI 调用反复撞坏源。
- **可选并发融合**：传入 `--mode merge` 并发查询优先级最高的多个源，URL 去重并按多源共识重排。
- **本地优先的干净抓取**：SSRF 安全校验、UTF-8/GBK 自动解码、X/GitHub/arXiv/微信公众号专用解析器、纯 Go 正文抽取转 Markdown、遇反爬/JS 壳自动降级远端提取、10 分钟分页缓存（`--offset`）与本地 BM25 目标片段抽取（`--objective`）。

## 安装

```sh
curl -fsSL https://raw.githubusercontent.com/what1f/ls-skills/main/install.sh | sh -s -- webx
```

## 常用命令

```sh
# 搜索（默认按优先级瀑布降级）
webx search "go 1.24 swiss tables"
webx search "mcp stdio" --site github.com --exclude-site csdn.net --recency month
webx search "rust async runtime" --mode merge --format json
webx search "claude code" --provider exa,keenable

# 网页抓取
webx fetch "https://go.dev/doc/go1.24"
webx fetch "https://docs.python.org/3/library/asyncio.html" --objective "TaskGroup"
webx fetch "https://docs.python.org/3/library/asyncio.html" --offset 16000
webx fetch "https://api.github.com/repos/golang/go" --raw

# 查看源状态与配置
webx providers
webx config show
webx config init          # 预览配置模板
webx config init --apply  # 写入 ~/.config/webx/config.json
```

## 配置说明

配置文件位于 `$XDG_CONFIG_HOME/webx/config.json`（可用 `WEBX_CONFIG` 覆盖），环境变量优先级高于配置文件：

| Provider | 环境变量 | 能力 | 说明 |
| --- | --- | --- | --- |
| `exa` | `EXA_API_KEY` | search | 默认免 Key MCP，配 Key 自动升 REST |
| `keenable` | `KEENABLE_API_KEY` | search, fetch | 默认免 Key REST，配免费 Key 提额 |
| `anysearch` | `ANYSEARCH_API_KEY` | search, fetch | 默认免 Key REST，配免费 Key 享 1k/天 |
| `parallel` | `PARALLEL_API_KEY` | search, fetch | 默认免 Key MCP，配 Key 自动升 REST |
| `tavily` | `TAVILY_API_KEY` | search, fetch | 配 Key 后自动进入优先队列 |
| `brave` | `BRAVE_API_KEY` / `BRAVE_SEARCH_API_KEY` | search | 独立索引，速度快 |
| `firecrawl` | `FIRECRAWL_API_KEY` / `FIRECRAWL_API_URL` | search, fetch | 支持云端 Key 或自建地址 |
| `perplexity` | `PERPLEXITY_API_KEY` / `PERPLEXITY_BASE_URL` | search | Perplexity Search API（`/search`） |
| `deepseek` | `WEBX_DEEPSEEK_API_KEY`（`DEEPSEEK_API_KEY`） | search, fetch | 付费接口；配 `WEBX_DEEPSEEK_API_KEY` 或写入配置自动加入默认队列，通用 `DEEPSEEK_API_KEY` 仅在显式 `--provider deepseek` 时生效 |
| `searxng` | `SEARXNG_URL`、`SEARXNG_TOKEN` | search | 自建 SearXNG |
| `jina` | `JINA_API_KEY` | fetch | 免 Key `r.jina.ai` 抓取兜底 |
