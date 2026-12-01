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
