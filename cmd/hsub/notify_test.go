package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const fakeToken = "123456789:AAFakeTokenFakeTokenFakeToken_ab"

type fakeTelegram struct {
	mu   sync.Mutex
	hits []string // "path|chat_id|text"
	fail bool
}

func newFakeTelegram(t *testing.T) *fakeTelegram {
	f := &fakeTelegram{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		defer f.mu.Unlock()
		f.hits = append(f.hits, r.URL.Path+"|"+r.PostForm.Get("chat_id")+"|"+r.PostForm.Get("text"))
		if f.fail {
			w.WriteHeader(401)
			_, _ = io.WriteString(w, `{"ok":false,"description":"Unauthorized "`+fakeToken+`"}`)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HSUB_TELEGRAM_API", srv.URL)
	return f
}

func (f *fakeTelegram) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.hits) }

func TestNotifyAndReportFlags(t *testing.T) {
	tg := newFakeTelegram(t)
	data := filepath.Join(t.TempDir(), "data")
	conf := filepath.Join(t.TempDir(), "notify.conf")
	e := newTenv(t, "data_dir = \""+data+"\"\nnotify_file = \""+conf+"\"\n")
	e.hsub("user", "add", "alice", "--upstream", "https://panel.example.org:2096/sub/x")

	if out := e.hsub("notify", "status"); !strings.Contains(out, "off") {
		t.Fatal(out)
	}
	if _, err := e.try("notify", "test"); err == nil {
		t.Fatal("test while off must fail")
	}
	tokFile := filepath.Join(t.TempDir(), "tok")
	_ = os.WriteFile(tokFile, []byte(fakeToken+"\n"), 0o600)
	if _, err := e.try("notify", "set", "--telegram-token-file", tokFile, "--chat-id", "not-a-number"); err == nil {
		t.Fatal("bad chat id accepted")
	}
	out := e.hsub("notify", "set", "--telegram-token-file", tokFile, "--chat-id", "-100123")
	if strings.Contains(out, fakeToken) {
		t.Fatal("the token was printed")
	}
	if st, err := os.Stat(conf); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("notify.conf: %v %v", st, err)
	}
	if out := e.hsub("notify", "status"); !strings.Contains(out, "-100123") || strings.Contains(out, fakeToken) {
		t.Fatal(out)
	}
	e.hsub("notify", "test")
	if tg.count() != 1 || !strings.HasPrefix(tg.hits[0], "/bot"+fakeToken+"/sendMessage|-100123|hsub test") {
		t.Fatalf("test message: %v", tg.hits)
	}

	// report flags: once per problem per day, even when the counts change
	now := time.Now()
	put(t, data, "alice", now.Add(-time.Hour), `{"v":1,"app":"0.10.0","paths":[{"key":"a","name":"chunk CF","carrier":"chunk","connects":10,"fails":8,"errors":{"timeout":8}}],"crashes":[{"at":5,"type":"OOM","stack":"s"}]}`)
	out = e.hsub("report", "--notify")
	if !strings.Contains(out, "sent 2 problem") || tg.count() != 2 {
		t.Fatalf("%q %v", out, tg.hits)
	}
	if h := tg.hits[1]; !strings.Contains(h, "alice: chunk CF fails 80%") || !strings.Contains(h, "crash(es)") {
		t.Fatal(h)
	}
	out = e.hsub("report", "--notify")
	if !strings.Contains(out, "nothing new") || tg.count() != 2 {
		t.Fatalf("a problem was sent twice in one day: %q %v", out, tg.hits)
	}
	put(t, data, "alice", now.Add(-30*time.Minute), `{"v":1,"app":"0.10.0","paths":[{"key":"a","name":"chunk CF","carrier":"chunk","connects":20,"fails":16,"errors":{"timeout":16}}]}`)
	e.hsub("report", "--notify")
	if tg.count() != 2 {
		t.Fatalf("the same problem with other counts was sent again: %v", tg.hits)
	}

	// Telegram refusing: the error says so, never shows the token, and the problems are retried next time
	tg.fail = true
	put(t, data, "alice", now, `{"v":1,"app":"0.10.0","paths":[{"key":"z","name":"ws direct","carrier":"ws","connects":10,"fails":9}]}`)
	_, err := e.try("report", "--notify")
	if err == nil || strings.Contains(err.Error(), fakeToken) {
		t.Fatalf("%v", err)
	}
	tg.fail = false
	if out := e.hsub("report", "--notify"); !strings.Contains(out, "sent 1 problem") {
		t.Fatal(out)
	}

	e.hsub("notify", "off")
	if _, err := os.Stat(conf); !os.IsNotExist(err) {
		t.Fatal("notify off kept the file")
	}
	if _, err := e.try("report", "--notify"); err == nil {
		t.Fatal("--notify while off must fail")
	}
}

func TestNotifyRefusesWorldReadableFile(t *testing.T) {
	conf := filepath.Join(t.TempDir(), "notify.conf")
	_ = os.WriteFile(conf, []byte("TELEGRAM_TOKEN="+fakeToken+"\nTELEGRAM_CHAT_ID=1\n"), 0o644)
	e := newTenv(t, "notify_file = \""+conf+"\"\n")
	if _, err := e.try("notify", "status"); err == nil {
		t.Fatal("a world-readable notify.conf was accepted")
	}
}
