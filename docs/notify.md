# Telegram alerts for report flags

Optional. hsub can message you when the diagnostics reports (docs/reports.md) flag a problem. Nothing is sent unless you set it up.

## Setup

```bash
# the token goes in through a file or stdin, never an argument (it would show in ps and shell history)
install -m 0600 /dev/null /root/tg.token && "${EDITOR:-nano}" /root/tg.token
hsub-ctl notify set --telegram-token-file - --chat-id 123456789 < /root/tg.token     # hsub runs as its own user; stdin works for it
hsub-ctl notify test       # sends "hsub test message from <host>"
hsub-ctl notify status     # on/off and the chat id; the token is never printed
hsub-ctl notify off        # removes the file
```

`notify.conf` (`notify_file`, default `/etc/hsub/notify.conf`) is two lines, `TELEGRAM_TOKEN=` and `TELEGRAM_CHAT_ID=`, mode 0600; hsub
refuses a copy that others can read. Group chat ids are negative, a channel can be `@name`.

## What is sent

`hsub-ctl report --since 24h --notify` runs the same summaries as `hsub-ctl report` and sends only the flagged problems
(a path failing at least half of at least 5 connects, the same on one network, crashes, battery restrictions) as one message.
A problem is sent once per day: the text is compared with its numbers removed, so "chunk CF fails 80% (8 of 10)" and "fails 85%
(17 of 20)" are the same problem. State is `data_dir/notify.state` (0600); entries older than a week are dropped. When Telegram
refuses the message the command fails and the problems stay unsent, so the next run tries again. Run it from cron or a timer:

```ini
# /etc/systemd/system/hsub-flags.service
[Service]
Type=oneshot
ExecStart=/usr/local/bin/hsub-ctl report --since 24h --notify
# /etc/systemd/system/hsub-flags.timer:  [Timer] OnCalendar=hourly  [Install] WantedBy=timers.target
```

## Tests and privacy

The token travels only inside the request URL to `api.telegram.org` (Go's HTTP client) and is removed from every error text. Tests
point `HSUB_TELEGRAM_API` at a fake endpoint. Report bodies, user tokens and client addresses are never sent: only user names and the
summary lines.
