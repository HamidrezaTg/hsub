package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"hsub/internal/config"
	"hsub/internal/server"
	"hsub/internal/subs"
	"hsub/internal/users"
)

const pairSecret = "deadbeefcafe0011"

func pairCode() string {
	b := base64.StdEncoding.EncodeToString([]byte("server=h.example.org:443\ncarrier=ws\nsecret=" + pairSecret + "\nuser=0123456789abcdef\n"))
	return "hstun-pair:" + b
}

type tenv struct {
	cfgPath string
	users   string
	t       *testing.T
}

func newTenv(t *testing.T, extra string) *tenv {
	dir := t.TempDir()
	e := &tenv{cfgPath: filepath.Join(dir, "hsub.toml"), users: filepath.Join(dir, "users.json"), t: t}
	toml := fmt.Sprintf("base_path = \"basepath1\"\nusers_file = %q\npublic_base = \"https://sub.example.org\"\n%s", e.users, extra)
	if err := os.WriteFile(e.cfgPath, []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *tenv) hsub(args ...string) string {
	e.t.Helper()
	out, err := e.try(args...)
	if err != nil {
		e.t.Fatalf("hsub %v: %v\n%s", args, err, out)
	}
	return out
}

func (e *tenv) try(args ...string) (string, error) {
	var out bytes.Buffer
	err := run(append(args, "-config", e.cfgPath), &out, io.Discard)
	return out.String(), err
}

func TestUserLifecycle(t *testing.T) {
	e := newTenv(t, "")
	out := e.hsub("user", "add", "alice", "--upstream", "https://panel.example.org:2096/sub/secretsubid", "--hstun-pair", pairCode(), "--hstun-name", "Phone", "--title", "Alice")
	m := regexp.MustCompile(`https://sub\.example\.org/basepath1/([A-Za-z0-9_-]{22,})`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no URL in %q", out)
	}
	tok := m[1]
	if url := strings.TrimSpace(e.hsub("user", "show", "alice", "--url")); url != "https://sub.example.org/basepath1/"+tok {
		t.Fatal(url)
	}
	for _, args := range [][]string{{"user", "list"}, {"user", "show", "alice"}} {
		o := e.hsub(args...)
		for _, leak := range []string{pairSecret, tok, "secretsubid", base64.StdEncoding.EncodeToString([]byte("server=h.example.org"))[:20]} {
			if strings.Contains(o, leak) {
				t.Fatalf("%v prints %q:\n%s", args, leak, o)
			}
		}
		if !strings.Contains(o, "u:01234567") {
			t.Fatalf("no key id in %s", o)
		}
	}
	if _, err := e.try("user", "add", "alice", "--upstream", "https://x.example.org/s"); err == nil {
		t.Fatal("duplicate accepted")
	}
	if _, err := e.try("user", "add", "bad name", "--upstream", "https://x.example.org/s"); err == nil {
		t.Fatal("bad name accepted")
	}
	if _, err := e.try("user", "add", "bob", "--upstream", "ftp://x"); err == nil {
		t.Fatal("bad upstream accepted")
	}
	if _, err := e.try("user", "add", "bob", "--hstun-pair", "hstun-pair:nope"); err == nil {
		t.Fatal("bad pair accepted")
	}
	if st, _ := os.Stat(e.users); st.Mode().Perm() != 0o600 {
		t.Fatal("users file mode", st.Mode())
	}
	// flags after the name or before it both work
	e.hsub("user", "add", "--upstream", "https://y.example.org/s", "carol", "--hstun", "hstun://"+strings.TrimPrefix(pairCode(), "hstun-pair:")+"#Laptop")
	if o := e.hsub("user", "show", "carol"); !strings.Contains(o, "Laptop") {
		t.Fatal(o)
	}

	out = e.hsub("user", "rotate-token", "alice")
	m2 := regexp.MustCompile(`basepath1/([A-Za-z0-9_-]{22,})`).FindStringSubmatch(out)
	if m2 == nil || m2[1] == tok {
		t.Fatalf("token not rotated: %s", out)
	}
	e.hsub("user", "disable", "alice")
	if o := e.hsub("user", "list"); !regexp.MustCompile(`alice\s+disabled`).MatchString(o) {
		t.Fatal(o)
	}
	e.hsub("user", "enable", "alice")
	e.hsub("user", "set-hstun", "alice", "--clear")
	if o := e.hsub("user", "show", "alice"); strings.Contains(o, "hstun:") {
		t.Fatal(o)
	}
	e.hsub("user", "set-hstun", "alice", "--hstun-pair", pairCode(), "--hstun-name", "A")
	e.hsub("user", "set-hstun", "alice", "--add", "--hstun-pair", pairCode(), "--hstun-name", "B")
	if o := e.hsub("user", "show", "alice"); strings.Count(o, "hstun:") != 2 {
		t.Fatal(o)
	}
	e.hsub("user", "remove", "carol")
	if _, err := e.try("user", "show", "carol"); err == nil {
		t.Fatal("carol still there")
	}
	if out := e.hsub("check"); !strings.Contains(out, "1 users") {
		t.Fatal(out)
	}
}

// The whole path: users created by the CLI, a fake 3x-ui subscription server, the real handler.
func TestEndToEnd(t *testing.T) {
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sub/e2e-sub-id" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Subscription-Userinfo", "upload=1; download=2; total=3; expire=4")
		w.Header().Set("Profile-Title", "My Panel")
		_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString([]byte("vless://a@x.example.org:443#one\ntrojan://p@y.example.org:443#two\n"))))
	}))
	defer panel.Close()
	e := newTenv(t, "[decoy]\nmin_delay_ms = 0\nmax_delay_ms = 0\n")
	out := e.hsub("user", "add", "alice", "--upstream", panel.URL+"/sub/e2e-sub-id", "--hstun-pair", pairCode(), "--hstun-name", "Phone")
	tok := regexp.MustCompile(`basepath1/([A-Za-z0-9_-]{22,})`).FindStringSubmatch(out)[1]

	cfg, err := config.Load(e.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	s, err := server.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), server.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/basepath1/" + tok)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	lines := subs.Decode(b)
	if resp.StatusCode != 200 || len(lines) != 3 || !strings.HasSuffix(lines[2], "#Phone") || !strings.HasPrefix(lines[2], "hstun://") {
		t.Fatalf("%d %q", resp.StatusCode, lines)
	}
	if resp.Header.Get("Subscription-Userinfo") != "upload=1; download=2; total=3; expire=4" || resp.Header.Get("Profile-Title") != "My Panel" {
		t.Fatalf("%v", resp.Header)
	}
	// rotate: the old URL becomes a decoy once the server reloads
	e.hsub("user", "rotate-token", "alice")
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	resp, _ = http.Get(ts.URL + "/basepath1/" + tok)
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatal("old token still works", resp.Status)
	}
}

func TestSyncCommand(t *testing.T) {
	var sawLogin bool
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/p/login":
			_ = r.ParseForm()
			sawLogin = r.PostForm.Get("username") == "admin" && r.PostForm.Get("password") == "pw"
			http.SetCookie(w, &http.Cookie{Name: "3x-ui", Value: "s", Path: "/"})
			_, _ = w.Write([]byte(`{"success":true}`))
		case "/p/panel/api/inbounds/list":
			if _, err := r.Cookie("3x-ui"); err != nil {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"obj":[{"id":1,"enable":true,"settings":"{\"clients\":[{\"email\":\"dora\",\"subId\":\"sid1\",\"enable\":true}]}"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer panel.Close()
	dir := t.TempDir()
	cred := filepath.Join(dir, "xui.cred")
	if err := os.WriteFile(cred, []byte("admin\npw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := newTenv(t, fmt.Sprintf("[xui]\nenabled = true\npanel_url = %q\ncredentials_file = %q\nsub_base = \"https://panel.example.org:2096/sub\"\n", panel.URL+"/p", cred))
	if out := e.hsub("sync", "--dry-run"); !strings.Contains(out, "would be added: [dora]") {
		t.Fatal(out)
	}
	if _, err := os.Stat(e.users); err == nil {
		t.Fatal("dry run wrote the users file")
	}
	if out := e.hsub("sync"); !strings.Contains(out, "added: [dora]") || !sawLogin {
		t.Fatal(out)
	}
	if out := e.hsub("user", "show", "dora"); !strings.Contains(out, "upstream:  https://panel.example.org:2096/...") || strings.Contains(out, "sid1") {
		t.Fatal(out)
	}
}

func TestUsageErrors(t *testing.T) {
	var out bytes.Buffer
	if err := run(nil, &out, io.Discard); err == nil {
		t.Fatal("no command accepted")
	}
	if err := run([]string{"frobnicate"}, &out, io.Discard); err == nil {
		t.Fatal("unknown command accepted")
	}
	out.Reset()
	if err := run([]string{"version"}, &out, io.Discard); err != nil || !strings.Contains(out.String(), version) {
		t.Fatal(err)
	}
}

func lineOf(server, name string) string {
	b := base64.StdEncoding.EncodeToString([]byte("server=" + server + "\ncarrier=ws\nsecret=" + pairSecret + "\nuser=0123456789abcdef\n"))
	return "hstun://" + b + "#" + strings.ReplaceAll(name, " ", "%20")
}

func TestSetHStunFromFileAndStdin(t *testing.T) {
	e := newTenv(t, "")
	e.hsub("user", "add", "alice", "--upstream", "https://panel.example.org:2096/sub/x", "--hstun-pair", pairCode(), "--hstun-name", "Old")
	dir := t.TempDir()
	l1, l2, l3 := lineOf("a.example.org:443", "Helsinki - ws direct"), lineOf("cf.example.org:443", "Helsinki - chunk CF"), lineOf("j.example.org:443", "Jery - ws direct")
	f1 := filepath.Join(dir, "lines.txt")
	_ = os.WriteFile(f1, []byte("# private\n"+l1+"\n"+l2+"\n"), 0o600)
	out := e.hsub("user", "set-hstun", "alice", "--file", f1)
	if !strings.Contains(out, "updated") || strings.Contains(out, pairSecret) {
		t.Fatal(out)
	}
	show := e.hsub("user", "show", "alice")
	if strings.Contains(show, "Old") || !strings.Contains(show, "Helsinki - ws direct") || !strings.Contains(show, "Helsinki - chunk CF") {
		t.Fatalf("--file did not replace:\n%s", show)
	}
	// --add-file from stdin in the --json form, with one duplicate that is not added twice
	js := `{"private":true,"user":"alice","lines":[{"name":"Jery - ws direct","line":"` + l3 + `"},{"name":"x","line":"` + l1 + `"}]}`
	stdin = strings.NewReader(js)
	defer func() { stdin = os.Stdin }()
	e.hsub("user", "set-hstun", "alice", "--add-file", "-")
	list := e.hsub("user", "show", "alice")
	if strings.Count(list, "hstun:") != 3 || strings.Contains(list, "renamed") || !strings.Contains(list, "Jery - ws direct") || !strings.Contains(list, "Helsinki - chunk CF") {
		t.Fatalf("--add-file:\n%s", list)
	}
	// replacing from stdin again leaves exactly those lines
	stdin = strings.NewReader(l3 + "\n")
	e.hsub("user", "set-hstun", "alice", "--file", "-")
	if got := e.hsub("user", "show", "alice"); strings.Count(got, "hstun:") != 1 {
		t.Fatalf("replace:\n%s", got)
	}
	// errors leave the user as it is
	for _, args := range [][]string{
		{"user", "set-hstun", "alice", "--file", filepath.Join(dir, "missing")},
		{"user", "set-hstun", "alice", "--file", f1, "--add-file", f1},
		{"user", "set-hstun", "nobody", "--file", f1},
	} {
		if _, err := e.try(args...); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	bad := filepath.Join(dir, "bad.txt")
	_ = os.WriteFile(bad, []byte("vless://u@h:1#x\n"), 0o600)
	if _, err := e.try("user", "set-hstun", "alice", "--file", bad); err == nil {
		t.Fatal("accepted a non-hstun line")
	}
	if got := e.hsub("user", "show", "alice"); strings.Count(got, "hstun:") != 1 {
		t.Fatalf("a failed import changed the user:\n%s", got)
	}
}

// Usage the exits report (hstun-ctl user usage NAME --json) is stored per exit, summed over exits and
// served as Subscription-Userinfo instead of the panel's header; stale records are ignored.
func TestSetUsageAndHeader(t *testing.T) {
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Subscription-Userinfo", "upload=1; download=2; total=3; expire=4")
		_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString([]byte("vless://a@x.example.org:443#one\n"))))
	}))
	defer panel.Close()
	e := newTenv(t, "[decoy]\nmin_delay_ms = 0\nmax_delay_ms = 0\n")
	out := e.hsub("user", "add", "alice", "--upstream", panel.URL+"/sub/x")
	tok := regexp.MustCompile(`basepath1/([A-Za-z0-9_-]{22,})`).FindStringSubmatch(out)[1]
	cfg, _ := config.Load(e.cfgPath)
	s, err := server.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), server.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	header := func() string {
		resp, err := http.Get(ts.URL + "/basepath1/" + tok)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.Header.Get("Subscription-Userinfo")
	}
	if h := header(); h != "upload=1; download=2; total=3; expire=4" {
		t.Fatalf("without stored usage the upstream header must pass: %q", h)
	}
	now := time.Now().Unix()
	put := func(js string, args ...string) {
		stdin = strings.NewReader(js)
		defer func() { stdin = os.Stdin }()
		e.hsub(append([]string{"user", "set-usage", "alice", "--file", "-"}, args...)...)
		if err := s.Reload(); err != nil {
			t.Fatal(err)
		}
	}
	put(fmt.Sprintf(`{"id":"0123456789ab","name":"alice","up":100,"down":900,"quota":5000,"expires":2000000000,"exit":"helsinki","updated":%d}`, now))
	if h := header(); h != "upload=100; download=900; total=5000; expire=2000000000" {
		t.Fatalf("one exit: %q", h)
	}
	put(fmt.Sprintf(`{"up":10,"down":20,"quota":1000,"expires":1900000000,"updated":%d}`, now), "--exit", "jery")
	put(fmt.Sprintf(`{"up":1,"down":2,"quota":0,"expires":0,"exit":"helsinki","updated":%d}`, now))
	if h := header(); h != "upload=11; download=22; total=1000; expire=1900000000" {
		t.Fatalf("two exits, the second push of one exit replaces its record: %q", h)
	}
	if out := e.hsub("user", "show", "alice"); !strings.Contains(out, "usage:     jery") || !strings.Contains(out, "usage:     helsinki") {
		t.Fatal(out)
	}
	// stale records are ignored: back to the upstream header
	put(`{"up":7,"down":7,"exit":"jery","updated":1000000000}`)
	put(`{"up":7,"down":7,"exit":"helsinki","updated":1000000000}`)
	if h := header(); h != "upload=1; download=2; total=3; expire=4" {
		t.Fatalf("stale usage must be ignored: %q", h)
	}
	// bad input
	stdin = strings.NewReader(`{"down":1}`)
	if _, err := e.try("user", "set-usage", "alice", "--file", "-"); err == nil {
		t.Fatal("usage without up was accepted")
	}
	stdin = os.Stdin
	if _, err := e.try("user", "set-usage", "alice"); err == nil {
		t.Fatal("set-usage without --file was accepted")
	}
	e.hsub("user", "set-usage", "alice", "--clear")
	if f, _ := users.Read(e.users); len(f.Find("alice").Usage) != 0 {
		t.Fatal("--clear kept usage")
	}
}

func TestUserShowURLMirrors(t *testing.T) {
	e := newTenv(t, "mirrors = [\"https://m1.example.org\", \"https://m2.example.org/\"]\n")
	e.hsub("user", "add", "alice", "--upstream", "https://panel.example.org:2096/sub/x")
	lines := strings.Fields(e.hsub("user", "show", "alice", "--url"))
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "https://sub.example.org/basepath1/") {
		t.Fatal(lines)
	}
	tok := strings.TrimPrefix(lines[0], "https://sub.example.org/basepath1/")
	if lines[1] != "https://m1.example.org/basepath1/"+tok || lines[2] != "https://m2.example.org/basepath1/"+tok {
		t.Fatal(lines)
	}
}
