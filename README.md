# hsub

> **hsub moved into hstun.** This repository is archived. The panel, the node agent and everything else of hsub now live in
> [HamidrezaTg/hstun](https://github.com/HamidrezaTg/hstun) (hstun 0.12.0 and later): `hstun panel ...`, `hstun node-agent ...`,
> `hstun-ctl panel ...`. Docs: [docs/hsub](https://github.com/HamidrezaTg/hstun/tree/main/docs/hsub). The full history was merged there.
> To move an existing hsub 0.2.x install: update hstun to 0.12.0 or later, then `hstun-ctl panel adopt-hsub`.

[English](README.md) · [فارسی](README.fa.md)

A small subscription server. It merges, per user, the user's **3x-ui** subscription with the user's **hstun** keys and
serves the result on one secret URL that PTunnel, v2rayNG, Hiddify and similar apps can import.

```
 3x-ui panel  ── /sub/<subId> ──┐
 (vless, vmess, trojan, ss)      ├──▶  hsub  ──▶  https://sub.example.org/<base_path>/<token>
 users file (hstun lines)  ──────┘     (merge, cache, headers)      one URL per user
```

Version 0.1.0. Pre-release, not independently audited.

## What it does

- Fetches the user's upstream subscription(s) (10 s timeout, 1 MB cap, 5 min cache, stale copy served up to 24 h when the
  panel is down), decodes base64 (standard or URL-safe, padding optional) or plain lines.
- Adds the user's hstun lines: `hstun://<body>#<name>`. Clients that do not know the scheme skip those lines; PTunnel uses them.
- Passes `Subscription-Userinfo`, `Profile-Update-Interval`, `Profile-Title`, `Support-Url` and `Profile-Web-Page-Url` from the
  first upstream; when the panel sends none, it uses the values set for the user (interval default 12 h, optional total and expiry).
- Output formats: base64 (default), `?format=plain`, `?format=json` (see below).
- Every other URL, method and wrong token gets a small decoy 404 page after a short random delay. Per-IP rate limit.

## Quick start

On the server that will run hsub, as root:

```bash
bash <(curl -Ls https://raw.githubusercontent.com/HamidrezaTg/hsub/main/install.sh) install --public-base https://sub.example.org
```

It creates the `hsub` system user, `/etc/hsub/hsub.toml` (random `base_path`), a hardened systemd unit and `hsub-ctl`.
Then:

1. Put TLS in front. Examples: [deploy/nginx.example.conf](deploy/nginx.example.conf) and
   [deploy/cloudflared.example.yml](deploy/cloudflared.example.yml). Proxy only `/<base_path>/` to `127.0.0.1:18480`.
   Behind a proxy set `trust_proxy = true` so the rate limit sees the real client address.
2. Add a user, with the user's 3x-ui subscription and an hstun pair code (from `hstun-ctl user add`):

   ```bash
   hsub-ctl user add alice \
     --upstream 'https://panel.example.org:2096/sub/SUBID' \
     --hstun-pair 'hstun-pair:...' --hstun-name 'Alice phone'
   ```
3. Print and send the URL privately: `hsub-ctl user show alice --url`.

The server notices changes to the users file within 5 seconds (or `hsub-ctl reload`).

### User commands

| command | |
|---|---|
| `user add NAME --upstream URL [--upstream URL] [--json-upstream URL] [--hstun L] [--hstun-pair P --hstun-name N] [--title T] [--interval H] [--total BYTES] [--expire UNIX]` | create |
| `user list` | names, state, counts, hstun key ids only (never the keys) |
| `user show NAME [--url]` | details; `--url` prints the secret URL (needs `public_base`) and, under it, the URL on each `mirrors` base |
| `user rotate-token NAME` | new URL, the old one stops working |
| `user disable NAME` / `enable NAME` / `remove NAME` | |
| `user set-hstun NAME [--add] [--clear] --hstun L / --hstun-pair P --hstun-name N` | replace or add hstun lines |
| `user set-hstun NAME --file FILE\|-` / `--add-file FILE\|-` | replace, or add to, the hstun lines with the output of `hstun-ctl user lines` (lines or `--json`) |

### One subscription, every way to reach the exit

`hstun-ctl user lines NAME` (on the exit) prints one `hstun://` line per public path and carrier of that user (direct
WebSocket, a Cloudflare chunk path, ...), all with the user's one key. PTunnel groups them into one server with several paths and
picks the best. Hand them to hsub from the exit's shell or over ssh (the lines are private: they hold the user's key):

```bash
hstun-ctl --name helsinki user lines alice --label Helsinki | ssh hsub-host 'hsub-ctl user set-hstun alice --add-file -'
# or from a file; --file replaces the user's hstun lines, --add-file keeps them and adds the new codes
hsub-ctl user set-hstun alice --file alice-helsinki.json
```

`--add-file` skips a line whose code the user already has (the stored name stays; use `--file` to rename or to drop old paths).
Input larger than 1 MiB or with more than 64 lines is refused, and a bad line changes nothing.

### Real usage in the subscription (data quota from hstun)

An hstun exit counts the bytes of each user and can give a user a data quota (`hstun-ctl user add NAME --quota 50GB --reset monthly`,
see hstun's docs/operations.md). `hstun-ctl user usage NAME --json` prints what a subscription needs. hsub never connects to an exit
by itself: you push that JSON into hsub, and hsub serves it as `Subscription-Userinfo: upload=..; download=..; total=..; expire=..`
(apps such as v2rayNG, Hiddify and PTunnel show a usage bar from it).

```bash
# once (on the hsub host), or from cron/systemd; --exit names the record so each exit replaces only its own
ssh helsinki 'hstun-ctl --name helsinki user usage alice --json' | hsub-ctl user set-usage alice --file -
ssh jery     'hstun-ctl user usage alice --json'                 | hsub-ctl user set-usage alice --file - --exit jery
hsub-ctl user set-usage alice --clear                            # forget the stored usage
```

Stored per exit (`hsub user show NAME` lists them); with several exits the header sums upload and download, `total` is the sum of the
quotas that exist (an exit without a quota adds nothing) and `expire` is the earliest expiry. Records older than `usage_max_age`
(default 72h) are ignored; with no fresh record hsub falls back to the panel's header, then to `--total/--expire` of the user. A
systemd timer example for a push every 15 minutes:

```ini
# /etc/systemd/system/hsub-usage-alice.service (the ssh key belongs to the user that runs it; hsub-ctl needs root or the hsub user)
[Service]
Type=oneshot
ExecStart=/bin/sh -c "ssh -o BatchMode=yes helsinki 'hstun-ctl --name helsinki user usage alice --json' | /usr/local/bin/hsub-ctl user set-usage alice --file -"
# /etc/systemd/system/hsub-usage-alice.timer: [Timer] OnCalendar=*:0/15  [Install] WantedBy=timers.target
```

The JSON holds no key: `up`, `down` (bytes of the current quota period), `quota` (bytes, 0 = none), `expires` (Unix seconds, 0 = never),
`exit`, `updated`. Input larger than 1 MiB or without `up` and `down` is refused.

### Telegram alerts for report flags (optional)

`hsub-ctl notify set --telegram-token-file - --chat-id N < token.txt` (the token is read from a file or stdin, never from the command
line; stored in `/etc/hsub/notify.conf`, mode 0600, same format as hstun-ctl's), `notify test`, `notify status`, `notify off`. Then
`hsub-ctl report --since 24h --notify` sends the flagged problems of the diagnostics reports (a path failing on a network, crashes,
battery restrictions) once per problem per day (state: `data_dir/notify.state`; numbers are ignored when comparing, so "fails 80%" and
"fails 85%" are one problem). Run it daily from cron or a timer. Details: [docs/notify.md](docs/notify.md).

### PTunnel gets only hstun lines

PTunnel refuses a subscription that carries other links (vless, vmess, ...). When the request's `User-Agent` starts with `PTunnel/`,
or `hstun-agent/` (the hstun agent), or the URL has `?client=ptunnel` or `?client=hstun-agent`, hsub answers with the user's hstun lines only (base64, `?format=plain` and `?format=json` keep their
shape). The upstream panel is still asked, but only for `Subscription-Userinfo`, `Profile-Update-Interval`, `Profile-Title`,
`Support-Url` and `Profile-Web-Page-Url`; the static `prepend`/`append` lines are left out too. Every other client keeps getting the
merged subscription. The answer carries `Vary: User-Agent`; put a cache in front only if it honours that.

### Announcement (`announce`, `announce_url`)

`announce = "..."` (one line, at most 280 characters) is sent to every client as the header `Announce: base64:<text>`, and
`announce_url = "https://..."` as `Announce-Url`. PTunnel shows the text on the home screen under the subscription's name (a tap
opens the page); Hiddify reads the same headers. Use it for "new app version", "server moved" or "support: ...". Remove the lines
and restart to take the message down. The text is public to anyone with a valid subscription URL, so keep secrets out of it.

`announce_lang = { fa = "...", ar = "...", zh-cn = "..." }` gives the same message in other languages (lowercase tags, each at
most 280 characters on one line; `announce` stays the default and is required). The client's `Accept-Language` header picks the
text: the first language it lists that the config has (`zh-CN` finds `zh-cn`, then `zh`), else `announce`. PTunnel sends its app
language; other clients send their own or none. The answer then carries `Vary: Accept-Language`.

### Backup subscription URLs (`mirrors`)

`mirrors = ["https://other.example.org", ...]` lists public bases of other hostnames that reach this same hsub (a second
Cloudflare name, another fronted address); `https://` only, at most 5. PTunnel and agent answers then carry
`PTunnel-Mirrors: <mirror1>/<base_path>/<token>, <mirror2>/<base_path>/<token>` so the app can fetch the subscription from another
name when the main one is blocked. The header is sent only to those clients and only when mirrors are configured. It holds the
token, so hsub never logs it. Your reverse proxy or tunnel must route each mirror hostname to hsub. `hsub user show NAME --url`
prints the mirror URLs under the main one.

### Diagnostics reports from PTunnel

PTunnel can send a daily diagnostics report (per-path connects and failures, errors, speeds, the CDN edge in use, crashes, scrubbed
logs, and the AS of the user's network) to the server its subscription came from. hsub tells the app by adding the header
`PTunnel-Report: 1` to PTunnel's subscription responses and takes the report on `POST /<base_path>/<token>/report` (the token
identifies the user; anything wrong gets the decoy 404; 64 KiB, gzip allowed; one report per user per 10 minutes).
`GET .../asn` answers `{"asn":...,"org":...,"cc":...}` for the requester from the public-domain iptoasn.com table without storing
the address (`hsub-ctl asn-update`, weekly timer; set `trust_proxy = "cloudflared"` behind cloudflared).

Reports are JSON lines under `data_dir` (default `/var/lib/hsub/reports/`, 30 days, 200 MB cap, client addresses only as a salted
hash). Read them with:

```bash
hsub-ctl report [--user NAME] [--since 24h|7d] [--json]    # summaries and flagged problems
hsub-ctl report show NAME [--last N]                       # raw reports, logs included
```

Schema, limits and what is never collected: [docs/reports.md](docs/reports.md). Turn it off with `reports = false`.

### Sync from 3x-ui (optional)

With `[xui]` enabled in `hsub.toml` (panel URL including its web base path, a 0600 credentials file with the user name on
line 1 and the password on line 2, and `sub_base`), `hsub-ctl sync` logs in to the panel, reads every client's e-mail and
`subId`, and creates a user per `subId` with upstream `<sub_base>/<subId>`. Existing users keep their token and hstun lines;
`--dry-run` shows the changes. Clients disabled in the panel are disabled here (and enabled again when the panel enables them);
`disable_missing = true` also disables users whose `subId` is gone.

## Formats

- default: base64 of the merged share lines, as v2rayNG and Hiddify expect.
- `?format=plain`: the same lines, one per line.
- `?format=json`: **PTunnel-specific.** It needs `--json-upstream` (3x-ui's `/json/<subId>`). The upstream JSON array is kept
  as it is and one object per hstun key is appended: `{"hstun": "hstun://...#name", "remarks": "name"}`. Other clients will not
  understand these entries.

## Config

See [deploy/hsub.example.toml](deploy/hsub.example.toml): listen address (loopback by default), `base_path`, `public_base`, `mirrors`,
users file, `trust_proxy` (`true` or `"cloudflared"`), report storage (`data_dir`, `reports`, `report_days`, `report_max_mb`, `asn_db`), cache,
rate limit, decoy, static lines to prepend or append, `[xui]`. Unknown keys are an error.

## Security notes

- **The URL is the credential.** Anyone who has `https://.../<base_path>/<token>` gets that user's servers and hstun key. Send it
  over a private channel; rotate with `user rotate-token` when it leaks.
- **Put hsub behind TLS** (nginx, Caddy, cloudflared). hsub itself speaks plain HTTP and listens on loopback; it warns when
  configured otherwise.
- The users file holds tokens and hstun secrets: mode 0600, owned by the `hsub` user. hsub warns when it is more open. Keep it
  out of backups that others can read.
- Tokens are 192 random bits and compared in constant time. They are never logged (logs name the user). Upstream URLs are logged by
  host only because their path is the panel's subscription id.
- Diagnostics reports are opt-out (`reports = false`), never contain client addresses or destinations, and expire (see
  [docs/reports.md](docs/reports.md)).
- Every network read has a deadline and a size cap; unknown paths cost a small delay and no upstream request.
- Do not give the panel credentials file more rights than 0600; use a panel account that cannot do more than you need (3x-ui has no
  read-only role, so keep sync off if you do not need it).

Details and reporting: [SECURITY.md](SECURITY.md).

## Development

```bash
export PATH="$(mise where go@1.26)/bin:$PATH" GOTOOLCHAIN=local
scripts/test.sh              # vet, gofmt, go test -race
scripts/test-install.sh      # installer in a temporary directory (builds and signs a local release)
```

Dependencies are vendored (only BurntSushi/toml). License: AGPL-3.0-or-later, see [LICENSE](LICENSE).
Releases are signed with `ssh-keygen -Y` (namespace `hsub-release`); `install.sh` checks the signature once a public key is
pinned in `RELEASE_PUBKEY`.
