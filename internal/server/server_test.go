package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hsub/internal/config"
	"hsub/internal/hline"
	"hsub/internal/subs"
	"hsub/internal/users"
)

const base = "pathabc123"

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func pairLine(t *testing.T, name string) string {
	t.Helper()
	body := base64.StdEncoding.EncodeToString([]byte("server=h.example.org:443\ncarrier=ws\nsecret=00ff00ff\nuser=0123456789abcdef\n"))
	l, err := hline.FromPair("hstun-pair:"+body, name)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// panel is a fake 3x-ui subscription server.
type panel struct {
	srv  *httptest.Server
	down atomic.Bool
	hits atomic.Int32
}

func newPanel(t *testing.T) *panel {
	p := &panel{}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.hits.Add(1)
		if p.down.Load() {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		switch r.URL.Path {
		case "/sub/abc":
			w.Header().Set("Subscription-Userinfo", "upload=10; download=20; total=1000; expire=1893456000")
			w.Header().Set("Profile-Update-Interval", "6")
			w.Header().Set("Profile-Title", "base64:"+base64.StdEncoding.EncodeToString([]byte("Panel Title")))
			w.Header().Set("Support-Url", "https://support.example.org")
			w.Header().Set("Profile-Web-Page-Url", "https://web.example.org")
			_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString([]byte("vless://u@a.example.org:443?type=ws#one\nvmess://eyJ2IjoyfQ==\ntrojan://p@b.example.org:443#t\nss://YWVzOnB3@c.example.org:8388#s\n"))))
		case "/sub/bare":
			_, _ = w.Write([]byte("vless://bare@d.example.org:443#bare\n"))
		case "/json/abc":
			_, _ = w.Write([]byte(`[{"remarks":"j1","outbounds":[{"protocol":"vless"}]}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(p.srv.Close)
	return p
}

type env struct {
	s     *Server
	ts    *httptest.Server
	cfg   *config.Config
	path  string
	panel *panel
	user  users.User
	slept []time.Duration
	skew  atomic.Int64 // added to the server clock (nanoseconds)
}

func newEnv(t *testing.T, mut func(*config.Config, *users.User)) *env {
	t.Helper()
	e := &env{panel: newPanel(t)}
	cfg := config.Defaults()
	cfg.BasePath = base
	cfg.DataDir = filepath.Join(t.TempDir(), "data")
	cfg.UsersFile = filepath.Join(t.TempDir(), "users.json")
	cfg.Rate = config.Rate{}
	cfg.ReloadPoll = config.Duration(20 * time.Millisecond)
	tok, _ := users.NewToken()
	e.user = users.User{Name: "alice", Token: tok, Enabled: true, Created: time.Now().UTC(),
		Upstreams:     []string{e.panel.srv.URL + "/sub/abc"},
		JSONUpstreams: []string{e.panel.srv.URL + "/json/abc"},
		HStun:         []users.HLine{{Name: "Phone", Line: pairLine(t, "Phone")}}}
	if mut != nil {
		mut(&cfg, &e.user)
	}
	e.cfg = &cfg
	if err := users.Write(cfg.UsersFile, &users.File{Users: []users.User{e.user}}); err != nil {
		t.Fatal(err)
	}
	s, err := New(&cfg, quiet(), Options{Now: func() time.Time { return time.Now().Add(time.Duration(e.skew.Load())) }, Sleep: func(d time.Duration) { e.slept = append(e.slept, d) }})
	if err != nil {
		t.Fatal(err)
	}
	e.s = s
	e.ts = httptest.NewServer(s.Handler())
	t.Cleanup(e.ts.Close)
	return e
}

func (e *env) url(q string) string { return e.ts.URL + "/" + base + "/" + e.user.Token + q }

func get(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestE2EMergedBase64AndHeaders(t *testing.T) {
	e := newEnv(t, nil)
	resp, body := get(t, e.url(""))
	if resp.StatusCode != 200 {
		t.Fatal(resp.Status, body)
	}
	lines := subs.Decode([]byte(body))
	if len(lines) != 5 || !strings.HasPrefix(lines[0], "vless://u@a.example.org") || !strings.HasPrefix(lines[4], "hstun://") || !strings.HasSuffix(lines[4], "#Phone") {
		t.Fatalf("lines: %q", lines)
	}
	h := resp.Header
	if h.Get("Subscription-Userinfo") != "upload=10; download=20; total=1000; expire=1893456000" ||
		h.Get("Profile-Update-Interval") != "6" || h.Get("Support-Url") != "https://support.example.org" ||
		h.Get("Profile-Web-Page-Url") != "https://web.example.org" ||
		subs.TitleText(h.Get("Profile-Title")) != "Panel Title" {
		t.Fatalf("headers: %v", h)
	}
	if cd := h.Get("Content-Disposition"); cd != `attachment; filename="Panel_Title"; filename*=UTF-8''Panel%20Title` {
		t.Fatal(cd)
	}
	if h.Get("Server") != "" || h.Get("Cache-Control") != "no-store" {
		t.Fatalf("headers: %v", h)
	}
}

func TestPlainFormat(t *testing.T) {
	e := newEnv(t, nil)
	resp, body := get(t, e.url("?format=plain"))
	if resp.StatusCode != 200 || !strings.Contains(body, "trojan://p@b.example.org") || !strings.HasSuffix(body, "\n") || strings.Contains(body, "base64") {
		t.Fatalf("%d %q", resp.StatusCode, body)
	}
	if resp, _ := get(t, e.url("?format=bogus")); resp.StatusCode != 400 {
		t.Fatal("bogus format", resp.Status)
	}
}

func TestJSONFormat(t *testing.T) {
	e := newEnv(t, nil)
	resp, body := get(t, e.url("?format=json"))
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		t.Fatal(resp.Status, resp.Header)
	}
	var arr []map[string]any
	if err := json.Unmarshal([]byte(body), &arr); err != nil || len(arr) != 2 {
		t.Fatalf("%v %s", err, body)
	}
	if arr[0]["remarks"] != "j1" || arr[1]["remarks"] != "Phone" || !strings.HasPrefix(arr[1]["hstun"].(string), "hstun://") {
		t.Fatalf("%s", body)
	}
}

func TestHeaderFallbackToUserConfig(t *testing.T) {
	e := newEnv(t, nil)
	if err := users.Update(e.cfg.UsersFile, func(f *users.File) error {
		u := f.Find("alice")
		u.Upstreams = []string{e.panel.srv.URL + "/sub/bare"}
		u.Title, u.Interval, u.Total, u.Expire = "Ünï Title", 3, 5000, 1900000000
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Reload(); err != nil {
		t.Fatal(err)
	}
	resp, _ := get(t, e.url(""))
	h := resp.Header
	if h.Get("Subscription-Userinfo") != "upload=0; download=0; total=5000; expire=1900000000" ||
		h.Get("Profile-Update-Interval") != "3" || subs.TitleText(h.Get("Profile-Title")) != "Ünï Title" ||
		!strings.HasPrefix(h.Get("Profile-Title"), "base64:") || h.Get("Support-Url") != "" {
		t.Fatalf("%v", h)
	}
	if !strings.Contains(h.Get("Content-Disposition"), "filename*=UTF-8''") {
		t.Fatal(h.Get("Content-Disposition"))
	}
}

func TestStaticLinesAndDefaultInterval(t *testing.T) {
	e := newEnv(t, func(c *config.Config, u *users.User) {
		c.Static = config.Static{Prepend: []string{"vless://first@e.example.org:443#first"}, Append: []string{"ss://last@f.example.org:1#last"}}
		u.Upstreams = nil
	})
	resp, body := get(t, e.url(""))
	lines := subs.Decode([]byte(body))
	if len(lines) != 3 || !strings.HasSuffix(lines[0], "#first") || !strings.HasSuffix(lines[2], "#last") {
		t.Fatalf("%q", lines)
	}
	if resp.Header.Get("Profile-Update-Interval") != "12" || subs.TitleText(resp.Header.Get("Profile-Title")) != "hsub" {
		t.Fatalf("%v", resp.Header)
	}
}

func TestDecoyForEverythingElse(t *testing.T) {
	e := newEnv(t, nil)
	last := "A"
	if strings.HasSuffix(e.user.Token, "A") {
		last = "B" // one character off, never the real token
	}
	cases := []string{
		e.ts.URL + "/",
		e.ts.URL + "/sub/abc",
		e.ts.URL + "/" + base,
		e.ts.URL + "/" + base + "/",
		e.ts.URL + "/" + base + "/short",
		e.ts.URL + "/" + base + "/" + e.user.Token + "x",
		e.ts.URL + "/" + base + "/" + e.user.Token + "/",
		e.ts.URL + "/" + base + "/" + e.user.Token[:len(e.user.Token)-1] + last,
		e.ts.URL + "/other/" + e.user.Token,
		e.ts.URL + "/" + base + "/" + strings.Repeat("A", 22),
		e.ts.URL + "/" + base + "/../" + e.user.Token,
	}
	var first string
	for _, c := range cases {
		resp, body := get(t, c)
		if resp.StatusCode != 404 || resp.Header.Get("Server") != "" || !strings.Contains(body, "Not Found") {
			t.Errorf("%s: %d", c, resp.StatusCode)
		}
		if first == "" {
			first = body
		} else if body != first {
			t.Errorf("%s: decoy body differs", c)
		}
	}
	resp, err := http.Post(e.url(""), "text/plain", strings.NewReader("x"))
	if err != nil || resp.StatusCode != 404 {
		t.Fatal("POST must get the decoy", err)
	}
	resp.Body.Close()
	if len(e.slept) < len(cases) {
		t.Fatalf("no delay on decoys: %d sleeps", len(e.slept))
	}
	for _, d := range e.slept {
		if d < 20*time.Millisecond || d > 200*time.Millisecond {
			t.Fatalf("delay %v out of range", d)
		}
	}
	if e.panel.hits.Load() != 0 {
		t.Fatal("decoy requests reached the panel")
	}
}

func TestDisabledUserGetsDecoy(t *testing.T) {
	e := newEnv(t, func(_ *config.Config, u *users.User) { u.Enabled = false })
	if resp, _ := get(t, e.url("")); resp.StatusCode != 404 {
		t.Fatal(resp.Status)
	}
}

func TestStaleServedWhenPanelDown(t *testing.T) {
	// a zero TTL makes every request refresh, so the second one has to fall back to the cache
	e2 := newEnv(t, func(c *config.Config, _ *users.User) { c.Cache.TTL = 0; c.Cache.StaleMax = config.Duration(time.Hour) })
	if resp, _ := get(t, e2.url("")); resp.StatusCode != 200 {
		t.Fatal(resp.Status)
	}
	e2.panel.down.Store(true)
	resp, body := get(t, e2.url(""))
	if resp.StatusCode != 200 || len(subs.Decode([]byte(body))) != 5 {
		t.Fatalf("stale not served: %d %q", resp.StatusCode, body)
	}
	if resp.Header.Get("Subscription-Userinfo") == "" {
		t.Fatal("stale response lost the headers")
	}
}

func TestPanelDownNoCache(t *testing.T) {
	e := newEnv(t, func(_ *config.Config, u *users.User) { u.HStun = nil })
	e.panel.down.Store(true)
	if resp, _ := get(t, e.url("")); resp.StatusCode != http.StatusBadGateway {
		t.Fatal(resp.Status)
	}
	// with an hstun line there is still something to serve
	e = newEnv(t, nil)
	e.panel.down.Store(true)
	resp, body := get(t, e.url(""))
	if resp.StatusCode != 200 || len(subs.Decode([]byte(body))) != 1 {
		t.Fatalf("%d %q", resp.StatusCode, body)
	}
}

func TestRateLimitPerIP(t *testing.T) {
	e := newEnv(t, func(c *config.Config, _ *users.User) { c.Rate = config.Rate{PerMinute: 1, Burst: 3} })
	var codes []int
	for i := 0; i < 5; i++ {
		resp, _ := get(t, e.ts.URL+"/nothing")
		codes = append(codes, resp.StatusCode)
	}
	if codes[0] != 404 || codes[2] != 404 || codes[3] != 429 || codes[4] != 429 {
		t.Fatalf("%v", codes)
	}
}

func TestLimiterRefill(t *testing.T) {
	now := time.Unix(0, 0)
	l := newLimiter(60, 2, func() time.Time { return now })
	if !l.allow("a") || !l.allow("a") || l.allow("a") {
		t.Fatal("burst")
	}
	if !l.allow("b") {
		t.Fatal("other key")
	}
	now = now.Add(1500 * time.Millisecond)
	if !l.allow("a") {
		t.Fatal("no refill")
	}
	l.max = 3
	for _, k := range []string{"c", "d", "e", "f", "g"} {
		l.allow(k)
	}
	if len(l.bucket) > 4 {
		t.Fatalf("limiter grew: %d", len(l.bucket))
	}
}

func TestClientIPTrust(t *testing.T) {
	mk := func(remote, xff string) *http.Request {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = remote
		if xff != "" {
			r.Header.Set("X-Forwarded-For", xff)
		}
		return r
	}
	on := &Server{cfg: &config.Config{TrustProxy: "true"}}
	cf := &Server{cfg: &config.Config{TrustProxy: "cloudflared"}}
	off := &Server{cfg: &config.Config{}}
	if got := on.clientIP(mk("127.0.0.1:5", "9.9.9.9, 203.0.113.7")); got != "203.0.113.7" {
		t.Fatal(got)
	}
	if got := on.clientIP(mk("198.51.100.1:5", "203.0.113.7")); got != "198.51.100.1" {
		t.Fatal("trusted XFF from a non-loopback peer:", got)
	}
	if got := off.clientIP(mk("127.0.0.1:5", "203.0.113.7")); got != "127.0.0.1" {
		t.Fatal(got)
	}
	r := mk("127.0.0.1:5", "9.9.9.9, 203.0.113.7")
	r.Header.Set("CF-Connecting-IP", "2001:db8::5")
	if got := cf.clientIP(r); got != "2001:db8::5" {
		t.Fatal(got)
	}
	if got := on.clientIP(r); got != "203.0.113.7" {
		t.Fatal("CF-Connecting-IP read without cloudflared:", got)
	}
	r = mk("198.51.100.1:5", "")
	r.Header.Set("CF-Connecting-IP", "2001:db8::5")
	if got := cf.clientIP(r); got != "198.51.100.1" {
		t.Fatal("CF-Connecting-IP from a non-loopback peer:", got)
	}
	if got := cf.clientIP(mk("127.0.0.1:5", "203.0.113.7")); got != "203.0.113.7" {
		t.Fatal("no CF header, fall back to XFF:", got)
	}
	if got := on.clientIP(mk("[::1]:5", "garbage")); got != "::1" {
		t.Fatal(got)
	}
}

func TestUsersFileReloadAndBadFile(t *testing.T) {
	e := newEnv(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.s.Watch(ctx)
	tok2, _ := users.NewToken()
	if resp, _ := get(t, e.ts.URL+"/"+base+"/"+tok2); resp.StatusCode != 404 {
		t.Fatal("unknown token served")
	}
	time.Sleep(15 * time.Millisecond)
	if err := users.Update(e.cfg.UsersFile, func(f *users.File) error {
		f.Users = append(f.Users, users.User{Name: "bob", Token: tok2, Enabled: true, Created: time.Now().UTC(),
			HStun: []users.HLine{{Name: "B", Line: pairLine(t, "B")}}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { resp, _ := get(t, e.ts.URL+"/"+base+"/"+tok2); return resp.StatusCode == 200 })
	// a broken file keeps the previous users
	time.Sleep(15 * time.Millisecond)
	if err := os.WriteFile(e.cfg.UsersFile, []byte("{ not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if resp, _ := get(t, e.ts.URL+"/"+base+"/"+tok2); resp.StatusCode != 200 {
		t.Fatal("a broken users file dropped the users")
	}
	// removing a user takes effect
	time.Sleep(15 * time.Millisecond)
	if err := users.Write(e.cfg.UsersFile, &users.File{Users: []users.User{e.user}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { resp, _ := get(t, e.ts.URL+"/"+base+"/"+tok2); return resp.StatusCode == 404 })
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition not reached")
}

func getUA(t *testing.T, url, ua string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func twoPathsEnv(t *testing.T) *env {
	return newEnv(t, func(c *config.Config, u *users.User) {
		u.HStun = []users.HLine{{Name: "Helsinki", Line: pairLine(t, "Helsinki")}, {Name: "Jery", Line: pairLine(t, "Jery")}}
		c.Static.Prepend = []string{"vless://static@s.example.org:443#static"}
	})
}

func TestPTunnelGetsOnlyHStunLines(t *testing.T) {
	e := twoPathsEnv(t)
	for _, tc := range []struct{ name, query, ua string }{
		{"user agent", "", "PTunnel/0.6.0 (android)"},
		{"client query", "?client=ptunnel", "Mozilla/5.0"},
		{"client query no UA", "?client=ptunnel", ""},
	} {
		resp, body := getUA(t, e.url(tc.query), tc.ua)
		if resp.StatusCode != 200 {
			t.Fatalf("%s: %s", tc.name, resp.Status)
		}
		lines := subs.Decode([]byte(body))
		if len(lines) != 2 || !strings.HasPrefix(lines[0], "hstun://") || !strings.HasSuffix(lines[0], "#Helsinki") || !strings.HasSuffix(lines[1], "#Jery") {
			t.Fatalf("%s: lines %q", tc.name, lines)
		}
		if strings.Contains(body, "vless") {
			t.Fatalf("%s: upstream link leaked into the PTunnel answer", tc.name)
		}
		// the headers still come from the upstream panel
		if resp.Header.Get("Subscription-Userinfo") != "upload=10; download=20; total=1000; expire=1893456000" ||
			resp.Header.Get("Profile-Update-Interval") != "6" || subs.TitleText(resp.Header.Get("Profile-Title")) != "Panel Title" ||
			resp.Header.Get("Cache-Control") != "no-store" || !strings.Contains(resp.Header.Get("Vary"), "User-Agent") {
			t.Fatalf("%s: headers %v", tc.name, resp.Header)
		}
	}
	// plain and json keep their shape, still hstun only
	_, plain := getUA(t, e.url("?format=plain"), "PTunnel/0.6.0")
	if strings.Count(plain, "\n") != 2 || strings.Contains(plain, "vless") || !strings.HasPrefix(plain, "hstun://") {
		t.Fatalf("plain: %q", plain)
	}
	_, js := getUA(t, e.url("?format=json"), "PTunnel/0.6.0")
	var arr []map[string]any
	if err := json.Unmarshal([]byte(js), &arr); err != nil || len(arr) != 2 || arr[0]["remarks"] != "Helsinki" {
		t.Fatalf("json: %v %s", err, js)
	}
}

func TestOtherClientsKeepTheMergedSub(t *testing.T) {
	e := twoPathsEnv(t)
	for _, ua := range []string{"", "v2rayNG/1.9", "Hiddify/2.0", "NotPTunnel/1.0", "ptunnel/1.0", "Mozilla PTunnel/1.0"} {
		_, body := getUA(t, e.url(""), ua)
		lines := subs.Decode([]byte(body))
		if len(lines) != 7 || !strings.HasPrefix(lines[0], "vless://static@") || !strings.Contains(strings.Join(lines, "\n"), "trojan://p@b.example.org") {
			t.Fatalf("UA %q: %d lines %q", ua, len(lines), lines)
		}
	}
	// ?client=other is not a switch
	_, body := getUA(t, e.url("?client=v2ray"), "")
	if len(subs.Decode([]byte(body))) != 7 {
		t.Fatal("an unknown client value changed the answer")
	}
}

func TestPTunnelWithPanelDownStillGetsLines(t *testing.T) {
	e := twoPathsEnv(t)
	e.panel.down.Store(true)
	resp, body := getUA(t, e.url(""), "PTunnel/0.6.0")
	if resp.StatusCode != 200 || len(subs.Decode([]byte(body))) != 2 {
		t.Fatalf("%s %q", resp.Status, body)
	}
	// defaults from the user's own settings fill the headers the panel could not
	if resp.Header.Get("Profile-Update-Interval") == "" {
		t.Fatal("no update interval")
	}
}

func TestHStunAgentGetsOnlyHStunLines(t *testing.T) {
	e := twoPathsEnv(t)
	for _, tc := range []struct{ query, ua string }{
		{"", "hstun-agent/0.11.0 (linux)"},
		{"?client=hstun-agent", "Mozilla/5.0"},
		{"?client=hstun-agent", ""},
	} {
		resp, body := getUA(t, e.url(tc.query), tc.ua)
		lines := subs.Decode([]byte(body))
		if resp.StatusCode != 200 || len(lines) != 2 || !strings.HasPrefix(lines[0], "hstun://") || strings.Contains(body, "vless") {
			t.Fatalf("%v: %s %q", tc, resp.Status, lines)
		}
		if resp.Header.Get("PTunnel-Report") != "1" || !strings.Contains(resp.Header.Get("Vary"), "User-Agent") {
			t.Fatalf("%v: headers %v", tc, resp.Header)
		}
	}
	for _, ua := range []string{"NotHstun-agent/1", "hstun-agent", "Mozilla hstun-agent/1"} {
		if _, body := getUA(t, e.url(""), ua); len(subs.Decode([]byte(body))) != 7 {
			t.Fatalf("UA %q got the hstun-only answer", ua)
		}
	}
}

func TestMirrorsHeader(t *testing.T) {
	e := newEnv(t, func(c *config.Config, u *users.User) {
		c.Mirrors = []string{"https://m1.example.org", "https://m2.example.org/"}
	})
	want := "https://m1.example.org/" + base + "/" + e.user.Token + ", https://m2.example.org/" + base + "/" + e.user.Token
	for _, tc := range []struct{ query, ua string }{{"", "PTunnel/0.6.0"}, {"", "hstun-agent/0.11.0"}, {"?client=hstun-agent", ""}, {"?format=plain", "PTunnel/0.6.0"}} {
		resp, _ := getUA(t, e.url(tc.query), tc.ua)
		if got := resp.Header.Get("PTunnel-Mirrors"); got != want {
			t.Errorf("%v: %q", tc, got)
		}
	}
	for _, ua := range []string{"", "v2rayNG/1.9"} {
		if resp, _ := getUA(t, e.url(""), ua); resp.Header.Get("PTunnel-Mirrors") != "" {
			t.Errorf("%q got the mirrors header", ua)
		}
	}
	none := newEnv(t, nil)
	if resp, _ := getUA(t, none.url(""), "PTunnel/0.6.0"); resp.Header.Get("PTunnel-Mirrors") != "" {
		t.Error("header without mirrors")
	}
}

func TestAnnounceByLanguage(t *testing.T) {
	e := newEnv(t, func(c *config.Config, u *users.User) {
		c.Announce = "new version"
		c.AnnounceURL = "https://example.org/get"
		c.AnnounceLang = map[string]string{"fa": "نسخه جدید"}
	})
	get := func(lang string) (string, string) {
		req, _ := http.NewRequest("GET", e.url(""), nil)
		req.Header.Set("User-Agent", "PTunnel/0.12.1")
		if lang != "" {
			req.Header.Set("Accept-Language", lang)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		b, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(resp.Header.Get("Announce"), "base64:"))
		return string(b), resp.Header.Get("Vary")
	}
	if got, vary := get("fa"); got != "نسخه جدید" || !strings.Contains(vary, "Accept-Language") {
		t.Errorf("fa: %q vary %q", got, vary)
	}
	if got, _ := get("en-US"); got != "new version" {
		t.Errorf("en: %q", got)
	}
	if got, _ := get(""); got != "new version" {
		t.Errorf("none: %q", got)
	}
}

func TestAnnounceHeader(t *testing.T) {
	e := newEnv(t, func(c *config.Config, u *users.User) {
		c.Announce = "نسخه جدید آمده است"
		c.AnnounceURL = "https://example.org/get"
	})
	for _, ua := range []string{"PTunnel/0.12.0", "hstun-agent/0.11.0", "", "v2rayNG/1.9"} {
		resp, _ := getUA(t, e.url(""), ua)
		got, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(resp.Header.Get("Announce"), "base64:"))
		if err != nil || string(got) != "نسخه جدید آمده است" || resp.Header.Get("Announce-Url") != "https://example.org/get" {
			t.Errorf("%q: %q %q", ua, resp.Header.Get("Announce"), resp.Header.Get("Announce-Url"))
		}
	}
	none := newEnv(t, nil)
	if resp, _ := getUA(t, none.url(""), "PTunnel/0.12.0"); resp.Header.Get("Announce") != "" || resp.Header.Get("Announce-Url") != "" {
		t.Error("announce header without a configured message")
	}
}
