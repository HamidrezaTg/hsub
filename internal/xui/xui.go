// Package xui reads clients from a 3x-ui panel and keeps the hsub users file in step with them.
//
// Only the panel's own API is used: POST /login, then GET /panel/api/inbounds/list. A client's
// subscription id (subId) and e-mail live inside the inbound's "settings" JSON string.
package xui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"hsub/internal/users"
)

const maxResponse = 16 << 20

// Client talks to one panel.
type Client struct {
	base string
	user string
	pass string
	hc   *http.Client
}

// New returns a client for panelURL (scheme, host, port and the panel's web base path, no trailing slash needed).
// hc may be nil.
func New(panelURL, user, pass string, hc *http.Client) (*Client, error) {
	u, err := url.Parse(panelURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, errors.New("panel_url must be an http(s) URL")
	}
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	jar, _ := cookiejar.New(nil)
	c := *hc
	c.Jar = jar
	return &Client{base: strings.TrimRight(panelURL, "/"), user: user, pass: pass, hc: &c}, nil
}

// ReadCredentials reads "user\npassword" from a file that must not be readable by group or others.
func ReadCredentials(path string) (user, pass string, err error) {
	st, err := os.Stat(path)
	if err != nil {
		return "", "", err
	}
	if st.Mode().Perm()&0o077 != 0 {
		return "", "", fmt.Errorf("%s has mode %04o: it holds the panel password, use chmod 600", path, st.Mode().Perm())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	lines := strings.Split(strings.TrimRight(string(b), "\r\n"), "\n")
	if len(lines) < 2 || strings.TrimSpace(lines[0]) == "" || lines[1] == "" {
		return "", "", fmt.Errorf("%s: expected the user name on line 1 and the password on line 2", path)
	}
	return strings.TrimSpace(lines[0]), strings.TrimRight(lines[1], "\r"), nil
}

type envelope struct {
	Success bool            `json:"success"`
	Msg     string          `json:"msg"`
	Obj     json.RawMessage `json:"obj"`
}

func (c *Client) do(req *http.Request) (*envelope, error) {
	resp, err := c.hc.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			return nil, fmt.Errorf("panel request failed: %v", ue.Err)
		}
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxResponse {
		return nil, errors.New("panel response too large")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("panel answered %d for %s", resp.StatusCode, req.URL.Path)
	}
	var e envelope
	if err := json.Unmarshal(b, &e); err != nil {
		return nil, fmt.Errorf("panel answer is not JSON (wrong panel_url or base path?): %w", err)
	}
	return &e, nil
}

// Login opens a session.
func (c *Client) Login(ctx context.Context) error {
	form := url.Values{"username": {c.user}, "password": {c.pass}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/login", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	e, err := c.do(req)
	if err != nil {
		return err
	}
	if !e.Success {
		return errors.New("panel login refused (user name or password wrong)")
	}
	return nil
}

// Inbound is the part of a panel inbound hsub needs.
type Inbound struct {
	ID       int    `json:"id"`
	Remark   string `json:"remark"`
	Enable   bool   `json:"enable"`
	Settings string `json:"settings"`
}

// PanelClient is one client of an inbound.
type PanelClient struct {
	Email  string
	SubID  string
	Enable bool
}

// Inbounds lists the inbounds (call Login first).
func (c *Client) Inbounds(ctx context.Context) ([]Inbound, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/panel/api/inbounds/list", nil)
	if err != nil {
		return nil, err
	}
	e, err := c.do(req)
	if err != nil {
		return nil, err
	}
	if !e.Success {
		return nil, fmt.Errorf("panel refused the inbound list: %s", e.Msg)
	}
	var in []Inbound
	if err := json.Unmarshal(e.Obj, &in); err != nil {
		return nil, fmt.Errorf("inbound list: %w", err)
	}
	return in, nil
}

// Clients extracts the clients out of the inbounds' settings strings. A client of a disabled inbound counts
// as disabled.
func Clients(in []Inbound) ([]PanelClient, error) {
	var out []PanelClient
	for _, ib := range in {
		if strings.TrimSpace(ib.Settings) == "" {
			continue
		}
		var s struct {
			Clients []struct {
				Email  string `json:"email"`
				SubID  string `json:"subId"`
				Enable *bool  `json:"enable"`
			} `json:"clients"`
		}
		if err := json.Unmarshal([]byte(ib.Settings), &s); err != nil {
			return nil, fmt.Errorf("inbound %d: settings are not JSON: %w", ib.ID, err)
		}
		for _, c := range s.Clients {
			en := ib.Enable && (c.Enable == nil || *c.Enable)
			out = append(out, PanelClient{Email: c.Email, SubID: c.SubID, Enable: en})
		}
	}
	return out, nil
}

// FetchClients logs in and returns every client.
func (c *Client) FetchClients(ctx context.Context) ([]PanelClient, error) {
	if err := c.Login(ctx); err != nil {
		return nil, err
	}
	in, err := c.Inbounds(ctx)
	if err != nil {
		return nil, err
	}
	return Clients(in)
}

// Options for Sync.
type Options struct {
	SubBase        string // https://panel.example.com:2096/sub
	SubJSONBase    string // optional
	DisableMissing bool
	Now            func() time.Time
}

// Report says what Sync changed.
type Report struct {
	Added, Updated, Disabled, Enabled []string
}

// Empty reports whether nothing changed.
func (r Report) Empty() bool {
	return len(r.Added)+len(r.Updated)+len(r.Disabled)+len(r.Enabled) == 0
}

func cleanName(email, subID string) string {
	var b strings.Builder
	for _, r := range email {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._@+-", r) {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	s := b.String()
	if len(s) > 64 {
		s = s[:64]
	}
	if strings.Trim(s, "_") == "" {
		s = "user-" + short(subID)
	}
	return s
}

func short(s string) string {
	if len(s) > 6 {
		return s[:6]
	}
	return s
}

func subURL(base, id string) string { return strings.TrimRight(base, "/") + "/" + url.PathEscape(id) }

// setManaged replaces the upstream that was made from base for this subId (same prefix, or the same path on
// another host after the panel moved), or adds it in front.
func setManaged(list []string, base, id, want string) ([]string, bool) {
	prefix := strings.TrimRight(base, "/") + "/"
	wantPath := ""
	if bu, err := url.Parse(want); err == nil {
		wantPath = bu.Path
	}
	for i, x := range list {
		same := strings.HasPrefix(x, prefix)
		if xu, err := url.Parse(x); err == nil && wantPath != "" && xu.Path == wantPath {
			same = true
		}
		if !same {
			continue
		}
		if x == want {
			return list, false
		}
		list = append([]string{}, list...)
		list[i] = want
		return list, true
	}
	return append([]string{want}, list...), true
}

// Sync updates f in place: a user per subId, upstream <sub_base>/<subId>. Tokens, hstun lines, titles and
// other upstreams of existing users are never touched.
func Sync(f *users.File, clients []PanelClient, o Options) (Report, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if err := users.ValidUpstream(o.SubBase + "/x"); err != nil {
		return Report{}, fmt.Errorf("sub_base: %w", err)
	}
	type group struct {
		emails  []string
		anyOn   bool
		present bool
	}
	groups := map[string]*group{}
	var order []string
	for _, c := range clients {
		if c.SubID == "" {
			continue
		}
		g := groups[c.SubID]
		if g == nil {
			g = &group{}
			groups[c.SubID] = g
			order = append(order, c.SubID)
		}
		if c.Email != "" {
			g.emails = append(g.emails, c.Email)
		}
		g.anyOn = g.anyOn || c.Enable
	}
	sort.Strings(order)
	var rep Report
	bySub := map[string]*users.User{}
	for i := range f.Users {
		if id := f.Users[i].XUISubID; id != "" {
			bySub[id] = &f.Users[i]
		}
	}
	for _, id := range order {
		g := groups[id]
		sort.Strings(g.emails)
		want := subURL(o.SubBase, id)
		wantJSON := ""
		if o.SubJSONBase != "" {
			wantJSON = subURL(o.SubJSONBase, id)
		}
		u := bySub[id]
		if u == nil {
			email := ""
			if len(g.emails) > 0 {
				email = g.emails[0]
			}
			name := cleanName(email, id)
			if f.Find(name) != nil {
				name = cleanName(email, id)
				if len(name) > 57 {
					name = name[:57]
				}
				name += "-" + short(id)
			}
			if f.Find(name) != nil {
				return rep, fmt.Errorf("cannot name the user for subId %s: %q is taken", short(id), name)
			}
			tok, err := users.NewToken()
			if err != nil {
				return rep, err
			}
			nu := users.User{Name: name, Token: tok, Upstreams: []string{want}, Enabled: g.anyOn, SyncDisabled: !g.anyOn,
				Created: o.Now().UTC(), XUISubID: id}
			if wantJSON != "" {
				nu.JSONUpstreams = []string{wantJSON}
			}
			f.Users = append(f.Users, nu)
			rep.Added = append(rep.Added, name)
			continue
		}
		changed := false
		var c bool
		if u.Upstreams, c = setManaged(u.Upstreams, o.SubBase, id, want); c {
			changed = true
		}
		if wantJSON != "" {
			if u.JSONUpstreams, c = setManaged(u.JSONUpstreams, o.SubJSONBase, id, wantJSON); c {
				changed = true
			}
		}
		if changed {
			rep.Updated = append(rep.Updated, u.Name)
		}
		switch {
		case !g.anyOn && u.Enabled:
			u.Enabled, u.SyncDisabled = false, true
			rep.Disabled = append(rep.Disabled, u.Name)
		case g.anyOn && !u.Enabled && u.SyncDisabled:
			u.Enabled, u.SyncDisabled = true, false
			rep.Enabled = append(rep.Enabled, u.Name)
		}
	}
	if o.DisableMissing {
		for i := range f.Users {
			u := &f.Users[i]
			if u.XUISubID != "" && groups[u.XUISubID] == nil && u.Enabled {
				u.Enabled, u.SyncDisabled = false, true
				rep.Disabled = append(rep.Disabled, u.Name)
			}
		}
	}
	return rep, nil
}
