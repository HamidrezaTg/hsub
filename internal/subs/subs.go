// Package subs decodes subscription bodies, merges them and renders the result.
package subs

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

// Decode turns an upstream body (base64 of lines, or plain lines) into share lines.
func Decode(body []byte) []string {
	s := strings.TrimSpace(string(body))
	s = strings.TrimPrefix(s, "\ufeff")
	if s == "" {
		return nil
	}
	if !strings.Contains(s, "://") {
		if dec, ok := decodeB64(s); ok && strings.Contains(dec, "://") {
			s = dec
		}
	}
	var out []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") && !strings.Contains(l, "://") {
			continue
		}
		out = append(out, l)
	}
	return out
}

func decodeB64(s string) (string, bool) {
	s = strings.Join(strings.Fields(s), "")
	s = strings.TrimRight(s, "=")
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return string(b), true
		}
	}
	return "", false
}

// Merge joins the groups in order and drops exact duplicates (first one wins).
func Merge(groups ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, g := range groups {
		for _, l := range g {
			l = strings.TrimSpace(l)
			if l == "" || seen[l] {
				continue
			}
			seen[l] = true
			out = append(out, l)
		}
	}
	return out
}

// Encode renders lines as the base64 body clients expect.
func Encode(lines []string) []byte {
	raw := strings.Join(lines, "\n")
	return []byte(base64.StdEncoding.EncodeToString([]byte(raw)))
}

// Plain renders lines one per line.
func Plain(lines []string) []byte {
	if len(lines) == 0 {
		return nil
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

// HStunEntry is a PTunnel-specific JSON element; other clients ignore it.
type HStunEntry struct {
	HStun   string `json:"hstun"`
	Remarks string `json:"remarks"`
}

// MergeJSON keeps every element of the upstream JSON documents (arrays are flattened, a single object is
// one element) and appends one HStunEntry per hstun line. Upstream elements are passed through untouched.
func MergeJSON(upstream [][]byte, hstun []HStunLine) ([]byte, error) {
	out := []json.RawMessage{}
	for _, b := range upstream {
		b = bytes.TrimSpace(b)
		if len(b) == 0 {
			continue
		}
		var arr []json.RawMessage
		if b[0] == '[' {
			if err := json.Unmarshal(b, &arr); err != nil {
				return nil, errors.New("upstream JSON is not valid")
			}
			out = append(out, arr...)
		} else if b[0] == '{' {
			if !json.Valid(b) {
				return nil, errors.New("upstream JSON is not valid")
			}
			out = append(out, json.RawMessage(b))
		} else {
			return nil, errors.New("upstream JSON is neither an array nor an object")
		}
	}
	for _, h := range hstun {
		e, _ := json.Marshal(HStunEntry{HStun: h.Line, Remarks: h.Name})
		out = append(out, e)
	}
	return json.Marshal(out)
}

// HStunLine is a line with its display name.
type HStunLine struct{ Name, Line string }

// FilenameFor builds a safe ASCII attachment name from a title.
func FilenameFor(title string) string {
	var b strings.Builder
	for _, r := range title {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('_')
		}
	}
	s := strings.Trim(b.String(), ".")
	if s == "" {
		s = "sub"
	}
	if len(s) > 64 {
		s = s[:64]
	}
	return s
}

// ContentDisposition is the header value for a title.
func ContentDisposition(title string) string {
	v := `attachment; filename="` + FilenameFor(title) + `"`
	if FilenameFor(title) != title && title != "" {
		v += "; filename*=UTF-8''" + url.PathEscape(title)
	}
	return v
}

// TitleHeader encodes a configured title for Profile-Title: plain when ASCII, else base64:.
func TitleHeader(title string) string {
	for _, r := range title {
		if r > 126 || r < 32 {
			return "base64:" + base64.StdEncoding.EncodeToString([]byte(title))
		}
	}
	return title
}

// TitleText returns the readable title from a Profile-Title header value.
func TitleText(h string) string {
	if v, ok := strings.CutPrefix(h, "base64:"); ok {
		if b, err := base64.StdEncoding.DecodeString(v); err == nil {
			return string(b)
		}
	}
	return h
}
