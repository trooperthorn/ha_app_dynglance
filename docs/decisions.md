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
and 4453208 (its image cache part is not ported; 1c3f04f needed nothing:
the fork's cookies already set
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

## 2026-12-12: passwordless Pi-hole; Reddit rewrite not ported

`internal/dynglance/widget-dns-stats.go`. Ported Panonim/dynacat daadac5
(Glance 72be293): Pi-hole v6 without a login password skips authentication.

Dynacat 8f1c496 (shared backoff for Reddit RSS rate limits) and the Reddit
rewrite it builds on were ported and then dropped before merge. On
2026-12-12, from a residential connection, Reddit answered the subreddit
RSS feed with 404 and the signed-out JSON listing with 403, and Dynacat
issue #236 reports the guest-token path returning 403 and Reddit no longer
accepting new API apps. The fallback could not help, so the Reddit widget
stays as it was. Not tested against a live Pi-hole.

## 2026-12-13: wave 1 of the configuration plan (PRs #33 to #50)

Decisions from the eighteen PRs merged on 2026-12-13. Unless a line says
otherwise, none of this has been run on a device; tests and CI passed.

### Weather from coordinates or the Home Assistant home zone (#33)

- `location` accepts plain decimal `lat,lon` (range-checked, no geocoding,
  `timezone=auto`) or `home-assistant`, which reads `/api/config` from the
  new `ha-url` option (default `http://homeassistant:8123`) with the
  existing `HA_TOKEN`. Rejected: `homeassistant_api: true`, which makes the
  app an HA administrator (see `home-assistant.md` step 4). The lookup is
  cached per config load like a geocoded place; failures are not cached.
- Ported Glance af3e38c: current and feels-like temperatures are rounded,
  not truncated. Area and country separators print only when set.
- Not acted on: other capitalisations of `home-assistant` go to the
  geocoder, like the widget's other keyword values. An `ha-url` with
  `user:pass@` would print the password in a non-200 error, because the
  shared `decodeJsonFromRequest` prints the full URL; that is a
  pre-existing issue in a helper every widget uses, to fix separately (for
  example with `URL.Redacted()`). With `HTTP_PROXY` set the token goes
  through the proxy, as `custom-api` already does.

### Monitor TCP checks and request headers (#34)

- TCP, not ICMP: the app is losing `NET_RAW`, and Glance declined ICMP for
  the same reason (Glance #2).
- A TCP site is recognised by the `tcp://` scheme on the check URL; there
  is no separate `type` key. Its link is the explicit HTTP `url`, or none.
- `method`, `allow-insecure`, `alt-status-codes`, `basic-auth` and
  `headers` are ignored for `tcp://` checks (documented, not rejected).
  TCP dials do not use `HTTP_PROXY` or `HTTPS_PROXY`.
- A `Host` header sets `request.Host`. `basic-auth` and `token` override an
  `Authorization` header. Configured headers are dropped on a redirect to
  a different host and port, kept within the same host.

### Host header check on the direct port (#35)

- Lenient default against DNS rebinding: an attacker needs a public name
  they control, so IP literals, single-label names, `.local`, `.lan`,
  `.home.arpa`, `.internal` and the app's own configured names (absolute
  `base-url`, OIDC `redirect-url`) are allowed. Rejected: Homepage's strict
  exact host:port default, which caused 41 of its last 1,500 support
  threads. Ports are ignored for the same reason.
- The Ingress bypass needs both the raw peer address 172.30.32.2 and
  `X-Ingress-Path`; `X-Forwarded-Host` is not consulted.
- Refusals are 421 Misdirected Request with a text body showing the YAML to
  add, logged once per name, capped at 100 names.
  `allowed-hosts: ["*"]` turns the check off.

### Config Upload validation, reserved names, atomic include writes (#36)

- The reserved-slug check moves from `newApplication` into
  `isConfigStateValid`, so `config:validate`, reload and both upload modes
  report it. Matching is exact and case-sensitive, like routing.
- `login`, `logout` and `callback`, refused before, stay errors. The newly
  listed names (`config-upload`, `settings`, `api`, `static`, `assets`,
  `.cache`, `manifest.json`) only log a warning, so an existing config that
  uses one still starts after the upgrade. Rejected: refusing them all at
  once, which could stop an upgraded app with no recovery screen yet.
- Include-mode validation runs on the whole config, because a fragment's
  role is only known where it is included. Both modes share the
  temp-file-and-rename write.
- Backup pruning only counts `<file>.bak-<digits>`, because upload
  filenames are user-chosen. Rejected: refusing filenames containing
  `.bak-`, which would change the upload filename rules.

### Docker widgets (#37)

- Health comes from the list endpoint's Status text: `(unhealthy)` is an
  error and `(health: starting)` a grey `starting` state, which a parent
  takes only when it is otherwise ok (Glance 5399e52 plus the starting
  state).
- Label links allow http, https and relative only, and `safeURL` is removed
  from the docker-containers link. Cost: custom schemes such as `vnc://` no
  longer link.
- docker-controller uses `newDockerAPIClient` and so supports remote
  sources; the docs warn about exposing the daemon and point to a
  restricted proxy. Remote TLS trusts system certificates only; client
  certificates are not supported.

### PWA manifest (#38)

- Built with `encoding/json`, not `html/template`, which escaped user text
  for HTML and produced invalid JSON.
- Shortcuts list only pages an anonymous viewer can open, because the
  manifest is public; with `require-auth` there are none. Capped at 4.
- Default touch icon is a committed 512 PNG (iOS ignores SVG touch icons);
  the SVG stays in the manifest. No maskable icon, because the artwork has
  no safe zone. A custom icon's `type` comes from its extension, omitted
  when unknown. `theme_color` stays the background colour.

### Dynawidgets pinned to a commit (#39)

- Panonim/dynawidgets has no license, so templates are fetched, not
  bundled. The default fetches from a reviewed SHA in
  `dynawidgetsPinnedRef`; a branch in `repo` works but logs a warning. To
  move the pin, review every template at the new commit for script, then
  update the constant and the docs.
- The template URL is built from the ref, not read from the upstream list.
- Cache: `<server.cache-dir>/dynawidgets/<repo>/`, or
  `/app/assets/dynawidgets/<repo>/` without a cache dir; reused offline
  with no expiry.
- Rejected: an opt-in before any fetch, which with nothing bundled would
  break every existing dynawidgets widget.

### Follow the device light or dark mode (#40)

- `theme.auto.light` and `theme.auto.dark` name existing presets. The choice
  is made in the browser; the server renders the dark preset as the no-JS
  fallback. `auto` is reserved only while auto mode is set.
- A manual pick is stored as before (`theme` cookie and `dynglance-theme`
  localStorage) plus the background colour; auto is stored as `auto`. Auto
  with `disable-picker` means everyone follows the device. The set-theme
  endpoint returns the background in `X-Color` so `theme-color` follows.
- Rejected: Dynacat PR #64's per-user system mode with four client-written
  cookies, for its size. Glance #709 (per-theme icons) is not addressed.

### Glance widget fixes (#41)

- Ported Glance c298a2c, cc874ad, a39fd46, 698db71, 96f70f8, 20672ee,
  736e060 and 7977a3f; adapted 283de66 and 06f74a2 (Blocky keeps whole
  milliseconds and its domains-count fallback).
- RSS thumbnails starting with `//` are not prefixed, unlike a39fd46,
  because prefixing breaks thumbnails that worked. Root-relative ones are
  prefixed with the full channel link as upstream does, so
  `thumbnail-link-prefix` stays the override.
- Dynacat 4453208's src decoding is ported with a divergence: only
  `;`-terminated character references are decoded, matching browser
  attribute parsing, so `&timestamp=` is not turned into a multiplication
  sign. The rest of 4453208's image cache changes is not ported.
- Dynacat 4c3bcff in part: OpenSubsonic `state`/`positionMs`,
  `show-paused`, the finished-track filter and forward-only progress; not
  the hide-username option or spacing changes.

### Home Assistant docs (#42)

- HA users get `troubleshooting.md` built on what HAOS offers: widget error
  text, the app log and a temporary `custom-api` reachability widget, not
  `docker exec`, `curl` or `diagnose`.
- Recommended local assets: `server.assets-path: /config/assets`; never
  `/config` or `/homeassistant`, because the folder is served with a
  directory listing. `home-assistant.md` joins the docs-site manifest.

### Widget errors and collapsible widgets (#43)

- `hide-errors` shows a neutral "Unavailable" line and drops the red
  older-data dot; notices stay and errors are always logged. The global
  default is a top-level `widget-defaults` block; a per-widget value wins.
  Widgets printing errors in their own content check `.ErrorsHidden`
  (today only `playing`).
- Error detail on tap reuses the text popover with
  `data-popover-trigger="click"`.
- Collapse state is keyed by page, type and title, because widget IDs
  change on reload; two same-named collapsible widgets on a page share it.
  Widgets without a header (`group`, `split-column`) ignore `collapsible`.
- Client-only collapse state is applied to the fetched copy before the
  `outerHTML` comparison, so a saved choice causes no needless swaps.

### Home Assistant entity widget (#44)

- `token` falls back to `HA_TOKEN`; not `homeassistant_api` or
  `SUPERVISOR_TOKEN`, which would make the app an HA administrator.
- Read-only: toggles are actions on the house and wait for the access
  control work. One `GET /api/states/<id>` per entity, like Homepage,
  rather than Dynacat's full state list.
- No default `url`: the app cannot know the user's `http:` settings, and
  outside the app that name could reach another machine with the token.
- After a 401 the widget stops until reload or restart, and reads one
  entity before fanning out, because each 401 is a failed HA login that can
  lead to an IP ban. A `url` ending in `/api` is rejected.
- Without `precision`, numbers round to two decimals with trailing zeros
  dropped (Dynacat #217).

### Glance core and UI fixes (#45)

- Bug 9 filters at the source, as Dynacat does, rather than removing
  `safeURL` from templates as Glance e19081c does, so app-scheme links in
  the config keep working.
- Bug 10: a page whose slug is already taken, or a later page whose title
  gives an empty slug, is served under a numbered slug (`home-2`, or
  `page`) with a warning. Rejected: failing validation, which keeps URLs
  predictable but would stop an upgraded app from starting while there is
  no recovery screen. The check is in `isConfigStateValid`.
- Bug 11: Tdie is preferred over Tctl, unlike Dynacat, because Tdie exists
  only where Tctl carries a fixed offset. Dynacat's acpitz fallback is
  dropped, because ACPI zones often measure something else.
- The selfh.st icon fallback accepts the unpinned path as well as the
  pinned one.
- Still open: the fallback server in main.go (the 503 moved-config page)
  has no `ReadTimeout`.

### Config variable substitution and error locations (#46)

- Variables are resolved in `yaml.Node` scalars after parsing. Rejected:
  Dynacat 99f14e5 and fb061c7's line-based comment scanner, a hand-written
  YAML lexer.
- Placeholders use U+FDD0 noncharacters, because Nerd Font icons live in the
  private-use range.
- Environment variables use a denylist (`SUPERVISOR_TOKEN`, `HASSIO_TOKEN`,
  `CONFIG_UPLOAD_PASSWORD`, the last with an exception for run.sh's managed
  block when no anchors are involved). Rejected: an allowlist, which would
  make every user list their own variables.
- The include line map is kept keyed by a hash of the merged text, so no
  caller signature changed. Column numbers start at 1. A variable at the
  start of any line is matched (Glance d6c579b).

### Secrets form on the app Configuration tab (#47)

- The app's secrets come from a `secrets` list option, written by `run.sh`
  at each start to `/run/secrets/<name>`, which `${secret:name}` already
  reads. Values stay out of `dynglance.yml` and the browser, and `!secret`
  can pull them from HA's `secrets.yaml`.
- Names match `^[a-zA-Z0-9_-]+$` in the schema, `run.sh` and `config.go`.
  Values with a line break are rejected. Files are 0400 in a 0700
  directory emptied at each start. `run.sh` reads values with `jq`, so a
  value never sits in a shell variable. AppArmor lets the binary read
  `/run/secrets/*`.
- Values are stored in the app's options and so are in HA backups, like the
  token. Considered: ten fixed name/value pairs, the fallback if the list
  does not render as a form. Rejected: reading secrets from any file path,
  as Homepage's `HOMEPAGE_FILE_` does.

### Image cache and image proxy (#48)

- Image fetches may reach private addresses only for a host:port written in
  that widget's config; everything else is public-only. Loopback,
  link-local, multicast, unspecified and cloud metadata addresses are
  refused for all. 100.64/10 counts as private.
- Checked at resolution and at connect time (dialer Control hook) against
  DNS rebinding; behind an outbound proxy only at resolution, as Dynacat.
- Accepted risk: private access is granted by hostname:port, so a
  configured public name that rebinds to a LAN address reaches it on that
  port. The RSS and custom-api fetches themselves already allow this.
- Public-only and private-allowed fetches use separate keys (`public:`).
- Images must sniff as images; SVG must be declared and contain `<svg`, and
  is served under a sandbox CSP.
- Refetch after 7 days keeping the old file on failure; unused files are
  deleted after 30 days, swept at most hourly. Icons and html widget images
  are pinned. `backup_exclude: [cache/*]` keeps the cache out of backups.

### Calendar events from ICS feeds and HA calendars (#49)

- A minimal ICS parser, not a dependency; EXDATE and RECURRENCE-ID are
  included. Unsupported RRULE parts are ignored with a debug log
  (documented); BYDAY is ignored in YEARLY rules.
- `home-assistant` is an object (`url`, `token`, colours); plain entity IDs
  still work in `calendars`. `url` has no default, for the same reason as
  #44; `token` defaults to `HA_TOKEN`.
- Days follow the server's time zone; popover times use the browser's.
  Windows TZIDs map through Go's CLDR table, unknown ones fall back to the
  server zone with a warning.

### Live updates on wall panels, to-do inside groups (#50)

- The to-do database opens when `collectTodoListIDs` finds any server list,
  nested or not, still lazily. Rejected: Dynacat 99f14e5's eager `init()`.
- The SSE morph skips a to-do widget only when paired with the same
  `data-widget-id`. Split-column items return to server order before the
  morph so Idiomorph pairs them. Dynacat has the blank-list bug too.
- Group tab choice is kept in sessionStorage by page slug and group
  position. Setup order: live-update state, URL hash, sessionStorage, first
  tab. A tab click updates the hash only when the hash already names a tab
  in that group.

## 2026-12-13: Settings starts with the gate, the status page and recovery mode

`internal/dynglance/settings.go`, `main.go` (`serveApp`), the app's
`config.yaml` and `run.sh`. The Settings MVP is split into three PRs that
land in turn: this one (Ingress listener, editor gate, status page, config
errors in the UI, recovery mode), then the `ui/pages.yml` save path with
history and Restore, then the page builder.

- **Ingress gets its own listener on 8099.** Settings routes exist only on
  that server, which refuses every peer but the Supervisor (`172.30.32.2`).
  Rejected: serving Settings on the shared 8080 listener behind a header
  check, where one missed check would expose it on the direct port.
  `ingress_port` can't be a user option, because the Supervisor proxies to
  the fixed number in `config.yaml`; run.sh passes the same number in
  `DYNGLANCE_INGRESS_PORT`. Side effect: Ingress no longer depends on
  `server.port`.
- **Editors come from the `settings_editors` option**, read once at start
  (`DYNGLANCE_SETTINGS_EDITORS`, one name per line), matched case-blind
  against `X-Remote-User-Name`, and only when `X-Remote-User-Id` is present
  too. Empty means off. Everything else gets 404, not 403, so the route
  is not advertised; each refused user is logged once, capped at 100.
  Rejected: allowing every HA administrator, which the user ruled out.
- **Failed reloads are shown to editors**, as a banner on the dashboard and
  on Settings, from a status record that outlives each application. The
  previous config keeps serving, as before. Errors come from the same
  messages the log shows; they can quote a YAML value, which editors may
  already read in the file.
- **Recovery mode.** With the Ingress port set, a config that can't load
  at startup no longer exits the app: the Ingress port serves a static
  error page (details for editors only) and the watcher keeps running, so
  a fixed file starts the dashboard. The direct port stays closed, so the
  image's `HEALTHCHECK` reports unhealthy meanwhile. Without the Ingress
  port (the standalone image) the app still exits, so existing Docker
  setups keep their restart behaviour.
- Not verified on a device: the user headers and Ingress on 8099 under
  Core 2026.12.2.

## 2026-12-13: Settings writes only ui/pages.yml, merged after the hand-written pages

`internal/dynglance/config.go` (`expandConfigFiles`, `decodeConfigText`),
`settings_pages.go`. Second of the three Settings PRs.

- **Merge point.** `ui/pages.yml` next to the main config is appended to the
  merged text after a marker comment line, and its `pages:` items are
  appended to the main `pages:` node after parsing. Rejected: splicing it
  in as text, which can't find the right place in `pages:`, and an implicit
  `$include`, which would also expand includes inside a file only Settings
  writes. The ui part is padded with blank lines when parsed alone, so its
  errors keep line numbers in the merged text and map back to
  `ui/pages.yml`. Only `pages:` is allowed in the file.
- **Text as written.** The file and its history hold the submitted text, so
  `${...}` references are never resolved into them. The editor is raw YAML
  for now; the form-based page builder (third PR) will write through the
  same save path.
- **Save rules.** Validation is the Config Upload check on the whole config
  with the new text in place. The client sends the SHA-256 of the version
  it loaded and a mismatch is refused with 409. Writes are temp file plus
  rename. Saves are serialized across reloads by a package lock.
- **Reload.** The watcher now returns a trigger, because a newly created
  `ui/pages.yml` is not watched yet. The response is sent before the reload
  replaces the listeners; the page then polls `/api/settings/status`.
- **History.** One file per save in `ui/.history/` named
  `<UTC time>-<user>.yml`, 30 kept; the first save also keeps the file it
  replaced. Restore is a save of that text. Compare is a line diff
  (longest common subsequence, skipped above 4 million line pairs).
- **Config Upload unchanged.** It keeps its own `.bak-*` backups and include
  flow; moving it onto this save path is left for a later change.

## 2026-12-13: The page builder edits ui/pages.yml as ordered options, forms from the widget structs

`internal/dynglance/settings_builder.go`, `static/js/settings-builder.js`.
Third of the three Settings PRs.

- **Model.** Pages, columns and widgets travel as ordered lists of
  key and value, read from the raw text before `${...}` substitution. A
  value is a typed scalar, a list of text, or YAML text for anything else.
  So options the forms don't know and the order of keys survive a save,
  and references stay references. Rejected: decoding into the Go structs,
  which drops unknown keys and would need the resolved values.
- **Forms.** Generated by reflection over each widget's yaml tags
  (`widgetFormFields`), with `widgetBase` options marked common. Kinds come
  from Go types; custom YAML types are text unless they hold a list, and
  nested structs and maps are a YAML box. A short table turns known text
  options into choices. A test checks `widgetTypeNames` against the
  `case` labels in `newWidget`. Rejected: a hand-written list of options per
  widget, which goes stale with every upstream widget change.
- **Writing.** The server builds the YAML from nodes, so no value can add
  structure, and strings with `${` are double-quoted. Keys must match
  `[A-Za-z0-9][A-Za-z0-9_.-]*` and appear once. Saves go through
  `saveUIPages`, so validation, the version check, history and reload are
  the same as for the text editor.
- **Limits.** Comments are not kept (the page warns). A file with anchors,
  other top-level keys or a non-list shape is reported and left to the
  text editor rather than rewritten.
- **Secrets.** The page gets the names in the secrets folder, never the
  values. `config.go` now reads secrets through the same `settingsSecretsDir`
  variable so the list and the resolver can't disagree.

## 2026-12-13: The camera widget serves snapshots through the app

`internal/dynglance/widget-camera.go`, route `GET /api/widgets/{widget}/camera/{index}`.

- **Through the app.** The browser loads `/api/widgets/<id>/camera/<n>` and the server fetches HA's `camera_proxy` with the token. Rejected: the state's `entity_picture`, which carries an access token into the page, and which the browser often can't reach anyway (Ingress, `homeassistant:8123`).
- **Its own GET route.** The action route is POST and widgets' `handleRequest` doesn't check the method, so opening it to GET could turn links into actions. The camera route checks page access like the content route but doesn't take the page lock, so a slow camera doesn't block the page.
- **What is passed through.** Only JPEG, PNG, WebP and GIF, with `nosniff` and a sandboxing CSP, so an upstream can't serve HTML or SVG on the app's origin. At most 10 MB.
- **Load on HA.** A snapshot under 2 seconds old is reused, and background tabs don't refresh. A 401 stops all requests until the config reloads, as in the entity widget.

## 2026-12-13: The actions widget calls only configured services, on pages that need a login

`internal/dynglance/widget-actions.go`, `actionsWidgetsNeedAccess` in config validation.

- **Index, not service.** The page posts `.../action/run/<n>`; the service, entity and data come from the config and are encoded once at load. A request can't name another service or add data.
- **Login required** (replaced on 2026-12-13 by "Control widgets are read-only unless signed in" below). The config fails to load if a page anyone can open holds an actions widget (nested in groups and split columns included). A page counts as protected when it has `allowed-users`/`allowed-groups`, or when an auth method is set up and `require-auth` isn't `false`. Rejected: a warning only, because the widget's purpose is to change things in the house. Cross-site posts are already refused by the same-origin check on POST.
- **Calls.** One second cooldown per button, so a double tap calls once. A 401 stops all calls until reload, as in the other HA widgets. HA's 400 message is shown (truncated), so wrong service data is visible on the button. Every call is logged with the button name.
- **Confirm.** A second press within 4 seconds rather than a browser dialog, which works on wall panels and touch screens.
- **Not changed.** `docker-controller` also changes things and has no such check; that is noted for a separate change.

## 2026-12-13: Quick launch opens on Ctrl+K and /, with the list built per request

`internal/dynglance/quick-launch.go`, `static/js/quick-launch.js`.

- **Keys.** Ctrl+K or Cmd+K, and `/` outside text fields, plus a button in the header and the mobile bar. Rejected for now: opening on any typed letter (the plan's "type anywhere"), because page `key-bind`s use single letters and would clash. `/` is skipped when a page uses it as its key-bind.
- **Access.** `GET /api/quick-launch` walks the pages the user may open (`canUserAccessPage`) at request time, so the list follows login and per-page access without a cache to invalidate. Containers come from the widget's last update, read under the page lock.
- **What is listed.** Visible pages, bookmarks, monitor sites with an http(s) address (not `tcp:`), and containers with a link, including nested groups and split columns. Links of hidden pages are listed. Only http(s) and relative links pass.
- **Matching** is client-side: every word must appear in the title, detail or page; titles starting with the query rank first. 50 results at most.

## 2026-12-13: Control widgets are read-only unless signed in

`canControl` and `controlWidget` in `internal/dynglance/dynglance.go`, `ingressUser` in `settings.go`. Supersedes the "Login required" point of the actions widget entry above.

- **Rule.** `actions` and `docker-controller` load on any page. Anyone who may open the page sees them; only a signed-in user may use them. Sean's call: pages stay readable for visitors, every action needs a login. Rejected: refusing the config (the first version of this change), which broke dashboards that show the widget publicly.
- **Who counts as signed in.** A DynGlance session (password or OIDC), or a Home Assistant user on the Ingress listener: request from the Supervisor proxy with the `X-Remote-User-*` headers, which the Supervisor sets and strips from clients. The same headers on port 8080 count for nothing.
- **Enforcement.** `handleWidgetActionRequest` answers 401 for control widgets before the widget sees the request, so docker-controller's pull status is gated too. Widget HTML is shared between users, so the page marks itself `data-controls-locked` and CSS hides docker-controller's buttons and pull field and dims action buttons; the server check is what matters.

## 2026-12-13: A slow widget holds up only itself

`internal/dynglance/widget-slots.go`; how it works is in `docs/design.md` ("Widget slots and page loads").

- **Problem.** A page request held the page's lock while every outdated widget fetched, up to 25 seconds. One slow service delayed the whole page, every other widget request on it (actions, to-do, docker-controller), quick launch and live updates. Reproduced in `slow_widgets_test.go`: 4.0 seconds for the page, 3.8 seconds for another widget's request.
- **Change.** One lock per top-level widget instead of per page, and each widget's last rendered HTML is kept. A page request waits for no widget: it serves each widget's last HTML, or a loading placeholder for one that has never rendered, and lists the widgets still updating. The browser fetches each of those on its own and swaps it in, reusing the path that the `lazy-load` option already had. So every widget behaves as if `lazy-load` were set whenever it isn't ready.
- **Rejected.** Waiting up to 2 seconds for outdated widgets, then serving the last HTML (the first version of this change): a slow widget still delayed the page by that much, and a widget that had never rendered still held up the first load after a restart, up to 25 seconds. Pushing late results only over live updates: pages without dynamic updates would show old data until their next poll.
- **Limits.** The page builds up in stages after a restart. A search widget inside a group that arrives as a placeholder isn't wired up until the page reloads, because its setup runs once per page.
- **Side effects.** Quick launch skips a widget that is busy updating instead of waiting, so its links can be missing for that moment; the list is rebuilt on every open. The live-update loop leaves a busy widget for its next tick.

## 2026-12-13: The one-column layout depends on the page's columns

`config.go` (`MobileLayoutMaxWidth`), `templates/page.html`, `static/css/mobile.css`, `page.js` (`setupColumnSwipe`); how it works is in `docs/design.md` ("One-column (mobile) layout").

- **Problem.** Every page switched to the phone layout at 1190px, whatever its columns. Inside the HA sidebar on a laptop, and on landscape tablets, a page that fits got one column at a time (Glance #645). Columns could only be changed with the bottom bar's dots (Glance #128, #695), and a phone always opened on the first full column.
- **Change.** The switch happens when a full column would get narrower than 400px, never above 1190px (so no page becomes one-column where it wasn't) and never below 768px (phones in landscape stay one-column). A sideways swipe moves between columns and stops at the ends. The page option `mobile-start-column` picks the column a phone opens on.
- **Rejected.** One media query per column layout: the whole of `mobile.css` five times. Wrapping around from the last column to the first, as Glance PR #684 does: at the ends a swipe would jump instead of stopping.

## 2026-12-13: The starter page goes in ui/pages.yml

`ha-addon/dynglance/starter/`, copied by `run.sh`; described in `docs/docs/home-assistant.md` ("The starter configuration").

- **Problem.** A new install got one `dynglance.yml` with a clock and server stats. Settings can't edit pages in `dynglance.yml`, so the first page a new user saw was read-only there, and the starter showed nothing about Home Assistant.
- **Change.** `dynglance.yml` holds only server settings. A Home page with a clock, weather (`location: home-assistant`), search, and links to Home Assistant's own pages goes in `ui/pages.yml`. The files live in the repo and are copied into the image, and `TestStarterConfigLoads` loads them the way the app does. They're written only when `dynglance.yml` is missing, and an existing `ui/pages.yml` is kept.
- **Choices.** The weather widget shows an error until the token is set; the error names the option, which makes it a pointer rather than a dead end. Server stats are left out: in an app container it isn't clear which machine they describe. The links use `target: _top` and Home Assistant's own paths, so they work in the sidebar and not on the direct port.

## 2026-12-13: AdGuard stats ask for the last 24 hours

`internal/dynglance/widget-dns-stats.go` (`fetchAdguardStats`); described in `docs/docs/configuration.md` (DNS Stats).

- **Change.** The widget sends `recent=86400000` to `/control/stats`, so AdGuard Home 0.107.72 and later return hourly values and totals for the last day whatever the retention. If that request fails (retention under a day makes it out of range), it retries without it. When an older version answers with `time_units: days` (retention over 7 days), the graph is hidden instead of drawing days as hours. Glance #733 and #828. `TestAdguardStatsCoverTheLastDay` covers all three cases against a fake server.
- **Not done.** Older versions still report totals for the whole retention period; their API has no way to ask for less.

## 2026-12-13: server-stats reads node_exporter and orders mountpoints

`pkg/sysinfo/nodeexporter.go`, `pkg/sysinfo/sysinfo.go`, `internal/dynglance/widget-server-stats.go`; described in `docs/docs/configuration.md` (Server Stats).

- **Ported.** Dynacat d3a038d (`type: node-exporter`, a streaming parser for the Prometheus `/metrics` page) and ae7d195 (`mountpoint-order`), with the part of 99f14e5 that applies the mountpoint options to a remote agent's mountpoints.
- **Adapted.** node_exporter requests send the server's `headers` and use the same client as `remote`, so the headers aren't sent on a redirect to another host. The CPU temperature keeps the fork's own sensor choice (Tdie before Tctl, exact `cpu-temp-sensor` match); only the "not found" error now lists the available sensors, since a node_exporter host can't be checked with `sensors` from here.
- **Not ported.** Dynacat's host os-release lookup, the `acpitz` fallback and fuzzy sensor matching that came in the same files.

## 2026-12-13: The config folder is mapped as app_config

`ha-addon/dynglance/config.yaml` (`map`).

- **Change.** `addon_config:rw` becomes `app_config:rw`, the current name in the apps configuration reference; Supervisor accepts the old one with a warning. The folder is the same: `/addon_configs/<slug>` on the host, `/config` inside the app, so nothing moves.
- **Requirement.** Supervisor 2026.07.1 or later (commit f49b81840, "Add app-based mapping options for app configs"). Supervisor updates itself; an older one would refuse the app's config.

## 2026-12-13: run.sh no longer edits dynglance.yml

`ha-addon/dynglance/run.sh`, `internal/dynglance/config.go` (`newConfigFromYAML`); described in `docs/docs/authentication.md` ("Config Upload").

- **Change.** `run.sh` used to delete and re-append a managed `config-upload:` block in the user's `dynglance.yml` on every start. The app now reads `CONFIG_UPLOAD_ENABLED` and `CONFIG_UPLOAD_PASSWORD` when the file's `config-upload:` sets nothing; a section that sets `enabled`, `password` or `password-hash` wins, as before. `run.sh` removes the old block once if its marker is there. The starter copy on first start is the only write left.
- **Kept.** The `${env:CONFIG_UPLOAD_PASSWORD}` exception under `config-upload:` stays, since `configuration.md` documents it for hand-written sections.
- **Later.** The one-time removal can go in a release or two, once installs have started on this version.

## 2026-12-13: One default link target, per page and for all pages

`internal/dynglance/link_target.go`, `config.go`, `widget-bookmarks.go`, `widget-monitor.go`, `widget-docker-containers.go`; described in `docs/docs/configuration.md` (`link-target`).

- **Change.** Page and top-level `link-target` (`_blank`, `_self`, `_top`, `_parent`). It's handed to bookmarks, monitor and docker-containers before they initialize, and container widgets pass it to their children. An explicit `same-tab`, `target` or `dynglance.same-tab` label still wins; with nothing set, links open in a new tab as before. Quick launch follows the computed target.
- **Interface.** The YAML keys are unchanged. bookmarks group `same-tab` and monitor site `same-tab` became `*bool` internally so "not set" can be told apart from `false`.
- **Left out.** Search keeps `new-tab` and `target`: it defaults to the same tab and its target applies only to new-tab searches. Feed widgets (RSS, Reddit, releases, repository and others) always open a new tab.

## 2026-12-13: Bookmarks can fetch their sites' own icons

`internal/dynglance/bookmarks_auto_icons.go`; described in `docs/docs/configuration.md` (Bookmarks, `auto-icons`).

- **Change.** `auto-icons: true` on a bookmarks widget gives links without an `icon` the icon their page declares, or `/favicon.ico`, cached through the image cache. Opt-in, because it makes a request to every bookmarked site when the config loads.
- **Network rule.** The page is fetched with private access limited to its own host, like icons in the config. Each icon candidate gets private access only if it's on that same host (`onConfiguredHost`); one on another host must be public. That keeps page content from steering the app at the LAN, as with the image cache SSRF fix.
- **Rejected.** A third-party favicon service (Homepage uses Google's): it would send every bookmarked address to that service and can't see LAN sites.
- **Limits.** Discovery runs on each config load with a 5 second budget for the whole widget, in parallel; the icon files themselves are reused from the cache. Self-signed HTTPS sites get no icon, since bookmarks have no `allow-insecure`.

## 2026-12-13: Bookmarks grid style, ported from Glance's dev branch

`internal/dynglance/widget-bookmarks.go`, `templates/bookmarks-grid.html`, `static/css/widget-bookmarks.css`; described in `docs/docs/configuration.md` (Bookmarks, `style`).

- **Source.** Glance `df9b886` on `dev` (unreleased), "Add grid style for bookmarks widget". Same option (`style: grid`), the same one-group rule, and the same tile sizes.
- **Differences.** The fork has neither Glance's added utility classes nor `ElemWithClass`, so the tile styles live under `.bookmarks-grid-*` in the bookmarks stylesheet and the icon is a plain `<img>` with the `flat-icon` class for auto-invert icons. The grid keeps the fork's per-link target logic and `frameless`. Glance's new "must have at least one group" error isn't ported: an empty list widget has always been allowed here.
- **Validation.** Any `style` other than `grid` or empty is a config error, so a typo doesn't silently fall back to the list.

## 2026-12-13: Page background image, ported from Dynacat with blur and opacity

`internal/dynglance/config.go`, `dynglance.go`, `templates/document.html`; described in `docs/docs/configuration.md` (Pages, `page-background`).

- **Source.** Dynacat PR #193 (`17ed6c4`, October 2026): `page-background` and `global-background`, with the same meaning and default. The first page with a background that isn't `global-background: false` lends it to pages without one. Same key names, so a Dynacat config carries over.
- **Added.** `page-background-blur` (0 to 50 px) and `page-background-opacity` (0 to 100 %), asked for in Homepage's issues. They travel with the background, so a page that borrows the global one also gets its blur and opacity.
- **How it's drawn.** Dynacat sets `background-image` on `body`, which can't be blurred or faded on its own. Here a fixed `body::before` at `z-index: -1` holds the image: the body's color is painted on the canvas below it, so lowering the opacity mixes in the theme's background color. A blurred image is pulled out past the window by twice the blur, so its edges don't fade.
- **Escaping.** The URL goes through `html/template`'s CSS `url()` context, not a `safeCSS` string.

## 2026-12-13: A top-level locale for dates, numbers and widget defaults

`internal/dynglance/locale.go`, `config.go`, `templates.go`, `static/js/page.js`, `static/js/calendar.js`; described in `docs/docs/configuration.md` (Locale).

- **Change.** `locale:` with `language` (a BCP 47 tag, checked with `golang.org/x/text/language`), `hour-format` and `units`. The language becomes the page's `lang`, which the browser's `Intl.DateTimeFormat` uses for the clock's date and weekday, the calendar's month and weekday names, and event times. On the server it picks the `x/text/message` printer behind `formatNumber` and `formatPrice`. `hour-format` and `units` are defaults handed to the clock, weather and DNS stats widgets before they initialize, the same way container widgets pass them to their children.
- **Unchanged without it.** With no language set, `lang` stays `en` and the scripts keep their old English strings, including the clock's "13 December" order, which `Intl` with `en` would turn into "December 13".
- **Number printer.** The printer is package state, because template functions are global. It's an `atomic.Pointer`, swapped when a new application is created, which only happens for one about to serve. The race detector passes.
- **Not covered.** Interface text (that's translations, a later step), server-side date labels such as the contribution graph's months and weather's hour labels (which follow `hour-format`), and relative times like "2h".
- **Why not `widget-defaults`.** That block holds options every widget has; these are locale settings that only some widgets read, and the language isn't a widget option at all.

## 2026-12-13: Settings edits theme and branding, kept in ui/pages.yml

`internal/dynglance/config.go` (`uiFileNodes`, `mergeUISection`), `settings_builder.go`, `templates/settings-status.html`, `static/js/settings-builder.js`; described in `docs/docs/home-assistant.md` (Settings, "Theme and branding").

- **Change.** `ui/pages.yml` may hold `theme:` and `branding:` besides `pages:`. The page builder has a Theme and branding panel with forms built from the config structs, saved with the pages by the same Save, so there is still one file, one version check and one history.
- **Precedence.** Option by option, the hand-written config wins: a UI option is added only where `dynglance.yml` doesn't set it. Settings never overrides the user's own file, and the panel lists the options that file sets so the user knows why a change doesn't show.
- **Automatic preset.** `auto:` is shown as two dropdowns, `auto-light` and `auto-dark`, with the config's preset names plus `default`; the server turns them back into `auto: {light, dark}`. An `auto:` with anything else in it stays a plain YAML option.
- **Same file, not a new one.** A second file would need its own version check, history and save path. The name `ui/pages.yml` is kept so existing installs and the docs don't change.
- **Next.** The General form (locale) joins the same mechanism as a third section once the `locale:` setting is on main. Done in "Settings edits the locale as a General form" below.

## 2026-12-13: A Test button for widgets in the page builder

`internal/dynglance/settings_widget_check.go`, `static/js/settings-builder.js`; described in `docs/docs/home-assistant.md` (Settings, page builder).

- **Change.** `POST /api/settings/builder/test` (Settings editors only, like the rest of `/api/settings/`) takes the widget from the form, builds a one-widget config the way Save would (so `${secret:...}` resolves), runs one `update` with a 20 second limit, and returns OK or the error, the time taken and an HTTP status parsed from the error text.
- **Why from the server.** HAOS users can't `docker exec` into the app to test reachability, and the browser's view of the network isn't the app's.
- **Status from the error.** Widgets use many HTTP clients and several ignore the update's context, so there's no single place to record the response status. The two wordings the code uses (`status code 401`, `401 Unauthorized`) are parsed instead. Some widgets, such as `custom-api`, don't treat every non-2xx answer as an error, so those report "worked".
- **Redaction.** On top of the existing secret query parameter redaction: the resolved values of every `${...}` in the widget's options and URL user info. Response bodies quoted in errors can echo a token, which the first rule catches when the token came from a reference.
- **Scope.** Nothing is saved or registered; the widget gets fresh providers and is dropped after the request. Each test is logged with the editor's name, type, result and time.

## 2026-12-13: Moving hand-written pages into the page builder by copying

`internal/dynglance/settings_builder.go` (`handWrittenPagesToBuilder`), `static/js/settings-builder.js`; described in `docs/docs/home-assistant.md` (Settings, page builder).

- **Change.** The builder response lists the hand-written config's pages (`copyablePages`), read from the raw text after includes so references stay unresolved. **Copy a page from your config** adds one to the builder; the user saves, then deletes the original.
- **Why copy, not move.** Settings never writes the hand-written config (an earlier decision), so it can't remove the original. The duplicate slug that shows until then is already handled by the numbered-slug fallback, and the message after copying says so.
- **Left out.** Pages using anchors or aliases, since the builder rejects those shapes, and pages whose shape the builder can't read. They stay hand-written.

## 2026-12-13: SABnzbd and NZBGet in the torrenting widget

`internal/dynglance/widget-torrenting-usenet.go`; described in `docs/docs/configuration.md` (Torrenting).

- **Change.** `client: sabnzbd` reads `api?mode=queue&output=json` with the API key in `password`. `client: nzbget` calls `listgroups` (parameter `0`) on `/jsonrpc` with basic auth. Field names come from the SABnzbd 4.5 API page and NZBGet's listgroups page; SABnzbd 5.x was not checked.
- **Why in this widget.** The review listed them as new sources for an existing widget rather than new widget types. A download list with progress and time left is the same view.
- **States.** Jobs map onto four shared states (downloading, queued, paused, processing), so icons and sorting need no case per client. NZBGet's par, unpack, move and script stages are all "processing"; such a job never counts as completed, because it is still in the queue.
- **Sizes.** NZBGet sizes use the `Hi`/`Lo` byte fields, not the rounded MB fields. SABnzbd only gives MB as strings.
- **Time left.** SABnzbd's estimate is shown for downloading and queued jobs; paused jobs show none. NZBGet has none per job.

## 2026-12-13: Portainer as a source for docker-containers

`internal/dynglance/widget-docker-portainer.go`; described in `docs/docs/configuration.md` (Docker Containers).

- **Change.** A `portainer:` block (`url`, `api-key`, `environment`) next to `sock-path`. The widget then reads `GET <url>/api/endpoints/<environment>/docker/containers/json` with the `X-API-Key` header. Portainer's docs say the answer is identical to Docker's `ContainerList`, so parsing, labels and grouping are shared.
- **Why.** The app ships with `docker_api: false`, so the Docker socket isn't mounted, and many users already run Portainer. It shows containers without turning that back on.
- **Environment required.** No default, because the right ID depends on the order environments were added.
- **Only docker-containers.** `docker-controller` starts and stops containers; giving it a Portainer token is a separate decision.

## 2026-12-13: Glances as a server-stats source

`pkg/sysinfo/glances.go`, `internal/dynglance/widget-server-stats-glances.go`; described in `docs/docs/configuration.md` (Server Stats).

- **Change.** `type: glances` reads seven plugins from the Glances REST API in parallel and maps them onto the same `SystemInfo` as the agent and node-exporter, so the template is unchanged.
- **API version.** The current Glances docs describe v5 only. v5 is tried first, then v4, and the answer is remembered per server. List plugins (`fs`, `sensors`) are read as a bare array or as v5's `{"data": [...]}`; v4 shapes beyond that were not checked against documentation.
- **Uptime.** v5 gives seconds. v4's text form isn't parsed, so v4 servers show no boot time.
- **CPU temperature.** The Glances docs don't say which sensor is the CPU, so nothing is guessed: it shows only when `cpu-temp-sensor` names a label.
- **Auth.** Basic auth with `username` (default `glances`) and `password`, as the v5 docs describe; `token` for a bearer token.
- **Mountpoints.** Every filesystem Glances reports is listed; use `mountpoints` or `hide-mountpoints-by-default` to trim.

## 2026-12-13: Bundled widget recipes

`internal/dynglance/recipes/`, `internal/dynglance/settings_recipes.go`, `scripts/import_recipes.py`; described in `docs/docs/home-assistant.md` (Settings, page builder).

- **Change.** 24 `custom-api` recipes from glanceapp/community-widgets (CC0-1.0 for the whole repository) at commit `f8dbffc24905f622f3629076d09c7ff91b61a687`, embedded in the binary with title, author, source and license. The page builder offers them per column; `POST /api/settings/builder/recipe` fills in the values and returns a builder widget.
- **Why the builder, not a `type: recipe`.** The recipes use `${ENV}` variables, which HA app users can't set easily. Filling them in once and adding the full widget keeps every request and template visible and editable, and nothing is fetched at run time. This replaces the review's "resolved before any remote fetch" idea; dynawidgets were already pinned to a reviewed commit.
- **Values.** Put into the parsed YAML scalars that held the variables, never into the text before parsing, so a value can't add keys. Some recipes use variables inside the template, so quotes, backticks, `< >`, `{{ }}` and line breaks are refused. A variable that only appears in a comment isn't asked for.
- **Review.** Every template was read for script, event handlers, forms, iframes, unescaped output and outside hosts, and tests check that secret variables appear in a template only inside `withHeader`. Left out: Seerr requests (inline event handlers and `fetch`), Tautulli (puts the API key in an `<img src>` sent to browsers), Syncthing (its debug mode prints the config with the API key and password hash; it needs hand-edited folder IDs), Frigate (the README block isn't valid YAML), and Technitium, WUD and NetAlertX (no `custom-api` block). The outside hosts, TLS settings and plain-HTTP recipes are listed in the docs.
- **Updating.** Change the commit and list in `scripts/import_recipes.py`, run it, and review the diff of every changed template the same way before committing.

## 2026-12-13: Settings edits the locale as a General form

`internal/dynglance/config.go` (`uiSettingsSections`), `settings_builder.go`, `settings_general.go`, `templates/settings-status.html`, `static/js/settings-builder.js`; described in `docs/docs/home-assistant.md` (Settings, "General, theme and branding").

- **Change.** `locale:` is the third section `ui/pages.yml` may hold, next to `theme:` and `branding:`, with the same precedence: an option the hand-written config sets wins. The panel is now "General, theme and branding", with General first.
- **From Home Assistant.** `POST /api/settings/builder/ha-locale` reads `/api/config` from `http://homeassistant:8123` with `HA_TOKEN`, the address and token the weather widget already uses for its location. It returns `language` when it parses as a language tag, and `units` from `unit_system.temperature` (`°F` is imperial, `°C` metric), since the unit system has no name field (`util/unit_system.py`, `as_dict`). The form fills those in; nothing is saved until Save.
- **Hour format.** Home Assistant's config has no time format (`core_config.py`, `as_dict`); it is each user's own frontend setting (`frontend/reference/hass-object.md`), so the form asks for it.
- **Fresh answer.** The request goes straight to Home Assistant, not through the shared fetcher, which would answer a second press from its cache.
- **Not `homeassistant_api`.** Reading through the Supervisor's Core proxy would need `homeassistant_api: true`, which makes the app an administrator of Home Assistant. The token the user already gives for widgets is enough.

## 2026-12-13: Settings adds your Home Assistant apps

`ha-addon/dynglance/config.yaml` (`hassio_api`), `internal/dynglance/settings_apps.go`, `static/js/settings-builder.js`; described in `docs/docs/home-assistant.md` (Settings, "Your Home Assistant apps"; "Security rating").

- **Change.** "Your Home Assistant apps" is the first entry of each column's ready-made widget list. It lists the installed apps with their state and pending updates; the picked ones become a Bookmarks widget named Apps, one link per app to `https://my.home-assistant.io/redirect/supervisor_app/?app=<slug>` (the link the contributors docs give in `apps/guides/repository.md`).
- **Permission.** `hassio_api: true` with the default `hassio_role`, chosen over `manager`. The default role reads only paths ending in `/info` (`apps/supervisor-api/index.md`), and the rating table lowers the rating only for `manager` and `admin` (`apps/reference/security-rating.md`), so the app keeps 8 of 8. `GET /addons`, the documented list, needs `manager`.
- **Source and its risk.** The list is the `addons` field of `GET /supervisor/info`, which the Supervisor API marks deprecated with no removal date. If a Supervisor drops it, Settings says so and suggests adding links by hand; it doesn't fall back to a wider role.
- **Safety.** The token goes to `http://supervisor` through a client that ignores `HTTP_PROXY`, and is redacted from errors. The server builds the widget from a fresh list, so only installed apps, under the Supervisor's names, are written; slugs must match `^[a-z0-9_]{1,64}$`, and `${...}` in a name is escaped so it can't read a secret when the config loads. Config text still can't read `SUPERVISOR_TOKEN`.
- **Not included.** Icons (`/addons/<app>/icon` isn't an info path, so the default role can't read it) and a direct link to an app's web UI (no documented path; the app page has its Open web UI button). The bookmarks are a snapshot: they don't change as apps are installed or removed.

## 2026-12-13: Renamed to NuGlance

Everything, slug included, at the owner's choice: `ha-addon/nuglance/config.yaml` (`name`, `slug`, `panel_title`), `internal/nuglance`, the Go module `github.com/trooperthorn/ha_app_nuglance`, the config file `nuglance.yml`, `NUGLANCE_*` variables, the JavaScript globals and events, the image and binary names; described in `docs/docs/home-assistant.md` ("Moving from DynGlance").

- **Slug.** A new slug is a new app to the Supervisor: options and `/addon_configs/<repo>_dynglance` don't carry over. Chosen over keeping `dynglance` so no internal name is left behind. The docs give the move by hand.
- **Fallbacks, as for the Dynacat rename.** `resolveConfigPath` reads `dynglance.yml` before `dynacat.yml` and `glance.yml`; Docker labels fall back to `dynglance.*` before `dynacat.*` and `glance.*`; the default to-do database keeps an existing `dynglance.db`. Environment variables have no fallback, as `DYNACAT_*` had none.
- **History left as written.** Earlier entries in this file and `ha-addon/nuglance/CHANGELOG.md` keep the old name and paths.
- **Repository.** `GITHUB_REPOSITORY` names the image, so the GitHub repository is renamed to `trooperthorn/ha_app_nuglance` before this change merges.

## 2026-12-14: The app's cache-dir and db-path default to /data

`ha-addon/nuglance/run.sh` exports `NUGLANCE_DATA_DIR=/data`; `newApplication` in `internal/nuglance/nuglance.go` then defaults `cache-dir` to `/data/cache` and `db-path` to `/data/nuglance.db`. Without it the defaults were `.cache` under the working directory `/app` and `/app/assets/nuglance.db`, which the app's AppArmor profile doesn't let it write: an uploaded `nuglance.yml` without a `server:` section stopped loading with `creating cache-dir: mkdir /app/.cache: permission denied`. Set values still win, and the standalone image keeps its defaults.

## 2026-12-14: The upload check and config:validate create cache-dir

`prepareCacheDir` in `internal/nuglance/nuglance.go`, called by `newApplication`, `validateConfigUpload` (`config-upload.go`) and `config:validate` (`main.go`). Before, both checks stopped after `newConfigFromYAML`, so an upload whose `cache-dir` couldn't be created was written and then failed at the reload.

- **Not `newApplication` itself:** building the widgets fetches every icon over the network and initialising OIDC calls the provider, which a check shouldn't do.
- **Still checked only at load:** the other errors `newApplication` can return, among them `secret-key` length, `config-upload` password rules, `trusted-proxies` entries, `allowed-hosts`, theme presets and OIDC. An upload that breaks one of them is written and then refused by the reload, which keeps serving the previous config.

## 2026-12-14: Technitium errors are shown, without the token

`fetchTechnitiumStats` in `internal/nuglance/widget-dns-stats.go`. Technitium answers a failed call with HTTP 200 and a `status` such as `invalid-token` (seen live, and in `ha_app_technitium_dns`'s CI), which the widget ignored, so a rejected token showed zeros. A `status` other than `ok` is now the widget's error, with Technitium's `errorMessage`. The token is in the query string, so a transport error, which repeats the URL, is redacted before it reaches the dashboard or the log. Pi-hole v5's `auth=` parameter has the same exposure and is left for a separate change.

## 2026-12-14: Settings can move a page out of nuglance.yml

`handleSettingsBuilderMove` in `internal/nuglance/settings_move.go`. Settings used to leave `nuglance.yml` alone, so a hand-written or uploaded page could only be copied, and the user had to delete the original by hand. Moving is the one exception to that rule: it deletes the page's lines from `nuglance.yml` (with the Config Upload `.bak` copy) and appends the page to `ui/pages.yml`, after checking both new files together with `validateConfigFiles`. `ui/pages.yml` is written first, so a failed second write shows the page twice instead of losing it. The lines are found from the YAML node positions of the unexpanded file, so only a plain block `pages:` list qualifies, and a page-level `$include` disables moving for all pages. A comment right above the next page or the next top-level key stays with it. Included files are never edited, since other pages may share them. Moving the last page leaves an empty `pages:`, which `appendUIPages` used to turn into a duplicate `pages` key; it now fills the empty key.
