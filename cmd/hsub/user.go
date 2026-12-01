package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"strings"
	"text/tabwriter"
	"time"

	"hsub/internal/config"
	"hsub/internal/hline"
	"hsub/internal/upstream"
	"hsub/internal/users"
)

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

// parseArgs parses flags that may come before or after the one positional argument (the user name).
func parseArgs(fs *flag.FlagSet, args []string, wantName bool) (string, error) {
	name := ""
	for {
		if err := fs.Parse(args); err != nil {
			return "", err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			break
		}
		if name != "" || !wantName {
			return "", fmt.Errorf("unexpected argument %q", rest[0])
		}
		name, args = rest[0], rest[1:]
	}
	if wantName && name == "" {
		return "", errors.New("a user name is required")
	}
	return name, nil
}

type hstunFlags struct {
	lines, pairs, names listFlag
}

func (h *hstunFlags) register(fs *flag.FlagSet) {
	fs.Var(&h.lines, "hstun", "hstun://... share line (repeatable)")
	fs.Var(&h.pairs, "hstun-pair", "hstun-pair:... code (repeatable)")
	fs.Var(&h.names, "hstun-name", "name for the matching --hstun-pair / --hstun line (repeatable, same order)")
}

// build turns the flags into stored lines. defName is used when a line has no name.
func (h *hstunFlags) build(defName string) ([]users.HLine, error) {
	var out []users.HLine
	nth := func(i int) string {
		if i < len(h.names) {
			return h.names[i]
		}
		return ""
	}
	for i, l := range h.lines {
		n := nth(i)
		norm, err := hline.Normalize(l, n)
		if err != nil {
			return nil, err
		}
		p, _ := hline.Parse(norm)
		if p.Name == "" {
			p.Name = defName
			norm = hline.Format(p.Body, p.Name)
		}
		out = append(out, users.HLine{Name: p.Name, Line: norm})
	}
	for i, c := range h.pairs {
		n := nth(len(h.lines) + i)
		if n == "" {
			n = defName
		}
		l, err := hline.FromPair(c, n)
		if err != nil {
			return nil, err
		}
		out = append(out, users.HLine{Name: n, Line: l})
	}
	return out, nil
}

func userURL(cfg *config.Config, u *users.User) string {
	p := "/" + cfg.BasePath + "/" + u.Token
	if cfg.PublicBase == "" {
		return p
	}
	return strings.TrimRight(cfg.PublicBase, "/") + p
}

func cmdUser(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("user: add|list|show|rotate-token|disable|enable|remove|set-hstun")
	}
	sub, args := args[0], args[1:]
	fs := newFlagSet("user " + sub)
	cp := configFlag(fs)
	var (
		ups, jups listFlag
		hf        hstunFlags
		title     = fs.String("title", "", "profile title")
		interval  = fs.Int("interval", 0, "update interval in hours")
		total     = fs.Int64("total", 0, "total bytes (used when the upstream sends none)")
		expire    = fs.Int64("expire", 0, "expiry, unix seconds")
		showURL   = fs.Bool("url", false, "print only the subscription URL")
		add       = fs.Bool("add", false, "add to the existing hstun lines instead of replacing them")
		clear     = fs.Bool("clear", false, "remove all hstun lines")
	)
	fs.Var(&ups, "upstream", "3x-ui subscription URL (repeatable)")
	fs.Var(&jups, "json-upstream", "3x-ui JSON subscription URL (repeatable)")
	hf.register(fs)
	name, err := parseArgs(fs, args, sub != "list")
	if err != nil {
		return err
	}
	cfg, err := config.Load(*cp)
	if err != nil {
		return err
	}
	path := cfg.UsersFile
	switch sub {
	case "add":
		if !users.ValidName(name) {
			return errors.New("the name must be 1-64 of A-Z a-z 0-9 . _ @ + -")
		}
		lines, err := hf.build(name)
		if err != nil {
			return err
		}
		tok, err := users.NewToken()
		if err != nil {
			return err
		}
		u := users.User{Name: name, Token: tok, Upstreams: ups, JSONUpstreams: jups, HStun: lines, Title: *title,
			Interval: *interval, Total: *total, Expire: *expire, Enabled: true, Created: time.Now().UTC()}
		if err := users.Update(path, func(f *users.File) error {
			if f.Find(name) != nil {
				return fmt.Errorf("user %s exists", name)
			}
			f.Users = append(f.Users, u)
			return nil
		}); err != nil {
			return err
		}
		fmt.Fprintf(out, "user %s added\n%s\n", name, userURL(cfg, &u))
		if cfg.PublicBase == "" {
			fmt.Fprintln(out, "(set public_base in the config to see the full URL)")
		}
		fmt.Fprintln(out, "The URL is the user's secret: send it only to that user.")
		return nil
	case "list":
		f, err := users.Read(path)
		if err != nil {
			return err
		}
		if len(f.Users) == 0 {
			fmt.Fprintln(out, "no users yet (hsub user add NAME --upstream URL)")
			return nil
		}
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tSTATE\tUPSTREAMS\tHSTUN (key ids)\tCREATED")
		for _, u := range f.Users {
			fmt.Fprintf(tw, "%s\t%s\t%d+%d\t%s\t%s\n", u.Name, state(u), len(u.Upstreams), len(u.JSONUpstreams), keyIDs(u), u.Created.Format("2006-01-02"))
		}
		return tw.Flush()
	case "show":
		f, err := users.Read(path)
		if err != nil {
			return err
		}
		u := f.Find(name)
		if u == nil {
			return fmt.Errorf("no user %s", name)
		}
		if *showURL {
			fmt.Fprintln(out, userURL(cfg, u))
			return nil
		}
		fmt.Fprintf(out, "name:      %s\nstate:     %s\ncreated:   %s\ntitle:     %s\ninterval:  %d\n", u.Name, state(*u), u.Created.Format(time.RFC3339), u.Title, u.Interval)
		for _, x := range u.Upstreams {
			fmt.Fprintf(out, "upstream:  %s\n", redactURL(x))
		}
		for _, x := range u.JSONUpstreams {
			fmt.Fprintf(out, "json:      %s\n", redactURL(x))
		}
		for _, h := range u.HStun {
			p, _ := hline.Parse(h.Line)
			fmt.Fprintf(out, "hstun:     %s  [%s]\n", h.Name, hline.KeyID(p.Body))
		}
		fmt.Fprintln(out, "(hsub user show NAME --url prints the secret URL)")
		return nil
	case "rotate-token":
		var u users.User
		if err := mutate(path, name, func(x *users.User) error {
			t, err := users.NewToken()
			if err != nil {
				return err
			}
			x.Token = t
			u = *x
			return nil
		}); err != nil {
			return err
		}
		fmt.Fprintf(out, "new URL for %s (the old one stops working within a few seconds):\n%s\n", name, userURL(cfg, &u))
		return nil
	case "disable", "enable":
		on := sub == "enable"
		if err := mutate(path, name, func(x *users.User) error { x.Enabled, x.SyncDisabled = on, false; return nil }); err != nil {
			return err
		}
		fmt.Fprintf(out, "user %s %sd\n", name, sub)
		return nil
	case "remove":
		if err := users.Update(path, func(f *users.File) error {
			for i := range f.Users {
				if f.Users[i].Name == name {
					f.Users = append(f.Users[:i], f.Users[i+1:]...)
					return nil
				}
			}
			return fmt.Errorf("no user %s", name)
		}); err != nil {
			return err
		}
		fmt.Fprintf(out, "user %s removed\n", name)
		return nil
	case "set-hstun":
		lines, err := hf.build(name)
		if err != nil {
			return err
		}
		if len(lines) == 0 && !*clear {
			return errors.New("give --hstun or --hstun-pair (or --clear to remove all)")
		}
		if err := mutate(path, name, func(x *users.User) error {
			if *add {
				x.HStun = append(x.HStun, lines...)
			} else {
				x.HStun = lines
			}
			return nil
		}); err != nil {
			return err
		}
		fmt.Fprintf(out, "user %s: hstun lines updated\n", name)
		return nil
	}
	return fmt.Errorf("unknown user command %q", sub)
}

func mutate(path, name string, fn func(*users.User) error) error {
	return users.Update(path, func(f *users.File) error {
		u := f.Find(name)
		if u == nil {
			return fmt.Errorf("no user %s", name)
		}
		return fn(u)
	})
}

func state(u users.User) string {
	switch {
	case u.Enabled:
		return "enabled"
	case u.SyncDisabled:
		return "disabled (sync)"
	}
	return "disabled"
}

func keyIDs(u users.User) string {
	if len(u.HStun) == 0 {
		return "-"
	}
	var ids []string
	for _, h := range u.HStun {
		p, err := hline.Parse(h.Line)
		if err != nil {
			ids = append(ids, "?")
			continue
		}
		ids = append(ids, hline.KeyID(p.Body))
	}
	return strings.Join(ids, " ")
}

// redactURL keeps scheme and host and hides the path (it holds the subscription id).
func redactURL(s string) string {
	u, err := url.Parse(s)
	if err != nil {
		return "?"
	}
	return u.Scheme + "://" + upstream.Host(s) + "/..."
}
