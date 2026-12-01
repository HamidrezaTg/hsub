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
	"errors"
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
