package asn

import (
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const table = `# comment
1.0.0.0	1.0.0.255	13335	US	CLOUDFLARENET
1.0.1.0	1.0.3.255	0	None	Not routed
5.22.0.0	5.22.255.255	58224	IR	TCI Iran Telecommunication Company
5.23.0.0	5.23.0.10	58224	IR	TCI Iran Telecommunication Company
2001:db8::	2001:db8:ffff:ffff:ffff:ffff:ffff:ffff	64500	ZZ	Example Net
2606:4700::	2606:4700:ffff:ffff:ffff:ffff:ffff:ffff	13335	US	CLOUDFLARENET
`

func TestLookup(t *testing.T) {
	// unsorted input is accepted
	lines := strings.Split(strings.TrimSpace(table), "\n")
	lines[1], lines[4] = lines[4], lines[1]
	d, err := Parse(strings.NewReader(strings.Join(lines, "\n")))
	if err != nil {
		t.Fatal(err)
	}
	if d.Len() != 5 {
		t.Fatalf("ranges %d (AS 0 must be dropped)", d.Len())
	}
	for _, tc := range []struct {
		ip  string
		asn uint32
		org string
		cc  string
	}{
		{"1.0.0.0", 13335, "CLOUDFLARENET", "US"},
		{"1.0.0.255", 13335, "CLOUDFLARENET", "US"},
		{"5.22.7.7", 58224, "TCI Iran Telecommunication Company", "IR"},
		{"5.23.0.10", 58224, "TCI Iran Telecommunication Company", "IR"},
		{"::ffff:5.22.7.7", 58224, "TCI Iran Telecommunication Company", "IR"},
		{"2001:db8::1", 64500, "Example Net", "ZZ"},
		{"2606:4700:1::5", 13335, "CLOUDFLARENET", "US"},
	} {
		got, ok := d.Lookup(netip.MustParseAddr(tc.ip))
		if !ok || got.ASN != tc.asn || got.Org != tc.org || got.CC != tc.cc {
			t.Errorf("%s: %+v %v", tc.ip, got, ok)
		}
	}
	for _, ip := range []string{"0.255.255.255", "1.0.1.1", "5.23.0.11", "9.9.9.9", "2001:db7::1", "2001:db9::", "::1"} {
		if got, ok := d.Lookup(netip.MustParseAddr(ip)); ok {
			t.Errorf("%s: unexpected %+v", ip, got)
		}
	}
	var nilDB *DB
	if _, ok := nilDB.Lookup(netip.MustParseAddr("1.0.0.1")); ok {
		t.Error("nil DB answered")
	}
	if _, ok := d.Lookup(netip.Addr{}); ok {
		t.Error("invalid address answered")
	}
}

func TestParseGzipAndErrors(t *testing.T) {
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	_, _ = zw.Write([]byte(table))
	zw.Close()
	d, err := Parse(&b)
	if err != nil || d.Len() != 5 {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "# only a comment\n", "1.0.0.0\t1.0.0.255\tx\tUS\tA\n", "1.0.0.0\t::1\t5\tUS\tA\n", "garbage\n", "1.0.0.0\t1.0.0.1\t5\n"} {
		if _, err := Parse(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, err := Parse(strings.NewReader("\x1f\x8b not gzip")); err == nil {
		t.Error("accepted broken gzip")
	}
}

func TestDownload(t *testing.T) {
	var body []byte
	status := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != 200 {
			http.Error(w, "no", status)
			return
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "data", "ip2asn.tsv.gz")
	var gzb bytes.Buffer
	zw := gzip.NewWriter(&gzb)
	_, _ = zw.Write([]byte(table))
	zw.Close()
	body = gzb.Bytes()
	n, err := Download(context.Background(), srv.URL, dest)
	if err != nil || n != 5 {
		t.Fatal(n, err)
	}
	if fi, err := os.Stat(dest); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatal(fi, err)
	}
	if db, err := Load(dest); err != nil || db.Len() != 5 {
		t.Fatal(err)
	}
	// failures leave the good table in place and no temp files behind
	for name, f := range map[string]func(){
		"http error": func() { status = 500 },
		"junk":       func() { status = 200; body = []byte("<html>blocked</html>") },
		"truncated":  func() { body = gzb.Bytes()[:gzb.Len()/2] },
		"too big":    func() { body = make([]byte, MaxDownload+10) },
	} {
		f()
		if _, err := Download(context.Background(), srv.URL, dest); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if db, err := Load(dest); err != nil || db.Len() != 5 {
			t.Fatalf("%s: old table damaged: %v", name, err)
		}
		if ents, _ := os.ReadDir(filepath.Dir(dest)); len(ents) != 1 {
			t.Fatalf("%s: leftovers %v", name, ents)
		}
	}
}
