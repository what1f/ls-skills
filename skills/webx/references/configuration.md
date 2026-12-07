# webx 配置与数据源指南

仅在用户要求配置 API Key、自定义搜索优先级、禁用特定源或排查持续限流时使用本文档。

## 诊断与初始化命令

```sh
webx providers --format json      # 查看所有源状态、当前生效顺序与环境变量名
webx config show --format json    # 查看生效配置路径、路由链与已配凭证（不打印密钥值）
webx config init                  # 预览默认配置模板
webx config init --apply          # 写入 ~/.config/webx/config.yaml（需用户确认后执行）
```

## 配置路径与生效规则

- 配置文件默认位于 `~/.config/webx/config.yaml`（可用 `WEBX_CONFIG` 覆盖），权限保持 `0600`。
- 优先级：命令行参数 > 环境变量 > `config.yaml`。
- 未写 `search.priority` 时自动分层：所有已配 Key / 自建源排在最前，免 Key 免费池（`exa → keenable → anysearch → parallel`）自动接在后面兜底。

## 支持的数据源与环境变量

| Provider | 环境变量 | 能力 | 说明 |
| --- | --- | --- | --- |
| `exa` | `EXA_API_KEY` | search | 免 Key MCP 开箱即用；配 Key 自动升 REST API |
| `keenable` | `KEENABLE_API_KEY` | search, fetch | 免 Key REST；可选免费 Key 提额至 100k/月 |
| `anysearch` | `ANYSEARCH_API_KEY` | search, fetch | 免 Key REST；可选免费 Key 享 1k/天 |
| `parallel` | `PARALLEL_API_KEY` | search, fetch | 免 Key MCP；配 Key 自动升 REST API |
| `tavily` | `TAVILY_API_KEY` | search, fetch | 配 Key 自动置顶（含 1k/月免费额度） |
| `brave` | `BRAVE_API_KEY` / `BRAVE_SEARCH_API_KEY` | search | 独立索引，速度快 |
| `firecrawl` | `FIRECRAWL_API_KEY` / `FIRECRAWL_API_URL` | search, fetch | 云端 Key 或自建地址 |
| `perplexity` | `PERPLEXITY_API_KEY` / `PERPLEXITY_BASE_URL` | search | Perplexity Search API |
| `deepseek` | `WEBX_DEEPSEEK_API_KEY`（`DEEPSEEK_API_KEY`） | search, fetch | 付费接口；设 `WEBX_DEEPSEEK_API_KEY` 或写入配置自动加入默认队列；通用的 `DEEPSEEK_API_KEY` 仅在显式 `--provider deepseek` 时生效 |
| `searxng` | `SEARXNG_URL`、`SEARXNG_TOKEN` | search | 自建 SearXNG |
| `jina` | `JINA_API_KEY` | fetch | 免 Key `r.jina.ai` 抓取兜底 |
| GitHub Fetch | `GITHUB_TOKEN` / `GH_TOKEN` | fetch | 提升 GitHub Issue/PR/源码抓取配额 |

## 常用配置项示例

```yaml
search:
  mode: failover               # failover（默认）| merge
  merge_sources: 2
  allow_free_fallback: true    # 设为 false 可禁止付费源失败后降级到免 Key 源
  priority: [tavily, brave, exa, keenable]  # 留空则自动分层
  disabled: [anysearch]
  rank:
    use_default_demotions: true
    demote_hosts: []
    prefer_hosts: []

fetch:
  allow_remote_fallback: true
  fallback_priority: []

providers:
  exa:
    api_key: ""
    tier: auto                 # auto | paid | free
```

## 安全与操作约定

- 用户提供 Key 后，写入 `~/.config/webx/config.yaml`（`chmod 600`）或提示用户写入 shell 环境变量，绝不在回复中回显原始 Key，也绝不提交进仓库。
- `deepseek` 为纯付费按次扣费接口，不要主动推荐作为免费 Key，只在用户明确要求时启用。
- 配置完成后运行 `webx providers` 确认目标源已变为 `ready (keyed)`。
