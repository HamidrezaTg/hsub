// Package reports validates, stores and summarises the diagnostics reports PTunnel sends (schema v1, see docs/reports.md).
package reports

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// Limits of one report (the HTTP layer also caps the body).
const (
	MaxPaths    = 64
	MaxCrashes  = 20
	MaxLogs     = 200
	MaxStack    = 8 << 10
	MaxNetworks = 32
	MaxEdges    = 32
	maxStr      = 512
)

// Edge is a Cloudflare (or other CDN) edge address a path used, and how it was verified.
type Edge struct {
	IP       string `json:"ip"`
	Verified string `json:"verified"` // traffic|speed|scan|none
	At       int64  `json:"at"`
}

// Path is the statistics of one tunnel path in the reported window.
type Path struct {
	Key        string         `json:"key"`
	Name       string         `json:"name"`
	Carrier    string         `json:"carrier"`
	Connects   int64          `json:"connects"`
	Fails      int64          `json:"fails"`
	Errors     map[string]int `json:"errors"`
	PingMS     float64        `json:"ping_ms"`
	DownMbit   float64        `json:"down_mbit"`
	UpMbit     float64        `json:"up_mbit"`
	BytesDown  int64          `json:"bytes_down"`
	BytesUp    int64          `json:"bytes_up"`
	Edge       string         `json:"edge"`
	Edges      []Edge         `json:"edges"`
	Drops      int64          `json:"drops"`
	ConnectedS int64          `json:"connected_s"`
}

// Crash is one app crash.
type Crash struct {
	At    int64  `json:"at"`
	Type  string `json:"type"`
	Stack string `json:"stack"`
}

// Network describes one network the app was on (never an IP address).
type Network struct {
	Net        string   `json:"net"` // wifi|cell|other
	ASN        int64    `json:"asn"`
	Org        string   `json:"org"`
	CC         string   `json:"cc"`
	MCCMNC     string   `json:"mcc_mnc"`
	Operator   string   `json:"operator"`
	IPv6       bool     `json:"ipv6"`
	PrivateDNS bool     `json:"private_dns"`
	Paths      []string `json:"paths"` // keys of the paths used on it
}

// Report is the typed view of a stored report. Unknown fields are kept only in Raw.
type Report struct {
	V                 int       `json:"v"`
	App               string    `json:"app"`
	OS                string    `json:"os"`
	Net               string    `json:"net"`
	Since             int64     `json:"since"`
	Until             int64     `json:"until"`
	Paths             []Path    `json:"paths"`
	Crashes           []Crash   `json:"crashes"`
	Logs              []string  `json:"logs"`
	Networks          []Network `json:"networks"`
	BatteryRestricted bool      `json:"battery_restricted"`
	AndroidSDK        int       `json:"android_sdk"`

	// added by the server
	Received int64  `json:"received"`
	User     string `json:"user"`
	IPHash   string `json:"ip_hash"`

	Raw json.RawMessage `json:"-"`
}

// Validate checks a report body: a JSON object with "v": 1 whose known fields have the right types and sizes.
// Unknown fields pass.
func Validate(body []byte) error {
	body = bytes.TrimSpace(body)
	if len(body) == 0 || body[0] != '{' {
		return errors.New("not a JSON object")
	}
	var probe struct {
		V json.RawMessage `json:"v"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		return fmt.Errorf("bad json: %w", err)
	}
	if string(bytes.TrimSpace(probe.V)) != "1" {
		return errors.New("unsupported schema version")
	}
	var r Report
	if err := json.Unmarshal(body, &r); err != nil {
		return fmt.Errorf("bad field type: %w", err)
	}
	return r.check()
}

func tooLong(ss ...string) bool {
	for _, s := range ss {
		if len(s) > maxStr {
			return true
		}
	}
	return false
}

func (r *Report) check() error {
	if tooLong(r.App, r.OS) {
		return errors.New("string too long")
	}
	switch r.Net {
	case "", "wifi", "cell", "other":
	default:
		return errors.New("bad net")
	}
	if len(r.Paths) > MaxPaths || len(r.Crashes) > MaxCrashes || len(r.Logs) > MaxLogs || len(r.Networks) > MaxNetworks {
		return errors.New("too many entries")
	}
	if r.Since < 0 || r.Until < 0 {
		return errors.New("negative time")
	}
	for _, p := range r.Paths {
		if tooLong(p.Key, p.Name, p.Carrier, p.Edge) || len(p.Errors) > 64 || len(p.Edges) > MaxEdges {
			return errors.New("path too large")
		}
		if p.Connects < 0 || p.Fails < 0 || p.Drops < 0 || p.ConnectedS < 0 || p.BytesDown < 0 || p.BytesUp < 0 ||
			p.PingMS < 0 || p.DownMbit < 0 || p.UpMbit < 0 {
			return errors.New("negative number")
		}
		for k, v := range p.Errors {
			if v < 0 || len(k) > 64 {
				return errors.New("bad errors map")
			}
		}
		for _, e := range p.Edges {
			if tooLong(e.IP, e.Verified) {
				return errors.New("edge too large")
			}
		}
	}
	for _, c := range r.Crashes {
		if len(c.Stack) > MaxStack || tooLong(c.Type) {
			return errors.New("crash too large")
		}
	}
	for _, n := range r.Networks {
		if tooLong(n.Net, n.Org, n.CC, n.MCCMNC, n.Operator) || len(n.Paths) > MaxPaths || n.ASN < 0 {
			return errors.New("network too large")
		}
	}
	return nil
}

// Annotate returns the report as one compact JSON line with the server fields added (client values for
// those names are overwritten). Unknown fields are kept as they are.
func Annotate(body []byte, received int64, user, ipHash string) ([]byte, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, err
	}
	set := func(k string, v any) {
		b, _ := json.Marshal(v)
		m[k] = b
	}
	set("received", received)
	set("user", user)
	set("ip_hash", ipHash)
	return json.Marshal(m)
}
