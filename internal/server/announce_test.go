package server

import "testing"

func TestAnnounceFor(t *testing.T) {
	by := map[string]string{"fa": "FA", "zh-cn": "ZH-CN", "zh": "ZH", "ar": "AR"}
	for _, tc := range []struct{ header, want string }{
		{"", "EN"},
		{"en-US,en;q=0.9", "EN"},
		{"fa", "FA"},
		{"FA-IR,fa;q=0.9,en;q=0.8", "FA"}, // the full tag is missing, its first part is there
		{"zh-CN,zh;q=0.9", "ZH-CN"},       // the full tag wins
		{"zh-TW", "ZH"},                   // the first part
		{"de;q=0.9,ar;q=0.8", "AR"},       // the first language the config has
		{"en;q=0.5,fa;q=0.9", "FA"},       // by q, not by order
		{"fa;q=0", "EN"},                  // q=0 means "not acceptable"
		{"*", "EN"},
		{"x" + string(make([]byte, 300)), "EN"}, // too long: ignored
	} {
		if got := announceFor("EN", by, tc.header); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.header, got, tc.want)
		}
	}
	if announceFor("EN", nil, "fa") != "EN" {
		t.Error("no translations: the main text")
	}
}
