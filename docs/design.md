# Design notes

This file documents architecture and implementation rationale for the fork's
Go and JavaScript source, the "why" behind non-obvious code shapes, that
doesn't belong in the user-facing DynGlance documentation under `docs/docs/`
or in `docs/operations.md` (release and CI mechanics). It is a maintainer
reference, not part of the published docs site.

## Shared HTTP request layer

`internal/dynglance/request-share.go` collapses concurrent, identical GET
requests from different widgets into a single fetch. Multiple widgets often
request the same external endpoint, for example two repository widgets
watching the same repo. Routing their GET requests through
`globalSharedFetcher` collapses identical concurrent requests into a single
fetch (singleflight) and keeps a short response cache so near-sequential
requests reuse the result instead of hitting the endpoint again.

The cache is requester-tolerant: each caller passes its own `maxAge` (its
widget's configured cache duration) and only reuses an entry younger than
that. A short-cache widget refetches on its own schedule while a long-cache
widget reuses freely, so every widget's configured cache setting is honored
even though the underlying fetch is shared.

Only GET requests are shared. POST and other methods (auth, GraphQL) always
go out directly, since those are not safe to deduplicate or cache.

`sharedFetcher.do` returns a shared response for a GET request. The returned
body is shared read-only across callers and must not be mutated; callers
should only unmarshal it.

## Widget slots and page loads

`internal/dynglance/widget-slots.go`. Each top-level widget of a page has a
`widgetSlot`: a mutex that guards the widget and every widget inside it (group,
split column), plus the HTML it last rendered. A widget's `update()` and
`Render()` run only with its slot held. Nothing holds a lock across a page, so
a slow widget holds up only itself.

- **Page content** (`pageWidgets`) never waits for a widget. It starts an
  update for each outdated widget in the background and serves what each slot
  has now: the last HTML, or for a widget that has never rendered its
  placeholder, the shared widget frame (`widget-base.html`) with the lazy-load
  spinner, rendered once at startup. The IDs of widgets still loading, and of
  any whose slot another request holds, go in `data-pending-widgets`.
  `page.js` (`fetchPendingWidgets`) asks for each of those on its own through
  the widget content endpoint, which waits for that widget's update, and
  swaps the result in. A widget that replaces a placeholder also gets the
  one-time setups (to-do, stopwatch, camera, actions) in
  `setupLoadedPlaceholder`.
- **Widget requests** (content, actions) and the live-update loop take the
  slot of the widget's top-level widget and re-render it afterwards, so the
  stored HTML stays current. The live-update loop and quick launch skip a busy
  slot instead of waiting.
- `widgetUpdateTimeout` (25 seconds) caps one `update()`, so a stalled
  outbound connection that never trips its own timeout can't hold its slot,
  and with it that widget's requests, forever.

## One-column (mobile) layout

`templates/page.html`, `static/css/mobile.css`, `page.MobileLayoutMaxWidth`
in `config.go`. The one-column layout (header hidden, bottom bar, one column
at a time) applies while `<html>` has the `mobile-layout` class. A small
inline script in the page head sets that class before paint, and again on
resize, when the viewport is no wider than the page's own width. Media
queries can't depend on the page, so the rules that used to sit in
`@media (max-width: 1190px)` are prefixed with `:where(html.mobile-layout)`;
`:where` adds no specificity, so the cascade is the same as it was.

The width is two 15px paddings, a 23px gap between columns, 300px for each
small column and 400px for each full column, clamped to 768 to 1190px.
Swiping between columns is `setupColumnSwipe` in `page.js`; a swipe that
starts on something that scrolls sideways, or on a form field, is left to it.

## Ingress base URL resolution

`internal/dynglance/dynglance.go`, `effectiveBaseURL`: the effective base
path prefixing every generated link, redirect, and cookie is the Home
Assistant Ingress path when present, otherwise the statically configured
`server.base-url` (for manually reverse-proxied setups). The user-facing
behaviour is described in the introduction of `docs/docs/home-assistant.md`.

`StaticAssetPath` (also in `dynglance.go`) must be called with the
requesting page's effective base URL (`.Request.BaseURL` in templates), not
the static `server.base-url` config value, so embedded asset links still
resolve correctly when accessed through Ingress.

Links built outside a request (the `assetResolver` in `widgetProviders`,
image-cache and image-proxy URLs, icon `/assets/` paths, and the branding
favicon, app icon and logo set at startup) cannot read `X-Ingress-Path`.
They go through `appLocalURL`: with no `server.base-url` (the Home
Assistant app) the link is relative, `./.cache/...`, which the browser
resolves against the page. Every HTML page is served one level below the
base (`/`, `/{page}`, `/login`, `/config-upload`), so `./` is always the app
root, under Ingress and on the direct port. With a `server.base-url` the
link keeps that prefix. A new HTML route nested deeper than one level would
break this and must use `.Request.BaseURL` instead.

## Config file watching

`internal/dynglance/config.go`, the fsnotify watch loop: on a `Rename` event,
Linux stops watching the renamed file, but Windows continues watching it
under the new name with no way to read that new name from the event. To keep
behavior consistent with Linux, the old path is removed from the manually
tracked includes on every rename; `debouncedParseAndCompareBeforeCallback`
re-adds it if it is still required after the rename triggers. This may
produce different edge-case behavior on Windows than on Linux for renames
that keep the file within a watched include tree. See
[fsnotify/fsnotify#255](https://github.com/fsnotify/fsnotify/issues/255).

### Config variable substitution

`internal/dynglance/config.go`, `parseConfigVariables` supports four forms
inside `dynglance.yml` values and keys:

| Syntax | Behavior |
| --- | --- |
| `${API_KEY}` | Replaced with the value of the `API_KEY` environment variable. |
| `\${API_KEY}` | Escaped; used as-is in the config, with the backslash stripped. |
| `${secret:api_key}` | Value loaded from `/run/secrets/api_key`. |
| `${readFileFromEnv:PATH_TO_SECRET}` | Value loaded from the file path named by the `PATH_TO_SECRET` environment variable. |

Each `${...}` is replaced with a placeholder (U+FDD0, an index, U+FDD0) before
the text is parsed, and resolved inside the parsed scalar. Comments are never
resolved, and a value cannot change the YAML structure around it. A plain
scalar that held a placeholder has its tag cleared and is trimmed, so
`port: ${PORT}` still decodes as an int as it did with text substitution.
Quoted and block scalars keep the value exactly. Text that already contains
U+FDD0 (a Unicode noncharacter) is rejected.

`SUPERVISOR_TOKEN`, `HASSIO_TOKEN` and `CONFIG_UPLOAD_PASSWORD` are denied for
`${...}`, `${env:...}` and `${readFileFromEnv:...}`. The one exception is
`password: ${env:CONFIG_UPLOAD_PASSWORD}` directly under `config-upload:`,
allowed when neither it nor the `config-upload` mapping has an anchor (an
alias could otherwise copy it into a rendered field). Older `run.sh` versions
wrote that line into a managed block; the app now reads `CONFIG_UPLOAD_ENABLED`
and `CONFIG_UPLOAD_PASSWORD` itself when the file's `config-upload:` sets
nothing (`newConfigFromYAML`).

`$include` splicing records the source file and line of every merged line.
`parseYAMLIncludes` stores that map keyed by a SHA-256 of the merged text,
because callers (the file watcher, Config Upload) pass only the bytes to
`newConfigFromYAML`. `newConfigFromYAML` rewrites `line N:` in YAML and
variable errors to `<file> line M:`.

## Custom API template functions

`internal/dynglance/widget-custom-api.go`:

- `customAPITemplateData.Subrequest` panics when the requested key was not
  defined, rather than returning a zero value. There is nothing sensible to
  return for an undefined subrequest, and returning zero values silently
  would be confusing from the user's perspective. Go's `text/template`
  package recovers from panics during execution and surfaces the panic
  message as an error, so this still fails gracefully for the person editing
  the config.
- The `trimPrefix` template function takes its arguments in `(prefix, s)`
  order, the reverse of the more natural `(s, prefix)`, specifically so
  calls can be piped: `{{ .JSON.String "foo" | trimPrefix "bar" | doSomethingElse }}`
  works because the piped value becomes the last argument to the function;
  `{{ trimPrefix (.JSON.String "foo") "bar" | doSomethingElse }}` would not
  chain as cleanly. `trimSuffix` follows the same convention.

## DNS stats widget (Pi-hole)

`internal/dynglance/widget-dns-stats.go`:

- `pihole5QueriesSeries.UnmarshalJSON` falls back to an empty map because
  when the user has query logging disabled, Pi-hole can return
  `domains_over_time` as an empty array instead of a map, which would
  otherwise break unmarshalling the rest of the response. See
  [Panonim/dynacat#289](https://github.com/Panonim/dynacat/issues/289).
- The history endpoint drops the first data point returned
  (`seriesResponse.History[1:]`). The dashboard shows the last 24 hours; at a
  10-minute interval that is `24 * (60/10) = 144` points, but Pi-hole v6
  returns 145. **Unverified**: the reason for the extra leading point is not
  known; the code assumes it is the oldest point and discards it. If Pi-hole
  changes its response shape again, re-check this assumption before trusting
  the discard.

## sysinfo widget (`pkg/sysinfo`)

- **Unverified**, Windows CPU load: `load.Avg()` values on Windows have been
  observed to be unreliable. Even with the CPU pegged near 50% for several
  minutes, `load1` was sometimes far under or far over with no clear
  pattern. Dividing by core count (as done on Unix) produced numbers that
  looked too low, so that adjustment is skipped on Windows. This has not
  been root-caused; treat Windows load percentages as approximate.
- **Unverified**, Windows CPU temperature: sensor reading is disabled on
  Windows because it requires elevated privileges, and when it is
  available anyway it has been observed to return a single sensor keyed
  `ACPI\ThermalZone\TZ00_0` that does not appear to be the CPU sensor and
  does not match the temperatures Libre Hardware Monitor reports for the
  same machine. Also disabled on OpenBSD, NetBSD, and FreeBSD because
  `github.com/shirou/gopsutil` does not implement sensor reading for those.
- Verified, container disk reporting: inside containers (Docker, for
  example), `disk.Partitions(false)` only returns devices whose source
  starts with `/dev/`, which skips the overlay root filesystem. When that
  leaves no mountpoints, `/` is added as a fallback so disk usage is still
  reported without requiring a host bind-mount.
- Verified, ZFS usage: `getZFSUsage` shells out to `zfs list` because
  `statfs(2)` on a ZFS pool root returns `Used=0` when all data lives in
  child datasets (this is the case on TrueNAS SCALE, for example). It
  returns an error if the `zfs` binary is unavailable or the mountpoint is
  not found, so callers can fall back to the `statfs` values in that case.
</content>
