// Command hsub is a small subscription server: it merges a user's 3x-ui subscription with the user's
// hstun lines and serves the result on a secret URL.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"hsub/internal/config"
	"hsub/internal/server"
	"hsub/internal/users"
	"hsub/internal/xui"
)

var version = "0.2.1"

const defaultConfig = "/etc/hsub/hsub.toml"

const usage = `hsub ` + "%s" + `: subscription server for 3x-ui + hstun

  hsub serve   [-config FILE]            run the server
  hsub check   [-config FILE]            check the config and the users file
  hsub sync    [-config FILE] [--dry-run]   create/update users from the 3x-ui panel ([xui] in the config)
  hsub user add NAME --upstream URL [--upstream URL] [--json-upstream URL]
               [--hstun 'hstun://...#name'] [--hstun-pair 'hstun-pair:...' --hstun-name N]
               [--title T] [--interval HOURS] [--total BYTES] [--expire UNIX]
  hsub user list | show NAME [--url] | rotate-token NAME | disable NAME | enable NAME | remove NAME
  hsub user set-hstun NAME [--add] [--clear] [--hstun L] [--hstun-pair P --hstun-name N]
  hsub user set-usage NAME --file FILE|- [--exit NAME] | --clear   (usage from hstun-ctl user usage NAME --json)
  hsub report  [--user NAME] [--since 24h|7d] [--json]   summaries of PTunnel diagnostics reports
  hsub report show NAME [--last N]       raw reports (pretty JSON, logs included)
  hsub report --notify                   send report flags (once per problem per day) to Telegram
  hsub notify set --telegram-token-file F --chat-id N | test | off | status
  hsub asn-update [--url URL]            download the IP-to-ASN table (iptoasn.com) into data_dir
  hsub version

The config is read from -config, $HSUB_CONFIG or ` + defaultConfig + `.
`

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "hsub:", err)
		os.Exit(1)
	}
}

func run(args []string, out, errw io.Writer) error {
	if len(args) == 0 {
		fmt.Fprintf(errw, usage, version)
		return errors.New("a command is required")
	}
	switch args[0] {
	case "serve":
		return cmdServe(args[1:])
	case "check":
		return cmdCheck(args[1:], out)
	case "sync":
		return cmdSync(args[1:], out)
	case "user":
		return cmdUser(args[1:], out)
	case "report":
		return cmdReport(args[1:], out)
	case "notify":
		return cmdNotify(args[1:], out)
	case "asn-update":
		return cmdASNUpdate(args[1:], out)
	case "version", "-v", "--version":
		fmt.Fprintln(out, "hsub", version)
		return nil
	case "help", "-h", "--help":
		fmt.Fprintf(out, usage, version)
		return nil
	}
	fmt.Fprintf(errw, usage, version)
	return fmt.Errorf("unknown command %q", args[0])
}

func configFlag(fs *flag.FlagSet) *string {
	def := os.Getenv("HSUB_CONFIG")
	if def == "" {
		def = defaultConfig
	}
	return fs.String("config", def, "config file")
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func cmdServe(args []string) error {
	fs := newFlagSet("serve")
	cp := configFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load(*cp)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	s, err := server.New(cfg, log, server.Options{})
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	if h, _, _ := net.SplitHostPort(cfg.Listen); !isLoopback(h) {
		log.Warn("listening on a non-loopback address: put TLS in front and firewall the port", "listen", cfg.Listen)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go s.Watch(ctx)
	hs := s.HTTPServer()
	errc := make(chan error, 1)
	go func() { errc <- hs.Serve(ln) }()
	log.Info("hsub listening", "version", version, "listen", cfg.Listen)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := hs.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func isLoopback(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func cmdCheck(args []string, out io.Writer) error {
	fs := newFlagSet("check")
	cp := configFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load(*cp)
	if err != nil {
		return err
	}
	f, err := users.Read(cfg.UsersFile)
	if err != nil {
		return err
	}
	if w := users.CheckMode(cfg.UsersFile); w != "" {
		fmt.Fprintln(out, "warning:", w)
	}
	fmt.Fprintf(out, "ok: config %s, %d users in %s\n", *cp, len(f.Users), cfg.UsersFile)
	return nil
}

func cmdSync(args []string, out io.Writer) error {
	fs := newFlagSet("sync")
	cp := configFlag(fs)
	dry := fs.Bool("dry-run", false, "show what would change")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load(*cp)
	if err != nil {
		return err
	}
	if !cfg.XUI.Enabled {
		return errors.New("[xui] is not enabled in the config")
	}
	user, pass, err := xui.ReadCredentials(cfg.XUI.CredentialsFile)
	if err != nil {
		return err
	}
	c, err := xui.New(cfg.XUI.PanelURL, user, pass, nil)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	clients, err := c.FetchClients(ctx)
	if err != nil {
		return err
	}
	opts := xui.Options{SubBase: cfg.XUI.SubBase, SubJSONBase: cfg.XUI.SubJSONBase, DisableMissing: cfg.XUI.DisableMissing}
	var rep xui.Report
	if *dry {
		f, err := users.Read(cfg.UsersFile)
		if err != nil {
			return err
		}
		if rep, err = xui.Sync(f, clients, opts); err != nil {
			return err
		}
	} else {
		err = users.Update(cfg.UsersFile, func(f *users.File) error {
			var e error
			rep, e = xui.Sync(f, clients, opts)
			return e
		})
		if err != nil {
			return err
		}
	}
	pre := ""
	if *dry {
		pre = "would be "
	}
	fmt.Fprintf(out, "%d panel clients; %sadded: %v, updated: %v, disabled: %v, enabled: %v\n",
		len(clients), pre, rep.Added, rep.Updated, rep.Disabled, rep.Enabled)
	return nil
}
