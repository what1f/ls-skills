package providers

import (
	"context"
	"net/http"
	"strings"

	"github.com/what1f/ls-skills/tools/webx/cli/internal/config"
)

const defaultJinaBase = "https://r.jina.ai/"

// JinaProvider implements Jina Reader (r.jina.ai) Markdown fetch fallback.
type JinaProvider struct {
	Client  *http.Client
	BaseURL string
}

func (p *JinaProvider) ID() string { return "jina" }

func (p *JinaProvider) Fetch(ctx context.Context, cfg *config.Config, req FetchRequest) (*FetchResult, error) {
	base := p.BaseURL
	if base == "" {
		base = defaultJinaBase
	}
	if !strings.HasSuffix(base, "/") {
		base += "/"
	}
	hdrs := map[string]string{
		"Accept":          "text/markdown, text/plain;q=0.9",
		"X-Return-Format": "markdown",
	}
	if req.NoCache {
		hdrs["X-No-Cache"] = "true"
	}
	if !cfg.UseKeyless("jina") {
		if key := strings.TrimSpace(cfg.Provider("jina").APIKey); key != "" {
			hdrs["Authorization"] = "Bearer " + key
		}
	}

	status, hdr, body, err := doRequest(ctx, p.Client, "jina", http.MethodGet, base+req.URL, hdrs, nil)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, httpStatusError("jina", status, hdr, body)
	}
	return parseJinaBody(string(body), req.URL)
}

func parseJinaBody(raw, fallbackURL string) (*FetchResult, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return nil, &ProviderError{Provider: "jina", Message: "empty reader body"}
	}
	var title, urlSource, finalURL, pub string
	content := text

	if idx := strings.Index(text, "\nMarkdown Content:"); idx >= 0 {
		header := text[:idx]
		rest := text[idx+len("\nMarkdown Content:"):]
		content = strings.TrimSpace(rest)
		for _, line := range strings.Split(header, "\n") {
			switch {
			case strings.HasPrefix(line, "Title:"):
				title = strings.TrimSpace(strings.TrimPrefix(line, "Title:"))
			case strings.HasPrefix(line, "URL Source:"):
				urlSource = strings.TrimSpace(strings.TrimPrefix(line, "URL Source:"))
			case strings.HasPrefix(line, "Final URL:"):
				fields := strings.Fields(strings.TrimPrefix(line, "Final URL:"))
				if len(fields) > 0 {
					finalURL = fields[0]
				}
			case strings.HasPrefix(line, "Published Time:"):
				pub = normalizeDateTag(strings.TrimPrefix(line, "Published Time:"))
			}
		}
	}
	if content == "" {
		return nil, &ProviderError{Provider: "jina", Message: "empty markdown content"}
	}
	if finalURL == "" {
		finalURL = urlSource
	}
	if finalURL == "" {
		finalURL = fallbackURL
	}
	return &FetchResult{
		Provider:    "jina",
		Title:       title,
		FinalURL:    finalURL,
		Content:     content,
		PublishedAt: pub,
	}, nil
}
