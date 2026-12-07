package fetch

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	xStatusRe      = regexp.MustCompile(`^/([^/]+)/status/(\d+)`)
	arxivIDRe      = regexp.MustCompile(`^/(?:abs|pdf|html)/([0-9]{4}\.[0-9]{4,5}(?:v\d+)?|[a-z-]+/[0-9]{7}(?:v\d+)?)(?:\.pdf)?$`)
	ghLineAnchorRe = regexp.MustCompile(`^L(\d+)(?:-L?(\d+))?$`)
	wechatVarRe    = regexp.MustCompile(`var\s+(msg_title|nickname|publish_time|ct)\s*=\s*["']([^"']*)["']`)
)

// SiteResult is returned by a dedicated site parser when it handles a URL.
type SiteResult struct {
	Title       string
	Author      string
	PublishedAt string
	FinalURL    string
	Content     string
	Source      string
	ETag        string
}

// TrySiteParser attempts dedicated structured extraction for X, GitHub, arXiv, and WeChat.
// Returns (nil, nil) if the URL is not handled by a site parser.
func TrySiteParser(ctx context.Context, client *http.Client, u *url.URL, githubToken string, cache *PageCache) (*SiteResult, error) {
	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	switch {
	case host == "x.com" || host == "twitter.com" || host == "mobile.twitter.com" || host == "fxtwitter.com":
		return fetchXStatus(ctx, client, u)
	case host == "github.com":
		return fetchGitHub(ctx, client, u, githubToken, cache)
	case host == "arxiv.org" || host == "ar5iv.labs.arxiv.org":
		return fetchArxiv(ctx, client, u)
	case host == "mp.weixin.qq.com":
		return fetchWeChat(ctx, client, u)
	default:
		return nil, nil
	}
}

// --- X / Twitter via FxTwitter API ---

func fetchXStatus(ctx context.Context, client *http.Client, u *url.URL) (*SiteResult, error) {
	m := xStatusRe.FindStringSubmatch(u.Path)
	if len(m) != 3 {
		return nil, nil
	}
	handle, id := m[1], m[2]
	apiURL := fmt.Sprintf("https://api.fxtwitter.com/%s/status/%s", handle, id)
	dl, err := Download(ctx, client, apiURL, map[string]string{"Accept": "application/json"})
	if err != nil || dl.Status >= 400 {
		return nil, err
	}

	var parsed struct {
		Tweet *struct {
			URL     string `json:"url"`
			Text    string `json:"text"`
			Created string `json:"created_at"`
			Author  struct {
				Name       string `json:"name"`
				ScreenName string `json:"screen_name"`
			} `json:"author"`
			Likes    int `json:"likes"`
			Retweets int `json:"retweets"`
			Replies  int `json:"replies"`
			Views    int `json:"views"`
			Quote    *struct {
				URL    string `json:"url"`
				Text   string `json:"text"`
				Author struct {
					Name       string `json:"name"`
					ScreenName string `json:"screen_name"`
				} `json:"author"`
			} `json:"quote"`
			Article *struct {
				Title   string `json:"title"`
				Content struct {
					Blocks []struct {
						Text string `json:"text"`
						Type string `json:"type"`
					} `json:"blocks"`
				} `json:"content"`
			} `json:"article"`
			Media *struct {
				Photos []struct {
					URL     string `json:"url"`
					AltText string `json:"altText"`
				} `json:"photos"`
			} `json:"media"`
		} `json:"tweet"`
	}
	if err := json.Unmarshal(dl.Body, &parsed); err != nil || parsed.Tweet == nil {
		return nil, nil
	}
	tw := parsed.Tweet
	author := tw.Author.Name
	if tw.Author.ScreenName != "" {
		if author != "" {
			author = fmt.Sprintf("%s (@%s)", author, tw.Author.ScreenName)
		} else {
			author = "@" + tw.Author.ScreenName
		}
	}

	var b strings.Builder
	title := fmt.Sprintf("Post by %s", author)
	if tw.Article != nil && strings.TrimSpace(tw.Article.Title) != "" {
		title = strings.TrimSpace(tw.Article.Title)
		fmt.Fprintf(&b, "# %s\n\n", title)
		for _, blk := range tw.Article.Content.Blocks {
			txt := strings.TrimSpace(blk.Text)
			if txt == "" {
				continue
			}
			switch blk.Type {
			case "header-one":
				fmt.Fprintf(&b, "# %s\n\n", txt)
			case "header-two":
				fmt.Fprintf(&b, "## %s\n\n", txt)
			case "header-three":
				fmt.Fprintf(&b, "### %s\n\n", txt)
			case "unordered-list-item":
				fmt.Fprintf(&b, "- %s\n", txt)
			case "blockquote":
				fmt.Fprintf(&b, "> %s\n\n", txt)
			default:
				fmt.Fprintf(&b, "%s\n\n", txt)
			}
		}
	} else {
		fmt.Fprintf(&b, "%s\n\n", strings.TrimSpace(tw.Text))
	}

	if tw.Quote != nil && strings.TrimSpace(tw.Quote.Text) != "" {
		fmt.Fprintf(&b, "> **Quoted @%s**: %s\n", tw.Quote.Author.ScreenName, strings.ReplaceAll(strings.TrimSpace(tw.Quote.Text), "\n", "\n> "))
		if tw.Quote.URL != "" {
			fmt.Fprintf(&b, "> Source: %s\n\n", tw.Quote.URL)
		}
	}
	if tw.Media != nil && len(tw.Media.Photos) > 0 {
		for _, ph := range tw.Media.Photos {
			alt := strings.TrimSpace(ph.AltText)
			if alt == "" {
				alt = "photo"
			}
			fmt.Fprintf(&b, "![%s](%s)\n", alt, ph.URL)
		}
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "Metrics: %d likes, %d retweets, %d replies", tw.Likes, tw.Retweets, tw.Replies)
	if tw.Views > 0 {
		fmt.Fprintf(&b, ", %d views", tw.Views)
	}

	pub := parseTwitterDate(tw.Created)
	finalURL := fmt.Sprintf("https://x.com/%s/status/%s", handle, id)
	return &SiteResult{
		Title:       title,
		Author:      author,
		PublishedAt: pub,
		FinalURL:    finalURL,
		Content:     strings.TrimSpace(b.String()),
		Source:      "fxtwitter",
	}, nil
}

func parseTwitterDate(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	for _, layout := range []string{time.RubyDate, time.RFC1123Z, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

// --- GitHub structured API parser (Issue / PR / Release / Blob with #L10-L40) ---

func fetchGitHub(ctx context.Context, client *http.Client, u *url.URL, token string, cache *PageCache) (*SiteResult, error) {
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 4 {
		return nil, nil
	}
	owner, repo, kind := parts[0], parts[1], parts[2]
	headers := map[string]string{
		"Accept":               "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28",
	}
	if token != "" {
		headers["Authorization"] = "Bearer " + token
	}

	cacheKey := "gh:" + u.Scheme + "://" + u.Host + u.Path
	stale, hasStale := cache.GetStale(cacheKey)
	if hasStale && stale.ETag != "" {
		headers["If-None-Match"] = stale.ETag
	}

	switch kind {
	case "issues", "pull":
		num := parts[3]
		if _, err := strconv.Atoi(num); err != nil {
			return nil, nil
		}
		apiURL := fmt.Sprintf("https://api.github.com/repos/%s/%s/issues/%s", owner, repo, num)
		dl, err := Download(ctx, client, apiURL, headers)
		if err != nil {
			return nil, nil
		}
		if dl.Status == http.StatusNotModified && hasStale {
			return &SiteResult{
				Title:       stale.Title,
				Author:      stale.Author,
				PublishedAt: stale.PublishedAt,
				FinalURL:    u.String(),
				Content:     stale.Content,
				Source:      "github-api",
				ETag:        stale.ETag,
			}, nil
		}
		if dl.Status >= 400 {
			return nil, nil
		}
		var item struct {
			Title     string `json:"title"`
			State     string `json:"state"`
			Body      string `json:"body"`
			CreatedAt string `json:"created_at"`
			UpdatedAt string `json:"updated_at"`
			HTMLURL   string `json:"html_url"`
			User      struct {
				Login string `json:"login"`
			} `json:"user"`
			Labels []struct {
				Name string `json:"name"`
			} `json:"labels"`
			Comments int `json:"comments"`
		}
		if err := json.Unmarshal(dl.Body, &item); err != nil {
			return nil, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "# %s (#%s)\n\n", item.Title, num)
		fmt.Fprintf(&b, "- **Repository**: %s/%s\n- **State**: %s\n- **Author**: @%s\n", owner, repo, item.State, item.User.Login)
		if len(item.Labels) > 0 {
			var names []string
			for _, l := range item.Labels {
				names = append(names, l.Name)
			}
			fmt.Fprintf(&b, "- **Labels**: %s\n", strings.Join(names, ", "))
		}
		b.WriteString("\n")
		if strings.TrimSpace(item.Body) != "" {
			b.WriteString(strings.TrimSpace(item.Body))
			b.WriteString("\n")
		}

		// Fetch latest comments (up to 15) if present.
		if item.Comments > 0 {
			cHeaders := map[string]string{
				"Accept":               "application/vnd.github+json",
				"X-GitHub-Api-Version": "2022-11-28",
			}
			if token != "" {
				cHeaders["Authorization"] = "Bearer " + token
			}
			cURL := fmt.Sprintf("https://api.github.com/repos/%s/%s/issues/%s/comments?per_page=15", owner, repo, num)
			if cdl, cerr := Download(ctx, client, cURL, cHeaders); cerr == nil && cdl.Status == 200 {
				var comments []struct {
					User struct {
						Login string `json:"login"`
					} `json:"user"`
					CreatedAt string `json:"created_at"`
					Body      string `json:"body"`
				}
				if json.Unmarshal(cdl.Body, &comments) == nil && len(comments) > 0 {
					b.WriteString("\n## Comments\n\n")
					for _, c := range comments {
						fmt.Fprintf(&b, "### @%s (%s)\n\n%s\n\n", c.User.Login, c.CreatedAt, strings.TrimSpace(c.Body))
					}
				}
			}
		}

		res := &SiteResult{
			Title:       fmt.Sprintf("%s · %s/%s#%s", item.Title, owner, repo, num),
			Author:      item.User.Login,
			PublishedAt: item.CreatedAt,
			FinalURL:    item.HTMLURL,
			Content:     strings.TrimSpace(b.String()),
			Source:      "github-api",
			ETag:        dl.ETag,
		}
		if res.FinalURL == "" {
			res.FinalURL = u.String()
		}
		return res, nil

	case "blob":
		if len(parts) < 5 {
			return nil, nil
		}
		ref := parts[3]
		filePath := strings.Join(parts[4:], "/")
		apiURL := fmt.Sprintf("https://api.github.com/repos/%s/%s/contents/%s?ref=%s", owner, repo, filePath, url.QueryEscape(ref))
		dl, err := Download(ctx, client, apiURL, headers)
		if err != nil {
			return nil, nil
		}
		var text string
		etag := dl.ETag
		if dl.Status == http.StatusNotModified && hasStale {
			text = stale.Content
			etag = stale.ETag
		} else if dl.Status == 200 {
			var file struct {
				Encoding string `json:"encoding"`
				Content  string `json:"content"`
			}
			if err := json.Unmarshal(dl.Body, &file); err != nil || file.Encoding != "base64" {
				return nil, nil
			}
			decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(file.Content, "\n", ""))
			if err != nil {
				return nil, nil
			}
			text = string(decoded)
		} else {
			return nil, nil
		}

		if u.Fragment != "" {
			if sliced, ok := sliceLineRange(text, u.Fragment); ok {
				text = sliced
			}
		}
		return &SiteResult{
			Title:    fmt.Sprintf("%s/%s: %s (%s)", owner, repo, filePath, ref),
			FinalURL: u.String(),
			Content:  text,
			Source:   "github-api",
			ETag:     etag,
		}, nil

	case "releases":
		if len(parts) >= 5 && parts[3] == "tag" {
			tag := strings.Join(parts[4:], "/")
			apiURL := fmt.Sprintf("https://api.github.com/repos/%s/%s/releases/tags/%s", owner, repo, url.PathEscape(tag))
			dl, err := Download(ctx, client, apiURL, headers)
			if err != nil || dl.Status >= 400 {
				return nil, nil
			}
			var rel struct {
				Name        string `json:"name"`
				TagName     string `json:"tag_name"`
				Body        string `json:"body"`
				PublishedAt string `json:"published_at"`
				HTMLURL     string `json:"html_url"`
			}
			if err := json.Unmarshal(dl.Body, &rel); err != nil {
				return nil, nil
			}
			title := rel.Name
			if title == "" {
				title = rel.TagName
			}
			return &SiteResult{
				Title:       fmt.Sprintf("%s · %s/%s", title, owner, repo),
				PublishedAt: rel.PublishedAt,
				FinalURL:    rel.HTMLURL,
				Content:     fmt.Sprintf("# %s (%s)\n\n%s", title, rel.TagName, strings.TrimSpace(rel.Body)),
				Source:      "github-api",
				ETag:        dl.ETag,
			}, nil
		}
	}
	return nil, nil
}

func sliceLineRange(text, fragment string) (string, bool) {
	m := ghLineAnchorRe.FindStringSubmatch(strings.TrimSpace(fragment))
	if len(m) < 2 {
		return text, false
	}
	start, err := strconv.Atoi(m[1])
	if err != nil || start < 1 {
		return text, false
	}
	end := start
	if m[2] != "" {
		if e, err := strconv.Atoi(m[2]); err == nil && e >= start {
			end = e
		}
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if start > len(lines) {
		return text, false
	}
	if end > len(lines) {
		end = len(lines)
	}
	var b strings.Builder
	for i := start - 1; i < end; i++ {
		fmt.Fprintf(&b, "%d: %s\n", i+1, lines[i])
	}
	return strings.TrimRight(b.String(), "\n"), true
}

// --- arXiv parser (LaTeXML HTML preferred, Atom API abstract fallback) ---

func fetchArxiv(ctx context.Context, client *http.Client, u *url.URL) (*SiteResult, error) {
	m := arxivIDRe.FindStringSubmatch(u.Path)
	if len(m) != 2 {
		return nil, nil
	}
	paperID := m[1]

	// Try official LaTeXML HTML first for full structured paper content.
	htmlURL := fmt.Sprintf("https://arxiv.org/html/%s", paperID)
	if dl, err := Download(ctx, client, htmlURL, nil); err == nil && dl.Status == 200 && dl.IsHTML() {
		if doc, err := ExtractHTML(dl.Text, dl.FinalURL); err == nil && !LooksBlockedOrThin(doc.Title, doc.Markdown) {
			return &SiteResult{
				Title:       doc.Title,
				Author:      doc.Author,
				PublishedAt: doc.PublishedAt,
				FinalURL:    dl.FinalURL,
				Content:     doc.Markdown,
				Source:      "arxiv-html",
			}, nil
		}
	}

	// Fall back to arXiv Atom API metadata + abstract.
	apiURL := fmt.Sprintf("https://export.arxiv.org/api/query?id_list=%s", url.QueryEscape(paperID))
	dl, err := Download(ctx, client, apiURL, map[string]string{"Accept": "application/atom+xml"})
	if err != nil || dl.Status >= 400 {
		return nil, nil
	}
	var feed struct {
		Entries []struct {
			Title     string `xml:"title"`
			Summary   string `xml:"summary"`
			Published string `xml:"published"`
			Updated   string `xml:"updated"`
			Authors   []struct {
				Name string `xml:"name"`
			} `xml:"author"`
		} `xml:"entry"`
	}
	if err := xml.Unmarshal(dl.Body, &feed); err != nil || len(feed.Entries) == 0 {
		return nil, nil
	}
	e := feed.Entries[0]
	var authors []string
	for _, a := range e.Authors {
		authors = append(authors, strings.TrimSpace(a.Name))
	}
	title := strings.Join(strings.Fields(e.Title), " ")
	summary := strings.Join(strings.Fields(e.Summary), " ")
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", title)
	if len(authors) > 0 {
		fmt.Fprintf(&b, "**Authors**: %s\n", strings.Join(authors, ", "))
	}
	fmt.Fprintf(&b, "**arXiv**: %s\n**PDF**: https://arxiv.org/pdf/%s\n\n## Abstract\n\n%s", paperID, paperID, summary)
	return &SiteResult{
		Title:       title,
		Author:      strings.Join(authors, ", "),
		PublishedAt: e.Published,
		FinalURL:    fmt.Sprintf("https://arxiv.org/abs/%s", paperID),
		Content:     b.String(),
		Source:      "arxiv-api",
	}, nil
}

// --- WeChat Official Accounts (mp.weixin.qq.com) ---

func fetchWeChat(ctx context.Context, client *http.Client, u *url.URL) (*SiteResult, error) {
	dl, err := Download(ctx, client, u.String(), nil)
	if err != nil || dl.Status >= 400 || !dl.IsHTML() {
		return nil, err
	}
	doc, err := ExtractHTML(dl.Text, dl.FinalURL)
	if err != nil {
		return nil, err
	}
	// Supplement metadata from WeChat inline JS variables.
	for _, m := range wechatVarRe.FindAllStringSubmatch(dl.Text, -1) {
		key, val := m[1], strings.TrimSpace(m[2])
		if val == "" {
			continue
		}
		switch key {
		case "msg_title":
			if doc.Title == "" {
				doc.Title = val
			}
		case "nickname":
			if doc.Author == "" {
				doc.Author = val
			}
		case "ct":
			if doc.PublishedAt == "" {
				if ts, err := strconv.ParseInt(val, 10, 64); err == nil && ts > 0 {
					doc.PublishedAt = time.Unix(ts, 0).UTC().Format(time.RFC3339)
				}
			}
		}
	}
	if LooksBlockedOrThin(doc.Title, doc.Markdown) {
		return nil, nil // allow remote fallback
	}
	return &SiteResult{
		Title:       doc.Title,
		Author:      doc.Author,
		PublishedAt: doc.PublishedAt,
		FinalURL:    dl.FinalURL,
		Content:     doc.Markdown,
		Source:      "wechat",
	}, nil
}
