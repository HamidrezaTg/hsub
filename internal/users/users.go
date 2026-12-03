// Package users holds the users file: who may fetch which subscription.
//
// The file is JSON, mode 0600, replaced atomically (temp file + rename). The CLI changes it under an
// flock; the server only reads it and re-reads it when its modification time or size changes.
package users

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"hsub/internal/hline"
)

// HLine is one hstun share line of a user.
type HLine struct {
	Name string `json:"name"`
	Line string `json:"line"`
}

// UsageRec is what one exit reported about the user (hstun-ctl user usage NAME --json, stored by
// hsub user set-usage): bytes of the current quota period, the quota, the key's expiry. hsub never
// asks an exit itself.
type UsageRec struct {
	Exit    string `json:"exit"`
	Up      int64  `json:"up"`
	Down    int64  `json:"down"`
	Quota   int64  `json:"quota,omitempty"`  // bytes; 0 = no quota on that exit
	Expire  int64  `json:"expire,omitempty"` // Unix seconds; 0 = never
	Updated int64  `json:"updated"`          // Unix seconds, when the exit measured it
}

// User is one subscriber.
type User struct {
	Name          string     `json:"name"`
	Token         string     `json:"token"`
	Upstreams     []string   `json:"upstreams,omitempty"`
	JSONUpstreams []string   `json:"json_upstreams,omitempty"`
	HStun         []HLine    `json:"hstun,omitempty"`
	Title         string     `json:"title,omitempty"`
	Interval      int        `json:"interval,omitempty"`
	Total         int64      `json:"total,omitempty"` // bytes, used when no upstream gives Subscription-Userinfo
	Expire        int64      `json:"expire,omitempty"`
	Enabled       bool       `json:"enabled"`
	Created       time.Time  `json:"created"`
	XUISubID      string     `json:"xui_sub_id,omitempty"`
	Usage         []UsageRec `json:"usage,omitempty"`         // one record per exit, from hsub user set-usage
	SyncDisabled  bool       `json:"sync_disabled,omitempty"` // disabled by hsub sync, so sync may enable it again
}

// File is the on-disk document.
type File struct {
	Users []User `json:"users"`
}

var nameRe = regexp.MustCompile(`^[A-Za-z0-9._@+-]{1,64}$`)

// ValidName reports whether s is an acceptable user name.
func ValidName(s string) bool { return nameRe.MatchString(s) }

// NewToken returns 32 random URL-safe characters (192 bits).
func NewToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ValidUpstream checks that s is an http(s) URL with a host.
func ValidUpstream(s string) error {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("upstream %q must be an http:// or https:// URL", s)
	}
	return nil
}

// Validate checks the whole file.
func (f *File) Validate() error {
	names, tokens := map[string]bool{}, map[string]bool{}
	for i := range f.Users {
		u := &f.Users[i]
		if !ValidName(u.Name) {
			return fmt.Errorf("user %q: name must be 1-64 of A-Z a-z 0-9 . _ @ + -", u.Name)
		}
		if names[u.Name] {
			return fmt.Errorf("user %q appears twice", u.Name)
		}
		names[u.Name] = true
		if len(u.Token) < 22 {
			return fmt.Errorf("user %q: token shorter than 22 characters", u.Name)
		}
		if tokens[u.Token] {
			return fmt.Errorf("user %q: token is shared with another user", u.Name)
		}
		tokens[u.Token] = true
		for _, s := range append(append([]string{}, u.Upstreams...), u.JSONUpstreams...) {
			if err := ValidUpstream(s); err != nil {
				return fmt.Errorf("user %q: %w", u.Name, err)
			}
		}
		for _, h := range u.HStun {
			if _, err := hline.Parse(h.Line); err != nil {
				return fmt.Errorf("user %q: hstun line %q: %w", u.Name, h.Name, err)
			}
		}
	}
	return nil
}

// Find returns the user with that name.
func (f *File) Find(name string) *User {
	for i := range f.Users {
		if f.Users[i].Name == name {
			return &f.Users[i]
		}
	}
	return nil
}

// Lookup finds a user by token. It compares against every user without stopping early, so the time
// does not depend on which prefix matched.
func (f *File) Lookup(token string) *User {
	var hit *User
	for i := range f.Users {
		u := &f.Users[i]
		if subtle.ConstantTimeCompare([]byte(u.Token), []byte(token)) == 1 {
			hit = u
		}
	}
	return hit
}

// Sort orders users by name (stable listing).
func (f *File) Sort() {
	sort.Slice(f.Users, func(i, j int) bool { return f.Users[i].Name < f.Users[j].Name })
}

// Parse decodes and validates users file content.
func Parse(b []byte) (*File, error) {
	var f File
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("users file: %w", err)
	}
	return &f, f.Validate()
}

// Read loads the users file; a missing file is an empty one.
func Read(path string) (*File, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &File{}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return &File{}, nil
	}
	return Parse(b)
}

// Write replaces the file atomically with mode 0600.
func Write(path string, f *File) error {
	if err := f.Validate(); err != nil {
		return err
	}
	f.Sort()
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".users-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(name)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	ok = true
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// Update runs fn on the current file under an exclusive lock and writes the result.
func Update(path string, fn func(*File) error) error {
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer func() { _ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN) }()
	f, err := Read(path)
	if err != nil {
		return err
	}
	if err := fn(f); err != nil {
		return err
	}
	return Write(path, f)
}

// Stamp identifies a version of the file for change detection.
type Stamp struct {
	MTime time.Time
	Size  int64
	Exist bool
}

// StatStamp returns the stamp of path.
func StatStamp(path string) Stamp {
	st, err := os.Stat(path)
	if err != nil {
		return Stamp{}
	}
	return Stamp{MTime: st.ModTime(), Size: st.Size(), Exist: true}
}

// CheckMode returns a warning when the file is readable by group or others.
func CheckMode(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return ""
	}
	if st.Mode().Perm()&0o077 != 0 {
		return fmt.Sprintf("%s has mode %04o; it holds secrets, use chmod 600", path, st.Mode().Perm())
	}
	return ""
}

// SumUsage adds the records that are not older than maxAge (0 = no limit) into the numbers of
// Subscription-Userinfo: upload and download are summed over the exits, total is the sum of the
// quotas that exist, expire is the earliest expiry (the first exit to stop working). ok is false when
// no record is fresh enough.
func SumUsage(recs []UsageRec, now time.Time, maxAge time.Duration) (up, down, total, expire int64, ok bool) {
	for _, r := range recs {
		if maxAge > 0 && now.Sub(time.Unix(r.Updated, 0)) > maxAge {
			continue
		}
		ok = true
		up += r.Up
		down += r.Down
		total += r.Quota
		if r.Expire > 0 && (expire == 0 || r.Expire < expire) {
			expire = r.Expire
		}
	}
	return
}

// SetUsage stores r as the user's record for r.Exit (replacing the old one).
func (u *User) SetUsage(r UsageRec) {
	for i := range u.Usage {
		if u.Usage[i].Exit == r.Exit {
			u.Usage[i] = r
			return
		}
	}
	u.Usage = append(u.Usage, r)
	sort.Slice(u.Usage, func(i, j int) bool { return u.Usage[i].Exit < u.Usage[j].Exit })
}
