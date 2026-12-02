// Package hline reads and writes the hstun share line that hsub puts into a subscription:
//
//	hstun://<body>#<urlencoded name>
//
// <body> is the body of an hstun pair code ("hstun-pair:<body>"): base64 of key=value lines.
package hline

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

const (
	SchemeLine = "hstun://"
	PrefixPair = "hstun-pair:"
	maxBody    = 8192
)

// Line is a parsed hstun share line.
type Line struct {
	Body string
	Name string
}

func checkBody(body string) error {
	if body == "" || len(body) > maxBody {
		return errors.New("hstun code: empty or too long")
	}
	b, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		return errors.New("hstun code: the body is not valid base64")
	}
	var server, secret bool
	for _, l := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(strings.TrimRight(l, "\r"), "=")
		if !ok || v == "" {
			continue
		}
		switch k {
		case "server":
			server = true
		case "secret":
			secret = true
		}
	}
	if !server {
		return errors.New("hstun code: it names no server")
	}
	if !secret {
		return errors.New("hstun code: it has no secret (use a pair code, not a join code)")
	}
	return nil
}

// Parse reads "hstun://body#name".
func Parse(s string) (Line, error) {
	s = strings.TrimSpace(s)
	rest, ok := strings.CutPrefix(s, SchemeLine)
	if !ok {
		return Line{}, errors.New("not an hstun:// line")
	}
	body, frag, _ := strings.Cut(rest, "#")
	if err := checkBody(body); err != nil {
		return Line{}, err
	}
	name, err := url.PathUnescape(frag)
	if err != nil {
		name = frag
	}
	return Line{Body: body, Name: name}, nil
}

// FromPair turns "hstun-pair:body" and a display name into a share line.
func FromPair(code, name string) (string, error) {
	code = strings.Join(strings.Fields(code), "")
	body, ok := strings.CutPrefix(code, PrefixPair)
	if !ok {
		return "", errors.New("not an hstun-pair: code")
	}
	if err := checkBody(body); err != nil {
		return "", err
	}
	return Format(body, name), nil
}

// Format builds the share line.
func Format(body, name string) string {
	l := SchemeLine + body
	if name != "" {
		l += "#" + url.PathEscape(name)
	}
	return l
}

// Normalize accepts either form of a line and returns the canonical share line;
// name overrides the fragment when not empty.
func Normalize(line, name string) (string, error) {
	l, err := Parse(line)
	if err != nil {
		return "", err
	}
	if name == "" {
		name = l.Name
	}
	return Format(l.Body, name), nil
}

// KeyID is a short, non-secret label for a code: the first 8 hex characters of the user token when the
// code has one, else of the SHA-256 of the body. Safe to print.
func KeyID(body string) string {
	if b, err := base64.StdEncoding.DecodeString(body); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(strings.TrimRight(l, "\r"), "user="); ok && len(v) >= 8 {
				return "u:" + v[:8]
			}
		}
	}
	h := sha256.Sum256([]byte(body))
	return "h:" + hex.EncodeToString(h[:4])
}

// Named is a share line with its display name.
type Named struct{ Name, Line string }

const (
	maxImportBytes = 1 << 20
	maxImportLines = 64
)

// ParseImport reads the output of `hstun-ctl user lines`: either one share line per line (blank lines and
// lines starting with # are skipped) or its --json form {"lines":[{"name":"...","line":"hstun://..."}]}.
// Each line is checked and put in canonical form; a JSON name wins over the one in the fragment, and
// defName names a line that has none. A line whose code was already seen is dropped (the same path under another name).
func ParseImport(data []byte, defName string) ([]Named, error) {
	if len(data) > maxImportBytes {
		return nil, errors.New("import: input is larger than 1 MiB")
	}
	var raw []Named
	trim := strings.TrimSpace(string(data))
	if strings.HasPrefix(trim, "{") || strings.HasPrefix(trim, "[") {
		var doc struct {
			Lines []struct {
				Name string `json:"name"`
				Line string `json:"line"`
			} `json:"lines"`
		}
		dec := json.NewDecoder(strings.NewReader(trim))
		if strings.HasPrefix(trim, "[") {
			if err := dec.Decode(&doc.Lines); err != nil {
				return nil, fmt.Errorf("import: bad JSON: %w", err)
			}
		} else if err := dec.Decode(&doc); err != nil {
			return nil, fmt.Errorf("import: bad JSON: %w", err)
		}
		for _, l := range doc.Lines {
			raw = append(raw, Named{Name: l.Name, Line: l.Line})
		}
	} else {
		for _, l := range strings.Split(trim, "\n") {
			if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
				raw = append(raw, Named{Line: l})
			}
		}
	}
	if len(raw) == 0 {
		return nil, errors.New("import: no hstun:// lines found")
	}
	if len(raw) > maxImportLines {
		return nil, fmt.Errorf("import: more than %d lines", maxImportLines)
	}
	var out []Named
	seen := map[string]bool{}
	for i, r := range raw {
		norm, err := Normalize(r.Line, r.Name)
		if err != nil {
			return nil, fmt.Errorf("import: line %d: %w", i+1, err)
		}
		p, _ := Parse(norm)
		if p.Name == "" {
			p.Name = defName
			norm = Format(p.Body, p.Name)
		}
		if seen[p.Body] { // the same code under another name is the same path
			continue
		}
		seen[p.Body] = true
		out = append(out, Named{Name: p.Name, Line: norm})
	}
	return out, nil
}
