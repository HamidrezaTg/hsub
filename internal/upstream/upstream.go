// Package upstream fetches subscription URLs with a timeout, a size cap and a cache that can serve
// stale content when the panel is down.
package upstream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// Meta is the subset of response headers hsub passes on.
type Meta struct {
	UserInfo string // Subscription-Userinfo
	Interval string // Profile-Update-Interval
	Title    string // Profile-Title
	Support  string // Support-Url
	WebPage  string // Profile-Web-Page-Url
}

// Result is one upstream answer.
type Result struct {
	Body  []byte
	Meta  Meta
	Stale bool          // served from cache after a failed refresh
	Age   time.Duration // time since the content was fetched
}

type entry struct {
	mu       sync.Mutex
	body     []byte
	meta     Meta
	fetched  time.Time
	failedAt time.Time
	failErr  error
}

// Options configures a Fetcher.
type Options struct {
	UserAgent string
	TTL       time.Duration
	StaleMax  time.Duration
	Timeout   time.Duration
	MaxBody   int64
	// FailBackoff is how long a failed upstream is not asked again (default 15 s).
	FailBackoff time.Duration
	Client      *http.Client // tests
	Now         func() time.Time
	Log         *slog.Logger
}

// Fetcher caches upstream subscriptions per URL.
type Fetcher struct {
	o  Options
	mu sync.Mutex
	m  map[string]*entry
}

// New returns a Fetcher.
func New(o Options) *Fetcher {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.FailBackoff == 0 {
		o.FailBackoff = 15 * time.Second
	}
	if o.Client == nil {
		o.Client = &http.Client{Timeout: o.Timeout}
	}
	if o.Client.CheckRedirect == nil {
		o.Client.CheckRedirect = func(_ *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many redirects")
			}
			return nil
		}
	}
	return &Fetcher{o: o, m: map[string]*entry{}}
}

func (f *Fetcher) entry(u string) *entry {
	f.mu.Lock()
	defer f.mu.Unlock()
	e := f.m[u]
	if e == nil {
		e = &entry{}
		f.m[u] = e
	}
	return e
}

// Forget drops cache entries whose URL is not in keep (called after the users file changes).
func (f *Fetcher) Forget(keep map[string]bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for u := range f.m {
		if !keep[u] {
			delete(f.m, u)
		}
	}
}

// Host is the loggable part of a URL (the path holds the subscription id, which is a secret).
func Host(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "?"
	}
	return u.Host
}

// Get returns the subscription at rawURL: from the cache while it is fresh, else fetched; when the fetch
// fails and cached content is younger than StaleMax, the stale content is returned.
func (f *Fetcher) Get(ctx context.Context, rawURL string) (Result, error) {
	e := f.entry(rawURL)
	e.mu.Lock()
	defer e.mu.Unlock()
	now := f.o.Now()
	if e.body != nil && now.Sub(e.fetched) < f.o.TTL {
		return Result{Body: e.body, Meta: e.meta, Age: now.Sub(e.fetched)}, nil
	}
	var err error
	if e.failErr != nil && now.Sub(e.failedAt) < f.o.FailBackoff {
		err = e.failErr
	} else {
		var body []byte
		var meta Meta
		body, meta, err = f.fetch(ctx, rawURL)
		if err == nil {
			e.body, e.meta, e.fetched, e.failErr = body, meta, now, nil
			return Result{Body: body, Meta: meta}, nil
		}
		e.failedAt, e.failErr = now, err
		f.o.Log.Warn("upstream fetch failed", "host", Host(rawURL), "err", err)
	}
	if e.body != nil && now.Sub(e.fetched) < f.o.StaleMax {
		f.o.Log.Warn("serving stale upstream", "host", Host(rawURL), "age", now.Sub(e.fetched).Round(time.Second).String())
		return Result{Body: e.body, Meta: e.meta, Stale: true, Age: now.Sub(e.fetched)}, nil
	}
	return Result{}, err
}

func (f *Fetcher) fetch(ctx context.Context, rawURL string) ([]byte, Meta, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), f.o.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, Meta{}, err
	}
	req.Header.Set("User-Agent", f.o.UserAgent)
	req.Header.Set("Accept", "*/*")
	resp, err := f.o.Client.Do(req)
	if err != nil {
		return nil, Meta{}, errors.New(redactErr(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, Meta{}, fmt.Errorf("status %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, f.o.MaxBody+1))
	if err != nil {
		return nil, Meta{}, fmt.Errorf("read: %w", err)
	}
	if int64(len(b)) > f.o.MaxBody {
		return nil, Meta{}, fmt.Errorf("body larger than %d bytes", f.o.MaxBody)
	}
	if len(b) == 0 {
		return nil, Meta{}, errors.New("empty body")
	}
	h := resp.Header
	return b, Meta{
		UserInfo: h.Get("Subscription-Userinfo"),
		Interval: h.Get("Profile-Update-Interval"),
		Title:    h.Get("Profile-Title"),
		Support:  h.Get("Support-Url"),
		WebPage:  h.Get("Profile-Web-Page-Url"),
	}, nil
}

// redactErr strips the URL (which holds the subscription id) out of a net/http error.
func redactErr(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Op + ": " + ue.Err.Error()
	}
	return err.Error()
}
