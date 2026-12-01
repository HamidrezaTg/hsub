# Security policy

hsub is pre-release software and has not been independently audited. Reports of real weaknesses are welcome and taken seriously.

## Reporting a vulnerability

**Do not open a public issue.** Use GitHub's private reporting instead:

> Repository → **Security** → **Report a vulnerability**
> (https://github.com/HamidrezaTg/hsub/security/advisories/new)

Only the maintainer sees it. Please include:

- what you found and what an attacker gains (read a subscription, learn a token, bypass the decoy or the rate limit, crash the server...);
- the hsub version (`hsub version`) and how it is deployed (nginx, cloudflared, direct);
- the smallest steps or config that reproduce it;
- whether you have told anyone else, and any date you plan to publish.

Never include a real token, subscription URL, hstun pair code or panel password in a report. Make fresh ones for a test.

## What to expect

hsub is maintained by one person in their spare time, so these are targets, not guarantees: an acknowledgement within about a week,
a first assessment within about two weeks, and a fix or mitigation for a confirmed issue as soon as it can be made and tested,
released with an advisory that credits you if you want to be named.

## What hsub protects, and what it does not

- A subscription URL (`/<base_path>/<token>`) is a bearer secret. hsub keeps tokens at 192 random bits, compares them in constant
  time, answers every other request with the same decoy page, and never logs tokens. It cannot protect a URL that is sent over an
  insecure channel or logged by a proxy in front of it (turn access logs off for the secret path, see `deploy/`).
- hsub speaks plain HTTP on loopback by design; TLS is the job of nginx, Caddy or cloudflared.
- The users file holds tokens and hstun secrets in clear text (mode 0600). Anyone who can read it can read every subscription.
- The optional 3x-ui sync stores the panel password in a 0600 file on the same host.
- Releases are verified with SHA256SUMS and an `ssh-keygen -Y` signature (namespace `hsub-release`) against a key pinned in
  `install.sh`. Until that key is pinned, the installer can only detect a broken download, not a forged release.
