package upstream

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestCacheStaleAndHeaders(t *testing.T) {
	var hits atomic.Int32
	var fail atomic.Bool
	var gotUA atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		gotUA.Store(r.UserAgent())
		if fail.Load() {
			http.Error(w, "boom", 500)
			return
		}
		w.Header().Set("Subscription-Userinfo", "upload=1; download=2; total=3; expire=4")
		w.Header().Set("Profile-Title", "base64:eHg=")
		_, _ = w.Write([]byte("vless://x"))
	}))
	defer srv.Close()
	clk := &clock{t: time.Unix(1_700_000_000, 0)}
	f := New(Options{UserAgent: "ua/1", TTL: 5 * time.Minute, StaleMax: 24 * time.Hour, Timeout: time.Second,
		MaxBody: 1 << 20, FailBackoff: time.Second, Now: clk.now, Log: quiet()})
	ctx := context.Background()
	r, err := f.Get(ctx, srv.URL+"/sub/x")
	if err != nil || string(r.Body) != "vless://x" || r.Meta.UserInfo == "" || r.Meta.Title != "base64:eHg=" {
		t.Fatalf("%+v %v", r, err)
	}
	if gotUA.Load() != "ua/1" {
		t.Fatal("user agent")
	}
	clk.add(time.Minute)
	if _, err := f.Get(ctx, srv.URL+"/sub/x"); err != nil || hits.Load() != 1 {
		t.Fatalf("not cached: hits=%d", hits.Load())
	}
	fail.Store(true)
	clk.add(10 * time.Minute)
	r, err = f.Get(ctx, srv.URL+"/sub/x")
	if err != nil || !r.Stale || string(r.Body) != "vless://x" {
		t.Fatalf("expected stale: %+v %v", r, err)
	}
	// backoff: no new request right after a failure
	n := hits.Load()
	if _, err := f.Get(ctx, srv.URL+"/sub/x"); err != nil || hits.Load() != n {
		t.Fatal("hammered a failing upstream")
	}
	clk.add(25 * time.Hour)
	if _, err := f.Get(ctx, srv.URL+"/sub/x"); err == nil {
		t.Fatal("served content older than stale_max")
	}
	fail.Store(false)
	clk.add(time.Minute)
	if r, err := f.Get(ctx, srv.URL+"/sub/x"); err != nil || r.Stale {
		t.Fatalf("no recovery: %+v %v", r, err)
	}
}

func TestBodyCapAndErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/big":
			_, _ = w.Write(bytes.Repeat([]byte("a"), 5000))
		case "/slow":
			time.Sleep(300 * time.Millisecond)
		case "/empty":
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	f := New(Options{UserAgent: "x", TTL: time.Minute, StaleMax: time.Hour, Timeout: 100 * time.Millisecond, MaxBody: 1024, Log: quiet()})
	for _, p := range []string{"/big", "/slow", "/empty", "/missing"} {
		if _, err := f.Get(context.Background(), srv.URL+p); err == nil {
			t.Errorf("%s: no error", p)
		}
	}
	_, err := f.Get(context.Background(), srv.URL+"/secret-sub-id-123/slow")
	if err != nil && strings.Contains(err.Error(), "secret-sub-id-123") {
		t.Fatalf("error leaks the URL: %v", err)
	}
}

func TestOneFetchForConcurrentRequests(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(50 * time.Millisecond)
		_, _ = w.Write([]byte("ss://x"))
	}))
	defer srv.Close()
	f := New(Options{UserAgent: "x", TTL: time.Minute, StaleMax: time.Hour, Timeout: time.Second, MaxBody: 1024, Log: quiet()})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = f.Get(context.Background(), srv.URL) }()
	}
	wg.Wait()
	if hits.Load() != 1 {
		t.Fatalf("hits=%d", hits.Load())
	}
}
