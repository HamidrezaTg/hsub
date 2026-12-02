package users

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func mk(t *testing.T, name string) User {
	tok, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	return User{Name: name, Token: tok, Enabled: true, Created: time.Now().UTC()}
}

func TestTokenAndLookup(t *testing.T) {
	a, b := mk(t, "a"), mk(t, "b")
	if len(a.Token) < 22 || a.Token == b.Token {
		t.Fatal("weak tokens")
	}
	f := &File{Users: []User{a, b}}
	if u := f.Lookup(b.Token); u == nil || u.Name != "b" {
		t.Fatal("lookup b")
	}
	for _, bad := range []string{"", a.Token[:10], a.Token + "x", "zzz"} {
		if f.Lookup(bad) != nil {
			t.Fatalf("matched %q", bad)
		}
	}
}

func TestWriteAtomic0600AndReload(t *testing.T) {
	p := filepath.Join(t.TempDir(), "users.json")
	if err := Update(p, func(f *File) error { f.Users = append(f.Users, mk(t, "x")); return nil }); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(p)
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	s1 := StatStamp(p)
	time.Sleep(10 * time.Millisecond)
	if err := Update(p, func(f *File) error { f.Users = append(f.Users, mk(t, "y")); return nil }); err != nil {
		t.Fatal(err)
	}
	if s1 == StatStamp(p) {
		t.Fatal("stamp did not change")
	}
	f, err := Read(p)
	if err != nil || len(f.Users) != 2 {
		t.Fatal(err, f)
	}
	if m, _ := filepath.Glob(filepath.Join(filepath.Dir(p), ".users-*")); len(m) != 0 {
		t.Fatalf("temp files left: %v", m)
	}
}

func TestValidateRejects(t *testing.T) {
	u := mk(t, "a")
	bad := []File{
		{Users: []User{{Name: "a b", Token: u.Token}}},
		{Users: []User{{Name: "a", Token: "short"}}},
		{Users: []User{u, u}},
		{Users: []User{{Name: "a", Token: u.Token, Upstreams: []string{"ftp://x"}}}},
	}
	for i, f := range bad {
		if f.Validate() == nil {
			t.Errorf("case %d accepted", i)
		}
	}
	if _, err := Parse([]byte(`{"users":[],"bogus":1}`)); err == nil {
		t.Error("unknown field accepted")
	}
}

func TestSumUsage(t *testing.T) {
	now := time.Unix(2000000000, 0)
	recs := []UsageRec{
		{Exit: "a", Up: 1, Down: 2, Quota: 100, Expire: 300, Updated: now.Unix()},
		{Exit: "b", Up: 10, Down: 20, Quota: 0, Expire: 200, Updated: now.Unix() - 60},
		{Exit: "old", Up: 999, Down: 999, Quota: 999, Updated: now.Unix() - 7200},
	}
	up, down, total, exp, ok := SumUsage(recs, now, time.Hour)
	if !ok || up != 11 || down != 22 || total != 100 || exp != 200 {
		t.Fatal(up, down, total, exp, ok)
	}
	if _, _, _, _, ok := SumUsage(recs[2:], now, time.Hour); ok {
		t.Fatal("stale only must not count")
	}
	if up, _, _, _, _ := SumUsage(recs, now, 0); up != 1010 {
		t.Fatal("maxAge 0 means no limit", up)
	}
	var u User
	u.SetUsage(recs[1])
	u.SetUsage(UsageRec{Exit: "b", Up: 5})
	if len(u.Usage) != 1 || u.Usage[0].Up != 5 {
		t.Fatal(u.Usage)
	}
}
