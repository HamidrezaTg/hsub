package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, s string) string {
	p := filepath.Join(t.TempDir(), "hsub.toml")
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadDefaults(t *testing.T) {
	c, err := Load(write(t, `base_path = "abcdef123"`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != "127.0.0.1:18480" || c.Cache.TTL.D() != 5*time.Minute || c.Cache.StaleMax.D() != 24*time.Hour || c.DefaultPeriod != 12 {
		t.Fatalf("%+v", c)
	}
}

func TestLoadRejects(t *testing.T) {
	for _, s := range []string{
		`base_path = "x"`,
		`base_path = "abcdef123"
bogus = 1`,
		`base_path = "abcdef123"
[cache]
ttl = "soon"`,
		`base_path = "abcdef123"
[xui]
enabled = true`,
		`base_path = "abc/def123"`,
	} {
		if _, err := Load(write(t, s)); err == nil {
			t.Errorf("accepted: %s", s)
		}
	}
}

func TestReportKeys(t *testing.T) {
	c, err := Load(write(t, `base_path = "abcdef123"`))
	if err != nil || !c.Reports || c.ReportDays != 30 || c.ReportMaxMB != 200 || c.DataDir != "/var/lib/hsub" {
		t.Fatalf("defaults: %v %+v", err, c)
	}
	c, err = Load(write(t, "base_path = \"abcdef123\"\ndata_dir = \"/srv/h\"\nreports = false\nreport_days = 7\nreport_max_mb = 5"))
	if err != nil || c.Reports || c.ReportDays != 7 || c.ReportMaxMB != 5 || c.DataDir != "/srv/h" {
		t.Fatalf("set: %v %+v", err, c)
	}
	for _, s := range []string{"report_days = 0", "report_days = 4000", "report_max_mb = 0", `data_dir = "rel/dir"`} {
		if _, err := Load(write(t, "base_path = \"abcdef123\"\n"+s)); err == nil {
			t.Errorf("accepted: %s", s)
		}
	}
	// a relative data_dir does not matter while reports are off
	if _, err := Load(write(t, "base_path = \"abcdef123\"\nreports = false\ndata_dir = \"rel\"")); err != nil {
		t.Error(err)
	}
}

func TestTrustProxyForms(t *testing.T) {
	for in, want := range map[string]Trust{"true": "true", "false": "", `"cloudflared"`: "cloudflared", `"true"`: "true", `""`: ""} {
		c, err := Load(write(t, "base_path = \"abcdef123\"\ntrust_proxy = "+in))
		if err != nil || c.TrustProxy != want {
			t.Errorf("%s: %v %q", in, err, c.TrustProxy)
		}
	}
	for _, in := range []string{`"nginx"`, "3"} {
		if _, err := Load(write(t, "base_path = \"abcdef123\"\ntrust_proxy = "+in)); err == nil {
			t.Errorf("accepted %s", in)
		}
	}
	c, _ := Load(write(t, "base_path = \"abcdef123\"\ndata_dir = \"/x\""))
	if c.ASNPath() != "/x/ip2asn-combined.tsv.gz" {
		t.Error(c.ASNPath())
	}
}

func TestExampleConfigLoads(t *testing.T) {
	c, err := Load("../../deploy/hsub.example.toml")
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != "127.0.0.1:18480" || c.Cache.MaxBody != 1048576 {
		t.Fatalf("%+v", c)
	}
}

func TestMirrors(t *testing.T) {
	c, err := Load(write(t, "base_path = \"abcdef123\"\nmirrors = [\"https://a.example.org\", \"https://b.example.org:8443/x\"]"))
	if err != nil || len(c.Mirrors) != 2 {
		t.Fatalf("%v %+v", err, c.Mirrors)
	}
	for _, s := range []string{`["http://a.example.org"]`, `["a.example.org"]`, `["https://"]`, `["https://u:p@a.example.org"]`,
		`["https://a.example.org?x=1"]`, `["https://a.example.org/#f"]`, `["https://a.example.org, https://b.example.org"]`,
		`["https://1.example.org","https://2.example.org","https://3.example.org","https://4.example.org","https://5.example.org","https://6.example.org"]`} {
		if _, err := Load(write(t, "base_path = \"abcdef123\"\nmirrors = "+s)); err == nil {
			t.Errorf("accepted: %s", s)
		}
	}
}

func TestAnnounceLangValidation(t *testing.T) {
	c := Defaults()
	c.BasePath = "abcdef123456"
	c.Announce = "x"
	c.AnnounceLang = map[string]string{"fa": "y", "zh-cn": "z"}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mut := range map[string]func(*Config){
		"upper-case tag": func(c *Config) { c.AnnounceLang = map[string]string{"FA": "y"} },
		"not a tag":      func(c *Config) { c.AnnounceLang = map[string]string{"persian": "y"} },
		"no main text":   func(c *Config) { c.Announce = "" },
		"empty text":     func(c *Config) { c.AnnounceLang = map[string]string{"fa": ""} },
		"two lines":      func(c *Config) { c.AnnounceLang = map[string]string{"fa": "a\nb"} },
		"too long":       func(c *Config) { c.AnnounceLang = map[string]string{"fa": strings.Repeat("x", 281)} },
	} {
		d := c
		d.AnnounceLang = map[string]string{"fa": "y"}
		mut(&d)
		if err := d.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestAnnounceValidation(t *testing.T) {
	c := Defaults()
	c.BasePath = "abcdef123456"
	c.Announce, c.AnnounceURL = "hello", "https://example.org/x"
	if err := c.Validate(); err != nil {
		t.Fatalf("good: %v", err)
	}
	for name, mod := range map[string]func(*Config){
		"url without text": func(c *Config) { c.Announce = "" },
		"http url":         func(c *Config) { c.AnnounceURL = "http://example.org/x" },
		"credentials":      func(c *Config) { c.AnnounceURL = "https://u:p@example.org/x" },
		"two lines":        func(c *Config) { c.Announce = "a\nb" },
		"too long":         func(c *Config) { c.Announce = strings.Repeat("x", 281) },
	} {
		d := Defaults()
		d.BasePath = "abcdef123456"
		d.Announce, d.AnnounceURL = "hello", "https://example.org/x"
		mod(&d)
		if d.Validate() == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
