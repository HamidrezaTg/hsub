package reports

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func rep(user string, recv int64, since int64, paths ...Path) Report {
	return Report{V: 1, User: user, Received: recv, Since: since, Until: recv, App: "0.10.0", OS: "android 14", Net: "wifi", Paths: paths}
}

func find(t *testing.T, s UserSum, name string) PathSum {
	t.Helper()
	for _, p := range s.Paths {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("no path %q in %+v", name, s.Paths)
	return PathSum{}
}

func TestSummarizePaths(t *testing.T) {
	t0 := int64(1_800_000_000)
	rs := []Report{
		rep("alice", t0, t0-86400, Path{Key: "a", Name: "Helsinki ws", Carrier: "ws", Connects: 10, Fails: 1, PingMS: 100,
			Errors: map[string]int{"tls": 1}, DownMbit: 5, UpMbit: 1, Edge: "1.1.1.1",
			Edges: []Edge{{IP: "1.1.1.1", Verified: "scan", At: 5}, {IP: "1.1.1.1", Verified: "traffic", At: 9}, {IP: "2.2.2.2", Verified: "speed", At: 99}}},
			Path{Key: "b", Name: "chunk CF", Carrier: "chunk", Connects: 10, Fails: 8, Errors: map[string]int{"timeout": 6, "reset": 2}}),
		rep("alice", t0+86400, t0, Path{Key: "a", Name: "Helsinki ws", Carrier: "ws", Connects: 5, Fails: 0, PingMS: 300},
			Path{Key: "b", Name: "chunk CF", Carrier: "chunk", Connects: 10, Fails: 9, Errors: map[string]int{"timeout": 1, "x": 1, "y": 1, "z": 1}}),
		rep("bob", t0, t0-100, Path{Key: "a", Name: "Jery", Connects: 2, Fails: 2}),
	}
	rs[1].Crashes = []Crash{{At: t0 + 5, Type: "OOM"}}
	rs[1].App = "0.10.1"
	sums := Summarize(rs)
	if len(sums) != 2 || sums[0].User != "alice" || sums[1].User != "bob" {
		t.Fatalf("%+v", sums)
	}
	a := sums[0]
	if a.Reports != 2 || a.LastReport != t0+86400 || a.App != "0.10.1" || a.Crashes != 1 || a.LastCrashType != "OOM" {
		t.Fatalf("%+v", a)
	}
	ws := find(t, a, "Helsinki ws")
	if ws.Connects != 15 || ws.Fails != 1 || ws.MedianPingMS != 200 || ws.DownMbit != 5 || ws.Edge != "1.1.1.1" || ws.EdgeVerified != "traffic" {
		t.Fatalf("%+v", ws)
	}
	ch := find(t, a, "chunk CF")
	if ch.Connects != 20 || ch.Fails != 17 || pct(ch.FailRate) != 85 || ch.Since != t0-86400 ||
		len(ch.TopErrors) != 3 || ch.TopErrors[0] != (KV{"timeout", 7}) || ch.TopErrors[1] != (KV{"reset", 2}) {
		t.Fatalf("%+v", ch)
	}
	if ch.EdgeVerified != "" || ch.Edge != "" {
		t.Fatalf("edge: %+v", ch)
	}
	var got []string
	for _, p := range a.Problems {
		got = append(got, p)
	}
	j := strings.Join(got, "\n")
	if !strings.Contains(j, "chunk CF fails 85% (17 of 20) since 2027-01-14") || !strings.Contains(j, "mostly timeout") ||
		!strings.Contains(j, `1 crash(es), last "OOM"`) || strings.Contains(j, "Helsinki") {
		t.Fatalf("problems:\n%s", j)
	}
	// bob: 2 connects is under the flag threshold
	if len(sums[1].Problems) != 0 {
		t.Fatalf("%v", sums[1].Problems)
	}
}

func TestVerifiedFor(t *testing.T) {
	for _, tc := range []struct {
		p    Path
		want string
	}{
		{Path{Edge: "1.1.1.1"}, "none"},
		{Path{Edge: "1.1.1.1", Edges: []Edge{{IP: "9.9.9.9", Verified: "traffic", At: 1}}}, "none"},
		{Path{Edge: "1.1.1.1", Edges: []Edge{{IP: "1.1.1.1", Verified: "scan", At: 1}, {IP: "1.1.1.1", Verified: "speed", At: 2}}}, "speed"},
		{Path{Edge: "1.1.1.1", Edges: []Edge{{IP: "1.1.1.1", Verified: "none", At: 3}}}, "none"},
	} {
		if got := verifiedFor(tc.p); got != tc.want {
			t.Errorf("%+v: %s", tc.p, got)
		}
	}
}

func TestMedianAndEmpty(t *testing.T) {
	for in, want := range map[string]float64{"": 0, "5": 5, "1,9": 5, "9,1,5": 5, "1,2,3,10": 2.5} {
		var v []float64
		for _, f := range strings.Split(in, ",") {
			if f != "" {
				var x float64
				for _, c := range f {
					x = x*10 + float64(c-'0')
				}
				v = append(v, x)
			}
		}
		if got := median(v); got != want {
			t.Errorf("%q: %v", in, got)
		}
	}
	if Summarize(nil) != nil {
		t.Error("summary of nothing")
	}
	var b bytes.Buffer
	WriteText(&b, nil, time.Now())
	if !strings.Contains(b.String(), "no reports") {
		t.Error(b.String())
	}
}

func TestSummarizeNetworks(t *testing.T) {
	t0 := int64(1_800_000_000)
	mk := func(recv int64, nets []Network, paths ...Path) Report {
		r := rep("alice", recv, recv-100, paths...)
		r.Networks = nets
		return r
	}
	tci := Network{Net: "cell", ASN: 58224, Org: "TCI", CC: "IR", MCCMNC: "43211", Operator: "MCI"}
	cz := Network{Net: "wifi", ASN: 12880, Org: "DCI", CC: "IR", Paths: []string{"ws"}}
	ws := func(c, f int64) Path { return Path{Key: "ws", Name: "ws direct", Carrier: "ws", Connects: c, Fails: f} }
	ck := func(c, f int64, edge string) Path {
		return Path{Key: "ck", Name: "chunk CF", Carrier: "chunk", Connects: c, Fails: f, Edge: edge,
			Edges: []Edge{{IP: edge, Verified: "traffic", At: 1}}}
	}
	rs := []Report{
		// one network entry without a path list: every path belongs to it
		mk(t0, []Network{tci}, ws(10, 10), ck(50, 1, "104.18.1.1")),
		mk(t0+10, []Network{tci}, ws(5, 5), ck(50, 1, "104.18.2.2")),
		// two networks: only the listed path is attributed to the second, the first lists none and gets nothing
		mk(t0+20, []Network{{Net: "cell", ASN: 58224, Org: "TCI", Paths: []string{"ck"}}, cz}, ws(10, 0), ck(10, 0, "104.18.1.1")),
		// no ASN: grouped by operator
		mk(t0+30, []Network{{Net: "cell", MCCMNC: "43235", Operator: "Irancell"}}, ws(5, 0)),
		mk(t0+40, nil, ws(30, 0)),
	}
	u := Summarize(rs)[0]
	var tciSum, czSum, ir NetSum
	for _, n := range u.Networks {
		switch n.Label {
		case "AS58224 TCI":
			tciSum = n
		case "AS12880 DCI":
			czSum = n
		case "Irancell 43235":
			ir = n
		}
	}
	if len(u.Networks) != 3 {
		t.Fatalf("%+v", u.Networks)
	}
	if tciSum.Reports != 3 || tciSum.ASN != 58224 {
		t.Fatalf("%+v", tciSum)
	}
	paths := map[string]NetPath{}
	for _, p := range tciSum.Paths {
		paths[p.Name] = p
	}
	if p := paths["ws direct"]; p.Connects != 15 || p.Fails != 15 || p.FailRate != 1 {
		t.Fatalf("ws on TCI: %+v", p)
	}
	if p := paths["chunk CF"]; p.Connects != 110 || p.Fails != 2 {
		t.Fatalf("chunk on TCI: %+v", p)
	}
	if len(tciSum.Edges) != 2 || tciSum.Edges[0].IP != "104.18.1.1" || tciSum.Edges[0].Connects != 60 || tciSum.Edges[0].Verified != "traffic" ||
		tciSum.Edges[1].IP != "104.18.2.2" {
		t.Fatalf("edges: %+v", tciSum.Edges)
	}
	if len(czSum.Paths) != 1 || czSum.Paths[0].Name != "ws direct" || czSum.Paths[0].Connects != 10 {
		t.Fatalf("%+v", czSum)
	}
	if ir.Operator != "Irancell" || len(ir.Paths) != 1 {
		t.Fatalf("%+v", ir)
	}
	// ws direct fails 100% on TCI but only 25% overall (15 of 60): only the network flag fires
	j := strings.Join(u.Problems, "\n")
	if !strings.Contains(j, "ws direct fails 100% (15 of 15) on AS58224 TCI") {
		t.Fatalf("problems:\n%s", j)
	}
	var b bytes.Buffer
	WriteText(&b, []UserSum{u}, time.Unix(t0+3600, 0))
	out := b.String()
	for _, want := range []string{"network AS58224 TCI (IR MCI 43211) [cell]: chunk CF ok 98%, ws direct fails 100%", "edge 104.18.1.1 via chunk CF: 98% ok of 60 (traffic)", "! ws direct fails 100%"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
}

func TestWriteTextPathTable(t *testing.T) {
	t0 := int64(1_800_000_000)
	r := rep("alice", t0, t0-100, Path{Key: "a", Name: "Helsinki ws", Carrier: "ws", Connects: 4, Fails: 1, PingMS: 120.4,
		DownMbit: 12.34, UpMbit: 2, Errors: map[string]int{"tls": 1}, Edge: "1.1.1.1"})
	var b bytes.Buffer
	WriteText(&b, Summarize([]Report{r}), time.Unix(t0+7200, 0))
	for _, want := range []string{"alice: 1 report(s)", "(2h0m0s ago)", "app 0.10.0", "25%", "120 ms", "12.3/2.0 Mbit", "1.1.1.1 (none)", "tls 1", "crashes: 0"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q in\n%s", want, b.String())
		}
	}
}
