---
name: webx
description: 多源联网搜索与干净网页抓取 CLI（webx）。当用户说「搜一下」「查一下」「联网搜索」「抓取网页」「看下这个链接/文档/推文/GitHub/arXiv/公众号」「search the web」「fetch url」「read this page」时使用。
metadata:
  version: "0.1.0" # x-release-please-version
  requires: "webx>=0.1.0"
---

# webx

缺少命令或 `webx version` 低于 `metadata.requires` 时先安装再重试：

```sh
curl -fsSL https://raw.githubusercontent.com/what1f/ls-skills/main/install.sh | sh -s -- webx
# Windows: & ([scriptblock]::Create((irm https://raw.githubusercontent.com/what1f/ls-skills/main/install.ps1))) webx
```

## 命令

完整参数见 `webx <command> --help`。

```sh
webx search "<query>" [--site <domain>] [--recency day|week|month] [--mode merge] --format json
webx fetch "<url>" [--objective "<question>"] [--offset <n>] --format json
```

- 默认不传 `--provider`，免 Key 开箱即用；已配 Key 自动优先并按顺序降级。
- 需要配置 API Key、调整优先级、禁用源或排查限流时，读 [references/configuration.md](references/configuration.md)。
- 仅在用户明确要求访问内网时传 `--allow-private`；退出码 2 查 `--help` 修正，退出码 3 停止重试并转告用户。
