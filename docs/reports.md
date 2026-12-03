# Diagnostics reports

PTunnel (the client of our hstun tunnel) can send a daily diagnostics report to the hsub server its servers came from.
The report is linked to the user by the subscription token. It helps to see which paths work from which networks.
Nothing is sent to anyone else; hsub stores it on its own disk.

## How the app learns that reports are accepted

A subscription response to PTunnel or the hstun agent (`User-Agent: PTunnel/...` or `hstun-agent/...`, or `?client=ptunnel` / `?client=hstun-agent`) carries the header
`PTunnel-Report: 1` when `reports = true` (the default). The app then posts to the subscription URL plus `/report`.

## Endpoints

All require the user's token in the path; a wrong or disabled token, a wrong method, a bad body or a disabled feature gets the
usual decoy 404 (after its short random delay).

### `POST /<base_path>/<token>/report`

- `Content-Type: application/json`. Body at most 64 KiB; `Content-Encoding: gzip` is allowed and the unpacked body may be at
  most 256 KiB.
- A JSON object with `"v": 1`. Known fields are type-checked (limits below), unknown fields are kept as they are.
- Answer `204`. Also `204` (nothing stored) when the user already had a report accepted in the last 10 minutes, and when the
  server cannot store (disk full, cap reached), so the app never retries in a loop. The per-IP rate limit applies as for the
  subscription.

### `GET /<base_path>/<token>/asn`

Answers about the requester's network without storing the address: `{"asn":58224,"org":"TCI","cc":"IR"}`, or `{"asn":0}` when
unknown or when no table is installed. At most 30 answers per user per UTC day, then `204` with an empty body. The address is the
direct peer, or, with `trust_proxy`, the address the proxy saw (`trust_proxy = true`: last `X-Forwarded-For` entry;
`trust_proxy = "cloudflared"`: `CF-Connecting-IP`). It is only used for the table lookup; it is not logged and not stored.

The table is the iptoasn.com "ip2asn-combined" file, **public domain (PDDL 1.0)**, from
`https://iptoasn.com/data/ip2asn-combined.tsv.gz` (size cap 50 MB). `hsub-ctl asn-update` downloads it to
`<data_dir>/ip2asn-combined.tsv.gz` (`asn_db` changes the path), checks that it parses and replaces the old file atomically; the
installer's weekly timer `hsub-asn.timer` runs it. The server reloads the table when the file changes (checked once a minute).
It keeps IPv4 and IPv6 ranges in sorted arrays and finds the address by binary search.

## Schema v1

```json
{
  "v": 1,
  "app": "0.10.0", "os": "android 14", "android_sdk": 34, "net": "wifi|cell|other",  // the agent sends os "linux ..."/"windows ..." and net "other"
  "battery_restricted": false,
  "since": 1767225600, "until": 1767312000,
  "paths": [{
    "key": "opaque hash", "name": "Helsinki · ws direct", "carrier": "ws|http|chunk",
    "connects": 12, "fails": 3, "errors": {"timeout": 2, "tls": 1},
    "ping_ms": 140, "down_mbit": 8.5, "up_mbit": 2.1, "bytes_down": 1000, "bytes_up": 500,
    "drops": 1, "connected_s": 5400,
    "edge": "104.18.1.1",
    "edges": [{"ip": "104.18.1.1", "verified": "traffic|speed|scan|none", "at": 1767300000}]
  }],
  "networks": [{
    "net": "wifi|cell|other", "asn": 58224, "org": "TCI", "cc": "IR", "mcc_mnc": "43211", "operator": "MCI",
    "ipv6": true, "private_dns": false, "paths": ["opaque hash"]
  }],
  "crashes": [{"at": 1767290000, "type": "OutOfMemoryError", "stack": "at most 8 KiB"}],
  "logs": ["at most 200 lines, already scrubbed by the app"]
}
```

- `connects` is the number of connection attempts of the path in the window, `fails` how many of them failed (so the fail rate is
  `fails / connects`). `errors` counts failures by kind; kinds are short words chosen by the app.
- `networks` lists the networks the app was on during the window. A path key under `paths` of a network means the path was used
  on it; with exactly one network and no `paths` list, every path counts for it. A path listed under several networks is
  counted in each (the app cannot split its counters, so keep one network per window when the numbers matter).
- Limits (a report over them is refused): at most 64 paths, 20 crashes, 200 log lines, 32 networks, 32 edges per path, stacks
  up to 8 KiB, strings up to 512 bytes, no negative numbers, `net` one of `wifi`, `cell`, `other`.

## What is stored

One JSON line per accepted report in `<data_dir>/reports/YYYY-MM-DD.jsonl` (UTC day of receipt; directories 0700, files 0600),
the report as received plus three server fields:

| field | meaning |
|---|---|
| `received` | Unix time of receipt |
| `user` | the hsub user name the token belongs to |
| `ip_hash` | first 8 bytes (hex) of HMAC-SHA256 over the client address with a random per-install salt (`<data_dir>/report-salt`, 0600). The address cannot be read back; the field only shows that one source sends many reports |

Retention: files older than `report_days` (default 30) are deleted; when all files together exceed `report_max_mb` (default
200) the oldest days are deleted first. If today's file alone reaches the cap, new reports are dropped (answered `204`) and an
error is logged.

## What is collected, and what never is

Collected: app version, Android version and SDK, network type, the operator or AS of the network (AS number, organisation, country,
MCC/MNC and operator name as the app reads them from the SIM/network), whether IPv6 and private DNS are on, battery
restriction state, per-path counters (connects, fails, error kinds, ping, speeds, bytes, drops, connected time), the
Cloudflare edge address used by a path and how it was verified, crash type and stack, and up to 200 scrubbed log lines.

Never collected or stored by hsub: the client's IP address (only the keyed hash above; the `/asn` address is not even hashed),
destinations or the sites visited, DNS names looked up, device identifiers (IMEI, advertising id, serial, Wi-Fi names or
BSSIDs), location, contacts, the user's hstun key. hsub never logs a report body or a token; its log line says only the user
name and the size. The app is responsible for scrubbing `logs` and `stack` before sending; hsub does not parse them.

## Reading the reports

```bash
hsub-ctl report                          # last 7 days, per user
hsub-ctl report --user alice --since 24h
hsub-ctl report --json                   # the same summaries as JSON
hsub-ctl report show alice --last 3      # raw reports, pretty JSON, logs included
```

The summary per user shows the last report time, app version, OS and network, per path the connects, fails, fail rate, top
error kinds, median ping, last speed, the edge in use and how it was verified, and the crash count. Below it come the networks
(grouped by AS number, or by operator when the app could not tell the AS), for example
`AS58224 TCI (IR MCI 43211) [cell]: chunk CF ok 98%, ws direct fails 100%`, and per network the edge addresses with their success
rate. Problems are listed with `!`: a path failing at least half of at least 5 connects ("chunk CF fails 80% (8 of 10) since
2026-12-01 10:00, mostly timeout"), the same on one network while the path is fine elsewhere, crashes, and battery restrictions.

## Configuration

```toml
data_dir = "/var/lib/hsub"   # the unit's StateDirectory (0700)
reports = true               # false: no PTunnel-Report header, POST .../report gets the decoy
report_days = 30
report_max_mb = 200
asn_db = ""                  # default <data_dir>/ip2asn-combined.tsv.gz
```

Existing installs: `hsub-ctl update` adds the state directory to the unit and installs the ASN timer; the keys above have
defaults, so the config file needs no change.
