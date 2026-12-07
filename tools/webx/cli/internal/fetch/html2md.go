package fetch

import (
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

// Document is the extracted readable representation of a web page.
type Document struct {
	Title       string
	Author      string
	PublishedAt string
	Markdown    string
	Parser      string
}

var (
	skipTags = map[string]bool{
		"script": true, "style": true, "noscript": true, "svg": true,
		"iframe": true, "canvas": true, "template": true, "form": true,
		"nav": true, "footer": true, "aside": true, "button": true,
		"input": true, "select": true, "textarea": true, "dialog": true,
	}
	clutterTokens = map[string]bool{
		"nav": true, "navbar": true, "sidebar": true, "side-bar": true, "footer": true,
		"header": true, "breadcrumb": true, "comment": true, "comments": true, "cookie": true,
		"banner": true, "popup": true, "modal": true, "advert": true, "ads": true,
		"promo": true, "sponsor": true, "share": true, "social": true, "related": true,
		"recommend": true, "newsletter": true, "subscribe": true, "toc": true,
		"table-of-contents": true, "menu": true, "toolbar": true,
	}
	keepTokens = map[string]bool{
		"article": true, "content": true, "main": true, "post": true, "entry": true,
		"markdown": true, "prose": true, "story": true, "body": true, "doc": true,
		"docs": true, "readme": true, "rich_media_content": true, "js_content": true,
	}
)

func hasKeyword(idClass string, set map[string]bool) bool {
	if idClass == "" {
		return false
	}
	low := strings.ToLower(idClass)
	for _, field := range strings.FieldsFunc(low, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_')
	}) {
		if set[field] {
			return true
		}
		// Also match hyphenated subwords like "post-content" or "site-footer".
		if strings.ContainsRune(field, '-') {
			for _, part := range strings.Split(field, "-") {
				if set[part] {
					return true
				}
			}
		}
	}
	return false
}

// ExtractHTML converts raw HTML into a clean Document (Defuddle-style main content scoring + Markdown).
func ExtractHTML(rawHTML, baseURL string) (*Document, error) {
	root, err := html.Parse(strings.NewReader(rawHTML))
	if err != nil {
		return nil, err
	}
	base, _ := url.Parse(baseURL)

	doc := &Document{Parser: "local-html"}
	extractMeta(root, doc)

	contentNode := findMainContent(root)
	if contentNode == nil {
		contentNode = findTag(root, "body")
	}
	if contentNode == nil {
		contentNode = root
	}

	var b strings.Builder
	renderNode(&b, contentNode, base, renderState{})
	md := cleanMarkdown(b.String())
	if doc.Title == "" {
		doc.Title = firstHeading(md)
	}
	doc.Markdown = md
	return doc, nil
}

func extractMeta(root *html.Node, doc *Document) {
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "title":
				if doc.Title == "" {
					doc.Title = strings.TrimSpace(collectText(n))
				}
			case "meta":
				name := strings.ToLower(attr(n, "name"))
				prop := strings.ToLower(attr(n, "property"))
				content := strings.TrimSpace(attr(n, "content"))
				if content != "" {
					switch {
					case prop == "og:title" && doc.Title == "":
						doc.Title = content
					case (name == "author" || prop == "article:author" || prop == "og:article:author") && doc.Author == "":
						doc.Author = content
					case (prop == "article:published_time" || name == "pubdate" || name == "date" || name == "publishdate") && doc.PublishedAt == "":
						doc.PublishedAt = content
					}
				}
			case "time":
				if doc.PublishedAt == "" {
					if dt := strings.TrimSpace(attr(n, "datetime")); dt != "" {
						doc.PublishedAt = dt
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
}

func findTag(root *html.Node, tag string) *html.Node {
	var found *html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if found != nil {
			return
		}
		if n.Type == html.ElementNode && n.Data == tag {
			found = n
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return found
}

func findMainContent(root *html.Node) *html.Node {
	// Prefer explicit high-signal semantic containers first.
	for _, selector := range []func(*html.Node) bool{
		func(n *html.Node) bool { return n.Type == html.ElementNode && attr(n, "id") == "js_content" },
		func(n *html.Node) bool { return n.Type == html.ElementNode && n.Data == "article" && textLen(n) > 200 },
		func(n *html.Node) bool {
			return n.Type == html.ElementNode && (n.Data == "main" || attr(n, "role") == "main") && textLen(n) > 200
		},
	} {
		var best *html.Node
		bestLen := 0
		var walk func(*html.Node)
		walk = func(n *html.Node) {
			if selector(n) {
				if l := textLen(n); l > bestLen {
					bestLen = l
					best = n
				}
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
		}
		walk(root)
		if best != nil {
			return best
		}
	}

	// Score div/section candidates by paragraph density minus link/clutter density.
	body := findTag(root, "body")
	if body == nil {
		return root
	}
	var best *html.Node
	bestScore := 0.0
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if skipTags[n.Data] {
				return
			}
			if n.Data == "div" || n.Data == "section" || n.Data == "main" || n.Data == "article" {
				s := scoreCandidate(n)
				if s > bestScore {
					bestScore = s
					best = n
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(body)
	if bestScore < 80 {
		return body
	}
	return best
}

func scoreCandidate(n *html.Node) float64 {
	idClass := attr(n, "id") + " " + attr(n, "class")
	if hasKeyword(idClass, clutterTokens) && !hasKeyword(idClass, keepTokens) {
		return 0
	}
	var pChars, linkChars, totalChars, pCount int
	var walk func(*html.Node, bool, bool)
	walk = func(cur *html.Node, inP, inA bool) {
		if cur.Type == html.ElementNode {
			if skipTags[cur.Data] || isHidden(cur) {
				return
			}
			if cur.Data == "p" || cur.Data == "pre" || cur.Data == "li" {
				inP = true
				pCount++
			}
			if cur.Data == "a" {
				inA = true
			}
		} else if cur.Type == html.TextNode {
			t := len(strings.TrimSpace(cur.Data))
			if t > 0 {
				totalChars += t
				if inP {
					pChars += t
				}
				if inA {
					linkChars += t
				}
			}
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c, inP, inA)
		}
	}
	walk(n, false, false)
	if totalChars < 120 {
		return 0
	}
	linkRatio := float64(linkChars) / float64(totalChars)
	if linkRatio > 0.55 {
		return 0
	}
	score := float64(pChars) + float64(totalChars)*0.25 + float64(pCount)*15
	score *= (1.0 - linkRatio*0.8)
	if hasKeyword(idClass, keepTokens) {
		score *= 1.35
	}
	return score
}

type renderState struct {
	listDepth int
	ordered   bool
	itemIndex int
	inPre     bool
	inQuote   bool
}

func renderNode(b *strings.Builder, n *html.Node, base *url.URL, st renderState) {
	if n.Type == html.TextNode {
		if st.inPre {
			b.WriteString(n.Data)
			return
		}
		txt := collapseSpaces(n.Data)
		if txt == "" {
			return
		}
		if txt == " " {
			cur := b.String()
			if len(cur) > 0 && cur[len(cur)-1] != ' ' && cur[len(cur)-1] != '\n' {
				b.WriteByte(' ')
			}
			return
		}
		b.WriteString(txt)
		return
	}
	if n.Type != html.ElementNode {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			renderNode(b, c, base, st)
		}
		return
	}

	if skipTags[n.Data] || isHidden(n) {
		return
	}
	idClass := attr(n, "id") + " " + attr(n, "class")
	if (n.Data == "div" || n.Data == "section" || n.Data == "ul") && hasKeyword(idClass, clutterTokens) && !hasKeyword(idClass, keepTokens) {
		if textLen(n) < 400 {
			return
		}
	}

	switch n.Data {
	case "h1", "h2", "h3", "h4", "h5", "h6":
		level := int(n.Data[1] - '0')
		txt := strings.TrimSpace(renderInline(n, base))
		if txt != "" {
			ensureBlankLine(b)
			b.WriteString(strings.Repeat("#", level))
			b.WriteByte(' ')
			b.WriteString(txt)
			b.WriteString("\n\n")
		}
	case "p":
		txt := strings.TrimSpace(renderInline(n, base))
		if txt != "" {
			ensureBlankLine(b)
			writeLines(b, txt, st.inQuote)
			b.WriteString("\n\n")
		}
	case "br":
		b.WriteString("\n")
	case "hr":
		ensureBlankLine(b)
		b.WriteString("---\n\n")
	case "blockquote":
		ensureBlankLine(b)
		var sub strings.Builder
		childSt := st
		childSt.inQuote = false
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			renderNode(&sub, c, base, childSt)
		}
		for _, line := range strings.Split(strings.TrimSpace(sub.String()), "\n") {
			b.WriteString("> ")
			b.WriteString(line)
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
	case "pre":
		ensureBlankLine(b)
		lang := detectCodeLang(n)
		code := strings.TrimRight(collectPreText(n), "\n")
		if code != "" {
			b.WriteString("```")
			b.WriteString(lang)
			b.WriteByte('\n')
			b.WriteString(code)
			b.WriteString("\n```\n\n")
		}
	case "code":
		if st.inPre {
			b.WriteString(collectPreText(n))
			return
		}
		code := strings.TrimSpace(collectText(n))
		if code != "" {
			b.WriteByte('`')
			b.WriteString(strings.ReplaceAll(code, "`", "'"))
			b.WriteByte('`')
		}
	case "strong", "b":
		txt := strings.TrimSpace(renderInline(n, base))
		if txt != "" {
			b.WriteString("**")
			b.WriteString(txt)
			b.WriteString("**")
		}
	case "em", "i":
		txt := strings.TrimSpace(renderInline(n, base))
		if txt != "" {
			b.WriteByte('*')
			b.WriteString(txt)
			b.WriteByte('*')
		}
	case "a":
		href := resolveHref(base, attr(n, "href"))
		txt := strings.TrimSpace(renderInline(n, base))
		if txt == "" {
			return
		}
		if href == "" || strings.HasPrefix(href, "javascript:") || strings.HasPrefix(href, "#") {
			b.WriteString(txt)
			return
		}
		b.WriteByte('[')
		b.WriteString(txt)
		b.WriteString("](")
		b.WriteString(href)
		b.WriteByte(')')
	case "img":
		src := attr(n, "src")
		if src == "" || strings.HasPrefix(src, "data:") {
			if ds := attr(n, "data-src"); ds != "" {
				src = ds
			}
		}
		src = resolveHref(base, src)
		if src == "" || strings.HasPrefix(src, "data:") {
			return
		}
		alt := strings.TrimSpace(attr(n, "alt"))
		if alt == "" {
			alt = "image"
		}
		b.WriteString("![")
		b.WriteString(alt)
		b.WriteString("](")
		b.WriteString(src)
		b.WriteByte(')')
	case "ul", "ol":
		if st.listDepth == 0 {
			ensureBlankLine(b)
		} else {
			ensureNewline(b)
		}
		childSt := st
		childSt.listDepth++
		childSt.ordered = n.Data == "ol"
		idx := 0
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode && c.Data == "li" {
				idx++
				childSt.itemIndex = idx
				renderNode(b, c, base, childSt)
			}
		}
		if st.listDepth == 0 {
			b.WriteByte('\n')
		}
	case "li":
		indent := strings.Repeat("  ", max(st.listDepth-1, 0))
		bullet := "- "
		if st.ordered {
			bullet = itoa(st.itemIndex) + ". "
		}
		var sub strings.Builder
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			renderNode(&sub, c, base, st)
		}
		txt := strings.TrimSpace(sub.String())
		if txt != "" {
			ensureNewline(b)
			b.WriteString(indent)
			b.WriteString(bullet)
			b.WriteString(strings.ReplaceAll(txt, "\n\n", "\n"+indent+"  "))
			b.WriteByte('\n')
		}
	case "table":
		ensureBlankLine(b)
		renderTable(b, n, base)
		b.WriteByte('\n')
	default:
		block := n.Data == "div" || n.Data == "section" || n.Data == "article" || n.Data == "main" || n.Data == "header" || n.Data == "figure" || n.Data == "figcaption"
		if block {
			ensureNewline(b)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			renderNode(b, c, base, st)
		}
		if block {
			ensureNewline(b)
		}
	}
}

func renderInline(n *html.Node, base *url.URL) string {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		renderNode(&b, c, base, renderState{})
	}
	return b.String()
}

func renderTable(b *strings.Builder, table *html.Node, base *url.URL) {
	var rows [][]string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "tr" {
			var row []string
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.ElementNode && (c.Data == "th" || c.Data == "td") {
					cell := strings.TrimSpace(renderInline(c, base))
					cell = strings.ReplaceAll(cell, "\n", " ")
					cell = strings.ReplaceAll(cell, "|", "\\|")
					row = append(row, cell)
				}
			}
			if len(row) > 0 {
				rows = append(rows, row)
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(table)
	if len(rows) == 0 {
		return
	}
	cols := 0
	for _, r := range rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	writeRow := func(r []string) {
		b.WriteByte('|')
		for i := 0; i < cols; i++ {
			b.WriteByte(' ')
			if i < len(r) {
				b.WriteString(r[i])
			}
			b.WriteString(" |")
		}
		b.WriteByte('\n')
	}
	writeRow(rows[0])
	b.WriteByte('|')
	for i := 0; i < cols; i++ {
		b.WriteString(" --- |")
	}
	b.WriteByte('\n')
	for _, r := range rows[1:] {
		writeRow(r)
	}
}

func detectCodeLang(pre *html.Node) string {
	check := func(n *html.Node) string {
		for _, cls := range strings.Fields(attr(n, "class")) {
			low := strings.ToLower(cls)
			if strings.HasPrefix(low, "language-") {
				return strings.TrimPrefix(low, "language-")
			}
			if strings.HasPrefix(low, "lang-") {
				return strings.TrimPrefix(low, "lang-")
			}
		}
		return ""
	}
	if l := check(pre); l != "" {
		return l
	}
	for c := pre.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == "code" {
			if l := check(c); l != "" {
				return l
			}
		}
	}
	return ""
}

func collectPreText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
		} else if cur.Type == html.ElementNode && cur.Data == "br" {
			b.WriteByte('\n')
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func collectText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.ElementNode && (skipTags[cur.Data] || isHidden(cur)) {
			return
		}
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

func textLen(n *html.Node) int {
	return len([]rune(collectText(n)))
}

func isHidden(n *html.Node) bool {
	if attr(n, "hidden") != "" || strings.EqualFold(attr(n, "aria-hidden"), "true") {
		return true
	}
	style := strings.ToLower(strings.ReplaceAll(attr(n, "style"), " ", ""))
	return strings.Contains(style, "display:none") || strings.Contains(style, "visibility:hidden")
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func resolveHref(base *url.URL, raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || base == nil {
		return s
	}
	ref, err := url.Parse(s)
	if err != nil {
		return s
	}
	return base.ResolveReference(ref).String()
}

func collapseSpaces(s string) string {
	if strings.TrimSpace(s) == "" {
		if len(s) > 0 {
			return " "
		}
		return ""
	}
	leading := s[0] == ' ' || s[0] == '\t' || s[0] == '\n' || s[0] == '\r'
	trailing := s[len(s)-1] == ' ' || s[len(s)-1] == '\t' || s[len(s)-1] == '\n' || s[len(s)-1] == '\r'
	mid := strings.Join(strings.Fields(s), " ")
	if leading {
		mid = " " + mid
	}
	if trailing {
		mid += " "
	}
	return mid
}

func ensureNewline(b *strings.Builder) {
	s := b.String()
	if len(s) > 0 && s[len(s)-1] != '\n' {
		b.WriteByte('\n')
	}
}

func ensureBlankLine(b *strings.Builder) {
	s := b.String()
	if len(s) == 0 {
		return
	}
	if strings.HasSuffix(s, "\n\n") {
		return
	}
	if strings.HasSuffix(s, "\n") {
		b.WriteByte('\n')
		return
	}
	b.WriteString("\n\n")
}

func writeLines(b *strings.Builder, s string, quote bool) {
	if !quote {
		b.WriteString(s)
		return
	}
	for i, line := range strings.Split(s, "\n") {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("> ")
		b.WriteString(line)
	}
}

func cleanMarkdown(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	var out []string
	blankRun := 0
	for _, l := range lines {
		trimmed := strings.TrimRight(l, " \t")
		if trimmed == "" {
			blankRun++
			if blankRun <= 1 {
				out = append(out, "")
			}
			continue
		}
		blankRun = 0
		out = append(out, trimmed)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func firstHeading(md string) string {
	for _, line := range strings.Split(md, "\n") {
		if strings.HasPrefix(line, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "# "))
		}
	}
	return ""
}

func itoa(n int) string {
	if n <= 0 {
		return "1"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

// LooksBlockedOrThin detects anti-bot challenge pages, JS-only empty shells, or trivially thin extractions.
func LooksBlockedOrThin(title, content string) bool {
	lowTitle := strings.ToLower(strings.TrimSpace(title))
	lowContent := strings.ToLower(strings.TrimSpace(content))
	if len([]rune(strings.TrimSpace(content))) < 120 {
		return true
	}
	for _, marker := range []string{
		"just a moment",
		"attention required! | cloudflare",
		"checking your browser before accessing",
		"verifying you are human",
		"enable javascript and cookies to continue",
		"please enable javascript to view this page",
		"access denied",
		"captcha",
	} {
		if strings.Contains(lowTitle, marker) || (len(lowContent) < 1200 && strings.Contains(lowContent, marker)) {
			return true
		}
	}
	return false
}
