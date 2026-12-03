#!/usr/bin/env bash
# hsub installer and manager (installed on the host as hsub-ctl). Debian/Ubuntu and other systemd Linux.
#
#   bash <(curl -Ls https://raw.githubusercontent.com/HamidrezaTg/hsub/main/install.sh) install
#
#   install [--public-base URL] [--listen ADDR] [--trust-proxy[=cloudflared]] [--version X.Y.Z] [--force-config]
#   update [--version X.Y.Z]      download, verify, replace the binary, roll back when it does not come up
#   status | logs [-f] | restart | reload | uninstall [--purge] [--yes] | version
#   user ... | sync | check | report ... | notify ... | asn-update
#                                 passed to the hsub binary (run as the hsub user), e.g.
#                                 hsub-ctl user add alice --upstream https://panel.example.org:2096/sub/ID
#                                 hsub-ctl report --since 24h   (PTunnel diagnostics reports; docs/reports.md)
#                                 hsub-ctl user set-usage NAME --file -   (usage from hstun-ctl user usage; README)
#                                 hsub-ctl notify set|test|off|status, report --notify   (Telegram; docs/notify.md)
set -Eeuo pipefail
pwd >/dev/null 2>&1 || cd / 2>/dev/null || true

INSTALLER_VERSION="0.2.0"
REPO="${HSUB_REPO:-HamidrezaTg/hsub}"
WANT_VERSION="${HSUB_VERSION:-}"
TOKEN="${GITHUB_TOKEN:-${GH_TOKEN:-}}"

# Directories can be moved for staging and tests (HSUB_TEST=1 also skips the user, systemd and root checks).
TEST="${HSUB_TEST:-0}"
ETC="${HSUB_ETC:-/etc/hsub}"
BIN_DIR="${HSUB_BIN_DIR:-/usr/local/bin}"
SHARE_DIR="${HSUB_SHARE_DIR:-/usr/share/hsub}"
SYSTEMD_DIR="${HSUB_SYSTEMD_DIR:-/etc/systemd/system}"
SVC_USER="${HSUB_USER:-hsub}"
UNIT="hsub.service"
ASN_UNIT="hsub-asn.service"
ASN_TIMER="hsub-asn.timer"
DATA_DIR="${HSUB_DATA_DIR:-/var/lib/hsub}" # the unit's StateDirectory=hsub creates /var/lib/hsub

# Release signature (ssh-keygen -Y, namespace hsub-release). The release workflow signs SHA256SUMS into
# SHA256SUMS.sig with the repository secret HSUB_RELEASE_SIGNING_KEY. RELEASE_PUBKEY is the public half.
# Same key as the hstun releases (SHA256:869dIep...); the namespace keeps the two kinds of signature apart.
RELEASE_PUBKEY="ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFMCLJPbORC3rq+gKH4OqVwbSq4wZ0sD1f2IcIO8CEFX"

if [ -t 1 ]; then R=$'\e[31m'; G=$'\e[32m'; Y=$'\e[33m'; N=$'\e[0m'; else R=; G=; Y=; N=; fi
info() { printf '%s\n' "${G}[hsub]${N} $*"; }
warn() { printf '%s\n' "${Y}[hsub] warning:${N} $*" >&2; }
die() { printf '%s\n' "${R}[hsub] error:${N} $*" >&2; exit 1; }

STAGE=""
trap '[ -z "$STAGE" ] || rm -rf "$STAGE"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM HUP

have() { command -v "$1" >/dev/null 2>&1; }
is_root() { [ "$(id -u)" = 0 ]; }
need_root() { [ "$TEST" = 1 ] || is_root || die "run as root (sudo -i, then run this again)"; }
have_systemd() { [ "$TEST" != 1 ] && [ -d /run/systemd/system ]; }
sysd() { have_systemd || return 0; systemctl "$@"; }
own() { [ "$TEST" = 1 ] && return 0; chown "$@"; }
rand_hex() { openssl rand -hex "$1"; }

detect_arch() {
  case "$(uname -m)" in
    x86_64 | amd64) echo amd64 ;;
    aarch64 | arm64) echo arm64 ;;
    *) die "unsupported CPU: $(uname -m) (amd64 and arm64 are built)" ;;
  esac
}

need_cmds() {
  local c missing=()
  for c in "$@"; do have "$c" || missing+=("$c"); done
  [ "${#missing[@]}" = 0 ] || die "missing commands: ${missing[*]} (install them first)"
}

# ---------- release download ----------
gh_curl() {
  local a=()
  [ -n "$TOKEN" ] && a=(-H "Authorization: Bearer $TOKEN")
  curl -fsSL ${a[@]+"${a[@]}"} "$@"
}

VERIFIED=""
verify_release() { # DIR NAME [local]: SHA256SUMS (and SHA256SUMS.sig) are in DIR
  local d=$1 name=$2 key=$RELEASE_PUBKEY
  [ "$TEST" = 1 ] && key=${HSUB_TEST_RELEASE_PUBKEY:-}
  (cd "$d" && grep " ${name}\$" SHA256SUMS | sha256sum -c - >/dev/null 2>&1) || die "checksum mismatch for $name"
  VERIFIED="checksum"
  if [ -n "$key" ]; then
    [ -s "$d/SHA256SUMS.sig" ] || die "the release has no SHA256SUMS.sig but a signing key is pinned in this installer: not installing it"
    have ssh-keygen || die "ssh-keygen is needed to check the release signature (install openssh-client)"
    printf 'hsub-release %s\n' "$key" >"$d/allowed_signers"
    ssh-keygen -Y verify -f "$d/allowed_signers" -I hsub-release -n hsub-release -s "$d/SHA256SUMS.sig" <"$d/SHA256SUMS" >/dev/null 2>&1 ||
      die "the release signature does not verify with the key pinned in this installer: not installing it"
    VERIFIED="checksum, signature"
  else
    warn "no release signing key is pinned in this installer yet: $name was checked against the SHA256SUMS of the same release only"
  fi
}

fetch_release() { # fills $STAGE with the unpacked release
  STAGE=$(mktemp -d)
  local arch api json tag ver name url surl sigurl
  if [ -n "${HSUB_TARBALL:-}" ]; then
    info "using local release file $HSUB_TARBALL"
    local tdir; tdir=$(dirname "$HSUB_TARBALL")
    [ -f "$tdir/SHA256SUMS" ] || die "$tdir/SHA256SUMS is missing"
    cp "$tdir/SHA256SUMS" "$STAGE/"
    [ ! -f "$tdir/SHA256SUMS.sig" ] || cp "$tdir/SHA256SUMS.sig" "$STAGE/"
    cp "$HSUB_TARBALL" "$STAGE/"
    verify_release "$STAGE" "$(basename "$HSUB_TARBALL")"
    tar -xzf "$HSUB_TARBALL" -C "$STAGE"
    return 0
  fi
  need_cmds curl tar jq sha256sum
  arch=$(detect_arch)
  if [ -n "$WANT_VERSION" ]; then api="https://api.github.com/repos/$REPO/releases/tags/v${WANT_VERSION#v}"; else api="https://api.github.com/repos/$REPO/releases/latest"; fi
  json=$(gh_curl -H "Accept: application/vnd.github+json" "$api") || die "cannot read the release at $api (private repository? export GITHUB_TOKEN with Contents: read)"
  tag=$(jq -r .tag_name <<<"$json"); ver=${tag#v}
  name="hsub_${ver}_linux_${arch}.tar.gz"
  url=$(jq -r --arg n "$name" '.assets[] | select(.name==$n) | .url' <<<"$json")
  surl=$(jq -r '.assets[] | select(.name=="SHA256SUMS") | .url' <<<"$json")
  sigurl=$(jq -r '.assets[] | select(.name=="SHA256SUMS.sig") | .url' <<<"$json")
  [ -n "$url" ] && [ -n "$surl" ] || die "release $tag has no $name or no SHA256SUMS"
  info "downloading hsub $ver ($arch)"
  gh_curl -H "Accept: application/octet-stream" -o "$STAGE/$name" "$url"
  gh_curl -H "Accept: application/octet-stream" -o "$STAGE/SHA256SUMS" "$surl"
  if [ -n "$sigurl" ]; then gh_curl -H "Accept: application/octet-stream" -o "$STAGE/SHA256SUMS.sig" "$sigurl"; fi
  verify_release "$STAGE" "$name"
  info "hsub $ver verified: $VERIFIED"
  tar -xzf "$STAGE/$name" -C "$STAGE"
}

install_files() {
  [ -x "$STAGE/hsub" ] || die "the release has no hsub binary"
  install -d "$BIN_DIR" "$SHARE_DIR"
  # keep the previous binary as .prev, but never overwrite a rollback copy with an identical binary
  if [ -x "$BIN_DIR/hsub" ] && ! cmp -s "$BIN_DIR/hsub" "$STAGE/hsub"; then cp -p "$BIN_DIR/hsub" "$BIN_DIR/hsub.prev"; fi
  install -m 0755 "$STAGE/hsub" "$BIN_DIR/hsub.new.$$"
  mv -f "$BIN_DIR/hsub.new.$$" "$BIN_DIR/hsub"
  rm -rf "${SHARE_DIR:?}/deploy" "${SHARE_DIR:?}/licenses"
  [ ! -d "$STAGE/deploy" ] || cp -r "$STAGE/deploy" "$SHARE_DIR/deploy"
  [ ! -d "$STAGE/licenses" ] || cp -r "$STAGE/licenses" "$SHARE_DIR/licenses"
  [ ! -f "$STAGE/install.sh" ] || install -m 0755 "$STAGE/install.sh" "$BIN_DIR/hsub-ctl"
  info "installed $("$BIN_DIR/hsub" version) to $BIN_DIR"
}

# ---------- config and unit ----------
toml_get() { sed -n "s/^$1[[:space:]]*=[[:space:]]*\"\(.*\)\"[[:space:]]*\(#.*\)\{0,1\}\$/\1/p" "$ETC/hsub.toml" | head -1; }

render_config() { # LISTEN PUBLIC_BASE TRUST_PROXY
  local base_path=$1
  base_path=${base_path:-$(rand_hex 8)}
  cat >"$ETC/hsub.toml" <<EOT
# hsub configuration (written by hsub-ctl install). Reference: $SHARE_DIR/deploy/hsub.example.toml
listen = "$2"
base_path = "$base_path"
public_base = "$3"
users_file = "$ETC/users.json"
notify_file = "$ETC/notify.conf"
trust_proxy = $4
data_dir = "$DATA_DIR"
reports = true
report_days = 30
report_max_mb = 200
user_agent = "v2rayNG/1.9.39"
default_title = "hsub"
default_interval = 12

[cache]
ttl = "5m"
stale_max = "24h"
timeout = "10s"
max_body = 1048576

[rate]
per_minute = 60
burst = 20

[decoy]
min_delay_ms = 20
max_delay_ms = 200

[xui]
enabled = false
panel_url = ""
credentials_file = "$ETC/xui.cred"
sub_base = ""
EOT
  own "root:$SVC_USER" "$ETC/hsub.toml"; chmod 0640 "$ETC/hsub.toml"
}

render_unit() {
  cat >"$SYSTEMD_DIR/$UNIT" <<EOT
[Unit]
Description=hsub subscription server
After=network-online.target
Wants=network-online.target

[Service]
User=$SVC_USER
Group=$SVC_USER
ExecStart=$BIN_DIR/hsub serve -config $ETC/hsub.toml
ExecReload=/bin/kill -HUP \$MAINPID
Restart=always
RestartSec=3
LimitNOFILE=4096
MemoryMax=256M
TasksMax=512
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ProtectKernelTunables=true
ProtectControlGroups=true
AmbientCapabilities=
CapabilityBoundingSet=
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
RestrictNamespaces=true
RestrictRealtime=true
RestrictSUIDSGID=true
LockPersonality=true
MemoryDenyWriteExecute=true
ProtectKernelModules=true
ProtectKernelLogs=true
ProtectClock=true
ProtectHostname=true
ProcSubset=pid
SystemCallArchitectures=native
SystemCallFilter=@system-service
SystemCallFilter=~@privileged @resources
UMask=0077
StateDirectory=hsub
StateDirectoryMode=0700

[Install]
WantedBy=multi-user.target
EOT
}

# weekly refresh of the IP-to-ASN table (iptoasn.com, public domain) used by GET .../asn
render_asn_units() {
  cat >"$SYSTEMD_DIR/$ASN_UNIT" <<EOT
[Unit]
Description=hsub: refresh the IP-to-ASN table
After=network-online.target
Wants=network-online.target

[Service]
Type=oneshot
User=$SVC_USER
Group=$SVC_USER
ExecStart=$BIN_DIR/hsub asn-update -config $ETC/hsub.toml
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ProtectKernelTunables=true
ProtectControlGroups=true
CapabilityBoundingSet=
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
RestrictNamespaces=true
RestrictRealtime=true
RestrictSUIDSGID=true
LockPersonality=true
MemoryDenyWriteExecute=true
SystemCallArchitectures=native
SystemCallFilter=@system-service
SystemCallFilter=~@privileged @resources
UMask=0077
StateDirectory=hsub
StateDirectoryMode=0700
EOT
  cat >"$SYSTEMD_DIR/$ASN_TIMER" <<EOT
[Unit]
Description=hsub: weekly IP-to-ASN table refresh

[Timer]
OnCalendar=weekly
RandomizedDelaySec=6h
Persistent=true

[Install]
WantedBy=timers.target
EOT
}

health_ok() { # the decoy answers 404 on any other path
  local listen code
  listen=$(toml_get listen)
  have curl || return 0
  for _ in 1 2 3 4 5 6; do
    code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 3 "http://$listen/health-probe" 2>/dev/null || true)
    [ "$code" = 404 ] && return 0
    sleep 1
  done
  return 1
}

# ---------- commands ----------
cmd_install() {
  local listen="127.0.0.1:18480" public="" trust=false force=0
  while [ $# -gt 0 ]; do
    case "$1" in
      --public-base) public=${2:?--public-base needs a URL}; shift 2 ;;
      --listen) listen=${2:?--listen needs host:port}; shift 2 ;;
      --trust-proxy) trust=true; shift ;;
      --trust-proxy=cloudflared) trust='"cloudflared"'; shift ;;
      --version) WANT_VERSION=${2:?--version needs a number}; shift 2 ;;
      --force-config) force=1; shift ;;
      *) die "install: unknown flag $1" ;;
    esac
  done
  need_root
  need_cmds openssl install
  fetch_release
  if [ "$TEST" != 1 ] && ! id "$SVC_USER" >/dev/null 2>&1; then
    useradd --system --home-dir /nonexistent --no-create-home --shell /usr/sbin/nologin "$SVC_USER"
    info "created system user $SVC_USER"
  fi
  install -d -m 0750 "$ETC"
  own "$SVC_USER:$SVC_USER" "$ETC" # the user commands run as this account and replace users.json atomically
  install_files
  if [ -f "$ETC/hsub.toml" ] && [ "$force" != 1 ]; then
    info "keeping the existing $ETC/hsub.toml (--force-config rewrites it; the base_path would change and every URL with it)"
  else
    render_config "" "$listen" "$public" "$trust"
    info "wrote $ETC/hsub.toml (base_path $(toml_get base_path))"
  fi
  if [ ! -f "$ETC/users.json" ]; then
    printf '{"users":[]}\n' >"$ETC/users.json"
    own "$SVC_USER:$SVC_USER" "$ETC/users.json"; chmod 0600 "$ETC/users.json"
  fi
  "$BIN_DIR/hsub" check -config "$ETC/hsub.toml" >/dev/null || die "the config does not pass: hsub check -config $ETC/hsub.toml"
  render_unit
  render_asn_units
  sysd daemon-reload
  sysd enable --now "$UNIT"
  sysd enable --now "$ASN_TIMER"
  sysd start --no-block "$ASN_UNIT" || true # first download of the table; the weekly timer keeps it fresh
  if have_systemd; then health_ok || warn "the service did not answer on $(toml_get listen); see: hsub-ctl logs"; fi
  info "installed. Next:"
  cat <<EOT

  1. Put TLS in front: examples in $SHARE_DIR/deploy (nginx.example.conf, cloudflared.example.yml).
     The proxied path prefix is /$(toml_get base_path)/
  2. Set public_base in $ETC/hsub.toml (the https:// address users reach), then: hsub-ctl restart
  3. Add a user:   hsub-ctl user add NAME --upstream 'https://panel.example.org:2096/sub/SUBID' --hstun-pair 'hstun-pair:...'
  4. Print its URL: hsub-ctl user show NAME --url   (the URL is the user's secret: send it privately)

EOT
}

cmd_update() {
  while [ $# -gt 0 ]; do
    case "$1" in
      --version) WANT_VERSION=${2:?--version needs a number}; shift 2 ;;
      *) die "update: unknown flag $1" ;;
    esac
  done
  need_root
  [ -f "$ETC/hsub.toml" ] || die "hsub is not installed (no $ETC/hsub.toml)"
  fetch_release
  local old; old=$("$BIN_DIR/hsub" version 2>/dev/null || echo unknown)
  install_files
  # units from before diagnostics reports lack the state directory and the ASN timer
  if ! grep -q '^StateDirectory=' "$SYSTEMD_DIR/$UNIT" 2>/dev/null; then
    render_unit
    render_asn_units
    sysd daemon-reload
    sysd enable --now "$ASN_TIMER"
    info "unit updated: StateDirectory for reports, weekly IP-to-ASN refresh"
  fi
  "$BIN_DIR/hsub" check -config "$ETC/hsub.toml" >/dev/null || { rollback; die "the new binary rejects the config; the previous one is back"; }
  sysd restart "$UNIT"
  if have_systemd && ! health_ok; then rollback; sysd restart "$UNIT"; die "the new version did not come up; rolled back to $old"; fi
  info "updated: $old -> $("$BIN_DIR/hsub" version)"
}

rollback() {
  if [ -x "$BIN_DIR/hsub.prev" ]; then
    cp -p "$BIN_DIR/hsub.prev" "$BIN_DIR/hsub.rb.$$" && mv -f "$BIN_DIR/hsub.rb.$$" "$BIN_DIR/hsub"
    warn "restored the previous binary"
  fi
}

cmd_status() {
  [ -f "$ETC/hsub.toml" ] || die "hsub is not installed (no $ETC/hsub.toml)"
  info "installer $INSTALLER_VERSION, binary $("$BIN_DIR/hsub" version 2>/dev/null || echo missing)"
  if have_systemd; then
    printf 'service: %s (enabled: %s)\n' "$(systemctl is-active "$UNIT" || true)" "$(systemctl is-enabled "$UNIT" 2>/dev/null || true)"
  fi
  printf 'listen:  %s\nbase:    /%s/\npublic:  %s\n' "$(toml_get listen)" "$(toml_get base_path)" "$(toml_get public_base)"
  run_hsub check
}

cmd_logs() {
  have journalctl || die "journalctl not found"
  if [ "${1:-}" = "-f" ]; then journalctl -u "$UNIT" -f -o cat; else journalctl -u "$UNIT" -n 100 --no-pager -o cat; fi
}

cmd_uninstall() {
  local purge=0 yes=0
  while [ $# -gt 0 ]; do
    case "$1" in
      --purge) purge=1; shift ;;
      --yes | -y) yes=1; shift ;;
      *) die "uninstall: unknown flag $1" ;;
    esac
  done
  need_root
  if [ "$yes" != 1 ]; then
    [ -t 0 ] || die "not a terminal: pass --yes"
    local ans what="the hsub service and binary"
    [ "$purge" = 0 ] || what="$what and ALL data in $ETC and $DATA_DIR (users, tokens, reports)"
    read -r -p "Remove $what? [y/N] " ans
    case "$ans" in y | Y | yes) ;; *) info "nothing changed"; return 0 ;; esac
  fi
  sysd disable --now "$UNIT" >/dev/null 2>&1 || true
  sysd disable --now "$ASN_TIMER" >/dev/null 2>&1 || true
  rm -f "${SYSTEMD_DIR:?}/$UNIT" "${SYSTEMD_DIR:?}/$ASN_UNIT" "${SYSTEMD_DIR:?}/$ASN_TIMER" "$BIN_DIR/hsub" "$BIN_DIR/hsub.prev" "$BIN_DIR/hsub-ctl"
  rm -rf "${SHARE_DIR:?}"
  sysd daemon-reload
  if [ "$purge" = 1 ]; then
    rm -rf "${ETC:?}" "${DATA_DIR:?}"
    [ "$TEST" = 1 ] || ! id "$SVC_USER" >/dev/null 2>&1 || userdel "$SVC_USER" 2>/dev/null || true
    info "removed everything, including $ETC, $DATA_DIR and the $SVC_USER user"
  else
    info "removed the service and the binary; $ETC (config, users) and $DATA_DIR (reports) are kept (--purge removes them)"
  fi
}

# run the hsub binary as the service user, so users.json stays owned by it
run_hsub() {
  local bin="$BIN_DIR/hsub"
  [ -x "$bin" ] || die "hsub is not installed ($bin)"
  if [ "$TEST" = 1 ] || [ "$(id -un)" = "$SVC_USER" ]; then
    "$bin" "$@" -config "$ETC/hsub.toml"
  elif is_root; then
    have runuser || die "runuser not found (util-linux); run as $SVC_USER yourself"
    runuser -u "$SVC_USER" -- "$bin" "$@" -config "$ETC/hsub.toml"
  else
    die "run as root (or as the $SVC_USER user)"
  fi
}

main() {
  local cmd=${1:-help}
  [ $# -eq 0 ] || shift
  case "$cmd" in
    install) cmd_install "$@" ;;
    update) cmd_update "$@" ;;
    status) cmd_status ;;
    logs) cmd_logs "$@" ;;
    restart) need_root; sysd restart "$UNIT"; info "restarted" ;;
    reload) need_root; sysd kill -s HUP "$UNIT"; info "sent SIGHUP (users are re-read; the server also polls every few seconds)" ;;
    uninstall) cmd_uninstall "$@" ;;
    user | sync | check | report | notify | asn-update) run_hsub "$cmd" "$@" ;;
    version) printf 'hsub-ctl %s\n' "$INSTALLER_VERSION" ;;
    help | -h | --help) sed -n '2,12p' "$0" | sed 's/^# \{0,1\}//' ;;
    *) die "unknown command $cmd (try: hsub-ctl help)" ;;
  esac
}
main "$@"
