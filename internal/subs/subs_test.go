package subs

import (
	"encoding/base64"
	"reflect"
	"strings"
	"testing"
)

func TestDecodeVariants(t *testing.T) {
	want := []string{"vless://a@h:1#x", "vmess://eyJ9", "trojan://p@h:2", "ss://Yg@h:3#n"}
	raw := strings.Join(want, "\n")
	cases := map[string]string{
		"std":        base64.StdEncoding.EncodeToString([]byte(raw)),
		"nopad":      base64.RawStdEncoding.EncodeToString([]byte(raw)),
		"url":        base64.URLEncoding.EncodeToString([]byte(raw + "?>>")),
		"plain":      raw,
		"plain crlf": strings.ReplaceAll(raw, "\n", "\r\n") + "\r\n",
		"wrapped":    func() string { s := base64.StdEncoding.EncodeToString([]byte(raw)); return s[:20] + "\n" + s[20:] }(),
	}
	for name, body := range cases {
		got := Decode([]byte(body))
		if name == "url" {
			// the extra bytes make the last line differ; only check the first lines
			if !reflect.DeepEqual(got[:3], want[:3]) {
				t.Errorf("%s: %v", name, got)
			}
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v", name, got)
		}
	}
	if Decode([]byte("  \n")) != nil || Decode([]byte("not base64 at all !!")) == nil {
		t.Error("edge cases")
	}
}

func TestMergeDedupeEncodeRoundTrip(t *testing.T) {
	m := Merge([]string{"a://1", "b://2"}, []string{"b://2", " c://3 "}, nil)
	if !reflect.DeepEqual(m, []string{"a://1", "b://2", "c://3"}) {
		t.Fatal(m)
	}
	if !reflect.DeepEqual(Decode(Encode(m)), m) {
		t.Fatal("round trip")
	}
	if string(Plain(m)) != "a://1\nb://2\nc://3\n" {
		t.Fatal("plain")
	}
}

func TestMergeJSON(t *testing.T) {
	out, err := MergeJSON([][]byte{[]byte(` [{"remarks":"a","outbounds":[1]}] `), []byte(`{"remarks":"b"}`)},
		[]HStunLine{{"Phone", "hstun://xx#Phone"}})
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"remarks":"a","outbounds":[1]},{"remarks":"b"},{"hstun":"hstun://xx#Phone","remarks":"Phone"}]`
	if string(out) != want {
		t.Fatalf("%s", out)
	}
	if _, err := MergeJSON([][]byte{[]byte("nope")}, nil); err == nil {
		t.Fatal("accepted garbage")
	}
	if o, _ := MergeJSON(nil, nil); string(o) != "[]" {
		t.Fatalf("empty = %s", o)
	}
}

func TestTitles(t *testing.T) {
	if FilenameFor("My Sub/../x") != "My_Sub..x" {
		t.Fatal("filename")
	}
	if strings.ContainsAny(FilenameFor("a/b\"c\r\n"), "/\"\r\n") {
		t.Fatal("unsafe filename")
	}
	h := TitleHeader("سلام")
	if !strings.HasPrefix(h, "base64:") || TitleText(h) != "سلام" {
		t.Fatal(h)
	}
	if TitleHeader("plain") != "plain" || ContentDisposition("") != `attachment; filename="sub"` {
		t.Fatal("plain")
	}
}
