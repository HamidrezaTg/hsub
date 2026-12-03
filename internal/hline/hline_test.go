package hline

import (
	"encoding/base64"
	"strings"
	"testing"
)

func body(lines ...string) string {
	return base64.StdEncoding.EncodeToString([]byte(strings.Join(lines, "\n") + "\n"))
}

func TestFromPairAndParse(t *testing.T) {
	b := body("server=example.org:443", "carrier=ws", "secret=00ff", "user=abcdef0123456789")
	line, err := FromPair("hstun-pair:"+b, "My Phone/1")
	if err != nil {
		t.Fatal(err)
	}
	if line != "hstun://"+b+"#My%20Phone%2F1" {
		t.Fatalf("line = %s", line)
	}
	l, err := Parse(line)
	if err != nil || l.Body != b || l.Name != "My Phone/1" {
		t.Fatalf("parse = %+v %v", l, err)
	}
	if got := KeyID(b); got != "u:abcdef01" {
		t.Fatalf("key id %s", got)
	}
	if strings.Contains(KeyID(body("server=a:1", "secret=ff")), "ff") {
		t.Fatal("key id leaks")
	}
}

func TestRejects(t *testing.T) {
	for _, s := range []string{
		"hstun-pair:%%%",
		"hstun-pair:" + body("server=a:1"), // no secret
		"hstun-pair:" + body("secret=ff"),  // no server
		"hstun-join:" + body("server=a:1"), // join code
	} {
		if _, err := FromPair(s, "x"); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
	if _, err := Parse("vless://x"); err == nil {
		t.Error("accepted vless")
	}
}

func TestNormalizeRename(t *testing.T) {
	b := body("server=a:1", "secret=ff")
	got, err := Normalize("hstun://"+b+"#old", "new name")
	if err != nil || !strings.HasSuffix(got, "#new%20name") {
		t.Fatal(got, err)
	}
}

func TestParseImportLinesAndJSON(t *testing.T) {
	body := base64.StdEncoding.EncodeToString([]byte("server=h.example.org:443\ncarrier=ws\nsecret=00ff\nuser=0123456789abcdef\n"))
	body2 := base64.StdEncoding.EncodeToString([]byte("server=cf.example.org:443\ncarrier=chunk\nsecret=00ff\nuser=0123456789abcdef\nconnect=1.2.3.4:443\n"))
	l1 := Format(body, "Helsinki · ws direct")
	l2 := Format(body2, "")
	got, err := ParseImport([]byte("# private\n\n"+l1+"\n  "+l2+"  \n"+l1+"\n"), "alice")
	if err != nil || len(got) != 2 {
		t.Fatalf("%v %v", err, got)
	}
	if got[0].Name != "Helsinki · ws direct" || got[1].Name != "alice" || !strings.HasSuffix(got[1].Line, "#alice") {
		t.Fatalf("names: %+v", got)
	}
	js := `{"private":true,"user":"alice","exit":"Jery","lines":[{"name":"Jery · chunk CF","path":"cf","line":"` + l2 + `"},{"name":"","line":"` + l1 + `"}]}`
	got, err = ParseImport([]byte(js), "alice")
	if err != nil || len(got) != 2 || got[0].Name != "Jery · chunk CF" || got[1].Name != "Helsinki · ws direct" {
		t.Fatalf("json: %v %+v", err, got)
	}
	if got, err = ParseImport([]byte(`[{"name":"x","line":"`+l1+`"}]`), "a"); err != nil || len(got) != 1 || got[0].Name != "x" {
		t.Fatalf("array: %v %+v", err, got)
	}
	for _, bad := range []string{"", "# only a comment\n", "hstun://%%%", "vless://u@h:1#x", `{"lines":[]}`, `{not json`, "hstun://" + base64.StdEncoding.EncodeToString([]byte("server=a:1\n"))} {
		if _, err := ParseImport([]byte(bad), "a"); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}
