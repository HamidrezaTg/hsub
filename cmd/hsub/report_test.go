package main

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hsub/internal/reports"
)

func reportEnv(t *testing.T) (*tenv, string) {
	data := filepath.Join(t.TempDir(), "data")
	e := newTenv(t, fmt.Sprintf("data_dir = %q\n", data))
	e.hsub("user", "add", "alice", "--upstream", "https://panel.example.org:2096/sub/x")
	e.hsub("user", "add", "bob", "--upstream", "https://panel.example.org:2096/sub/y")
	return e, data
}

func put(t *testing.T, data, user string, at time.Time, body string) {
	t.Helper()
	line, err := reports.Annotate([]byte(body), at.Unix(), user, "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	if err := reports.NewStore(data, 30, 10, func() time.Time { return at }).Append(line); err != nil {
		t.Fatal(err)
	}
}

func TestReportCommand(t *testing.T) {
	e, data := reportEnv(t)
	if out := e.hsub("report"); !strings.Contains(out, "no reports") {
		t.Fatal(out)
	}
	now := time.Now()
	put(t, data, "alice", now.Add(-2*time.Hour), `{"v":1,"app":"0.10.0","os":"android 14","net":"cell","since":1,"paths":[`+
		`{"key":"a","name":"chunk CF","carrier":"chunk","connects":10,"fails":8,"errors":{"timeout":8}},`+
		`{"key":"b","name":"Helsinki ws","carrier":"ws","connects":10,"fails":0,"ping_ms":90}],`+
		`"crashes":[{"at":5,"type":"OOM","stack":"s"}],"logs":["line one"],"networks":[{"net":"cell","asn":58224,"org":"TCI","cc":"IR"}]}`)
	put(t, data, "bob", now.Add(-48*time.Hour), `{"v":1,"app":"0.9.0","os":"linux 6.8 amd64","net":"other","paths":[]}`)
	put(t, data, "alice", now.Add(-10*24*time.Hour), `{"v":1,"app":"0.8.0"}`)

	out := e.hsub("report") // default 7d: alice's recent report, bob's, not the 10-day-old one
	for _, want := range []string{"alice: 1 report(s)", "bob: 1 report(s)", "linux 6.8 amd64", "app 0.10.0", "chunk CF fails 80% (8 of 10)", "crash(es)", "AS58224 TCI", "mostly timeout"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	out = e.hsub("report", "--user", "alice", "--since", "24h")
	if !strings.Contains(out, "alice:") || strings.Contains(out, "bob") {
		t.Fatal(out)
	}
	if out := e.hsub("report", "--since", "1h"); !strings.Contains(out, "no reports") {
		t.Fatal(out)
	}
	if out := e.hsub("report", "--since", "30d", "--user", "alice"); !strings.Contains(out, "2 report(s)") {
		t.Fatal(out)
	}
	var sums []reports.UserSum
	if err := json.Unmarshal([]byte(e.hsub("report", "--json")), &sums); err != nil || len(sums) != 2 || sums[0].User != "alice" || sums[0].Crashes != 1 {
		t.Fatalf("%v %+v", err, sums)
	}
	if out := e.hsub("report", "--json", "--since", "1h"); strings.TrimSpace(out) != "[]" {
		t.Fatal(out)
	}
	for _, args := range [][]string{{"report", "--since", "soon"}, {"report", "--since", "-1d"}, {"report", "--user", "nobody"}, {"report", "extra"}} {
		if _, err := e.try(args...); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}

func TestReportShow(t *testing.T) {
	e, data := reportEnv(t)
	now := time.Now()
	put(t, data, "alice", now.Add(-3*time.Hour), `{"v":1,"app":"A1","logs":["first log"]}`)
	put(t, data, "alice", now.Add(-2*time.Hour), `{"v":1,"app":"A2","logs":["second log"],"unknown":{"k":1}}`)
	put(t, data, "bob", now.Add(-time.Hour), `{"v":1,"app":"B1"}`)
	out := e.hsub("report", "show", "alice")
	if !strings.Contains(out, "\"app\": \"A2\"") || strings.Contains(out, "A1") || !strings.Contains(out, "second log") || !strings.Contains(out, "\"user\": \"alice\"") || !strings.Contains(out, "\"unknown\"") {
		t.Fatal(out)
	}
	out = e.hsub("report", "show", "alice", "--last", "5")
	if !strings.Contains(out, "A1") || !strings.Contains(out, "A2") || strings.Index(out, "A1") > strings.Index(out, "A2") || strings.Contains(out, "B1") {
		t.Fatal(out)
	}
	out = e.hsub("report", "show", "--last", "1", "bob")
	if !strings.Contains(out, "B1") {
		t.Fatal(out)
	}
	for _, args := range [][]string{{"report", "show"}, {"report", "show", "nobody"}, {"report", "show", "alice", "--last", "0"}} {
		if _, err := e.try(args...); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}

func TestASNUpdateCommand(t *testing.T) {
	var gzTable []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(gzTable) }))
	defer srv.Close()
	f, _ := os.CreateTemp(t.TempDir(), "t")
	zw := gzip.NewWriter(f)
	_, _ = zw.Write([]byte("5.22.0.0\t5.22.255.255\t58224\tIR\tTCI\n"))
	zw.Close()
	f.Close()
	gzTable, _ = os.ReadFile(f.Name())
	e, data := reportEnv(t)
	out := e.hsub("asn-update", "--url", srv.URL)
	if !strings.Contains(out, "1 ranges") {
		t.Fatal(out)
	}
	if fi, err := os.Stat(filepath.Join(data, "ip2asn-combined.tsv.gz")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatal(fi, err)
	}
	gzTable = []byte("junk")
	if _, err := e.try("asn-update", "--url", srv.URL); err == nil {
		t.Fatal("junk accepted")
	}
}

func TestParseSince(t *testing.T) {
	for in, want := range map[string]time.Duration{"24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "90m": 90 * time.Minute, "0.5d": 12 * time.Hour} {
		if got, err := parseSince(in); err != nil || got != want {
			t.Errorf("%s: %v %v", in, got, err)
		}
	}
	for _, in := range []string{"", "d", "x", "0h", "-2d"} {
		if _, err := parseSince(in); err == nil {
			t.Errorf("accepted %q", in)
		}
	}
}
