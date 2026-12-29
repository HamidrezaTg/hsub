package server

import (
	"sort"
	"strconv"
	"strings"
)

// announceFor is the announcement a client reads: the text for the first language of its Accept-Language header that the
// config has (the full tag, then its first part: "zh-CN" finds "zh-cn" and then "zh"), else the main text.
func announceFor(main string, byLang map[string]string, acceptLanguage string) string {
	if len(byLang) == 0 || acceptLanguage == "" || len(acceptLanguage) > 256 {
		return main
	}
	type cand struct {
		tag string
		q   float64
		i   int
	}
	var cands []cand
	for i, part := range strings.Split(acceptLanguage, ",") {
		tag, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		tag = strings.ToLower(strings.TrimSpace(tag))
		if tag == "" || tag == "*" {
			continue
		}
		q := 1.0
		if k, v, ok := strings.Cut(strings.TrimSpace(params), "="); ok && strings.TrimSpace(k) == "q" {
			if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
				q = f
			}
		}
		if q > 0 {
			cands = append(cands, cand{tag, q, i})
		}
	}
	sort.SliceStable(cands, func(a, b int) bool { return cands[a].q > cands[b].q })
	for _, c := range cands {
		if t, ok := byLang[c.tag]; ok {
			return t
		}
		if base, _, ok := strings.Cut(c.tag, "-"); ok {
			if t, ok := byLang[base]; ok {
				return t
			}
		}
	}
	return main
}
