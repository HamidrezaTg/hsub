// Package config reads hsub.toml.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Duration is a TOML string such as "5m".
type Duration time.Duration

func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(strings.TrimSpace(string(b)))
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

func (d Duration) D() time.Duration { return time.Duration(d) }

// Trust is trust_proxy: false, true (last X-Forwarded-For entry from a loopback peer) or "cloudflared"
// (CF-Connecting-IP from a loopback peer, falling back to X-Forwarded-For).
type Trust string

// UnmarshalTOML accepts a bool or a string.
func (t *Trust) UnmarshalTOML(v any) error {
	switch x := v.(type) {
	case bool:
		if x {
			*t = "true"
		} else {
			*t = ""
		}
	case string:
		switch x {
		case "cloudflared", "true":
			*t = Trust(x)
		case "false", "":
			*t = ""
		default:
			return fmt.Errorf("trust_proxy: %q is not true, false or \"cloudflared\"", x)
		}
	default:
		return fmt.Errorf("trust_proxy must be true, false or \"cloudflared\"")
	}
	return nil
}

// On reports whether a loopback proxy is trusted at all.
func (t Trust) On() bool { return t != "" }

// Cloudflare reports whether CF-Connecting-IP is read.
func (t Trust) Cloudflare() bool { return t == "cloudflared" }

type Decoy struct {
	HTMLFile   string `toml:"html_file"`
	MinDelayMS int    `toml:"min_delay_ms"`
	MaxDelayMS int    `toml:"max_delay_ms"`
}

type Cache struct {
	TTL      Duration `toml:"ttl"`
	StaleMax Duration `toml:"stale_max"`
	Timeout  Duration `toml:"timeout"`
	MaxBody  int64    `toml:"max_body"`
}

type Rate struct {
	PerMinute int `toml:"per_minute"`
	Burst     int `toml:"burst"`
}

type Static struct {
	Prepend []string `toml:"prepend"`
	Append  []string `toml:"append"`
}

// XUI is the optional sync from a 3x-ui panel (hsub sync).
type XUI struct {
	Enabled         bool   `toml:"enabled"`
	PanelURL        string `toml:"panel_url"`        // including the panel's web base path
	CredentialsFile string `toml:"credentials_file"` // 0600; line 1 user name, line 2 password
	SubBase         string `toml:"sub_base"`         // e.g. https://panel.example.com:2096/sub
	SubJSONBase     string `toml:"sub_json_base"`    // optional, e.g. https://panel.example.com:2096/json
	DisableMissing  bool   `toml:"disable_missing"`  // disable users whose subId vanished from the panel
}

type Config struct {
	Listen      string `toml:"listen"`
	BasePath    string `toml:"base_path"`
	PublicBase  string `toml:"public_base"`
	Announce    string `toml:"announce"`     // a short message every client shows with the subscription (header "Announce"), max 280 characters
	AnnounceURL string `toml:"announce_url"` // the page it points to (header "Announce-Url"), https only
	// AnnounceLang holds the same message in other languages, by language tag ("fa", "ar", "zh-cn"): a client whose Accept-Language
	// names one of them (PTunnel sends its app language) gets that text; any other client gets Announce.
	AnnounceLang  map[string]string `toml:"announce_lang"`
	Mirrors       []string          `toml:"mirrors"` // public bases of other hostnames that reach this hsub (PTunnel-Mirrors header), max 5
	UsersFile     string            `toml:"users_file"`
	TrustProxy    Trust             `toml:"trust_proxy"`
	DataDir       string            `toml:"data_dir"`      // state: diagnostics reports and the salt for their address hashes
	Reports       bool              `toml:"reports"`       // accept diagnostics reports from PTunnel
	ReportDays    int               `toml:"report_days"`   // keep report files this many days
	ReportMaxMB   int               `toml:"report_max_mb"` // total size cap of the report files; the oldest days go first
	ASNDB         string            `toml:"asn_db"`        // iptoasn.com ip2asn-combined.tsv(.gz); default <data_dir>/ip2asn-combined.tsv.gz
	NotifyFile    string            `toml:"notify_file"`   // Telegram bot token and chat id (hsub notify set); missing = no notifications
	UserAgent     string            `toml:"user_agent"`
	ReloadPoll    Duration          `toml:"reload_poll"`
	DefaultTitle  string            `toml:"default_title"`
	DefaultPeriod int               `toml:"default_interval"`
	// UsageMaxAge: stored usage (hsub user set-usage) older than this is ignored and the upstream header is used.
	UsageMaxAge Duration `toml:"usage_max_age"`
	Decoy       Decoy    `toml:"decoy"`
	Cache       Cache    `toml:"cache"`
	Rate        Rate     `toml:"rate"`
	Static      Static   `toml:"static"`
	XUI         XUI      `toml:"xui"`
}

var basePathRe = regexp.MustCompile(`^[A-Za-z0-9_-]{6,64}$`)

// langTagRe is a lowercase language tag: "fa", "zh", "zh-cn".
var langTagRe = regexp.MustCompile(`^[a-z]{2,3}(-[a-z0-9]{2,8})?$`)

// ASNPath is the IP-to-ASN table file.
func (c *Config) ASNPath() string {
	if c.ASNDB != "" {
		return c.ASNDB
	}
	return filepath.Join(c.DataDir, "ip2asn-combined.tsv.gz")
}

// Defaults returns the configuration with every default filled in.
func Defaults() Config {
	return Config{
		Listen:        "127.0.0.1:18480",
		UsersFile:     "/etc/hsub/users.json",
		DataDir:       "/var/lib/hsub",
		Reports:       true,
		ReportDays:    30,
		ReportMaxMB:   200,
		NotifyFile:    "/etc/hsub/notify.conf",
		UserAgent:     "v2rayNG/1.9.39",
		ReloadPoll:    Duration(5 * time.Second),
		DefaultTitle:  "hsub",
		DefaultPeriod: 12,
		UsageMaxAge:   Duration(72 * time.Hour),
		Decoy:         Decoy{MinDelayMS: 20, MaxDelayMS: 200},
		Cache: Cache{TTL: Duration(5 * time.Minute), StaleMax: Duration(24 * time.Hour),
			Timeout: Duration(10 * time.Second), MaxBody: 1 << 20},
		Rate: Rate{PerMinute: 60, Burst: 20},
	}
}

// Load reads and validates a config file. Unknown keys are an error.
func Load(path string) (*Config, error) {
	c := Defaults()
	md, err := toml.DecodeFile(path, &c)
	if err != nil {
		return nil, err
	}
	if u := md.Undecoded(); len(u) > 0 {
		return nil, fmt.Errorf("%s: unknown key %s", path, u[0])
	}
	return &c, c.Validate()
}

func (c *Config) Validate() error {
	if _, _, err := net.SplitHostPort(c.Listen); err != nil {
		return fmt.Errorf("listen %q: %w", c.Listen, err)
	}
	if !basePathRe.MatchString(c.BasePath) {
		return errors.New("base_path must be 6-64 characters of A-Z a-z 0-9 _ - (the installer sets a random one)")
	}
	if c.UsersFile == "" {
		return errors.New("users_file is required")
	}
	if c.Cache.MaxBody < 1024 || c.Cache.MaxBody > 64<<20 {
		return errors.New("cache.max_body must be between 1 KiB and 64 MiB")
	}
	if c.Cache.TTL.D() < 0 || c.Cache.StaleMax.D() < 0 || c.Cache.Timeout.D() <= 0 {
		return errors.New("cache durations: ttl and stale_max must not be negative, timeout must be positive")
	}
	if c.Rate.PerMinute < 0 || c.Rate.Burst < 0 {
		return errors.New("rate values must not be negative")
	}
	if c.Decoy.MinDelayMS < 0 || c.Decoy.MaxDelayMS < c.Decoy.MinDelayMS {
		return errors.New("decoy delay: 0 <= min_delay_ms <= max_delay_ms")
	}
	if c.DefaultPeriod < 1 {
		return errors.New("default_interval must be at least 1 (hours)")
	}
	if c.UsageMaxAge.D() < 0 {
		return errors.New("usage_max_age must not be negative (0 = never ignore stored usage)")
	}
	if c.ReloadPoll.D() < time.Second {
		return errors.New("reload_poll must be at least 1s")
	}
	if c.PublicBase != "" && !strings.HasPrefix(c.PublicBase, "https://") && !strings.HasPrefix(c.PublicBase, "http://") {
		return errors.New("public_base must start with https:// (or http://)")
	}
	if n := len([]rune(c.Announce)); n > 280 || strings.ContainsAny(c.Announce, "\r\n\x00") {
		return errors.New("announce: at most 280 characters, on one line")
	}
	for tag, text := range c.AnnounceLang {
		if !langTagRe.MatchString(tag) {
			return fmt.Errorf("announce_lang: %q is not a lowercase language tag like fa or zh-cn", tag)
		}
		if c.Announce == "" || text == "" || len([]rune(text)) > 280 || strings.ContainsAny(text, "\r\n\x00") {
			return fmt.Errorf("announce_lang.%s: needs announce, and at most 280 characters on one line", tag)
		}
	}
	if c.AnnounceURL != "" {
		u, err := url.Parse(c.AnnounceURL)
		if c.Announce == "" || err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || len(c.AnnounceURL) > 2048 || strings.ContainsAny(c.AnnounceURL, " ,\r\n") {
			return errors.New("announce_url: needs announce, and must be an https:// URL without credentials")
		}
	}
	if len(c.Mirrors) > 5 {
		return errors.New("mirrors: at most 5")
	}
	for _, m := range c.Mirrors {
		u, err := url.Parse(m)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(m, " ,\r\n") {
			return fmt.Errorf("mirrors: %q must be an https:// base URL (no credentials, query or fragment)", m)
		}
	}
	if c.ReportDays < 1 || c.ReportDays > 3650 {
		return errors.New("report_days must be between 1 and 3650")
	}
	if c.ReportMaxMB < 1 || c.ReportMaxMB > 100000 {
		return errors.New("report_max_mb must be between 1 and 100000")
	}
	if c.Reports && !filepath.IsAbs(c.DataDir) {
		return errors.New("data_dir must be an absolute path when reports are enabled")
	}
	if c.XUI.Enabled {
		if c.XUI.PanelURL == "" || c.XUI.CredentialsFile == "" || c.XUI.SubBase == "" {
			return errors.New("[xui] needs panel_url, credentials_file and sub_base")
		}
	}
	return nil
}
