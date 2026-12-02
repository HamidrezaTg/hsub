package reports

import (
	"bufio"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const dayFmt = "2006-01-02"

// ErrFull means today's file alone already reaches the size cap.
var ErrFull = errors.New("report storage is full")

// Store keeps reports as JSON lines in <data_dir>/reports/YYYY-MM-DD.jsonl (UTC days).
type Store struct {
	data     string
	dir      string
	days     int
	maxBytes int64
	now      func() time.Time

	mu   sync.Mutex
	salt []byte
}

// NewStore returns a store; nothing is created until the first Append.
func NewStore(dataDir string, days, maxMB int, now func() time.Time) *Store {
	if now == nil {
		now = time.Now
	}
	return &Store{data: dataDir, dir: filepath.Join(dataDir, "reports"), days: days, maxBytes: int64(maxMB) << 20, now: now}
}

func (s *Store) ensureDirs() error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	for _, d := range []string{s.data, s.dir} {
		if err := os.Chmod(d, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// IPHash is a keyed hash of an address with the install's random salt (created on first use), short enough to be
// useless for anything but spotting one source sending a lot.
func (s *Store) IPHash(ip string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.salt == nil {
		p := filepath.Join(s.data, "report-salt")
		b, err := os.ReadFile(p)
		if err != nil || len(b) < 16 {
			if err := s.ensureDirs(); err != nil {
				return "", err
			}
			b = make([]byte, 32)
			if _, err := rand.Read(b); err != nil {
				return "", err
			}
			if err := os.WriteFile(p, b, 0o600); err != nil {
				return "", err
			}
		}
		s.salt = b
	}
	m := hmac.New(sha256.New, s.salt)
	m.Write([]byte(ip))
	return hex.EncodeToString(m.Sum(nil)[:8]), nil
}

// Append adds one line (no newline inside) to the file of the current day, then applies retention.
func (s *Store) Append(line []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureDirs(); err != nil {
		return err
	}
	now := s.now().UTC()
	if err := s.pruneLocked(now); err != nil {
		return err
	}
	name := filepath.Join(s.dir, now.Format(dayFmt)+".jsonl")
	if fi, err := os.Stat(name); err == nil && fi.Size()+int64(len(line))+1 > s.maxBytes {
		return ErrFull
	}
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(append([]byte(nil), line...), '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Prune applies the retention rules now.
func (s *Store) Prune() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pruneLocked(s.now().UTC())
}

type dayFile struct {
	day  time.Time
	path string
	size int64
}

func listDays(dir string) ([]dayFile, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []dayFile
	for _, e := range ents {
		n, ok := strings.CutSuffix(e.Name(), ".jsonl")
		if !ok || e.IsDir() {
			continue
		}
		d, err := time.Parse(dayFmt, n)
		if err != nil {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, dayFile{d, filepath.Join(dir, e.Name()), fi.Size()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].day.Before(out[j].day) })
	return out, nil
}

func (s *Store) pruneLocked(now time.Time) error {
	files, err := listDays(s.dir)
	if err != nil {
		return err
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	cut := today.AddDate(0, 0, -s.days)
	var keep []dayFile
	var total int64
	for _, f := range files {
		if f.day.Before(cut) {
			if err := os.Remove(f.path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			continue
		}
		keep = append(keep, f)
		total += f.size
	}
	// over the cap: oldest days first, but the newest file is never deleted here (Append refuses to grow it)
	for i := 0; total > s.maxBytes && i < len(keep)-1; i++ {
		if err := os.Remove(keep[i].path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		total -= keep[i].size
	}
	return nil
}

// Load reads the reports received at or after since (zero: all), oldest first, optionally of one user.
// Lines that do not parse are skipped.
func Load(dataDir string, since time.Time, user string) ([]Report, error) {
	dir := filepath.Join(dataDir, "reports")
	files, err := listDays(dir)
	if err != nil {
		return nil, err
	}
	var out []Report
	for _, f := range files {
		if !since.IsZero() && f.day.AddDate(0, 0, 1).Before(since.UTC()) {
			continue
		}
		fh, err := os.Open(f.path)
		if err != nil {
			return nil, err
		}
		br := bufio.NewReaderSize(fh, 64<<10)
		for {
			line, err := br.ReadBytes('\n')
			if len(strings.TrimSpace(string(line))) > 0 {
				var r Report
				if json.Unmarshal(line, &r) == nil && r.V == 1 && (user == "" || r.User == user) &&
					(since.IsZero() || r.Received >= since.Unix()) {
					r.Raw = append(json.RawMessage(nil), line...)
					out = append(out, r)
				}
			}
			if err != nil {
				if err != io.EOF {
					fh.Close()
					return nil, fmt.Errorf("%s: %w", f.path, err)
				}
				break
			}
		}
		fh.Close()
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Received < out[j].Received })
	return out, nil
}
