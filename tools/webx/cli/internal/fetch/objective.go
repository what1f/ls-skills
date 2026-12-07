package fetch

import (
	"math"
	"sort"
	"strings"
	"unicode"
)

// ExtractByObjective uses zero-dependency BM25 (with English + CJK tokenization) to return
// the highest-relevance passages from content up to maxChars.
func ExtractByObjective(content, objective string, maxChars int) (string, bool) {
	queryTokens := tokenize(objective)
	if len(queryTokens) == 0 {
		return content, false
	}
	chunks := splitChunks(content, 700)
	if len(chunks) <= 2 {
		return content, false
	}

	docs := make([][]string, len(chunks))
	df := map[string]int{}
	totalLen := 0
	for i, c := range chunks {
		toks := tokenize(c)
		docs[i] = toks
		totalLen += len(toks)
		seen := map[string]bool{}
		for _, t := range toks {
			if !seen[t] {
				seen[t] = true
				df[t]++
			}
		}
	}
	avgDL := float64(totalLen) / float64(len(chunks))
	if avgDL == 0 {
		return content, false
	}

	const k1 = 1.5
	const b = 0.75
	nDocs := float64(len(chunks))

	type scored struct {
		idx   int
		score float64
	}
	var ranked []scored
	for i, toks := range docs {
		tf := map[string]int{}
		for _, t := range toks {
			tf[t]++
		}
		dl := float64(len(toks))
		var s float64
		for _, qt := range queryTokens {
			f := float64(tf[qt])
			if f == 0 {
				continue
			}
			n := float64(df[qt])
			idf := math.Log((nDocs-n+0.5)/(n+0.5) + 1.0)
			s += idf * (f * (k1 + 1.0)) / (f + k1*(1.0-b+b*(dl/avgDL)))
		}
		if s > 0 {
			ranked = append(ranked, scored{idx: i, score: s})
		}
	}
	if len(ranked) == 0 {
		return content, false
	}

	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].idx < ranked[j].idx
	})

	if maxChars <= 0 {
		maxChars = 8000
	}
	var picked []int
	used := 0
	for _, r := range ranked {
		clen := len([]rune(chunks[r.idx]))
		if used > 0 && used+clen+6 > maxChars {
			continue
		}
		picked = append(picked, r.idx)
		used += clen + 6
		if used >= maxChars {
			break
		}
	}
	sort.Ints(picked)

	var out []string
	for i, idx := range picked {
		if i > 0 && idx > picked[i-1]+1 {
			out = append(out, "…")
		}
		out = append(out, chunks[idx])
	}
	return strings.Join(out, "\n\n"), true
}

func splitChunks(content string, targetRunes int) []string {
	paras := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n\n")
	var chunks []string
	var cur []string
	curLen := 0
	for _, p := range paras {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		plen := len([]rune(p))
		if curLen > 0 && curLen+plen > targetRunes {
			chunks = append(chunks, strings.Join(cur, "\n\n"))
			cur = nil
			curLen = 0
		}
		cur = append(cur, p)
		curLen += plen
	}
	if len(cur) > 0 {
		chunks = append(chunks, strings.Join(cur, "\n\n"))
	}
	return chunks
}

func tokenize(s string) []string {
	var tokens []string
	var word []rune
	var cjkRun []rune

	flushWord := func() {
		if len(word) >= 2 {
			tokens = append(tokens, strings.ToLower(string(word)))
		}
		word = word[:0]
	}
	flushCJK := func() {
		for _, r := range cjkRun {
			tokens = append(tokens, string(r))
		}
		for i := 0; i+1 < len(cjkRun); i++ {
			tokens = append(tokens, string(cjkRun[i:i+2]))
		}
		cjkRun = cjkRun[:0]
	}

	for _, r := range s {
		switch {
		case isCJK(r):
			flushWord()
			cjkRun = append(cjkRun, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-':
			flushCJK()
			word = append(word, r)
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return tokens
}

func isCJK(r rune) bool {
	return (r >= 0x4E00 && r <= 0x9FFF) ||
		(r >= 0x3400 && r <= 0x4DBF) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0x3040 && r <= 0x30FF)
}
