package server

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hsub/internal/config"
	"hsub/internal/reports"
	"hsub/internal/users"
)

const goodReport = `{"v":1,"app":"0.10.0","os":"android 14","net":"wifi","since":1,"until":2,` +
	`"paths":[{"key":"k1","name":"Helsinki","carrier":"ws","connects":4,"fails":1,"errors":{"tls":1}}],"future":{"x":1}}`

func (e *env) reportURL() string { return e.url("/report") }

func post(t *testing.T, url, ctype, enc string, body []byte) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if enc != "" {
		req.Header.Set("Content-Encoding", enc)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func gz(t *testing.T, s string) []byte {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	_, _ = w.Write([]byte(s))
	w.Close()
	return b.Bytes()
}

func (e *env) stored(t *testing.T) []reports.Report {
	rs, err := reports.Load(e.cfg.DataDir, time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

func TestReportAccepted(t *testing.T) {
	e := newEnv(t, nil)
	resp, body := post(t, e.reportURL(), "application/json; charset=utf-8", "", []byte(goodReport))
	if resp.StatusCode != 204 || body != "" {
		t.Fatalf("%s %q", resp.Status, body)
	}
	rs := e.stored(t)
	if len(rs) != 1 || rs[0].User != "alice" || rs[0].App != "0.10.0" || rs[0].Received == 0 || len(rs[0].IPHash) != 16 {
		t.Fatalf("%+v", rs)
	}
	if strings.Contains(string(rs[0].Raw), "127.0.0.1") || !strings.Contains(string(rs[0].Raw), `"future":{"x":1}`) {
		t.Fatalf("stored line: %s", rs[0].Raw)
	}
	fi, err := os.Stat(filepath.Join(e.cfg.DataDir, "reports"))
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatal(fi, err)
	}
}

func TestReportGzip(t *testing.T) {
	e := newEnv(t, nil)
	resp, _ := post(t, e.reportURL(), "application/json", "gzip", gz(t, goodReport))
	if resp.StatusCode != 204 || len(e.stored(t)) != 1 {
		t.Fatalf("%s", resp.Status)
	}
	// declared gzip but plain bytes
	e.skew.Add(int64(time.Hour))
	if resp, _ := post(t, e.reportURL(), "application/json", "gzip", []byte(goodReport)); resp.StatusCode != 404 {
		t.Fatal("bad gzip", resp.Status)
	}
	if resp, _ := post(t, e.reportURL(), "application/json", "br", []byte(goodReport)); resp.StatusCode != 404 {
		t.Fatal("unknown encoding", resp.Status)
	}
	if len(e.stored(t)) != 1 {
		t.Fatal("bad requests were stored")
	}
}

func TestReportSizeLimits(t *testing.T) {
	e := newEnv(t, nil)
	pad := func(n int) string { return `{"v":1,"pad":"` + strings.Repeat("a", n) + `"}` }
	// raw body over 64 KiB
	if resp, _ := post(t, e.reportURL(), "application/json", "", []byte(pad(maxReportBody))); resp.StatusCode != 404 {
		t.Fatal("64 KiB+ plain", resp.Status)
	}
	// gzip body small, unpacked over 256 KiB
	big := gz(t, pad(maxReportUnpacked))
	if len(big) > maxReportBody {
		t.Fatal("test setup: compressed too large", len(big))
	}
	if resp, _ := post(t, e.reportURL(), "application/json", "gzip", big); resp.StatusCode != 404 {
		t.Fatal("unpacked over 256 KiB", resp.Status)
	}
	// just inside both limits is fine, and failures did not use the rate slot
	if resp, _ := post(t, e.reportURL(), "application/json", "", []byte(pad(60<<10))); resp.StatusCode != 204 {
		t.Fatal("60 KiB", resp.Status)
	}
	e.skew.Add(int64(time.Hour))
	if resp, _ := post(t, e.reportURL(), "application/json", "gzip", gz(t, pad(200<<10))); resp.StatusCode != 204 {
		t.Fatal("200 KiB unpacked", resp.Status)
	}
}

func TestReportRejectsAndKeepsSlot(t *testing.T) {
	e := newEnv(t, nil)
	for name, tc := range map[string]struct{ ctype, body string }{
		"bad json":     {"application/json", `{"v":1,`},
		"no version":   {"application/json", `{"app":"x"}`},
		"array":        {"application/json", `[1]`},
		"text type":    {"text/plain", goodReport},
		"no type":      {"", goodReport},
		"negative":     {"application/json", `{"v":1,"paths":[{"connects":-5}]}`},
		"wrong v type": {"application/json", `{"v":"1"}`},
	} {
		resp, body := post(t, e.reportURL(), tc.ctype, "", []byte(tc.body))
		if resp.StatusCode != 404 || !strings.Contains(body, "Not Found") {
			t.Errorf("%s: %s", name, resp.Status)
		}
	}
	if resp, _ := post(t, e.reportURL(), "application/json", "", []byte(goodReport)); resp.StatusCode != 204 {
		t.Fatal("a good report right after bad ones was refused", resp.Status)
	}
}

func TestReportRateLimitPerUser(t *testing.T) {
	e := newEnv(t, nil)
	for i := 0; i < 3; i++ {
		if resp, _ := post(t, e.reportURL(), "application/json", "", []byte(goodReport)); resp.StatusCode != 204 {
			t.Fatal(resp.Status)
		}
	}
	if n := len(e.stored(t)); n != 1 {
		t.Fatalf("stored %d, want 1 (excess is dropped with 204)", n)
	}
	e.skew.Add(int64(9 * time.Minute))
	post(t, e.reportURL(), "application/json", "", []byte(goodReport))
	if n := len(e.stored(t)); n != 1 {
		t.Fatalf("9 minutes: %d", n)
	}
	e.skew.Add(int64(2 * time.Minute))
	post(t, e.reportURL(), "application/json", "", []byte(goodReport))
	if n := len(e.stored(t)); n != 2 {
		t.Fatalf("11 minutes: %d", n)
	}
}

func TestReportSecondUserIndependent(t *testing.T) {
	e := newEnv(t, nil)
	post(t, e.reportURL(), "application/json", "", []byte(goodReport))
	tok, _ := users.NewToken()
	f, _ := users.Read(e.cfg.UsersFile)
	f.Users = append(f.Users, users.User{Name: "bob", Token: tok, Enabled: true, Created: time.Now().UTC()})
	if err := users.Write(e.cfg.UsersFile, f); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Reload(); err != nil {
		t.Fatal(err)
	}
	if resp, _ := post(t, e.ts.URL+"/"+base+"/"+tok+"/report", "application/json", "", []byte(goodReport)); resp.StatusCode != 204 {
		t.Fatal(resp.Status)
	}
	if n := len(e.stored(t)); n != 2 {
		t.Fatal(n)
	}
}

func TestReportDecoys(t *testing.T) {
	e := newEnv(t, func(c *config.Config, u *users.User) {})
	tok := e.user.Token
	bad := tok[:len(tok)-1] + map[bool]string{true: "B", false: "A"}[strings.HasSuffix(tok, "A")]
	var first string
	for _, u := range []string{
		e.ts.URL + "/" + base + "/" + bad + "/report",
		e.ts.URL + "/" + base + "/short/report",
		e.ts.URL + "/other/" + tok + "/report",
		e.ts.URL + "/" + base + "/" + tok + "/report/",
		e.ts.URL + "/" + base + "/" + tok + "/reports",
		e.ts.URL + "/" + base + "/report",
	} {
		resp, body := post(t, u, "application/json", "", []byte(goodReport))
		if resp.StatusCode != 404 {
			t.Errorf("%s: %s", u, resp.Status)
		}
		if first == "" {
			first = body
		} else if body != first {
			t.Errorf("%s: decoy differs", u)
		}
	}
	// other methods on /report
	for _, m := range []string{http.MethodGet, http.MethodPut, http.MethodHead} {
		req, _ := http.NewRequest(m, e.reportURL(), nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != 404 {
			t.Errorf("%s: %v %v", m, resp, err)
		}
		resp.Body.Close()
	}
	if len(e.slept) < 6 {
		t.Fatalf("decoys without delay: %d", len(e.slept))
	}
	if len(e.stored(t)) != 0 {
		t.Fatal("stored something")
	}
}

func TestReportDisabledUserAndDisabledFeature(t *testing.T) {
	e := newEnv(t, func(c *config.Config, u *users.User) { u.Enabled = false })
	if resp, _ := post(t, e.reportURL(), "application/json", "", []byte(goodReport)); resp.StatusCode != 404 {
		t.Fatal("disabled user", resp.Status)
	}
	e = newEnv(t, func(c *config.Config, u *users.User) { c.Reports = false })
	if resp, _ := post(t, e.reportURL(), "application/json", "", []byte(goodReport)); resp.StatusCode != 404 {
		t.Fatal("reports off", resp.Status)
	}
	if _, err := os.Stat(e.cfg.DataDir); err == nil {
		t.Fatal("data dir created with reports off")
	}
}

func TestReportFullStorageStillAnswers204(t *testing.T) {
	e := newEnv(t, func(c *config.Config, u *users.User) { c.ReportMaxMB = 1 })
	rd := filepath.Join(e.cfg.DataDir, "reports")
	_ = os.MkdirAll(rd, 0o700)
	_ = os.WriteFile(filepath.Join(rd, time.Now().UTC().Format("2006-01-02")+".jsonl"), make([]byte, 1<<20), 0o600)
	if resp, _ := post(t, e.reportURL(), "application/json", "", []byte(goodReport)); resp.StatusCode != 204 {
		t.Fatal(resp.Status)
	}
	if n := len(e.stored(t)); n != 0 {
		t.Fatal(n)
	}
}

func TestPTunnelReportHeader(t *testing.T) {
	e := twoPathsEnv(t)
	for _, tc := range []struct{ query, ua string }{{"", "PTunnel/0.6.0 (android)"}, {"?client=ptunnel", "Mozilla/5.0"}, {"?format=plain", "PTunnel/0.6.0"}} {
		resp, _ := getUA(t, e.url(tc.query), tc.ua)
		if resp.Header.Get("PTunnel-Report") != "1" {
			t.Errorf("%v: header missing", tc)
		}
	}
	for _, ua := range []string{"", "v2rayNG/1.9", "Hiddify/2.0"} {
		if resp, _ := getUA(t, e.url(""), ua); resp.Header.Get("PTunnel-Report") != "" {
			t.Errorf("%q got the header", ua)
		}
	}
	off := newEnv(t, func(c *config.Config, u *users.User) { c.Reports = false })
	if resp, _ := getUA(t, off.url(""), "PTunnel/0.6.0"); resp.Header.Get("PTunnel-Report") != "" {
		t.Error("header with reports disabled")
	}
}

func TestAgentReportAccepted(t *testing.T) {
	for _, osv := range []string{"linux 6.8 amd64", "windows 11 amd64"} {
		e := newEnv(t, nil)
		body := `{"v":1,"app":"0.11.0","os":"` + osv + `","net":"other","since":1,"until":2,"paths":[]}`
		if resp, _ := post(t, e.reportURL(), "application/json", "", []byte(body)); resp.StatusCode != 204 {
			t.Fatalf("%s: %s", osv, resp.Status)
		}
		rs := e.stored(t)
		if len(rs) != 1 || rs[0].Net != "other" || rs[0].OS != osv {
			t.Fatalf("%s: %+v", osv, rs)
		}
	}
}
