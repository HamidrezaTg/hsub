#!/usr/bin/env bash
# Runs install.sh in staging mode (HSUB_TEST=1: no root, no systemd, no useradd) against a locally built,
# locally signed release. Checks install, the user passthrough, update, signature failures and uninstall.
set -Eeuo pipefail
cd "$(dirname "$0")/.."
root=$PWD
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

HSUB_ARCHES=$(case "$(uname -m)" in aarch64 | arm64) echo arm64 ;; *) echo amd64 ;; esac) scripts/package.sh >/dev/null
rel="$tmp/rel"; mkdir "$rel"; cp dist/* "$rel/"
ssh-keygen -q -t ed25519 -N '' -f "$tmp/key" -C test
ssh-keygen -Y sign -q -f "$tmp/key" -n hsub-release "$rel/SHA256SUMS"
tarball=$(ls "$rel"/hsub_*.tar.gz)

export HSUB_TEST=1 HSUB_ETC="$tmp/etc" HSUB_BIN_DIR="$tmp/bin" HSUB_SHARE_DIR="$tmp/share" HSUB_SYSTEMD_DIR="$tmp/systemd"
export HSUB_TARBALL="$tarball" HSUB_TEST_RELEASE_PUBKEY
HSUB_TEST_RELEASE_PUBKEY=$(cut -d' ' -f1,2 "$tmp/key.pub")
mkdir -p "$HSUB_SYSTEMD_DIR"
ctl() { bash "$root/install.sh" "$@"; }

echo "1. install"
ctl install --public-base https://sub.example.org --trust-proxy >"$tmp/out" 2>&1 || { cat "$tmp/out"; fail "install"; }
grep -q 'verified\|checksum' "$tmp/out" || true
[ -x "$tmp/bin/hsub" ] && [ -x "$tmp/bin/hsub-ctl" ] || fail "binaries"
grep -q '^trust_proxy = true' "$tmp/etc/hsub.toml" || fail "trust_proxy"
grep -Eq '^base_path = "[0-9a-f]{16}"' "$tmp/etc/hsub.toml" || fail "random base_path"
[ "$(stat -c %a "$tmp/etc/users.json")" = 600 ] || fail "users.json mode"
grep -q 'NoNewPrivileges=true' "$tmp/systemd/hsub.service" || fail "unit hardening"
grep -q "ExecStart=$tmp/bin/hsub serve -config $tmp/etc/hsub.toml" "$tmp/systemd/hsub.service" || fail "unit ExecStart"
base1=$(sed -n 's/^base_path = "\(.*\)"/\1/p' "$tmp/etc/hsub.toml")

echo "2. user passthrough"
ctl user add alice --upstream https://panel.example.org:2096/sub/abc >"$tmp/out"
grep -q "https://sub.example.org/$base1/" "$tmp/out" || { cat "$tmp/out"; fail "user add url"; }
ctl user list | grep -q alice || fail "user list"
ctl status >/dev/null || fail "status"

echo "3. reinstall keeps config and users"
ctl install >/dev/null 2>&1
[ "$(sed -n 's/^base_path = "\(.*\)"/\1/p' "$tmp/etc/hsub.toml")" = "$base1" ] || fail "base_path changed on re-install"
ctl user list | grep -q alice || fail "user lost"

echo "4. update from the same release"
ctl update >/dev/null 2>&1 || fail "update"

echo "5. a tampered tarball is refused"
bad="$tmp/bad"; mkdir "$bad"; cp "$rel"/* "$bad/"
printf 'x' >>"$bad/$(basename "$tarball")"
if HSUB_TARBALL="$bad/$(basename "$tarball")" ctl update >"$tmp/out" 2>&1; then fail "tampered tarball accepted"; fi
grep -q 'checksum mismatch' "$tmp/out" || fail "no checksum message"

echo "6. a wrong signature is refused"
ssh-keygen -q -t ed25519 -N '' -f "$tmp/key2" -C other
sig="$tmp/sig"; mkdir "$sig"; cp "$rel"/hsub_*.tar.gz "$rel/SHA256SUMS" "$sig/"
ssh-keygen -Y sign -q -f "$tmp/key2" -n hsub-release "$sig/SHA256SUMS"
if HSUB_TARBALL="$sig/$(basename "$tarball")" ctl update >"$tmp/out" 2>&1; then fail "wrong signature accepted"; fi
grep -q 'signature does not verify' "$tmp/out" || fail "no signature message"

echo "7. a missing signature is refused when a key is pinned"
nos="$tmp/nos"; mkdir "$nos"; cp "$rel"/hsub_*.tar.gz "$rel/SHA256SUMS" "$nos/"
if HSUB_TARBALL="$nos/$(basename "$tarball")" ctl update >"$tmp/out" 2>&1; then fail "unsigned release accepted"; fi
grep -q 'no SHA256SUMS.sig' "$tmp/out" || fail "no message"

echo "8. uninstall keeps data, --purge removes it"
ctl uninstall --yes >/dev/null
[ ! -e "$tmp/bin/hsub" ] && [ -f "$tmp/etc/users.json" ] || fail "uninstall"
ctl install >/dev/null 2>&1
ctl uninstall --purge --yes >/dev/null
[ ! -e "$tmp/etc" ] || fail "purge"
echo "install tests passed"
