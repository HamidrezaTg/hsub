package reports

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidate(t *testing.T) {
	good := []string{
		`{"v":1}`,
		`{"v":1,"app":"0.10.0","net":"wifi","since":1,"until":2,"future":{"x":[1,2]},"paths":[{"key":"k","connects":3,"fails":1,"errors":{"tls":1},"edges":[{"ip":"1.2.3.4","verified":"scan","at":5}]}]}`,
		`  {"v":1,"networks":[{"net":"cell","asn":58224,"paths":["k"]}],"battery_restricted":true,"android_sdk":34}`,
	}
	for _, g := range good {
		if err := Validate([]byte(g)); err != nil {
			t.Errorf("rejected %s: %v", g, err)
		}
	}
	bad := map[string]string{
		"empty":        ``,
		"array":        `[{"v":1}]`,
		"no version":   `{"app":"x"}`,
		"version 2":    `{"v":2}`,
		"string ver":   `{"v":"1"}`,
		"float ver":    `{"v":1.5}`,
		"bad json":     `{"v":1,`,
		"trailing":     `{"v":1} x`,
		"net":          `{"v":1,"net":"satellite"}`,
		"type":         `{"v":1,"paths":"no"}`,
		"negative":     `{"v":1,"paths":[{"connects":-1}]}`,
		"stack":        `{"v":1,"crashes":[{"stack":"` + strings.Repeat("a", MaxStack+1) + `"}]}`,
		"logs":         `{"v":1,"logs":[` + strings.TrimSuffix(strings.Repeat(`"l",`, MaxLogs+1), ",") + `]}`,
		"paths":        `{"v":1,"paths":[` + strings.TrimSuffix(strings.Repeat(`{},`, MaxPaths+1), ",") + `]}`,
		"network type": `{"v":1,"networks":[{"asn":"x"}]}`,
		"long name":    `{"v":1,"paths":[{"name":"` + strings.Repeat("n", 600) + `"}]}`,
	}
	for n, b := range bad {
		if err := Validate([]byte(b)); err == nil {
			t.Errorf("%s accepted", n)
		}
	}
}

func TestAnnotateKeepsUnknownAndOverwritesServerFields(t *testing.T) {
	out, err := Annotate([]byte("{\"v\":1,\n \"user\":\"mallory\",\"received\":1,\"extra\":{\"a\":[1]}}"), 99, "alice", "abcd")
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(string(out), "\n") {
		t.Fatal("not one line")
	}
	var m map[string]any
	_ = json.Unmarshal(out, &m)
	if m["user"] != "alice" || m["received"] != float64(99) || m["ip_hash"] != "abcd" || m["extra"] == nil {
		t.Fatalf("%v", m)
	}
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func line(t *testing.T, user string, at time.Time) []byte {
	b, err := Annotate([]byte(`{"v":1,"app":"0.10.0"}`), at.Unix(), user, "h")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func names(t *testing.T, dir string) []string {
	ents, err := os.ReadDir(filepath.Join(dir, "reports"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

func TestStoreRotationAndPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	c := &clock{time.Date(2026, 12, 1, 23, 59, 0, 0, time.UTC)}
	s := NewStore(dir, 30, 10, c.now)
	if err := s.Append(line(t, "alice", c.t)); err != nil {
		t.Fatal(err)
	}
	c.t = c.t.Add(2 * time.Minute) // past midnight UTC
	if err := s.Append(line(t, "alice", c.t)); err != nil {
		t.Fatal(err)
	}
	if got := names(t, dir); len(got) != 2 || got[0] != "2026-12-01.jsonl" || got[1] != "2026-12-02.jsonl" {
		t.Fatalf("%v", got)
	}
	for p, want := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, "reports"): 0o700,
		filepath.Join(dir, "reports", "2026-12-01.jsonl"): 0o600} {
		fi, err := os.Stat(p)
		if err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v %v", p, fi, err)
		}
	}
	rs, err := Load(dir, time.Time{}, "")
	if err != nil || len(rs) != 2 {
		t.Fatalf("%v %v", rs, err)
	}
}

func TestStoreRetention(t *testing.T) {
	dir := t.TempDir()
	c := &clock{time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	s := NewStore(dir, 3, 10, c.now)
	rd := filepath.Join(dir, "reports")
	_ = os.MkdirAll(rd, 0o700)
	for _, n := range []string{"2026-12-01.jsonl", "2026-12-06.jsonl", "2026-12-07.jsonl", "2026-12-09.jsonl", "notes.txt", "x.jsonl"} {
		_ = os.WriteFile(filepath.Join(rd, n), []byte("{}\n"), 0o600)
	}
	if err := s.Append(line(t, "a", c.t)); err != nil {
		t.Fatal(err)
	}
	// keep today-3 = 12-07 and newer; foreign files are untouched
	want := "2026-12-07.jsonl 2026-12-09.jsonl 2026-12-10.jsonl notes.txt x.jsonl"
	if got := strings.Join(names(t, dir), " "); got != want {
		t.Fatalf("got %s", got)
	}
}

func TestStoreSizeCap(t *testing.T) {
	dir := t.TempDir()
	c := &clock{time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	s := NewStore(dir, 30, 1, c.now) // 1 MiB
	rd := filepath.Join(dir, "reports")
	_ = os.MkdirAll(rd, 0o700)
	blob := make([]byte, 600<<10)
	for _, n := range []string{"2026-12-07.jsonl", "2026-12-08.jsonl", "2026-12-09.jsonl"} {
		_ = os.WriteFile(filepath.Join(rd, n), blob, 0o600)
	}
	if err := s.Append(line(t, "a", c.t)); err != nil {
		t.Fatal(err)
	}
	// 3 x 600 KiB over 1 MiB: oldest days go until it fits (only 12-09 + today remain)
	if got := strings.Join(names(t, dir), " "); got != "2026-12-09.jsonl 2026-12-10.jsonl" {
		t.Fatalf("got %s", got)
	}
	// today's file alone at the cap: the report is refused, nothing else is deleted
	_ = os.WriteFile(filepath.Join(rd, "2026-12-10.jsonl"), make([]byte, 1<<20), 0o600)
	if err := s.Append(line(t, "a", c.t)); err != ErrFull {
		t.Fatalf("got %v", err)
	}
}

func TestIPHashStableSaltedAndPrivate(t *testing.T) {
	d1, d2 := t.TempDir(), t.TempDir()
	a, b := NewStore(d1, 30, 1, nil), NewStore(d1, 30, 1, nil)
	h1, err := a.IPHash("203.0.113.7")
	if err != nil {
		t.Fatal(err)
	}
	h1b, _ := b.IPHash("203.0.113.7") // second process, same salt file
	h2, _ := NewStore(d2, 30, 1, nil).IPHash("203.0.113.7")
	h3, _ := a.IPHash("203.0.113.8")
	if h1 != h1b || h1 == h2 || h1 == h3 || len(h1) != 16 || strings.Contains(h1, "203") {
		t.Fatal(h1, h1b, h2, h3)
	}
	fi, err := os.Stat(filepath.Join(d1, "report-salt"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatal(fi, err)
	}
}

func TestLoadFiltersAndSkipsGarbage(t *testing.T) {
	dir := t.TempDir()
	c := &clock{time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	s := NewStore(dir, 30, 10, c.now)
	_ = s.Append(line(t, "alice", c.t.Add(-48*time.Hour)))
	_ = s.Append(line(t, "bob", c.t.Add(-time.Hour)))
	_ = s.Append(line(t, "alice", c.t))
	f, _ := os.OpenFile(filepath.Join(dir, "reports", "2026-12-10.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString("not json\n{\"v\":2}\n")
	f.Close()
	all, _ := Load(dir, time.Time{}, "")
	if len(all) != 3 {
		t.Fatalf("%d", len(all))
	}
	rs, _ := Load(dir, c.t.Add(-24*time.Hour), "")
	if len(rs) != 2 {
		t.Fatalf("since: %d", len(rs))
	}
	rs, _ = Load(dir, time.Time{}, "alice")
	if len(rs) != 2 || rs[0].User != "alice" || len(rs[0].Raw) == 0 {
		t.Fatalf("user: %v", rs)
	}
	if rs, err := Load(filepath.Join(dir, "missing"), time.Time{}, ""); err != nil || len(rs) != 0 {
		t.Fatal(rs, err)
	}
}
