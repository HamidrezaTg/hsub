package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"hsub/internal/asn"
	"hsub/internal/config"
	"hsub/internal/reports"
	"hsub/internal/users"
)

// parseSince accepts Go durations plus a "d" suffix for days ("24h", "7d").
func parseSince(s string) (time.Duration, error) {
	var d time.Duration
	if n, ok := strings.CutSuffix(s, "d"); ok {
		v, err := strconv.ParseFloat(n, 64)
		if err != nil {
			return 0, fmt.Errorf("--since %q: use 24h or 7d", s)
		}
		d = time.Duration(v * float64(24*time.Hour))
	} else {
		var err error
		if d, err = time.ParseDuration(s); err != nil {
			return 0, fmt.Errorf("--since %q: use 24h or 7d", s)
		}
	}
	if d <= 0 {
		return 0, fmt.Errorf("--since %q must be positive", s)
	}
	return d, nil
}

func cmdReport(args []string, out io.Writer) error {
	if len(args) > 0 && args[0] == "show" {
		return cmdReportShow(args[1:], out)
	}
	fs := newFlagSet("report")
	cp := configFlag(fs)
	user := fs.String("user", "", "only this user")
	since := fs.String("since", "7d", "window, e.g. 24h or 7d")
	asJSON := fs.Bool("json", false, "machine-readable output")
	notifyFlags := fs.Bool("notify", false, "send the problems not sent today to Telegram (hsub notify set first) instead of printing the report")
	if _, err := parseArgs(fs, args, false); err != nil {
		return err
	}
	win, err := parseSince(*since)
	if err != nil {
		return err
	}
	cfg, err := config.Load(*cp)
	if err != nil {
		return err
	}
	if *user != "" {
		if err := knownUser(cfg, *user); err != nil {
			return err
		}
	}
	now := time.Now()
	rs, err := reports.Load(cfg.DataDir, now.Add(-win), *user)
	if err != nil {
		return err
	}
	sums := reports.Summarize(rs)
	if *notifyFlags {
		pr := map[string][]string{}
		for _, u := range sums {
			if p := reports.Problems(u); len(p) > 0 {
				pr[u.User] = p
			}
		}
		return sendFlags(cfg, pr, now, out)
	}
	if *asJSON {
		if sums == nil {
			sums = []reports.UserSum{}
		}
		b, err := json.MarshalIndent(sums, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(out, string(b))
		return nil
	}
	reports.WriteText(out, sums, now)
	return nil
}

func knownUser(cfg *config.Config, name string) error {
	f, err := users.Read(cfg.UsersFile)
	if err != nil {
		return err
	}
	for _, u := range f.Users {
		if u.Name == name {
			return nil
		}
	}
	return fmt.Errorf("no user %q", name)
}

func cmdReportShow(args []string, out io.Writer) error {
	fs := newFlagSet("report show")
	cp := configFlag(fs)
	last := fs.Int("last", 1, "how many of the newest reports")
	name, err := parseArgs(fs, args, true)
	if err != nil {
		return err
	}
	if *last < 1 {
		return errors.New("--last must be at least 1")
	}
	cfg, err := config.Load(*cp)
	if err != nil {
		return err
	}
	rs, err := reports.Load(cfg.DataDir, time.Time{}, name)
	if err != nil {
		return err
	}
	if len(rs) == 0 {
		return fmt.Errorf("no reports from %q", name)
	}
	if len(rs) > *last {
		rs = rs[len(rs)-*last:]
	}
	for i, r := range rs {
		var b bytes.Buffer
		if err := json.Indent(&b, bytes.TrimSpace(r.Raw), "", "  "); err != nil {
			return err
		}
		if i > 0 {
			fmt.Fprintln(out)
		}
		fmt.Fprintln(out, b.String())
	}
	return nil
}

func cmdASNUpdate(args []string, out io.Writer) error {
	fs := newFlagSet("asn-update")
	cp := configFlag(fs)
	url := fs.String("url", asn.DefaultURL, "table URL")
	if _, err := parseArgs(fs, args, false); err != nil {
		return err
	}
	cfg, err := config.Load(*cp)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	n, err := asn.Download(ctx, *url, cfg.ASNPath())
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "ok: %d ranges in %s (the server picks it up within a minute)\n", n, cfg.ASNPath())
	return nil
}
