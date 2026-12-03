package reports

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

// Thresholds for flagging a problem.
const (
	flagMinConnects = 5
	flagFailRate    = 0.5
)

// KV is an error kind and its count.
type KV struct {
	Kind  string `json:"kind"`
	Count int    `json:"count"`
}

// PathSum is one path summed over the reports of a user in the window.
type PathSum struct {
	Key          string  `json:"key"`
	Name         string  `json:"name"`
	Carrier      string  `json:"carrier"`
	Connects     int64   `json:"connects"`
	Fails        int64   `json:"fails"`
	FailRate     float64 `json:"fail_rate"`
	TopErrors    []KV    `json:"top_errors,omitempty"`
	MedianPingMS float64 `json:"median_ping_ms"`
	DownMbit     float64 `json:"last_down_mbit"`
	UpMbit       float64 `json:"last_up_mbit"`
	SpeedAt      int64   `json:"last_speed_report"`
	Edge         string  `json:"edge"`
	EdgeVerified string  `json:"edge_verified"`
	Drops        int64   `json:"drops"`
	ConnectedS   int64   `json:"connected_s"`
	Since        int64   `json:"since"` // earliest start of a window that contributed
}

// NetPath is what one path did on one network.
type NetPath struct {
	Name     string  `json:"name"`
	Carrier  string  `json:"carrier"`
	Connects int64   `json:"connects"`
	Fails    int64   `json:"fails"`
	FailRate float64 `json:"fail_rate"`
}

// NetEdge is what one CDN edge did for one path on one network.
type NetEdge struct {
	Path     string  `json:"path"`
	IP       string  `json:"ip"`
	Verified string  `json:"verified"`
	Connects int64   `json:"connects"`
	Fails    int64   `json:"fails"`
	FailRate float64 `json:"fail_rate"`
}

// NetSum groups the reports by network: an AS number, or the cellular operator when there is none.
type NetSum struct {
	Label    string    `json:"label"`
	ASN      int64     `json:"asn"`
	Org      string    `json:"org,omitempty"`
	CC       string    `json:"cc,omitempty"`
	Operator string    `json:"operator,omitempty"`
	MCCMNC   string    `json:"mcc_mnc,omitempty"`
	Nets     []string  `json:"nets"`
	Reports  int       `json:"reports"`
	Paths    []NetPath `json:"paths"`
	Edges    []NetEdge `json:"edges,omitempty"`
}

// UserSum is the summary of one user.
type UserSum struct {
	User              string    `json:"user"`
	Reports           int       `json:"reports"`
	LastReport        int64     `json:"last_report"`
	App               string    `json:"app"`
	OS                string    `json:"os"`
	Net               string    `json:"net"`
	AndroidSDK        int       `json:"android_sdk,omitempty"`
	BatteryRestricted bool      `json:"battery_restricted,omitempty"`
	Paths             []PathSum `json:"paths"`
	Networks          []NetSum  `json:"networks,omitempty"`
	Crashes           int       `json:"crashes"`
	LastCrashType     string    `json:"last_crash_type,omitempty"`
	LastCrashAt       int64     `json:"last_crash_at,omitempty"`
	Problems          []string  `json:"problems,omitempty"`
}

func rate(fails, connects int64) float64 {
	if connects <= 0 {
		return 0
	}
	return float64(fails) / float64(connects)
}

func pathID(p Path) string {
	if p.Key != "" {
		return p.Key
	}
	return p.Name + "|" + p.Carrier
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sort.Float64s(v)
	if len(v)%2 == 1 {
		return v[len(v)/2]
	}
	return (v[len(v)/2-1] + v[len(v)/2]) / 2
}

// verifiedFor says how an edge address was verified (the newest matching entry), "none" when unknown.
func verifiedFor(p Path) string {
	best, at := "none", int64(-1)
	for _, e := range p.Edges {
		if e.IP == p.Edge && e.At > at && e.Verified != "" {
			best, at = e.Verified, e.At
		}
	}
	return best
}

func topErrors(m map[string]int, n int) []KV {
	var out []KV
	for k, v := range m {
		if v > 0 {
			out = append(out, KV{k, v})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Kind < out[j].Kind
	})
	if len(out) > n {
		out = out[:n]
	}
	return out
}

func pathLabel(p PathSum) string {
	if p.Name != "" {
		return p.Name
	}
	if p.Carrier != "" {
		return p.Carrier
	}
	return p.Key
}

func day(ts int64) string { return time.Unix(ts, 0).UTC().Format("2006-01-02 15:04") }

func pct(r float64) int { return int(r*100 + 0.5) }

// Summarize builds one summary per user from reports (any order).
func Summarize(rs []Report) []UserSum {
	by := map[string][]Report{}
	for _, r := range rs {
		by[r.User] = append(by[r.User], r)
	}
	var out []UserSum
	for user, list := range by {
		sort.SliceStable(list, func(i, j int) bool { return list[i].Received < list[j].Received })
		out = append(out, summarizeUser(user, list))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].User < out[j].User })
	return out
}

type pathAcc struct {
	PathSum
	errs  map[string]int
	pings []float64
}

type netAcc struct {
	NetSum
	nets  map[string]bool
	paths map[string]*NetPath
	edges map[string]*NetEdge
}

func summarizeUser(user string, list []Report) UserSum {
	u := UserSum{User: user, Reports: len(list)}
	paths := map[string]*pathAcc{}
	var order []string
	nets := map[string]*netAcc{}
	var netOrder []string
	for _, r := range list {
		u.LastReport, u.App, u.OS, u.Net = r.Received, r.App, r.OS, r.Net
		u.AndroidSDK, u.BatteryRestricted = r.AndroidSDK, r.BatteryRestricted
		for _, c := range r.Crashes {
			u.Crashes++
			if c.At >= u.LastCrashAt {
				u.LastCrashAt, u.LastCrashType = c.At, c.Type
			}
		}
		start := r.Since
		if start <= 0 {
			start = r.Received
		}
		byKey := map[string]Path{}
		for _, p := range r.Paths {
			id := pathID(p)
			byKey[id] = p
			a := paths[id]
			if a == nil {
				a = &pathAcc{errs: map[string]int{}}
				a.Since = start
				paths[id] = a
				order = append(order, id)
			}
			if start < a.Since {
				a.Since = start
			}
			a.Key, a.Name, a.Carrier = p.Key, p.Name, p.Carrier
			a.Connects += p.Connects
			a.Fails += p.Fails
			a.Drops += p.Drops
			a.ConnectedS += p.ConnectedS
			for k, v := range p.Errors {
				a.errs[k] += v
			}
			if p.PingMS > 0 {
				a.pings = append(a.pings, p.PingMS)
			}
			if p.DownMbit > 0 || p.UpMbit > 0 {
				a.DownMbit, a.UpMbit, a.SpeedAt = p.DownMbit, p.UpMbit, r.Received
			}
			if p.Edge != "" {
				a.Edge, a.EdgeVerified = p.Edge, verifiedFor(p)
			}
		}
		for _, n := range r.Networks {
			id := netID(n)
			a := nets[id]
			if a == nil {
				a = &netAcc{nets: map[string]bool{}, paths: map[string]*NetPath{}, edges: map[string]*NetEdge{}}
				a.Label = netLabel(n)
				nets[id] = a
				netOrder = append(netOrder, id)
			}
			a.Reports++
			a.ASN = n.ASN
			for _, f := range []struct {
				dst *string
				v   string
			}{{&a.Org, n.Org}, {&a.CC, n.CC}, {&a.Operator, n.Operator}, {&a.MCCMNC, n.MCCMNC}} {
				if f.v != "" {
					*f.dst = f.v
				}
			}
			if n.Net != "" {
				a.nets[n.Net] = true
			}
			keys := n.Paths
			if len(keys) == 0 && len(r.Networks) == 1 {
				for id := range byKey {
					keys = append(keys, id)
				}
			}
			for _, k := range keys {
				p, ok := byKey[k]
				if !ok {
					continue
				}
				np := a.paths[k]
				if np == nil {
					np = &NetPath{}
					a.paths[k] = np
				}
				np.Name, np.Carrier = p.Name, p.Carrier
				np.Connects += p.Connects
				np.Fails += p.Fails
				if p.Edge != "" {
					ek := k + "|" + p.Edge
					ne := a.edges[ek]
					if ne == nil {
						ne = &NetEdge{Path: p.Name, IP: p.Edge}
						a.edges[ek] = ne
					}
					ne.Verified = verifiedFor(p)
					ne.Connects += p.Connects
					ne.Fails += p.Fails
				}
			}
		}
	}
	for _, id := range order {
		a := paths[id]
		a.FailRate = rate(a.Fails, a.Connects)
		a.TopErrors = topErrors(a.errs, 3)
		a.MedianPingMS = median(a.pings)
		u.Paths = append(u.Paths, a.PathSum)
	}
	sort.SliceStable(u.Paths, func(i, j int) bool { return pathLabel(u.Paths[i]) < pathLabel(u.Paths[j]) })
	for _, id := range netOrder {
		a := nets[id]
		for n := range a.nets {
			a.Nets = append(a.Nets, n)
		}
		sort.Strings(a.Nets)
		for _, np := range a.paths {
			np.FailRate = rate(np.Fails, np.Connects)
			a.Paths = append(a.Paths, *np)
		}
		sort.Slice(a.Paths, func(i, j int) bool { return a.Paths[i].Name < a.Paths[j].Name })
		for _, ne := range a.edges {
			ne.FailRate = rate(ne.Fails, ne.Connects)
			a.Edges = append(a.Edges, *ne)
		}
		sort.Slice(a.Edges, func(i, j int) bool {
			if a.Edges[i].Path != a.Edges[j].Path {
				return a.Edges[i].Path < a.Edges[j].Path
			}
			return a.Edges[i].IP < a.Edges[j].IP
		})
		u.Networks = append(u.Networks, a.NetSum)
	}
	sort.SliceStable(u.Networks, func(i, j int) bool { return u.Networks[i].Label < u.Networks[j].Label })
	u.Problems = problems(u)
	return u
}

func netID(n Network) string {
	if n.ASN != 0 {
		return fmt.Sprintf("as%d", n.ASN)
	}
	return "op|" + n.Operator + "|" + n.MCCMNC + "|" + n.Net
}

func netLabel(n Network) string {
	switch {
	case n.ASN != 0:
		l := fmt.Sprintf("AS%d", n.ASN)
		if n.Org != "" {
			l += " " + n.Org
		}
		return l
	case n.Operator != "" || n.MCCMNC != "":
		return strings.TrimSpace(fmt.Sprintf("%s %s", n.Operator, n.MCCMNC))
	}
	return "unknown network"
}

// Problems lists what is wrong in one user's summary (the `!` lines of the text report).
func Problems(u UserSum) []string { return problems(u) }

func problems(u UserSum) []string {
	var out []string
	flagged := map[string]bool{}
	for _, p := range u.Paths {
		if p.Connects >= flagMinConnects && p.FailRate >= flagFailRate {
			flagged[p.Name+"|"+p.Carrier] = true
			s := fmt.Sprintf("%s fails %d%% (%d of %d) since %s", pathLabel(p), pct(p.FailRate), p.Fails, p.Connects, day(p.Since))
			if len(p.TopErrors) > 0 {
				s += ", mostly " + p.TopErrors[0].Kind
			}
			out = append(out, s)
		}
	}
	for _, n := range u.Networks {
		for _, p := range n.Paths {
			if p.Connects >= flagMinConnects && p.FailRate >= flagFailRate && !flagged[p.Name+"|"+p.Carrier] {
				out = append(out, fmt.Sprintf("%s fails %d%% (%d of %d) on %s", p.Name, pct(p.FailRate), p.Fails, p.Connects, n.Label))
			}
		}
	}
	if u.Crashes > 0 {
		out = append(out, fmt.Sprintf("%d crash(es), last %q at %s", u.Crashes, u.LastCrashType, day(u.LastCrashAt)))
	}
	if u.BatteryRestricted {
		out = append(out, "battery restrictions apply to the app (it may be stopped in the background)")
	}
	return out
}

// WriteText prints summaries for people.
func WriteText(w io.Writer, sums []UserSum, now time.Time) {
	if len(sums) == 0 {
		fmt.Fprintln(w, "no reports in this window")
		return
	}
	for i, u := range sums {
		if i > 0 {
			fmt.Fprintln(w)
		}
		ago := now.Sub(time.Unix(u.LastReport, 0)).Round(time.Minute)
		fmt.Fprintf(w, "%s: %d report(s), last %s UTC (%s ago), app %s, %s, net %s\n",
			u.User, u.Reports, day(u.LastReport), ago, orDash(u.App), orDash(u.OS), orDash(u.Net))
		tw := tabwriter.NewWriter(w, 2, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  path\tcarrier\tconnects\tfails\trate\tping\tspeed d/u\tedge (verified)\terrors")
		for _, p := range u.Paths {
			edge := "-"
			if p.Edge != "" {
				edge = p.Edge + " (" + p.EdgeVerified + ")"
			}
			ping, speed := "-", "-"
			if p.MedianPingMS > 0 {
				ping = fmt.Sprintf("%.0f ms", p.MedianPingMS)
			}
			if p.SpeedAt > 0 {
				speed = fmt.Sprintf("%.1f/%.1f Mbit", p.DownMbit, p.UpMbit)
			}
			var es []string
			for _, e := range p.TopErrors {
				es = append(es, fmt.Sprintf("%s %d", e.Kind, e.Count))
			}
			fmt.Fprintf(tw, "  %s\t%s\t%d\t%d\t%d%%\t%s\t%s\t%s\t%s\n", pathLabel(p), orDash(p.Carrier), p.Connects, p.Fails,
				pct(p.FailRate), ping, speed, edge, orDash(strings.Join(es, ", ")))
		}
		tw.Flush()
		for _, n := range u.Networks {
			var ps []string
			for _, p := range n.Paths {
				if p.Connects == 0 {
					continue
				}
				if p.FailRate >= flagFailRate {
					ps = append(ps, fmt.Sprintf("%s fails %d%%", p.Name, pct(p.FailRate)))
				} else {
					ps = append(ps, fmt.Sprintf("%s ok %d%%", p.Name, 100-pct(p.FailRate)))
				}
			}
			extra := n.CC
			if n.ASN != 0 {
				extra = strings.TrimSpace(extra + " " + n.Operator + " " + n.MCCMNC)
			}
			if extra != "" {
				extra = " (" + extra + ")"
			}
			fmt.Fprintf(w, "  network %s%s [%s]: %s\n", n.Label, extra, orDash(strings.Join(n.Nets, "/")), orDash(strings.Join(ps, ", ")))
			for _, e := range n.Edges {
				fmt.Fprintf(w, "    edge %s via %s: %d%% ok of %d (%s)\n", e.IP, e.Path, 100-pct(e.FailRate), e.Connects, e.Verified)
			}
		}
		fmt.Fprintf(w, "  crashes: %d\n", u.Crashes)
		for _, p := range u.Problems {
			fmt.Fprintf(w, "  ! %s\n", p)
		}
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
