# Decisions

Dated design decisions pulled out of source comments during the 2026-09-03
comment-to-docs pass, each with the alternative that was rejected and why.
This is a maintainer reference, not part of the published docs site under
`docs/docs/`.

## 2026-09-03: bookmark widget uses raw/processed field pairs instead of pointer dereference in templates

`internal/dynglance/widget-bookmarks.go`, the `SameTabRaw`/`SameTab` and
`HideArrowRaw`/`HideArrow` fields. A `*bool` is needed to tell "not set in
config" apart from "explicitly set to false", but Go's `text/template`
cannot dereference a pointer directly: `{{ if not .SameTab }}` would
evaluate true for any non-nil pointer regardless of what it points to,
because the pointer itself is truthy. Rejected: exposing the raw `*bool`
field to templates and asking template authors to work around the
dereference problem themselves. Chosen instead: parse the raw pointer field
once in Go and duplicate it into a plain `bool` field that templates read
directly, at the cost of one extra field per optional boolean.

## 2026-09-03: custom-api template functions take `(prefix, s)` rather than `(s, prefix)`

`internal/dynglance/widget-custom-api.go`, `trimPrefix` and `trimSuffix`.
Go template pipelines pass the piped value as the *last* argument to the
next function, not the first. Rejected: the more natural argument order
`trimPrefix(s, prefix)`, matching `strings.TrimPrefix`. Chosen instead: the
reversed order `trimPrefix(prefix, s)`, so a template author can chain
calls like `{{ .JSON.String "foo" | trimPrefix "bar" | doSomethingElse }}`
instead of having to nest calls as
`{{ trimPrefix (.JSON.String "foo") "bar" | doSomethingElse }}`.

## 2026-09-03: ZFS disk usage shells out to `zfs list` instead of using statfs

`pkg/sysinfo/sysinfo.go`, `getZFSUsage`. Rejected: relying on `statfs(2)`
for all filesystems uniformly, as is done for non-ZFS mountpoints. That
call returns `Used=0` for a ZFS pool root when all the pool's data lives in
child datasets, which is the normal layout on TrueNAS SCALE and similar
systems, making the sensor read as empty. Chosen instead: shell out to
`zfs list -H -p -o used,available,mountpoint` for ZFS mountpoints and fall
back to the `statfs` values only if the `zfs` binary is unavailable or the
mountpoint is not found.

## 2026-09-03: container disk reporting falls back to `/` instead of requiring a host bind-mount

`pkg/sysinfo/sysinfo.go`, filesystem enumeration. Inside a container,
`disk.Partitions(false)` only returns devices whose source starts with
`/dev/`, which excludes the overlay root filesystem and leaves the widget
with no mountpoints to report. Rejected: requiring the operator to bind-mount
a host path so a `/dev/`-prefixed device shows up. Chosen instead: when no
mountpoints are found, add `/` explicitly, so disk usage is still reported
out of the box without requiring extra container configuration.

## 2026-09-03: Ingress base URL is read from a request header, not only from static config

`internal/dynglance/dynglance.go`, `effectiveBaseURL` and the
`X-Ingress-Path` header handling. Each Home Assistant installation's
Ingress path prefix (`/api/hassio_ingress/<token>`) is random and assigned
at runtime, so it cannot be known when `dynglance.yml` is written. Rejected:
requiring the operator to set a fixed `server.base-url` for Ingress
deployments, which cannot represent a value that changes per installation
and is not known until Supervisor proxies the request. Chosen instead: read
the Supervisor-supplied `X-Ingress-Path` header on each request and prefer
it over the static `server.base-url` when present, falling back to the
static value for manually reverse-proxied setups. Full user-facing detail
is in `docs/docs/home-assistant.md`.

## 2026-09-04: `effectiveBaseURL` validates the `X-Ingress-Path` header instead of trusting it unconditionally

`internal/dynglance/dynglance.go`, `effectiveBaseURL`. Found by triaging
`gosec` G710 (open redirect) findings added by the security workflow: every
login/logout/OIDC-callback redirect is built as
`effectiveBaseURL(r) + "/some/path"`, and the header value was used as-is
with no validation. Inside Home Assistant's Ingress proxy this header is set
safely by Supervisor, but the app also accepts direct port access
(documented in `docs/docs/home-assistant.md`) and ships as a standalone
Docker image with no Supervisor in front of it at all; in either of those
modes a client can set `X-Ingress-Path` to anything, including an absolute
URL like `https://evil.example.com`, turning every one of those redirects
into an open redirect to an attacker's origin. Rejected: suppressing the
`gosec` findings with `#nosec`, since the taint warning was correct and the
header genuinely is attacker-controlled outside the Ingress-proxied
deployment mode. Rejected: writing a new validator, since `auth.go` already
has `isSafeLocalPath` (same-origin-path check, with its own test coverage in
`auth_redirect_test.go`) guarding the post-login redirect-target cookie for
exactly this class of bypass, backslash variants included. Chosen instead:
reuse `isSafeLocalPath` for the Ingress header too, so a forged header
degrades to the configured static `server.base-url` instead of being
followed, and the two same-origin checks in the codebase can't drift apart.

## 2026-09-04: Go toolchain bumped 1.25.14 to 1.26.8, a minor version, not held on 1.25.x

`go.mod`, `Dockerfile`, and `ha-addon/dynglance/Dockerfile`. PR #7's image
scan flagged a stdlib CVE (CVE-2026-46600) fixed only in Go 1.26.6 or
later; no 1.25.x patch carries the fix. Rejected: staying on the latest
1.25.x patch (1.25.14, itself a same-day earlier fix for a different batch
of stdlib CVEs) and treating this one CVE as accepted residual risk, since
a minor version bump carries more compatibility risk than a patch bump.
Checked the Go 1.26 release notes for anything that could break this
codebase before deciding: no language or standard library changes affect
how this app uses `net/http`, `html/template`, `text/template`,
`encoding/json`, `encoding/xml`, or `context`; the only two notices that
touch packages this app actually uses are `http.Client` now scoping
cookies to `Request.Host` (affects `widget-torrenting.go`'s cookie jar
only if a request's `Host` header differs from its connection target,
which this app never sets) and `http.ServeMux` trailing-slash redirects
changing from 301 to 307 (more correct, not a behavior this app or a
browser depends on). Go's own release notes state the Go 1 compatibility
promise holds for 1.26. Chosen: bump to 1.26.8 (the latest patch as of
this session) now, rather than defer past the point of forgetting why the
CVE was accepted.

## 2026-09-04: standalone-image Dockerfiles run `apk upgrade` before installing packages

`Dockerfile`, `Dockerfile.goreleaser`. Bumping the Alpine base from 3.21 to
3.24 (previous decision) fixed every `curl` CVE the image scan had found,
but the very next run surfaced a fresh batch of `libssl3`/`libcrypto3`
CVEs instead, with a patched package version already available upstream.
This is Alpine's ordinary rolling release cycle, not a regression: a base
image tag is a snapshot of whatever packages were current when it was last
published, and new CVEs get disclosed against those snapshotted versions
continuously. Rejected: chasing each new disclosure with another version
bump, which only ever fixes the packages that happen to be behind as of
the last time someone looked. Chosen instead: `apk upgrade --no-cache`
before `apk add`, so every build pulls whatever Alpine's repo currently
has for every package already in the base image, not just the ones this
Dockerfile explicitly installs. This does not fully solve image staleness
(a build today is still frozen at today's packages until the next build),
but it removes the specific failure mode of the base layer alone being
stale relative to the image tag.

Deliberately not applied to `ha-addon/dynglance/Dockerfile`'s runtime
stage: it builds from `${BUILD_FROM}` (`ghcr.io/home-assistant/base` by
default), a Home Assistant-curated and version-pinned base image for
Supervisor compatibility, not raw Alpine. Running `apk upgrade` there
could pull packages from a different repository branch than what HA
built and tested that base image against, and that compatibility can't be
verified from outside a real Home Assistant environment.
</content>

## 2026-09-04: releases come from a merge to `main`, not a hand-pushed tag

`Release` publishes the version already in `ha-addon/dynglance/config.yaml` and calls
`deploy.yml` with it; `Prepare release` writes the next version into both version fields
in a reviewed, auto-merged PR. Rejected: the previous flow, where the maintainer pushed a
`YYYY.MM.DD.V` tag by hand and the app version was bumped separately, which
`operations.md` itself described as "nothing automates that today". Tags stay bare
because the Supervisor shows the app version verbatim and the deploy job tags images
with it.

## 2026-09-04: upstream code comments stay

The comment-to-docs pass covered the workflows and `docs/`. Comments inside the Go
sources and the static JavaScript, which this fork shares with `Panonim/dynacat`, are left
as written so upstream merges stay clean.

## 2026-09-04: Cookie `Secure` follows the request scheme; CodeQL alerts dismissed

CodeQL raised `go/cookie-secure-not-set` on every `http.SetCookie` in
`auth.go`, `auth_oidc.go`, and `theme.go` because `Secure` is computed
(`a.isRequestHTTPS(r)`) rather than the literal `true`. The computed value is
the correct design: the app runs behind Home Assistant ingress, and many
installations reach Home Assistant over plain HTTP on the LAN, where a
`Secure` cookie would never be sent back and login would loop. Every cookie
also sets `HttpOnly` and `SameSite`. The ten alerts are dismissed as false
positives with this entry as the reason. Rejected: `Secure: true`
unconditionally, which breaks HTTP-only installations; rejected: a config
switch, which moves the same decision to the user with less information.

## 2026-09-04: Docs site pins CDN scripts with Subresource Integrity

CodeQL raised `js/functionality-from-untrusted-source` on the three
highlight.js scripts and `marked` loaded from CDNs without integrity hashes.
`docs/index.html` now pins `marked` to 18.0.11 and carries a sha384
`integrity` attribute plus `crossorigin="anonymous"` on all four tags, so a
changed or tampered CDN file fails to load instead of executing. When
bumping a version, recompute the hash (`curl <url> | openssl dgst -sha384
-binary | openssl base64 -A`). `escapeHtml` in `docs/assets/app.js` now also
escapes double and single quotes, closing the attribute-context gap CodeQL
flagged in the search results template.


## 2026-11-23: Go toolchain patch bump 1.26.8 to 1.26.11, go-jose 4.1.4 to 4.1.9

`go.mod`, `go.sum`, `Dockerfile`, and `ha-addon/dynglance/Dockerfile`. The
image scan had been failing on `main` since October: Grype flagged one
Critical and eleven High stdlib CVEs in the compiled binary (fixed in Go
1.26.9, with one further Medium fixed in 1.26.10) and
`GHSA-mgcc-cww5-fp2q` (High) in the indirect dependency
`github.com/go-jose/go-jose/v4` (fixed in 4.1.6). Both have fixed releases,
so both are bumped to the latest patch on the same line (Go 1.26.11,
go-jose 4.1.9) and no scanner ignore is added. Rejected: moving to Go 1.27,
since a patch bump clears every finding without the compatibility review a
minor bump needs. The earlier `zlib` finding (CVE-2026-85091) needed no
change: Alpine published a fixed package and the existing `apk upgrade`
step already pulls it.

## 2026-11-23: five OpenSSL CVEs ignored in the image scan, per package and per CVE

`.grype.yaml` (new). With the Go findings above cleared, the same scan
failed on `libcrypto3`/`libssl3` 3.5.9-r1 for CVE-2026-84786,
CVE-2026-107493, CVE-2026-107494, CVE-2026-121482 and CVE-2026-124709, all
High, none with a fixed version: 3.5.9 is the newest upstream OpenSSL 3.5
release and Alpine 3.24 and edge both ship 3.5.9-r1. Rejected: raising the
`severity-cutoff`, setting `only-fixed: true`, or ignoring the packages
wholesale, each of which would also hide future advisories that do have a
fix. Rejected: a different runtime base, since the image needs `zfs` and
`curl` from Alpine and the app binary itself (CGO disabled, Go TLS) does
not link OpenSSL. Chosen: ten ignore entries, one per CVE per package,
dated, with removal tracked in `docs/backlog.md`; `apk upgrade` pulls the
fixed package as soon as Alpine publishes one.

## 2026-11-23: x/net, brotli and klauspost/compress bumped for the same scan

`go.mod`, `go.sum`. The scan also reports Go vulnerability database IDs
(`GO-2026-...`) for modules compiled into the binary: `golang.org/x/net`
0.58.0 (GO-2026-6612 Critical; GO-2026-6603, -6610, -6611, -6617, -6860
High; fixed by 0.62.0), `github.com/andybalholm/brotli` 1.0.6
(GO-2026-6888 Critical, fixed in 1.2.7) and
`github.com/klauspost/compress` 1.20.0 (GO-2026-6865 High, fixed in
1.20.2). All have fixed releases, so each is bumped to its latest release
(x/net 0.63.0, brotli 1.3.0, compress 1.20.5); `go get` raised
`golang.org/x/crypto`, `x/sys` and `x/text` with x/net as its minimum
requirements. brotli and compress are indirect (pulled in by `utls`), and
the build and test suite pass unchanged. No ignores for any of these.

## 2026-12-03: no capability added for the Supervisor 2026.12 reduced default set

`ha-addon/dynglance/config.yaml` and `apparmor.txt`. Supervisor 2026.12
removes `NET_RAW`, `MKNOD`, `AUDIT_WRITE` and `SETFCAP` from the default
capability set of app containers ("Apps will lose four default Linux
capabilities", 2026-11-06); an app that needs one has to list it in
`privileged`. The manifest has no `privileged` key and keeps none. Neither
AppArmor profile grants any capability or a `raw`/`packet` network rule,
so the four are already blocked today, and the Go source opens no raw
socket (the `monitor` widget is HTTP-only). Rejected: requesting `NET_RAW`
as a precaution, which would cost a rating point for a capability the
profile denies anyway. The multicast plugin deprecation (2026-11-17) does
not apply: the app does no mDNS or SSDP discovery. Evidence and the device
test are in `docs/docs/home-assistant.md` under "Supervisor 2026.12
reduced default capabilities". The device test has not been run.

## 2026-12-07: upstream security sync, same-origin check accepts X-Forwarded-Host

`internal/dynglance/dynglance.go` (`sameOriginMiddleware`). Ported the
security fixes from Panonim/dynacat f1550b3, da844ef, 943e025, c20d17d
and 4453208 (1c3f04f needed nothing: the fork's cookies already set
Secure/HttpOnly/SameSite and use `effectiveBaseURL`). Upstream rejects
unsafe-method requests whose Origin host differs from `r.Host`. Behind HA
Ingress the Supervisor proxy dials the app at its container address, so
`r.Host` is not the host the browser used, and the browser-facing host
arrives in `X-Forwarded-Host`; upstream's check would reject every POST
through Ingress. The fork also accepts an Origin equal to
`X-Forwarded-Host`. That doesn't reopen CSRF: a cross-site form or simple
fetch can't set `X-Forwarded-Host`, and through Ingress the Supervisor sets
it to the real HA host, which an attacker's Origin won't match. Rejected:
trusting any request carrying `X-Ingress-Path`, which a direct client can
send. Session cookies are invalidated once by the new token format
(64-bit expiry, credential-bound username hash, nonce). The Ingress path
has not been tested on a device.

## 2026-12-12: upstream bug-fix sync, two deviations

Ported six upstream Panonim/dynacat fixes for code the fork still has:
1960f61 (Jellyfin/Emby token in a header instead of `?api_key=`), 14cabcc
(releases widget: the `repository:` struct form ignored its `gitlab:` and
other source prefixes), 0318237 (qBittorrent 5.2+ answers login with 204),
2562708 (changedetection.io `open_link`), the SSE part of 5ec9e52 (keepalive
ping, health-probed reconnect with a banner, full reload when widget IDs
change after a config reload) and 7840943 (calendar disappearing after a
live update inside `group` or `split-column`). The editor guard in 5ec9e52
is left out because the fork has no editor.

Two deviations from upstream. changedetection reads `open_link` but falls
back to `url`, so servers that only send `url` keep their links; upstream
switched the field outright. Emby requests also carry `X-Emby-Token`,
because it is unverified whether Emby reads the `MediaBrowser Token`
`Authorization` header that upstream sends to both servers. Jellyfin and
Emby image URLs still carry `api_key`, as they do upstream; whether
Jellyfin 12 rejects them there is unverified.

Reviewed and not ported: c1c0df9 (the fork serves the image cache through
`http.Dir`, which already rejects traversal), e01f540 (the fork has no OIDC
provider logout), c1b2ef6 (sharing OIDC sessions across reloads needs its
per-request allowlist re-check as well; left for a separate decision), the
Go module bumps (Dependabot covers them), and everything built on the
upstream editor, setup screen, Windows build and widgets the fork lacks.
None of this has been run on a device.

## 2026-12-12: OIDC sessions survive config reloads

`internal/dynglance/auth_session.go` (`oidcSessionStoreFor`), `auth.go`
(`getAuthenticatedUser`). Ported Panonim/dynacat c1b2ef6: a config reload
no longer logs every OIDC user out, and the OIDC `allowed-users` and
`allowed-groups` lists are checked on every request, not only at login.
Before this, the reload that built a new session store was also what
enforced config changes on existing sessions, so the per-request checks are
required, not optional.

Two additions beyond upstream. The password-user conflict check from
4453208 (`oidcUsernameTaken`) also runs on every request, so a reload that
adds a password user with the same name ends that OIDC session instead of
letting it act as the new user. The store is shared only while the issuer
URL and client ID stay the same; a reload that points at another provider
starts an empty store, since its sessions were issued by the old one. A
session that fails a check is deleted, as an expired one is. Removing the
`oidc:` block and restoring it with the same provider within 14 days brings
back the old sessions, still subject to the checks. Not tested on a device
or against a real provider.

## 2026-12-12: Reddit rewrite with RSS backoff, passwordless Pi-hole

`internal/dynglance/widget-reddit.go`, `widget-dns-stats.go`. Ported
Panonim/dynacat 8f1c496 (shared backoff for Reddit RSS rate limits) and
daadac5 (Pi-hole v6 without a login password). The backoff only guards the
RSS fallback, which the fork lacked, so `widget-reddit.go` now matches
upstream main in full: signed-out requests use a guest token on
oauth.reddit.com, fall back to the subreddit RSS feed when blocked, and all
direct RSS requests share one rate limit window. Upstream reached that state
over a5b4ffa, fb061c7, f2c145a and c20d17d; only the Reddit parts of those
were taken, plus `StatsUnknown` on forum posts, the three template guards
that hide scores for RSS posts, and `httpURLOrEmpty`. The one deviation is
the three-argument `SecureImageURL` call the fork already uses.

Config impact: a Reddit widget with `search` and no `app-auth` now fails at
startup with a config error, as upstream does, because Reddit no longer
serves signed-out searches. Not tested against live Reddit or a Pi-hole.
