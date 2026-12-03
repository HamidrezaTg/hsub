package server

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"hsub/internal/config"
	"hsub/internal/users"
)

const asnTable = "127.0.0.0\t127.255.255.255\t58224\tIR\tTCI\n2001:db8::\t2001:db8::ffff\t64500\tZZ\tExample\n"

func asnEnv(t *testing.T, table string, mut func(*config.Config)) *env {
	return newEnv(t, func(c *config.Config, u *users.User) {
		p := t.TempDir() + "/ip2asn.tsv"
		if table != "" {
			_ = os.WriteFile(p, []byte(table), 0o600)
		}
		c.ASNDB = p
		if mut != nil {
			mut(c)
		}
	})
}

func asnGet(t *testing.T, e *env, h map[string]string) (*http.Response, string) {
	req, _ := http.NewRequest(http.MethodGet, e.url("/asn"), nil)
	for k, v := range h {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var sb strings.Builder
	buf := make([]byte, 512)
	for {
		n, err := resp.Body.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return resp, sb.String()
}

func TestASNLookup(t *testing.T) {
	e := asnEnv(t, asnTable, nil)
	resp, body := asnGet(t, e, nil) // the test client connects from 127.0.0.1
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/json" {
		t.Fatal(resp.Status)
	}
	var got map[string]any
	_ = json.Unmarshal([]byte(body), &got)
	if got["asn"] != float64(58224) || got["org"] != "TCI" || got["cc"] != "IR" {
		t.Fatal(body)
	}
}

func TestASNUsesTrustedForwardedAddress(t *testing.T) {
	// 2001:db8::5 is in the table, the loopback peer is too: only the header can say which one was used
	e := asnEnv(t, "2001:db8::\t2001:db8::ffff\t64500\tZZ\tExample\n", func(c *config.Config) { c.TrustProxy = "cloudflared" })
	_, body := asnGet(t, e, nil)
	if body != `{"asn":0}` {
		t.Fatal("peer address answered:", body)
	}
	_, body = asnGet(t, e, map[string]string{"CF-Connecting-IP": "2001:db8::5"})
	if !strings.Contains(body, "64500") {
		t.Fatal(body)
	}
	e = asnEnv(t, "2001:db8::\t2001:db8::ffff\t64500\tZZ\tExample\n", nil) // proxy not trusted: header ignored
	if _, body = asnGet(t, e, map[string]string{"CF-Connecting-IP": "2001:db8::5", "X-Forwarded-For": "2001:db8::5"}); body != `{"asn":0}` {
		t.Fatal("untrusted header used:", body)
	}
}

func TestASNUnknownAndMissingTable(t *testing.T) {
	for _, table := range []string{"10.0.0.0\t10.255.255.255\t1\tZZ\tX\n", ""} {
		e := asnEnv(t, table, nil)
		resp, body := asnGet(t, e, nil)
		if resp.StatusCode != 200 || body != `{"asn":0}` {
			t.Fatalf("%q: %s %s", table, resp.Status, body)
		}
	}
	// a corrupt table also answers asn 0
	e := asnEnv(t, "garbage\n", nil)
	if _, body := asnGet(t, e, nil); body != `{"asn":0}` {
		t.Fatal(body)
	}
}

func TestASNTableReloadsWhenFileChanges(t *testing.T) {
	e := asnEnv(t, "", nil)
	if _, body := asnGet(t, e, nil); body != `{"asn":0}` {
		t.Fatal(body)
	}
	_ = os.WriteFile(e.cfg.ASNDB, []byte(asnTable), 0o600)
	if _, body := asnGet(t, e, nil); body != `{"asn":0}` {
		t.Fatal("rechecked within a minute:", body)
	}
	e.skew.Add(int64(2 * time.Minute))
	if _, body := asnGet(t, e, nil); !strings.Contains(body, "58224") {
		t.Fatal(body)
	}
}

func TestASNDailyLimitAndDecoys(t *testing.T) {
	e := asnEnv(t, asnTable, nil)
	for i := 1; i <= asnPerDay+3; i++ {
		resp, body := asnGet(t, e, nil)
		if i <= asnPerDay && resp.StatusCode != 200 || i > asnPerDay && (resp.StatusCode != 204 || body != "") {
			t.Fatalf("request %d: %s %q", i, resp.Status, body)
		}
	}
	e.skew.Add(int64(25 * time.Hour))
	if resp, _ := asnGet(t, e, nil); resp.StatusCode != 200 {
		t.Fatal("limit did not reset the next day", resp.Status)
	}
	for _, u := range []string{
		e.ts.URL + "/" + base + "/" + strings.Repeat("A", 22) + "/asn",
		e.ts.URL + "/" + base + "/" + e.user.Token + "/asn/",
	} {
		if resp, _ := get(t, u); resp.StatusCode != 404 {
			t.Errorf("%s: %s", u, resp.Status)
		}
	}
	if resp, _ := post(t, e.url("/asn"), "application/json", "", []byte("{}")); resp.StatusCode != 404 {
		t.Error("POST /asn", resp.Status)
	}
	d := asnEnv(t, asnTable, func(c *config.Config) {})
	f, _ := users.Read(d.cfg.UsersFile)
	f.Users[0].Enabled = false
	_ = users.Write(d.cfg.UsersFile, f)
	_ = d.s.Reload()
	if resp, _ := asnGet(t, d, nil); resp.StatusCode != 404 {
		t.Error("disabled user", resp.Status)
	}
}
