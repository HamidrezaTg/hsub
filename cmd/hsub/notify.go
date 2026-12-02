package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hsub/internal/config"
	"hsub/internal/notify"
)

// cmdNotify is `hsub notify set|test|off|status`: the optional Telegram settings for report flags.
func cmdNotify(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("notify: set|test|off|status")
	}
	sub, args := args[0], args[1:]
	fs := newFlagSet("notify " + sub)
	cp := configFlag(fs)
	tokenFile := fs.String("telegram-token-file", "", "set: file holding the bot token (- for stdin); the token is never taken from the command line")
	chat := fs.String("chat-id", "", "set: Telegram chat id (negative for groups) or @channel")
	if _, err := parseArgs(fs, args, false); err != nil {
		return err
	}
	cfg, err := config.Load(*cp)
	if err != nil {
		return err
	}
	path := cfg.NotifyFile
	switch sub {
	case "set":
		if *tokenFile == "" || *chat == "" {
			return errors.New("usage: hsub notify set --telegram-token-file FILE --chat-id N")
		}
		var b []byte
		if *tokenFile == "-" {
			b, err = io.ReadAll(io.LimitReader(stdin, 4096))
		} else {
			b, err = os.ReadFile(*tokenFile)
		}
		if err != nil {
			return err
		}
		c := notify.Config{Token: strings.TrimSpace(string(b)), ChatID: strings.TrimSpace(*chat)}
		if err := notify.Save(path, c); err != nil {
			return err
		}
		fmt.Fprintf(out, "saved %s (0600); try: hsub-ctl notify test\n", path)
		return nil
	case "off":
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		fmt.Fprintln(out, "notifications off (token file removed)")
		return nil
	case "status":
		c, err := notify.Load(path)
		if err != nil {
			return err
		}
		if c == nil {
			fmt.Fprintln(out, "notifications: off")
		} else {
			fmt.Fprintf(out, "notifications: on (Telegram chat %s, token set)\n", c.ChatID)
		}
		return nil
	case "test":
		c, err := notify.Load(path)
		if err != nil {
			return err
		}
		if c == nil {
			return errors.New("notifications are off (hsub notify set ...)")
		}
		host, _ := os.Hostname()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := notify.Send(ctx, *c, "hsub test message from "+host); err != nil {
			return err
		}
		fmt.Fprintln(out, "test message sent")
		return nil
	}
	return fmt.Errorf("unknown notify command %q", sub)
}

// sendFlags sends the report problems that were not sent today to Telegram (hsub report --notify).
func sendFlags(cfg *config.Config, problems map[string][]string, now time.Time, out io.Writer) error {
	c, err := notify.Load(cfg.NotifyFile)
	if err != nil {
		return err
	}
	if c == nil {
		return errors.New("--notify: notifications are off (hsub notify set ...)")
	}
	dd := notify.LoadDedupe(filepath.Join(cfg.DataDir, "notify.state"), now)
	var lines []string
	for _, user := range sortedKeys(problems) {
		for _, p := range problems[user] {
			if dd.Fresh(notify.Key(user, p), now) {
				lines = append(lines, "! "+user+": "+p)
			}
		}
	}
	if len(lines) == 0 {
		fmt.Fprintln(out, "notify: nothing new to send")
		return nil
	}
	if err := notify.Send(context.Background(), *c, "hsub report flags\n"+strings.Join(lines, "\n")); err != nil {
		return err // the state is not saved: the next run tries again
	}
	if err := dd.Save(); err != nil {
		return err
	}
	fmt.Fprintf(out, "notify: sent %d problem(s)\n", len(lines))
	return nil
}

func sortedKeys(m map[string][]string) []string {
	var k []string
	for x := range m {
		k = append(k, x)
	}
	for i := 1; i < len(k); i++ {
		for j := i; j > 0 && k[j] < k[j-1]; j-- {
			k[j], k[j-1] = k[j-1], k[j]
		}
	}
	return k
}
