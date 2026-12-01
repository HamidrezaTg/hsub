package config

import (
	"os"
	"path/filepath"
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

func TestExampleConfigLoads(t *testing.T) {
	c, err := Load("../../deploy/hsub.example.toml")
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != "127.0.0.1:18480" || c.Cache.MaxBody != 1048576 {
		t.Fatalf("%+v", c)
	}
}
