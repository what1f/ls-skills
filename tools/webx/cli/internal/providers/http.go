package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultUserAgent = "webx/0.1"
	maxAPIResponse   = 4 << 20 // 4 MiB
)

func doRequest(ctx context.Context, client *http.Client, providerID, method, targetURL string, headers map[string]string, body []byte) (int, http.Header, []byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL, reader)
	if err != nil {
		return 0, nil, nil, &ProviderError{Provider: providerID, Message: err.Error()}
	}
	req.Header.Set("User-Agent", defaultUserAgent)
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, nil, classifyNetError(providerID, err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponse))
	if err != nil {
		return resp.StatusCode, resp.Header, nil, classifyNetError(providerID, err)
	}
	return resp.StatusCode, resp.Header, data, nil
}

func classifyNetError(providerID string, err error) error {
	if errors.Is(err, context.Canceled) {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &ProviderError{Provider: providerID, Message: "request timeout", Timeout: true}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return &ProviderError{Provider: providerID, Message: "network timeout", Timeout: true}
	}
	return &ProviderError{Provider: providerID, Message: err.Error(), Network: true}
}

func parseRetryAfter(h http.Header) time.Duration {
	if h == nil {
		return 0
	}
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

func httpStatusError(providerID string, status int, h http.Header, body []byte) error {
	msg := strings.TrimSpace(string(body))
	if len(msg) > 220 {
		msg = msg[:220]
	}
	if msg == "" {
		msg = http.StatusText(status)
	}
	return &ProviderError{
		Provider:   providerID,
		Status:     status,
		Message:    msg,
		RetryAfter: parseRetryAfter(h),
	}
}

// mcpCall executes a stateless JSON-RPC 2.0 `tools/call` against an MCP HTTP/SSE endpoint
// and returns the combined text content payload.
func mcpCall(ctx context.Context, client *http.Client, providerID, endpoint, tool string, args map[string]any) (string, error) {
	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      tool,
			"arguments": args,
		},
	}
	rawReq, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	status, hdr, body, err := doRequest(ctx, client, providerID, http.MethodPost, endpoint, map[string]string{
		"Content-Type": "application/json",
		"Accept":       "application/json, text/event-stream",
	}, rawReq)
	if err != nil {
		return "", err
	}
	if status >= 400 {
		return "", httpStatusError(providerID, status, hdr, body)
	}
	return parseMCPBody(providerID, string(body))
}

type mcpEnvelope struct {
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Result *struct {
		IsError bool `json:"isError"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"result"`
}

func parseMCPBody(providerID, body string) (string, error) {
	candidates := collectJSONCandidates(body)
	sawEnvelope := false
	for _, c := range candidates {
		var env mcpEnvelope
		if err := json.Unmarshal([]byte(c), &env); err != nil {
			continue
		}
		if env.Error != nil {
			msg := env.Error.Message
			if msg == "" {
				msg = fmt.Sprintf("MCP error code %d", env.Error.Code)
			}
			return "", mcpTextError(providerID, msg)
		}
		if env.Result == nil {
			continue
		}
		sawEnvelope = true
		var texts []string
		for _, item := range env.Result.Content {
			if item.Text != "" {
				texts = append(texts, item.Text)
			}
		}
		joined := strings.TrimSpace(strings.Join(texts, "\n"))
		if env.Result.IsError {
			if joined == "" {
				joined = "MCP tool returned error"
			}
			return "", mcpTextError(providerID, joined)
		}
		if joined != "" {
			return joined, nil
		}
	}
	if sawEnvelope {
		return "", &ProviderError{Provider: providerID, Message: "MCP response contained no text content"}
	}
	return "", &ProviderError{Provider: providerID, Message: "unrecognized MCP response shape"}
}

func mcpTextError(providerID, msg string) error {
	low := strings.ToLower(msg)
	status := 0
	if strings.Contains(low, "rate limit") || strings.Contains(low, "too many requests") || strings.Contains(low, "429") || strings.Contains(low, "slow down") {
		status = 429
	} else if strings.Contains(low, "quota") || strings.Contains(low, "402") {
		status = 402
	}
	if len(msg) > 220 {
		msg = msg[:220]
	}
	return &ProviderError{Provider: providerID, Status: status, Message: msg}
}

func collectJSONCandidates(body string) []string {
	var out []string
	trimmed := strings.TrimSpace(body)
	if strings.HasPrefix(trimmed, "{") {
		out = append(out, trimmed)
	}
	// Split strictly on CRLF, CR, LF (never Unicode line separators inside CJK text).
	normalized := strings.ReplaceAll(body, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		if strings.HasPrefix(line, "data: ") {
			cand := strings.TrimSpace(line[len("data: "):])
			if strings.HasPrefix(cand, "{") {
				out = append(out, cand)
			}
		}
	}
	return out
}

func buildDomainQuery(query string, domains []string) string {
	q := strings.TrimSpace(query)
	if len(domains) == 0 {
		return q
	}
	var parts []string
	for _, d := range domains {
		parts = append(parts, "site:"+d)
	}
	siteExpr := parts[0]
	if len(parts) > 1 {
		siteExpr = "(" + strings.Join(parts, " OR ") + ")"
	}
	if q == "" {
		return siteExpr
	}
	return q + " " + siteExpr
}

func appendExcludeSites(query string, excludeDomains []string) string {
	q := strings.TrimSpace(query)
	for _, d := range excludeDomains {
		q = strings.TrimSpace(q + " -site:" + d)
	}
	return q
}

func recencyToISODate(recency string) string {
	now := time.Now().UTC()
	switch recency {
	case "day":
		return now.AddDate(0, 0, -2).Format("2006-01-02")
	case "week":
		return now.AddDate(0, 0, -7).Format("2006-01-02")
	case "month":
		return now.AddDate(0, 0, -30).Format("2006-01-02")
	case "year":
		return now.AddDate(0, 0, -365).Format("2006-01-02")
	default:
		return ""
	}
}

func normalizeDateTag(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.EqualFold(s, "n/a") || strings.EqualFold(s, "none") {
		return ""
	}
	if len(s) >= 10 && s[4] == '-' && s[7] == '-' {
		if _, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return s[:10]
		}
	}
	for _, layout := range []string{
		time.RFC3339,
		time.RFC1123,
		time.RFC1123Z,
		"Jan 2, 2006",
		"January 2, 2006",
		"2 Jan 2006",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format("2006-01-02")
		}
	}
	return ""
}

func validHTTPURL(raw string) string {
	s := strings.TrimSpace(raw)
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return u.String()
}

func truncateSnippet(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return strings.TrimSpace(string(runes[:maxRunes]))
}
