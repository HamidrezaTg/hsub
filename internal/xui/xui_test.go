package xui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hsub/internal/users"
)

// fakePanel mirrors the 3x-ui endpoints hsub uses, under a web base path.
func fakePanel(t *testing.T, clientsJSON string) *httptest.Server {
	t.Helper()
	const bp = "/panelpath"
	mux := http.NewServeMux()
	mux.HandleFunc(bp+"/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.ParseForm() != nil {
			http.NotFound(w, r)
			return
		}
		if r.PostForm.Get("username") == "admin" && r.PostForm.Get("password") == "s3cret pass" {
			http.SetCookie(w, &http.Cookie{Name: "3x-ui", Value: "sess1", Path: bp + "/", HttpOnly: true})
			_, _ = w.Write([]byte(`{"success":true,"msg":"Login successful","obj":null}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":false,"msg":"Wrong username or password","obj":null}`))
	})
	mux.HandleFunc(bp+"/panel/api/inbounds/list", func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("3x-ui"); err != nil || c.Value != "sess1" {
			http.NotFound(w, r) // 3x-ui hides the API from anonymous callers
			return
		}
		settings := clientsJSON
		obj := []map[string]any{
			{"id": 1, "remark": "ws", "enable": true, "settings": settings},
			{"id": 2, "remark": "off", "enable": false, "settings": `{"clients":[{"email":"carol","subId":"sub-carol","enable":true}]}`},
			{"id": 3, "remark": "nosettings", "enable": true, "settings": ""},
		}
		b, _ := json.Marshal(map[string]any{"success": true, "msg": "", "obj": obj})
		_, _ = w.Write(b)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

const clients1 = `{"clients":[
 {"email":"alice@example.org","subId":"sub-alice","enable":true,"id":"u1"},
 {"email":"bob smith","subId":"sub-bob","enable":false},
 {"email":"alice-2","subId":"sub-alice","enable":true},
 {"email":"nosub","subId":""}
],"decryption":"none"}`

func TestFetchClients(t *testing.T) {
	srv := fakePanel(t, clients1)
	c, err := New(srv.URL+"/panelpath/", "admin", "s3cret pass", nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.FetchClients(context.Background())
	if err != nil || len(got) != 5 {
		t.Fatalf("%v %v", got, err)
	}
	if got[0].Email != "alice@example.org" || !got[0].Enable || got[1].Enable || got[4].Enable {
		t.Fatalf("%+v", got)
	}
	bad, _ := New(srv.URL+"/panelpath", "admin", "pw-zzz", nil)
	if err := bad.Login(context.Background()); err == nil || strings.Contains(err.Error(), "pw-zzz") {
		t.Fatalf("bad login: %v", err)
	}
	if _, err := bad.Inbounds(context.Background()); err == nil {
		t.Fatal("inbound list without a session")
	}
	wrongBase, _ := New(srv.URL+"/nope", "admin", "s3cret pass", nil)
	if wrongBase.Login(context.Background()) == nil {
		t.Fatal("wrong base path accepted")
	}
}

func TestReadCredentials(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.cred")
	if err := os.WriteFile(p, []byte("admin\ns3cret pass\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	u, pw, err := ReadCredentials(p)
	if err != nil || u != "admin" || pw != "s3cret pass" {
		t.Fatal(u, pw, err)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadCredentials(p); err == nil {
		t.Fatal("world-readable credentials accepted")
	}
	_ = os.WriteFile(p, []byte("only-one-line\n"), 0o600)
	if _, _, err := ReadCredentials(p); err == nil {
		t.Fatal("one line accepted")
	}
}

func TestSync(t *testing.T) {
	srv := fakePanel(t, clients1)
	c, _ := New(srv.URL+"/panelpath", "admin", "s3cret pass", nil)
	cl, err := c.FetchClients(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	o := Options{SubBase: "https://panel.example.org:2096/sub", SubJSONBase: "https://panel.example.org:2096/json", Now: func() time.Time { return now }}
	f := &users.File{}
	rep, err := Sync(f, cl, o)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Added) != 3 || len(f.Users) != 3 {
		t.Fatalf("%+v", rep)
	}
	if err := f.Validate(); err != nil {
		t.Fatal(err)
	}
	a := f.Find("alice-2") // first email in sorted order is "alice-2" < "alice@..."
	if a == nil {
		t.Fatalf("names: %+v", f.Users)
	}
	if a.Upstreams[0] != "https://panel.example.org:2096/sub/sub-alice" || a.JSONUpstreams[0] != "https://panel.example.org:2096/json/sub-alice" || !a.Enabled || len(a.Token) < 22 {
		t.Fatalf("%+v", a)
	}
	b := f.Find("bob_smith")
	if b == nil || b.Enabled || !b.SyncDisabled {
		t.Fatalf("bob: %+v", b)
	}
	if carol := f.Find("carol"); carol == nil || carol.Enabled {
		t.Fatal("client of a disabled inbound must be disabled")
	}

	// second run: nothing changes, tokens and hstun lines survive, an operator edit is kept
	tok := a.Token
	a.Upstreams = append(a.Upstreams, "https://other.example.org/sub/extra")
	a.HStun = []users.HLine{{Name: "x", Line: "hstun://keep"}}
	rep, err = Sync(f, cl, o)
	if err != nil || !rep.Empty() || a.Token != tok || len(a.HStun) != 1 || len(a.Upstreams) != 2 {
		t.Fatalf("%+v %v", rep, err)
	}

	// panel moved: managed upstream follows, the extra one stays
	o2 := o
	o2.SubBase = "https://new.example.org/sub"
	rep, _ = Sync(f, cl, o2)
	if len(rep.Updated) == 0 || a.Upstreams[0] != "https://new.example.org/sub/sub-alice" || a.Upstreams[1] != "https://other.example.org/sub/extra" || len(a.Upstreams) != 2 {
		t.Fatalf("%+v %v", rep, a.Upstreams)
	}

	// a client turned on in the panel is turned on here; one that disappears is disabled only when asked
	cl2 := append([]PanelClient{}, cl...)
	for i := range cl2 {
		if cl2[i].SubID == "sub-bob" {
			cl2[i].Enable = true
		}
	}
	rep, _ = Sync(f, cl2, o2)
	if len(rep.Enabled) != 1 || !f.Find("bob_smith").Enabled {
		t.Fatalf("%+v", rep)
	}
	var onlyAlice []PanelClient
	for _, x := range cl2 {
		if x.SubID == "sub-alice" {
			onlyAlice = append(onlyAlice, x)
		}
	}
	if rep, _ = Sync(f, onlyAlice, o2); len(rep.Disabled) != 0 {
		t.Fatalf("disabled without the option: %+v", rep)
	}
	o2.DisableMissing = true
	if rep, _ = Sync(f, onlyAlice, o2); len(rep.Disabled) != 1 || f.Find("bob_smith").Enabled {
		t.Fatalf("%+v", rep)
	}
}

func TestSyncNameCollision(t *testing.T) {
	tok, _ := users.NewToken()
	f := &users.File{Users: []users.User{{Name: "dave", Token: tok, Enabled: true, Created: time.Now()}}}
	rep, err := Sync(f, []PanelClient{{Email: "dave", SubID: "abcdef123", Enable: true}}, Options{SubBase: "https://p.example.org/sub"})
	if err != nil || len(rep.Added) != 1 || rep.Added[0] != "dave-abcdef" {
		t.Fatalf("%+v %v", rep, err)
	}
	if _, err := Sync(f, nil, Options{SubBase: "ftp://x"}); err == nil {
		t.Fatal("bad sub_base accepted")
	}
}
