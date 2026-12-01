#!/usr/bin/env bash
# Builds dist/hsub_<version>_linux_{amd64,arm64}.tar.gz and dist/SHA256SUMS.
# HSUB_ARCHES="amd64" limits the build (tests). The version comes from cmd/hsub/main.go.
set -Eeuo pipefail
cd "$(dirname "$0")/.."
if command -v mise >/dev/null 2>&1 && gobin=$(mise where go@1.26 2>/dev/null); then
  export PATH="$gobin/bin:$PATH"
fi
export GOTOOLCHAIN=local
ver=$(sed -n 's/^var version = "\(.*\)"$/\1/p' cmd/hsub/main.go)
inst=$(sed -n 's/^INSTALLER_VERSION="\(.*\)"$/\1/p' install.sh)
[ "$ver" = "$inst" ] || { echo "version $ver != INSTALLER_VERSION $inst" >&2; exit 1; }
rm -rf dist
mkdir -p dist
for arch in ${HSUB_ARCHES:-amd64 arm64}; do
  d=$(mktemp -d)
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -mod=vendor -ldflags "-s -w" -o "$d/hsub" ./cmd/hsub
  cp install.sh "$d/install.sh"
  cp -r deploy "$d/deploy"
  mkdir "$d/licenses"
  cp LICENSE "$d/licenses/hsub-AGPL-3.0"
  cp vendor/github.com/BurntSushi/toml/COPYING "$d/licenses/BurntSushi-toml-MIT"
  tar --sort=name --owner=0 --group=0 --numeric-owner --mtime='2026-01-01 00:00:00' -C "$d" -czf "dist/hsub_${ver}_linux_${arch}.tar.gz" .
  rm -rf "$d"
done
(cd dist && sha256sum hsub_*.tar.gz >SHA256SUMS)
ls -l dist
