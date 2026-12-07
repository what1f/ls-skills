package fetch

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

const (
	maxPageBytes  = 5 << 20 // 5 MiB
	browserUA     = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	defaultAccept = "text/html,application/xhtml+xml,application/xml;q=0.9,text/markdown;q=0.8,text/plain;q=0.7,*/*;q=0.5"
)

// Downloaded holds a raw HTTP page download.
type Downloaded struct {
	FinalURL    string
	Status      int
	ContentType string
	MimeType    string
	Charset     string
	ETag        string
	Body        []byte
	Text        string
}

func (d *Downloaded) IsHTML() bool {
	return d.MimeType == "text/html" || d.MimeType == "application/xhtml+xml" ||
		(d.MimeType == "" && looksLikeHTML(d.Text))
}

func (d *Downloaded) IsTextual() bool {
	if d.IsHTML() {
		return true
	}
	if strings.HasPrefix(d.MimeType, "text/") {
		return true
	}
	switch d.MimeType {
	case "application/json", "application/xml", "application/javascript",
		"application/x-yaml", "application/yaml", "application/toml",
		"application/rss+xml", "application/atom+xml":
		return true
	}
	return strings.HasSuffix(d.MimeType, "+json") || strings.HasSuffix(d.MimeType, "+xml")
}

// Download fetches targetURL with compression and charset decoding.
func Download(ctx context.Context, client *http.Client, targetURL string, extraHeaders map[string]string) (*Downloaded, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Accept", defaultAccept)
	req.Header.Set("Accept-Encoding", "gzip, deflate")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9,zh-CN;q=0.8,zh;q=0.7")
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var reader io.Reader = resp.Body
	switch strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding"))) {
	case "gzip":
		gr, err := gzip.NewReader(resp.Body)
		if err == nil {
			defer gr.Close()
			reader = gr
		}
	case "deflate":
		fr := flate.NewReader(resp.Body)
		defer fr.Close()
		reader = fr
	}

	raw, err := io.ReadAll(io.LimitReader(reader, maxPageBytes))
	if err != nil {
		return nil, err
	}

	ct := resp.Header.Get("Content-Type")
	mediaType, params, _ := mime.ParseMediaType(ct)
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	charset := strings.TrimSpace(params["charset"])

	finalURL := targetURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}

	dl := &Downloaded{
		FinalURL:    finalURL,
		Status:      resp.StatusCode,
		ContentType: ct,
		MimeType:    mediaType,
		Charset:     charset,
		ETag:        resp.Header.Get("ETag"),
		Body:        raw,
	}
	if dl.IsTextual() || len(raw) == 0 {
		dl.Text = decodeText(raw, charset)
	}
	return dl, nil
}

func extractMetaCharset(head []byte) string {
	low := strings.ToLower(string(head))
	idx := strings.Index(low, "charset=")
	if idx < 0 {
		return ""
	}
	rest := strings.TrimLeft(low[idx+len("charset="):], " \t\"'")
	end := 0
	for end < len(rest) {
		c := rest[end]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			end++
			continue
		}
		break
	}
	return rest[:end]
}

func decodeLatin1(raw []byte) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, c := range raw {
		b.WriteRune(rune(c))
	}
	return b.String()
}

func decodeText(raw []byte, headerCharset string) string {
	if len(raw) == 0 {
		return ""
	}
	// Strip UTF-8 BOM.
	if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		return string(raw[3:])
	}

	cs := strings.ToLower(strings.TrimSpace(headerCharset))
	if cs == "" {
		head := raw
		if len(head) > 4096 {
			head = head[:4096]
		}
		cs = extractMetaCharset(head)
	}

	switch cs {
	case "", "utf-8", "utf8":
		if utf8.Valid(raw) {
			return string(raw)
		}
		// Fallback for Chinese pages missing a charset header.
		if decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes(raw); err == nil {
			return string(decoded)
		}
		return string(raw)
	case "gbk", "gb2312", "gb18030", "x-gbk", "gb_2312", "gb_2312-80":
		if decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes(raw); err == nil {
			return string(decoded)
		}
		return string(raw)
	case "iso-8859-1", "latin1", "latin-1", "windows-1252", "cp1252":
		return decodeLatin1(raw)
	default:
		if utf8.Valid(raw) {
			return string(raw)
		}
		if decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes(raw); err == nil {
			return string(decoded)
		}
		return string(raw)
	}
}

func looksLikeHTML(s string) bool {
	head := strings.ToLower(strings.TrimSpace(s))
	if len(head) > 512 {
		head = head[:512]
	}
	return strings.HasPrefix(head, "<!doctype html") || strings.Contains(head, "<html") || strings.Contains(head, "<body")
}

// FormatHTTPStatusError formats a non-2xx HTTP status for diagnostics.
func FormatHTTPStatusError(status int, rawURL string) error {
	return fmt.Errorf("HTTP %d fetching %s", status, rawURL)
}
