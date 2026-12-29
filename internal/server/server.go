// Package server is the hsub HTTP side: one secret URL per user, a decoy 404 for everything else.
package server

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"hsub/internal/asn"
	"hsub/internal/config"
	"hsub/internal/reports"
	"hsub/internal/subs"
	"hsub/internal/upstream"
	"hsub/internal/users"
)

const defaultDecoy = `<!DOCTYPE html>
<html><head><meta charset="utf-8"><title>404 Not Found</title></head>
<body><h1>Not Found</h1><p>The requested URL was not found on this server.</p></body></html>
`

// Server serves subscriptions.
type Server struct {
	cfg   *config.Config
	log   *slog.Logger
	fetch *upstream.Fetcher
	lim   *limiter
	decoy []byte
	now   func() time.Time
	sleep func(time.Duration)

	users atomic.Pointer[users.File]
	mu    sync.Mutex // guards stamp
	stamp users.Stamp

	store *reports.Store

	rmu     sync.Mutex
	lastRep map[string]time.Time // user -> last accepted report

	amu      sync.Mutex // guards the ASN table and its per-user daily counters
	asnDB    *asn.DB
	asnStamp users.Stamp
	asnCheck time.Time
	asnSeen  bool
	asnDay   string
	asnCount map[string]int
}

// Options are test hooks.
type Options struct {
	Now   func() time.Time
	Sleep func(time.Duration)
	Fetch *upstream.Fetcher
}

// New builds a Server and loads the users file.
func New(cfg *config.Config, log *slog.Logger, o Options) (*Server, error) {
	if log == nil {
		log = slog.Default()
	}
	s := &Server{cfg: cfg, log: log, now: o.Now, sleep: o.Sleep, decoy: []byte(defaultDecoy)}
	if s.now == nil {
		s.now = time.Now
	}
	if s.sleep == nil {
		s.sleep = time.Sleep
	}
	s.lastRep = map[string]time.Time{}
	s.asnCount = map[string]int{}
	if cfg.Reports {
		s.store = reports.NewStore(cfg.DataDir, cfg.ReportDays, cfg.ReportMaxMB, s.now)
	}
	s.lim = newLimiter(cfg.Rate.PerMinute, cfg.Rate.Burst, s.now)
	s.fetch = o.Fetch
	if s.fetch == nil {
		s.fetch = upstream.New(upstream.Options{
			UserAgent: cfg.UserAgent, TTL: cfg.Cache.TTL.D(), StaleMax: cfg.Cache.StaleMax.D(),
			Timeout: cfg.Cache.Timeout.D(), MaxBody: cfg.Cache.MaxBody, Log: log,
		})
	}
	if cfg.Decoy.HTMLFile != "" {
		b, err := os.ReadFile(cfg.Decoy.HTMLFile)
		if err != nil {
			return nil, fmt.Errorf("decoy html_file: %w", err)
		}
		if len(b) > 64<<10 {
			return nil, fmt.Errorf("decoy html_file is larger than 64 KiB")
		}
		s.decoy = b
	}
	if err := s.Reload(); err != nil {
		return nil, err
	}
	if s.store != nil {
		if err := s.store.Prune(); err != nil {
			log.Warn("report retention failed", "err", err)
		}
	}
	return s, nil
}

// Reload re-reads the users file. On an error the previous users stay active.
func (s *Server) Reload() error {
	st := users.StatStamp(s.cfg.UsersFile)
	f, err := users.Read(s.cfg.UsersFile)
	if err != nil {
		return err
	}
	if w := users.CheckMode(s.cfg.UsersFile); w != "" {
		s.log.Warn(w)
	}
	s.users.Store(f)
	s.mu.Lock()
	s.stamp = st
	s.mu.Unlock()
	keep := map[string]bool{}
	for _, u := range f.Users {
		for _, x := range u.Upstreams {
			keep[x] = true
		}
		for _, x := range u.JSONUpstreams {
			keep[x] = true
		}
	}
	s.fetch.Forget(keep)
	s.log.Info("users loaded", "count", len(f.Users))
	return nil
}

// Watch reloads the users file when its mtime or size changes (polled) and on SIGHUP, until ctx ends.
func (s *Server) Watch(ctx context.Context) {
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)
	t := time.NewTicker(s.cfg.ReloadPoll.D())
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-hup:
			s.reloadLogged("SIGHUP")
		case <-t.C:
			s.mu.Lock()
			same := s.stamp == users.StatStamp(s.cfg.UsersFile)
			s.mu.Unlock()
			if !same {
				s.reloadLogged("file changed")
			}
		}
	}
}

func (s *Server) reloadLogged(why string) {
	if err := s.Reload(); err != nil {
		// remember the stamp so a broken file is reported once, not every poll
		s.mu.Lock()
		s.stamp = users.StatStamp(s.cfg.UsersFile)
		s.mu.Unlock()
		s.log.Error("users reload failed, keeping the previous users", "why", why, "err", err)
	}
}

// Handler returns the HTTP handler.
func (s *Server) Handler() http.Handler { return http.HandlerFunc(s.serve) }

// HTTPServer returns an http.Server with deadlines set.
func (s *Server) HTTPServer() *http.Server {
	return &http.Server{
		Addr: s.cfg.Listen, Handler: s.Handler(),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 8 << 10,
	}
}

func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if s.cfg.TrustProxy.On() {
		if a, err := netip.ParseAddr(host); err == nil && a.Unmap().IsLoopback() {
			if s.cfg.TrustProxy.Cloudflare() {
				if p, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("CF-Connecting-IP"))); err == nil {
					return p.Unmap().String()
				}
			}
			// the proxy appends the address it saw; the rightmost entry is the one we can trust
			parts := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
			if p, err := netip.ParseAddr(strings.TrimSpace(parts[len(parts)-1])); err == nil {
				return p.Unmap().String()
			}
		}
	}
	return host
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if !s.lim.allow(ip) {
		w.Header().Set("Retry-After", "30")
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return
	}
	path, route := r.URL.Path, ""
	for _, rt := range []string{"report", "asn"} {
		if p, ok := strings.CutSuffix(path, "/"+rt); ok {
			path, route = p, rt
			break
		}
	}
	want := http.MethodPost
	switch route {
	case "":
		want = ""
	case "asn":
		want = http.MethodGet
	}
	if want == "" && r.Method != http.MethodGet && r.Method != http.MethodHead || want != "" && r.Method != want {
		s.decoyPage(w)
		return
	}
	token, ok := s.matchPath(path)
	if !ok || route == "report" && !s.cfg.Reports {
		s.decoyPage(w)
		return
	}
	u := s.users.Load().Lookup(token)
	if u == nil || !u.Enabled {
		s.decoyPage(w)
		return
	}
	switch route {
	case "report":
		s.handleReport(w, r, u, ip)
	case "asn":
		s.handleASN(w, u, ip)
	default:
		s.respond(w, r, u, ip)
	}
}

func (s *Server) matchPath(p string) (string, bool) {
	rest, ok := strings.CutPrefix(p, "/"+s.cfg.BasePath+"/")
	if !ok || len(rest) < 22 || len(rest) > 128 {
		return "", false
	}
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return "", false
		}
	}
	return rest, true
}

func (s *Server) decoyPage(w http.ResponseWriter) {
	lo, hi := s.cfg.Decoy.MinDelayMS, s.cfg.Decoy.MaxDelayMS
	d := lo
	if hi > lo {
		d += rand.IntN(hi - lo + 1)
	}
	if d > 0 {
		s.sleep(time.Duration(d) * time.Millisecond)
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(len(s.decoy)))
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write(s.decoy)
}

type fetched struct {
	res upstream.Result
	err error
}

func (s *Server) fetchAll(ctx context.Context, urls []string) []fetched {
	out := make([]fetched, len(urls))
	var wg sync.WaitGroup
	for i, u := range urls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i].res, out[i].err = s.fetch.Get(ctx, u)
		}()
	}
	wg.Wait()
	return out
}

// ptunnelClient reports whether the request comes from PTunnel or the hstun agent: its User-Agent starts with
// "PTunnel/" or "hstun-agent/", or the URL says ?client=ptunnel or ?client=hstun-agent (for a client that cannot
// set its User-Agent). They refuse subscriptions that carry upstream links, so they are answered with the user's
// hstun lines only.
func ptunnelClient(r *http.Request) bool {
	ua := r.UserAgent()
	if strings.HasPrefix(ua, "PTunnel/") || strings.HasPrefix(ua, "hstun-agent/") {
		return true
	}
	c := r.URL.Query().Get("client")
	return c == "ptunnel" || c == "hstun-agent"
}

func (s *Server) respond(w http.ResponseWriter, r *http.Request, u *users.User, ip string) {
	format := r.URL.Query().Get("format")
	switch format {
	case "", "base64", "plain", "json":
	default:
		http.Error(w, "unknown format", http.StatusBadRequest)
		return
	}
	var hl []subs.HStunLine
	var hlines []string
	for _, h := range u.HStun {
		hl = append(hl, subs.HStunLine{Name: h.Name, Line: h.Line})
		hlines = append(hlines, h.Line)
	}
	urls := u.Upstreams
	if format == "json" {
		urls = u.JSONUpstreams
	}
	results := s.fetchAll(r.Context(), urls)
	var ok []upstream.Result
	failed, stale := 0, 0
	for _, f := range results {
		if f.err != nil {
			failed++
			continue
		}
		if f.res.Stale {
			stale++
		}
		ok = append(ok, f.res)
	}
	var body []byte
	ctype := "text/plain; charset=utf-8"
	n := len(hl)
	onlyHStun := ptunnelClient(r)
	if onlyHStun {
		// the upstream was fetched for its headers only; its links and the static lines stay out
		if len(hl) == 0 {
			s.log.Warn("PTunnel asked, but the user has no hstun lines", "user", u.Name)
		}
		switch format {
		case "json":
			body, _ = subs.MergeJSON(nil, hl)
			ctype = "application/json; charset=utf-8"
		case "plain":
			body = subs.Plain(hlines)
		default:
			body = subs.Encode(hlines)
		}
	} else if format == "json" {
		var raws [][]byte
		for _, f := range ok {
			raws = append(raws, f.Body)
		}
		var err error
		body, err = subs.MergeJSON(raws, hl)
		if err != nil {
			s.log.Error("json merge failed", "user", u.Name, "err", err)
			http.Error(w, "bad upstream", http.StatusBadGateway)
			return
		}
		ctype = "application/json; charset=utf-8"
	} else {
		var groups [][]string
		groups = append(groups, s.cfg.Static.Prepend)
		for _, f := range ok {
			groups = append(groups, subs.Decode(f.Body))
		}
		groups = append(groups, hlines, s.cfg.Static.Append)
		lines := subs.Merge(groups...)
		n = len(lines)
		if n == 0 && len(urls) > 0 && len(ok) == 0 {
			s.log.Error("all upstreams failed and nothing else to serve", "user", u.Name)
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
			return
		}
		if format == "plain" {
			body = subs.Plain(lines)
		} else {
			body = subs.Encode(lines)
		}
	}
	s.headers(w, u, ok)
	if s.cfg.Announce != "" {
		text := announceFor(s.cfg.Announce, s.cfg.AnnounceLang, r.Header.Get("Accept-Language"))
		if len(s.cfg.AnnounceLang) > 0 {
			w.Header().Add("Vary", "Accept-Language")
		}
		// base64 keeps any language and the header ASCII; Hiddify and PTunnel read the same "base64:" form
		w.Header().Set("Announce", "base64:"+base64.StdEncoding.EncodeToString([]byte(text)))
		if s.cfg.AnnounceURL != "" {
			w.Header().Set("Announce-Url", s.cfg.AnnounceURL)
		}
	}
	if onlyHStun && s.cfg.Reports {
		w.Header().Set("PTunnel-Report", "1") // this server takes diagnostics reports at <url>/report
	}
	if onlyHStun && len(s.cfg.Mirrors) > 0 {
		// the same path and token on every other public base; the header is never logged (it holds the token)
		var m []string
		for _, b := range s.cfg.Mirrors {
			m = append(m, strings.TrimRight(b, "/")+"/"+s.cfg.BasePath+"/"+u.Token)
		}
		w.Header().Set("PTunnel-Mirrors", strings.Join(m, ", "))
	}
	w.Header().Add("Vary", "User-Agent")
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
	s.log.Info("served", "user", u.Name, "ip", ip, "format", format, "hstun_only", onlyHStun, "lines", n, "upstreams_failed", failed, "stale", stale)
}

func safeHeader(v string) bool {
	return v != "" && len(v) <= 2048 && !strings.ContainsAny(v, "\r\n\x00")
}

func (s *Server) headers(w http.ResponseWriter, u *users.User, ok []upstream.Result) {
	h := w.Header()
	var m upstream.Meta
	if len(ok) > 0 {
		m = ok[0].Meta // the first upstream wins
	}
	set := func(k, v string) {
		if safeHeader(v) {
			h.Set(k, v)
		}
	}
	set("Subscription-Userinfo", m.UserInfo)
	// usage the exits reported (hsub user set-usage) wins over the panel's numbers
	if up, down, total, exp, have := users.SumUsage(u.Usage, time.Now(), s.cfg.UsageMaxAge.D()); have {
		if total == 0 {
			total = u.Total
		}
		if exp == 0 {
			exp = u.Expire
		}
		v := fmt.Sprintf("upload=%d; download=%d; total=%d", up, down, total)
		if exp > 0 {
			v += fmt.Sprintf("; expire=%d", exp)
		}
		h.Set("Subscription-Userinfo", v)
	}
	if h.Get("Subscription-Userinfo") == "" && (u.Total > 0 || u.Expire > 0) {
		set("Subscription-Userinfo", fmt.Sprintf("upload=0; download=0; total=%d; expire=%d", u.Total, u.Expire))
	}
	set("Profile-Update-Interval", m.Interval)
	if h.Get("Profile-Update-Interval") == "" {
		iv := u.Interval
		if iv < 1 {
			iv = s.cfg.DefaultPeriod
		}
		h.Set("Profile-Update-Interval", strconv.Itoa(iv))
	}
	set("Profile-Title", m.Title)
	title := subs.TitleText(h.Get("Profile-Title"))
	if h.Get("Profile-Title") == "" {
		title = u.Title
		if title == "" {
			title = s.cfg.DefaultTitle
		}
		set("Profile-Title", subs.TitleHeader(title))
	}
	set("Support-Url", m.Support)
	set("Profile-Web-Page-Url", m.WebPage)
	h.Set("Content-Disposition", subs.ContentDisposition(title))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
}
