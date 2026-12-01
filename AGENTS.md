# hsub: agent notes

Go module `hsub`: a small subscription server that merges a user's 3x-ui subscription with the user's hstun lines.

- Toolchain: Go >= 1.26.11 via mise (`export PATH="$(mise where go@1.26)/bin:$PATH" GOTOOLCHAIN=local`).
- Test: `scripts/test.sh` (`go vet`, gofmt check, `go test -race ./...`). Run it before committing.
- Dependencies are vendored (`go mod vendor` after changing go.mod). Keep them minimal: only BurntSushi/toml today.
- No secrets in git: `.gitignore` blocks `*.toml` (except `*.example.toml`), `users.json`, `*.cred`, keys. Tests use only
  made-up tokens and hosts (example.org, 127.0.0.1 httptest servers).
- Layout: `cmd/hsub` (CLI), `internal/config`, `internal/users` (users file), `internal/hline` (hstun share lines),
  `internal/subs` (decode/merge/render), `internal/upstream` (fetch + cache), `internal/server` (HTTP, decoy, rate limit,
  reload), `internal/xui` (panel sync), `install.sh` (installed as `hsub-ctl`), `deploy/` (nginx, cloudflared examples).
- Rules that stay: every route except `/<base_path>/<token>` is the decoy 404; tokens are compared in constant time;
  never log tokens or upstream URLs with secrets (log user names); every network read has a deadline and a size cap.
- Installer: keep `INSTALLER_VERSION` equal to `var version` in `cmd/hsub/main.go`; after editing run
  `mise x shellcheck@0.11.0 -- shellcheck install.sh scripts/*.sh`.
- License AGPL-3.0-or-later. Author name in public files is "Hamidreza".
