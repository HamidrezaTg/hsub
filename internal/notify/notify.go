// Package notify sends short Telegram messages, optionally, for report flags.
//
// The config file (notify.conf, mode 0600, the same format hstun-ctl uses) has two lines:
//
//	TELEGRAM_TOKEN=<bot token>
//	TELEGRAM_CHAT_ID=<chat id>
//
// The token only ever travels inside the request URL to the Telegram API (Go's client, never a command line)
// and is removed from every error text. Tests point HSUB_TELEGRAM_API at a fake endpoint.
package notify

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Config is the contents of notify.conf.
type Config struct {
	Token  string
	ChatID string
}

var (
	tokenRe = regexp.MustCompile(`^[0-9]{3,20}:[A-Za-z0-9_-]{20,100}$`)
	chatRe  = regexp.MustCompile(`^-?[0-9]{1,20}$|^@[A-Za-z0-9_]{4,64}$`)
)

// Validate checks the shapes of the token and the chat id.
func (c Config) Validate() error {
	if !tokenRe.MatchString(c.Token) {
		return errors.New("the bot token does not look like a Telegram token (123456:ABC...)")
	}
	if !chatRe.MatchString(c.ChatID) {
		return errors.New("the chat id must be a number (negative for groups) or @channelname")
	}
	return nil
}

// Load reads notify.conf. A missing file is (nil, nil): notifications are off. A file that others can read is refused.
func Load(path string) (*Config, error) {
	st, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s must not be readable by others (chmod 0600)", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var c Config
	sc := bufio.NewScanner(io.LimitReader(f, 64<<10))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		switch strings.TrimSpace(k) {
		case "TELEGRAM_TOKEN":
			c.Token = v
		case "TELEGRAM_CHAT_ID":
			c.ChatID = v
		}
	}
	if c.Token == "" && c.ChatID == "" {
		return nil, nil
	}
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &c, sc.Err()
}

// Save writes notify.conf atomically with mode 0600.
func Save(path string, c Config) error {
	if err := c.Validate(); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".notify-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := fmt.Fprintf(f, "# Telegram notifications (hsub notify set); keep this file private\nTELEGRAM_TOKEN=%s\nTELEGRAM_CHAT_ID=%s\n", c.Token, c.ChatID); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// APIBase is the Telegram API root; HSUB_TELEGRAM_API replaces it (tests).
func APIBase() string {
	if v := os.Getenv("HSUB_TELEGRAM_API"); v != "" {
		return strings.TrimRight(v, "/")
	}
	return "https://api.telegram.org"
}

// Send posts text to the chat. Errors never contain the token.
func Send(ctx context.Context, c Config, text string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	form := url.Values{"chat_id": {c.ChatID}, "text": {text}, "disable_web_page_preview": {"true"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, APIBase()+"/bot"+c.Token+"/sendMessage", strings.NewReader(form.Encode()))
	if err != nil {
		return errors.New("could not build the Telegram request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the URL holds the token
		}
		return fmt.Errorf("telegram: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var r struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	_ = json.Unmarshal(b, &r)
	if resp.StatusCode != http.StatusOK || !r.OK {
		d := r.Description
		if d == "" {
			d = resp.Status
		}
		return fmt.Errorf("telegram refused the message: %s", strings.ReplaceAll(d, c.Token, "<token>"))
	}
	return nil
}

// Dedupe remembers which problems were sent on which day (a small JSON file).
type Dedupe struct {
	path string
	seen map[string]string
}

var digits = regexp.MustCompile(`[0-9]+`)

// Key makes a problem comparable across runs: the numbers (counts, times, percentages) are dropped.
func Key(user, problem string) string { return user + "|" + digits.ReplaceAllString(problem, "#") }

// LoadDedupe reads the state file (missing or damaged: empty) and drops entries older than a week.
func LoadDedupe(path string, now time.Time) *Dedupe {
	d := &Dedupe{path: path, seen: map[string]string{}}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &d.seen)
	}
	cut := now.AddDate(0, 0, -7).Format("2006-01-02")
	for k, v := range d.seen {
		if v < cut {
			delete(d.seen, k)
		}
	}
	return d
}

// Fresh reports whether key was not sent today and marks it as sent.
func (d *Dedupe) Fresh(key string, now time.Time) bool {
	day := now.Format("2006-01-02")
	if d.seen[key] == day {
		return false
	}
	d.seen[key] = day
	return true
}

// Save writes the state file (0600).
func (d *Dedupe) Save() error {
	b, err := json.Marshal(d.seen)
	if err != nil {
		return err
	}
	tmp := d.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, d.path)
}
