# Home Assistant integration

This page covers running NuGlance as the Home Assistant app and showing
Home Assistant data on a dashboard. If something doesn't work, see
[Troubleshooting](troubleshooting.md).

Open the dashboard from the Home Assistant sidebar (Ingress, served on port
8099 inside the app) or directly on port 8080. Under Ingress, NuGlance reads the `X-Ingress-Path` header that
Supervisor sends and builds its links under that path, so Ingress needs no
configuration. Leave `server.base-url` unset in the app: it is meant for a
reverse proxy that serves NuGlance under a fixed sub-path, and links built
at startup (icons, cached images) would carry that prefix under Ingress too.
To use your own icons, images and CSS, see
[section 9](#9-using-your-own-icons-images-and-css).

The `home-assistant` widget shows entity states (see "Show entities with the
`home-assistant` widget" below and
[Home Assistant](configuration.md#home-assistant) in the widget reference).
For layouts it can't do, pull data out of Home Assistant's REST API into the
`custom-api` widget instead (steps 2 and 3).
Both fetch and render server-side, so your Home Assistant token is never
sent to the browser - anyone viewing the dashboard sees only the rendered
HTML, so this works even with NuGlance's own authentication turned off
(e.g. behind the Home Assistant add-on's Ingress, or on a kiosk display that
has no login of its own). Both are read-only.

## Moving from DynGlance

This app was called DynGlance until 2026-12-13. Its slug changed from
`dynglance` to `nuglance` with the name, so Home Assistant lists NuGlance as a
new app next to the old one, with its own options and config folder. Nothing
carries over by itself:

1. Install NuGlance and start it once, which writes a starter `nuglance.yml`.
2. Copy your files from the old app's folder under `/addon_configs/` (the one
   ending in `_dynglance`) to the new one (ending in `_nuglance`), with the
   File editor or Studio Code Server. Rename `dynglance.yml` to
   `nuglance.yml`, replacing the starter file.
3. Enter the options again on NuGlance's Configuration tab: the token,
   Secrets, Config Upload, and Settings users.
4. Restart NuGlance, check it, then uninstall DynGlance.

If you run the image on its own instead, NuGlance still reads a
`dynglance.yml` when there is no `nuglance.yml`, `dynglance.*` Docker labels
when there is no `nuglance.*` label, and the to-do database `dynglance.db` when
there is no `nuglance.db`. Environment variables that started with
`DYNGLANCE_` now start with `NUGLANCE_`, with no fallback.

## 1. Create a long-lived access token in Home Assistant

In Home Assistant, go to your profile (bottom left) → **Security** →
**Long-lived access tokens** → **Create Token**. Copy it somewhere safe; you
won't be able to see it again.

**Running as the Home Assistant add-on:** paste the token into the add-on's
**Configuration** tab, under **Home Assistant long-lived token** - it's never
typed into `nuglance.yml` at all. The add-on passes it through as the
`HA_TOKEN` environment variable, so your widgets reference it the same way
either way (see step 2).

**Running standalone (Docker/binary):** pass it in as an environment
variable yourself and reference it with `${env:HA_TOKEN}` (see
[Templating / variables](configuration.md#configuring-nuglance) for the
`${env:...}`/`${secret:...}` syntax) rather than pasting it directly into
`nuglance.yml`.

Either way, treat this token like a password: anyone who has it can read
(and, depending on scope, control) your Home Assistant instance. Don't
commit it to version control.

## Show entities with the `home-assistant` widget

```yaml
- type: home-assistant
  url: http://homeassistant:8123
  entities:
    - entity: sensor.living_room_temperature
    - entity: binary_sensor.front_door
      name: Front door
    - entity: sensor.power_usage
      precision: 0
```

With no `token` line, the widget uses `HA_TOKEN`, which the app fills from
the **Home Assistant long-lived token** option. Standalone, set `HA_TOKEN`
in the container's environment or add `token: ${secret:ha_token}`.

`http://homeassistant:8123` is Home Assistant Core's name on the app's
internal network. It works when Home Assistant serves plain HTTP on port
8123, the default. If you turned on SSL in Home Assistant's `http:`
settings or changed the port, use your instance's normal address instead.
The widget doesn't default to this address: it can't know your `http:`
settings, and outside the app the name could resolve to another machine
that would then receive the token.

The widget polls every 30 seconds by default (`cache` and
`update-interval`), one request per entity. It shows each entity's friendly
name and state with its unit, rounds long decimals, and shows
`unavailable`, `unknown` and missing entities in their own colour. A
rejected token shows as an error on the widget, and the widget stops
sending requests until the config is reloaded or the app restarts, because
Home Assistant counts each rejected request as a failed login (and bans the
app's address after `login_attempts_threshold` failures, if you set it).
All options are in
[Home Assistant](configuration.md#home-assistant) in the widget reference.

The widget can't switch anything: it makes no service calls.

## 2. Display a single entity's state

```yaml
- type: custom-api
  title: Living Room Temperature
  cache: 30s
  url: http://homeassistant.local:8123/api/states/sensor.living_room_temperature
  headers:
    Authorization: "Bearer ${env:HA_TOKEN}"
  template: |
    <div class="size-h2">{{ .JSON.String "state" }}°{{ .JSON.String "attributes.unit_of_measurement" }}</div>
    <div class="color-highlight">{{ .JSON.String "attributes.friendly_name" }}</div>
```

Replace `homeassistant.local:8123` with your instance's address. If
NuGlance is running as the Home Assistant app, `http://homeassistant:8123`
reaches Home Assistant over the internal app network; see
[Troubleshooting](troubleshooting.md#home-assistant-data).

## 3. Display several entities in one widget

Use `subrequests` to fetch multiple entities concurrently and combine them in
a single widget, instead of adding one `custom-api` widget per entity:

```yaml
- type: custom-api
  title: Home
  cache: 30s
  headers: &ha-auth
    Authorization: "Bearer ${env:HA_TOKEN}"
  url: http://homeassistant.local:8123/api/states/sensor.living_room_temperature
  subrequests:
    humidity:
      url: http://homeassistant.local:8123/api/states/sensor.living_room_humidity
      headers: *ha-auth
    front_door:
      url: http://homeassistant.local:8123/api/states/binary_sensor.front_door
      headers: *ha-auth
  template: |
    {{ $humidity := .Subrequest "humidity" }}
    {{ $door := .Subrequest "front_door" }}
    <div class="flex justify-between">
      <span>Temperature</span>
      <span>{{ .JSON.String "state" }}°{{ .JSON.String "attributes.unit_of_measurement" }}</span>
    </div>
    <div class="flex justify-between">
      <span>Humidity</span>
      <span>{{ $humidity.JSON.String "state" }}%</span>
    </div>
    <div class="flex justify-between">
      <span>Front door</span>
      <span>{{ if eq ($door.JSON.String "state") "on" }}Open{{ else }}Closed{{ end }}</span>
    </div>
```

See [custom-api.md](custom-api.md) for the full templating reference
(loops, conditionals, formatting helpers) and the `subrequests` property
documentation in [configuration.md](configuration.md#subrequests).

### Weather for your home location

The weather widget can use the same token to read the home location set in
Home Assistant, instead of a city name:

```yaml
- type: weather
  location: home-assistant
```

As the add-on, the default `ha-url` (`http://homeassistant:8123`) reaches Home
Assistant over the internal app network. Standalone, set `ha-url` to your
instance's address. See [`location`](configuration.md#location) and
[`ha-url`](configuration.md#ha-url).

## 4. Why there's no "no-token" shortcut anymore

Earlier builds of the add-on set `homeassistant_api: true`, which let the
container skip the token entirely and call `http://supervisor/core/api/...`
using an auto-injected `SUPERVISOR_TOKEN`. That's been removed: it's a
standing network-access grant to Home Assistant's Core API that isn't scored
by Home Assistant's add-on security rating but is still a real privilege,
and the token-based method above already covers the same need with one extra
step (pasting a token into the Configuration tab) instead of a permanent
grant. Use `${env:HA_TOKEN}` against your instance's normal address
(`http://homeassistant.local:8123/api/...` or similar) as shown above.

## 5. Uploading/replacing nuglance.yml from the Configuration tab

The `/config-upload` page (see [Config Upload](authentication.md#config-upload))
is also a Configuration-tab toggle when running as the add-on: turn on
**Config Upload** and set a **Config Upload passphrase** (12+ characters),
and the passphrase-gated page becomes available with no YAML editing at all
- the add-on manages the `config-upload:` section of `nuglance.yml` for
you. Leaving the passphrase blank (or under 12 characters) keeps it disabled
even if the toggle is on, so a half-filled-in option can't accidentally
start the app with a broken config.

Every upload, in either mode, is checked against the same rules the app uses
at startup before anything is written, and the file it replaces is kept as a
timestamped `.bak-<unix-timestamp>` copy next to it (the last 5). A rejected
upload leaves your files as they were.

## 6. Referencing config files that live in your Home Assistant config folder

The add-on maps Home Assistant's own config directory into the container,
read-only, at `/homeassistant`. Combined with `nuglance.yml`'s `$include`
directive, this lets you keep widget definitions alongside the rest of your
Home Assistant config (e.g. under a `nuglance/` folder you already sync or
back up) instead of duplicating them into the add-on's own `/config`:

```yaml
# in /addon_configs/<slug>/nuglance.yml
pages:
  - name: Home
    columns:
      - size: full
        widgets:
          - $include: /homeassistant/nuglance/home-widgets.yml
```

`/homeassistant/nuglance/home-widgets.yml` is then just a plain YAML list of
widgets (or any other includable fragment), edited directly from the Home
Assistant `/config` folder via the File editor/Studio Code Server add-ons,
Samba, or an automation that regenerates it. Included files are watched the
same as `nuglance.yml` itself, so edits apply automatically without
restarting the add-on.

If you're running the standalone Docker container instead of the add-on,
the equivalent is mounting the folder yourself, e.g.
`-v /path/to/ha/config:/homeassistant:ro`.

### The add-on's three mapped directories

- `app_config` → `/config`, read-write: where `nuglance.yml`, custom
  CSS/assets and themes live. Editable from the Studio Code Server or File
  editor add-ons. See section 9 for serving files from it.
- `share` → `/share`, read-only: only useful if a widget needs to read files
  that already live in Home Assistant's shared folder (e.g. bookmarked local
  docs). Nothing in NuGlance writes to `/share`, hence read-only.
- `homeassistant_config` → `/homeassistant`, read-only: see section 6 above.

### The starter configuration

When the app starts and `/config/nuglance.yml` doesn't exist, it creates two
files:

- `nuglance.yml` with only the `server:` settings. `cache-dir` and `db-path`
  point into `/data`, so the image cache and to-do lists survive updates.
- `ui/pages.yml` with a Home page: a clock, the weather for your Home
  Assistant home location, a search bar and links to Home Assistant's
  Overview, Energy, Map, Logbook, History and Settings. The links open in
  the Home Assistant window rather than inside NuGlance; they use paths
  on Home Assistant's own address, so from the direct port (8080) they
  lead nowhere.

The page is in `ui/pages.yml` so that Settings (section 10) can edit it.
The weather shows an error until you set the `home_assistant_token` option;
remove the widget if you don't want to. An existing `ui/pages.yml` is never
overwritten. Existing installs aren't changed: the files are created only
when `nuglance.yml` is missing.

## 7. Pushing data from Home Assistant instead of polling

The recipes above are pull-based: NuGlance polls Home Assistant on
`cache`'s schedule (as low as a few seconds, though very short intervals add
load to both sides). There is currently no push/webhook-receiver widget that
would let a Home Assistant automation notify NuGlance the instant something
changes - polling with a short `cache` is the supported approach today. A
generic webhook-ingest widget is a reasonable feature request; see the
project's issue tracker if you'd like to propose one.

## 8. Secrets from the Configuration tab

The app's **Secrets** option is a list of name and value pairs. At every
start, `run.sh` writes each value to `/run/secrets/<name>` inside the
container, and `nuglance.yml` reads it with the same `${secret:name}` syntax
as Docker secrets in the standalone image (see
[Other ways of providing tokens/passwords/secrets](configuration.md#other-ways-of-providing-tokenspasswordssecrets)):

```yaml
- type: custom-api
  url: https://example.local/api/status
  headers:
    X-API-KEY: "${secret:unifi_api_key}"
```

- **Name:** letters, digits, `_` and `-`, the same rule `${secret:...}`
  uses. An entry with any other name is skipped, and the log gives its
  position in the list.
- **Value:** one line. A value with a line break is skipped, and the log
  names the entry but never shows the value.
- **From Home Assistant's `secrets.yaml`:** type `!secret some_key` as the
  value. The Supervisor replaces it with `some_key` from Home Assistant's
  `secrets.yaml` before the app starts, so the app only ever sees the real
  value.
- **When changes apply:** on the next app restart. Each start empties
  `/run/secrets` and writes it again, so a deleted entry is gone after the
  restart. The files are mode `0400` in a `0700` directory, owned by root,
  which the app runs as.
- **Quoting:** `${secret:name}` is replaced as plain text before the YAML is
  parsed. Write it as `"${secret:name}"` so a value with `#` or `: ` stays
  one string; use single quotes for a value that contains `"` or `\`.
- **Missing names:** a `${secret:name}` without a matching entry stops
  `nuglance.yml` from loading, with a `reading secret file` error in the log.

The values are stored with the app's options, like the token and the Config
Upload passphrase, so they are in the app's backups.

If the Configuration tab shows **Secrets** as YAML instead of rows of name
and value, choose **Edit in YAML** from the tab's menu and add entries
there, quoting any `!secret` value so it stays a string:

```yaml
secrets:
  - name: unifi_api_key
    value: "!secret unifi_api_key"
```

## 9. Using your own icons, images and CSS

NuGlance serves one folder of your own files under `/assets/`. In the app,
keep that folder in the app's config folder, which survives restarts and
updates:

1. Create a folder named `assets` next to `nuglance.yml`. From the File
   editor or Studio Code Server apps it is
   `/addon_configs/<slug>/assets/`; inside the app it is `/config/assets`.
2. Add `assets-path` to the existing `server:` section of `nuglance.yml`:

   ```yaml
   server:
     assets-path: /config/assets
   ```

   The folder must exist. If it doesn't, the config is rejected with
   `assets directory does not exist: /config/assets`: at startup the app
   stops, and on a live reload the previous config keeps running. The error
   is in the app's log either way.
3. Copy your files into it and refer to them as `/assets/<file>`:

```yaml
branding:
  logo-url: /assets/logo.svg
  favicon-url: /assets/favicon.png
  app-icon-url: /assets/app-icon.png

theme:
  custom-css-file: /assets/custom.css

pages:
  - name: Home
    columns:
      - size: full
        widgets:
          - type: monitor
            sites:
              - title: NAS
                url: http://192.168.1.10
                icon: /assets/icons/nas.png
```

`icon`, `title-icon` and the page `name-icon` take `/assets/...` paths, and
so do `logo-url`, `favicon-url`, `app-icon-url` and `custom-css-file`.
Write the leading `/` as in the example: NuGlance rewrites paths that
start with `/assets/` for Ingress and for `server.base-url`.

These links work from the sidebar and on port 8080 alike. With
`server.base-url` unset, NuGlance writes them relative to the page
(`./assets/...`), and the browser resolves that to the app under Ingress
too. Versions before 2026.12.13.1 wrote them from the site root, so icons
and images from `/assets/` were missing in the sidebar.

Things to know:

- `custom-css-file` has to be a file in this folder. The dashboard's
  Content-Security-Policy only allows stylesheets served by NuGlance
  itself, so the browser blocks a stylesheet from another site.
- Files under `/assets/` are sent with a two-hour browser cache. After you
  replace a file, reload the page without the cache or give the file a new
  name. The custom CSS link carries a version that changes whenever the
  config reloads or the app restarts.
- Anyone who can open the dashboard can read every file in the folder,
  including a listing of its contents. Don't keep secrets there, and never
  set `assets-path` to `/config` or `/homeassistant` themselves: that would
  publish `nuglance.yml` or your Home Assistant `secrets.yaml`. With an
  `auth:` section configured, `/assets/` requires a login unless
  `require-auth: false` is set; in that case the folder is public even if
  some pages are restricted.

### Icons by name or URL, and the image cache

`icon`, `title-icon` and `name-icon` also accept library names (`si:`,
`mdi:`, `di:`, `sh:`) and full URLs; see [Icons](configuration.md#icons).
NuGlance downloads each of these once, on the server, and serves its own
copy from `/.cache/`, so the browser doesn't contact the icon host.

- The copies live in `cache-dir`, which defaults to `/data/cache` in the
  app and survives restarts and updates. The app can write only to `/data`
  and `/config`, so a `cache-dir` elsewhere stops the config from loading.
- A cached icon is never downloaded again. To pick up a changed image at
  the same URL, change the URL, for example by adding `?v=2`.
- If the download fails (host unreachable, not an image, or a self-signed
  certificate: the cache always checks certificates), the page links to the
  original URL and the browser loads it itself. NuGlance tries the
  download again the next time the config loads.
- `logo-url`, `favicon-url` and `app-icon-url` don't go through the cache.
  A remote URL there is loaded by the browser directly, so prefer a file in
  `/assets/` for them.

## 10. Settings for chosen Home Assistant users

Settings is a page for the people you name in the app's **Settings editors**
option. It is off until you add someone. Editors see the state of the
configuration and edit pages that Settings keeps in its own file.

**Who sees it.** Add Home Assistant usernames to **Settings editors** on the
app's **Configuration** tab and restart the app. Use the login name (on
**Settings > People**, open the user and look at **Username**), not the
display name; case doesn't matter. Those users get a **Settings** link in
the dashboard's navigation when they open NuGlance from the Home Assistant
sidebar. Everyone else, Home Assistant administrators included, sees the
dashboard without it, and `/settings` answers `404 Page not found`. Each
refused user is logged once, with their username and user ID:

```
WARN Refused Settings: this Home Assistant user is not on settings_editors user=alex user_id=...
```

**Only through the sidebar.** Ingress, the sidebar, is served on its own
port, 8099 inside the app, which only accepts the Supervisor's Ingress
proxy (`172.30.32.2`). The Supervisor tells the app who is signed in with
the `X-Remote-User-Id` and `X-Remote-User-Name` headers and removes any copy
a browser sends, so the app trusts them only on that port. Port 8080 never
serves Settings. 8099 is fixed by `ingress_port` in the app's
`config.yaml`; it is not on your network, so it can't clash with anything.
Port 8080 stays the direct port: change it or turn it off on the app's
**Network** tab. Because Ingress no longer uses `server.port`, changing
`server.port` in `nuglance.yml` no longer breaks the sidebar; it does
change where the direct port's traffic has to go, so keep it at 8080 unless
you also change the mapping on the **Network** tab. Don't set `server.port`
to 8099.

**Pages managed in Settings.** Settings keeps its pages in its own file,
`ui/pages.yml` next to `nuglance.yml` (`/addon_configs/<slug>/ui/pages.yml`
in the File editor). It never writes your included files, and it changes
`nuglance.yml` only when you move a page out of it (below). The pages table
marks the pages still in `nuglance.yml` "read-only here". The file holds
a `pages:` list and, optionally, `theme:` and `branding:`, all in the same
format as in `nuglance.yml`. Its pages come after yours in the navigation.
An option that `nuglance.yml` sets under `theme:` or `branding:` wins over
the same option here, so your hand-written file always has the last word.
It is read whenever it exists; no `$include` line is needed.

**Page builder.** The builder edits the same file with forms. Pick a page
from the list (or **Add page**), set its options, then add columns and
widgets. Drag a widget to move it within its column or to another one; a
line shows where it will go. Each widget also has **Edit**, arrows to move
it up, down or to the next column (for keyboards and touch screens, where
dragging doesn't work), and a remove button; columns move left and right. **Edit** opens
the widget's options: its own first, then "Options every widget has"
(title, cache, collapsible and so on). Leave an option empty to use the
widget's default.

**Test** in the widget's editor runs one update of the widget as it is in
the form, from the app itself, and shows how long it took and the error if
it failed, with the HTTP status when the error has one. Nothing is saved.
It's the way to check that the app can reach a service when you can't open
a shell in its container. Secrets and passwords from the widget's options,
user names and passwords in URLs, and query parameters that look like keys
are replaced with `[redacted]` in the error. "Worked" means the widget
updated without an error: a widget that shows whatever the service sends
back, such as `custom-api`, reports a 401 with an empty answer as worked.

**General, theme and branding.** Under the pages, **General, theme and
branding** has three forms, saved by the same **Save** and written to
`ui/pages.yml`.

**General** holds the [locale](configuration.md#locale): the language,
hour format and units. **Use Home Assistant's language and units** reads
them from Home Assistant at `http://homeassistant:8123`, with the token from
the app's `home_assistant_token` option, and fills them in; nothing is
saved until you press **Save**. The hour format isn't part of Home
Assistant's own settings (each user picks it in their profile), so choose
it in the form.

**Theme** and **Branding** have the
theme's colors and options and the branding options (logo, app name,
footer and so on), saved by the same **Save**. **auto-light** and
**auto-dark** pick the presets used while the visitor's device is in light
or dark mode: the presets in your config, plus `default`. Leave both empty
to keep one theme for everyone. Options your `nuglance.yml` already sets
in `locale:`, `theme:` or `branding:` are listed above the forms; changing
them in a form has no effect until you remove them from `nuglance.yml`.

**Moving a page you wrote by hand.** To edit a page from `nuglance.yml`
here, pick it in **Move a page from your config here**. Settings adds it to
`ui/pages.yml` with its options as written, so `${secret:...}` and
`${env:...}` stay references, and deletes its lines from `nuglance.yml`,
keeping a timestamped `nuglance.yml.bak-<unix-timestamp>` copy. Both files
are checked together first, and nothing is written if the result wouldn't
load. What the page includes with `$include` is copied into it; the included
files stay as they are, for the other pages that use them. Save or reload
the builder first, because the move saves `ui/pages.yml`. To undo a move,
put the `.bak` copy back with Config Upload and remove the page here.

Only pages written directly in the `pages:` list of `nuglance.yml` are
offered. If the list itself uses a page-level `$include`, none are, because
which lines hold which page is then unclear. **Copy a page from your config**
puts a copy in the builder without touching `nuglance.yml`; until you delete
the original, both show, and the copy is served at a numbered address such
as `/home-2`. Pages that use YAML anchors or aliases are offered for neither,
because the builder can't keep them as they are.

**Your Home Assistant apps.** The first entry of **Add a ready-made
widget** lists the apps installed in Home Assistant, with their state and
whether an update is waiting. Tick the ones you want, and **Add to column**
puts a Bookmarks widget named Apps in the column, with a link to each
app's page in your Home Assistant (through `my.home-assistant.io`, like the
ready-made Apps page). The list comes from the Supervisor when you open it;
the bookmarks don't change when you install or remove apps later, so add
them again then. Each link has a generic icon, since the app's permission
can't read app icons.

**Ready-made widgets.** Each column has **Add a ready-made widget**, a list
of 24 `custom-api` recipes from
[glanceapp/community-widgets](https://github.com/glanceapp/community-widgets)
(CC0), bundled with the app at a fixed commit and reviewed: Proxmox VE and
Backup Server, TrueNAS SCALE, Unraid, Uptime Kuma, PeaNUT, Sonarr, Radarr,
Prowlarr, Scrutiny, Gluetun, Cloudflare Tunnels, Gotify, Paperless-ngx,
AdGuard Home, Immich, Jellyfin, Plex, Speedtest Tracker, Nginx Proxy
Manager, Tailscale, Audiobookshelf, Overseerr and Beszel. Nothing is fetched
from the internet to offer them.

Pick one, fill in the values it asks for, and **Add to column** puts the
whole widget in the column, where you can read and change every option.
Keys and passwords start as `${secret:...}` with a name made from the
variable; create that secret, or pick another. Values can't contain quotes,
backticks, `<`, `>`, `{{`, `}}` or line breaks, since some recipes use them
inside their template. Some things to know before using one:

- Proxmox VE and Unraid turn off certificate checks (`allow-insecure: true`),
  because both ship self-signed certificates. Proxmox Backup Server makes its
  requests from the template, where that option has no effect, so a
  self-signed Backup Server certificate makes it fail.
- Gluetun, PeaNUT and Scrutiny call `http://` addresses, so their keys cross
  your network unencrypted.
- Cloudflare Tunnels and Tailscale call `api.cloudflare.com` and
  `api.tailscale.com` with your token. Cloudflare Tunnels and Nginx Proxy
  Manager show icons from `developers.cloudflare.com`, `cdn.jsdelivr.net` and
  `simpleicons.org`, which each browser that opens the page loads.
- Nginx Proxy Manager signs in with the admin email and password.

**Ready-made pages.** **Add a ready-made page** inserts a page to start
from. Like **Add page**, nothing is written until you save, and **Check**
and **Save** test it like any other page.

- **Apps:** a monitor for Home Assistant itself and links to the pages of
  Terminal & SSH, Studio Code Server, Samba share and the Mosquitto broker.
  The links go through `my.home-assistant.io`, which opens them in your own
  Home Assistant; replace them with the apps you use.
- **Media:** what's playing and recently added on Jellyfin, and a
  qBittorrent list. It can't be saved until each server has its token or
  password: **Check** names the one that's missing. For Plex or Emby,
  change the `jellyfin:` prefix of the host URL.
- **Network:** Pi-hole statistics (Pi-hole 6 at `http://pi.hole`), a
  monitor for a router at `192.168.1.1`, and a speed test. Change the
  addresses to yours. The speed test runs a real test on its schedule.

A second copy of a page gets a number, for example "Network 2".

- The forms are built from the app's own widget definitions, so every
  option a widget accepts has a field. Options that hold a list of
  settings, such as `sites` on a monitor or `entities` on a Home Assistant
  widget, are a small YAML box. Options the forms don't know, for example
  from a newer version, are shown under "Other options in the file" and
  kept.
- Fields for passwords, tokens and keys have a **Use a secret** list with
  the names of your secrets (see section 8). Picking one writes
  `${secret:name}`. The list never shows a value.
- **Check** shows the first problem and the YAML it would save; **Save**
  goes through the same save as the text editor, history included.
  **Discard changes** reloads the file.
- The builder rewrites the file in a standard layout, so comments in
  `ui/pages.yml` are not kept; the builder warns when the file has some.
  A file that uses YAML anchors (`&name` and `*name`) can't be kept that
  way, so the builder says so and only the text editor below edits it.

The text editor below shows the file as text, with three buttons:

- **Check** loads the whole configuration as it would be with your text
  and shows the first error, with the line in `ui/pages.yml`.
- **Save** runs the same check, then writes the file (to a temporary file
  that is renamed into place), records it in the history and reloads the
  dashboard. The result line says when the new pages are showing, or shows
  the error if the reload failed. If someone else saved since you opened
  Settings, the save is refused; reload the page to see their version.
- **Import a file** puts a `.yml` file from your computer into the editor,
  for example pages you used elsewhere. Nothing is saved until you Save.

Text is saved exactly as you typed it. `${secret:name}` and `${env:NAME}`
stay references in the file and its history; the app resolves them only
when it loads the configuration. Every save is logged with the Home
Assistant user who made it.

**History and Restore.** The last 30 saves are kept in `ui/.history/`, named
by time and user. The first save also keeps the file as it was before, if
there was one. **Compare** shows what restoring an entry would change, and
**Restore** saves that entry through the same check, so it is itself added
to the history. The files are part of the app's configuration folder, so
they are in Home Assistant backups.

**What it shows.** The configuration file, when it was loaded, the app
version and the list of pages, with the file each page comes from. When a change to `nuglance.yml` (or a file
it includes) fails to load, the app keeps serving the previous
configuration, as before, and editors also see a banner on the dashboard
and on Settings:

```
The configuration change at 14:02:11 wasn't applied.
nuglance.yml line 12: ...
Still showing the configuration loaded at 13:40:05.
```

The banner goes away when a fixed file loads.

**When the configuration is broken at startup.** Before, the app stopped,
and the error was only in the log. Now the app keeps running and the
sidebar shows "NuGlance can't load its configuration". Editors see the
error on that page; other users are pointed to the log. Port 8080 doesn't
answer until the file is fixed. Save a fixed file and the dashboard starts
by itself (if the app couldn't even read the file list, for example because
an `$include` file is missing, restart the app after fixing it). Outside
Home Assistant, the standalone image still stops on a broken configuration.

## Security rating

`docker_api` is **off by default** (`config.yaml`). The `server-stats`
widget (host CPU/RAM/disk/temperature) doesn't touch Docker at all - it
reads `/proc`, `/sys`, and similar directly via `gopsutil`, both for its
built-in `type: local` mode and for a remote agent's HTTP endpoint - so it
never needed this privilege. Only the separate `docker-containers` and
`docker-controller` widgets (listing/controlling containers) actually
require the Docker socket.

With `docker_api` off, an AppArmor profile shipped (`apparmor.txt`), and
Ingress enabled, the add-on reaches the maximum score under Home Assistant
Supervisor's own rating logic (`supervisor/apps/utils.py`): baseline 5 +
Ingress's +2 + AppArmor's +1 = **8 of 8**.

`hassio_api: true` (for **Your Home Assistant apps** in Settings) keeps
the 8: it uses the default `hassio_role`, which can read only the
Supervisor's info endpoints, and only the `manager` and `admin` roles lower
the rating. The Supervisor token stays out of reach of the config: `${SUPERVISOR_TOKEN}`
is refused like the other app secrets.

If you want the Docker widgets instead, set `docker_api: true` back in
`config.yaml` and rebuild a local copy of the add-on (also uncomment the
Docker socket rules in `apparmor.txt` - they're left in place, commented
out, for exactly this). Per Supervisor's rating logic that's an
unconditional override:

```python
# Docker Access & full Access
if app.access_docker_api or app.with_full_access:
    rating = 1
```

It forces the rating to 1 regardless of anything else the add-on does right
- Ingress and the AppArmor profile still apply, they just can't move the
number while this override is in effect. There is no config.yaml option,
schema field, or Supervisor REST API that makes `docker_api` conditional -
it's read once from the add-on's manifest at install/update time. Two
things worth knowing if you go this route:
- **Protection mode** (Settings → Add-ons → NuGlance → Info tab, or
  `POST /apps/{slug}/security` / `POST /addons/{slug}/security` with
  `{"protected": false}`) is a real, existing, per-installation toggle -
  but it does **not** affect the rating number, which reflects what the
  add-on's manifest *requests*, not what's currently granted. What it does
  affect is whether the Docker socket is actually mounted at runtime
  (`supervisor/docker/app.py`: `if not app.protected and app.access_docker_api:
  mounts.append(MOUNT_DOCKER)`) - with protection mode left on (the
  default), the socket isn't mounted even though `docker_api: true` is
  declared, so the widgets still won't work until you turn it off.
- Toggling protection mode back on later doesn't retroactively re-secure
  anything already running - it takes effect on the next container
  recreate, not the next start/stop.

**Does `server-stats`' `type: local` mode need `host_pid`/`host_network` to
see real host-level numbers?** Checked `pkg/sysinfo/sysinfo.go` and how
Linux/Docker expose `/proc` and mount namespaces - the four things it
reports break down like this:

- **Uptime, CPU, memory** - all three are read from `/proc/uptime`,
  `/proc/stat`, and `/proc/meminfo`. None of these are namespace-virtualized
  by a standard container runtime (that requires something like `lxcfs`,
  which isn't in play here) - a container without `host_pid` still sees the
  *host's* real boot time, CPU accounting, and total/used physical memory
  through these files. This add-on already reports accurate host-wide
  numbers for all three with zero elevated privileges.
- **Disk** is different in kind, not degree: mountpoint usage is read via
  each filesystem's actual mount, and mounts are inherently scoped to the
  container's own mount namespace - there's no `/proc`-style loophole here.
  With this add-on's current `map:` list, `server-stats` sees `/data`,
  `/config`, `/homeassistant`, `/share`, and the container's own root
  overlay - not the Raspberry Pi's real root filesystem/SD card as a whole.

So three of the four already work exactly as intended with no extra
privilege, and disk is a real, structural limitation - but not one that
`host_pid`, `host_network`, `full_access`, or any other elevated grant
would actually fix (mount namespaces aren't affected by any of those). The
two real options, in order of preference:
1. **Point `server-stats` at a remote agent running directly on the host**
   instead of `type: local` - the widget already supports this over plain
   HTTP (see [Server Stats](configuration.md#server-stats)), and it needs
   *zero* elevated Supervisor privileges, since it's just an outbound HTTP
   call this add-on already makes for other widgets.
2. **Bind-mount the host's root filesystem in in** (e.g. via `/` mapped
   read-only) - technically possible but a much larger grant than anything
   discussed above, on par with `full_access`; not recommended.

## Further tightening (2026.08.23.4)

With the above confirmed, the AppArmor profile and `map:` list were
tightened further to match reality rather than being defensively broad:
- `share:rw` → `share:ro` in `config.yaml` (nothing in NuGlance writes to
  `/share`), and the matching AppArmor rule for it and `/homeassistant`
  narrowed to read-only.
- Removed `/etc/passwd r,` and the `nuglance_bin` profile's `/tmp/** rw,`
  from `apparmor.txt` - verified via source (no `os/user` import, no
  `/etc/passwd` or `os.TempDir`/`/tmp` reference anywhere in the Go code)
  that the running binary never touches either.

The outer bootstrap profile's broader `/bin/** ix,`/`/usr/bin/** ix,`
execute rules were deliberately left alone: they cover bashio's own
internal dependency chain (jq and various coreutils), which isn't something
that can be safely enumerated by reading this repo's source - narrowing it
without the `complain`-mode-plus-audit-log process the official Home
Assistant add-on template itself recommends risks breaking add-on startup
outright, which is worse than a somewhat generous bootstrap profile in
front of a tightly-scoped one for the actual long-running process.

## Supervisor 2026.12 reduced default capabilities

Supervisor 2026.12 stops granting `NET_RAW`, `MKNOD`, `AUDIT_WRITE` and
`SETFCAP` to app containers on new installations unless the app lists them
in `privileged`, and applies that to all installations no later than
Supervisor 2027.05 (developer blog, "Apps will lose four default Linux
capabilities", 2026-11-06). NuGlance requests none of them, and
`config.yaml` is unchanged: the audit of 2026-12-03 found nothing that
needs one. The security rating above does not change.

The main evidence is the AppArmor profile. Neither the bootstrap profile
`nuglance` nor the `nuglance_bin` profile for the running binary has a
`capability` rule, and the only network rules are `inet`/`inet6` `stream`
and `dgram` (no `raw` or `packet`). A profile that does not allow a
capability already blocks it today, so dropping the four from the bounding
set changes nothing for either process.

| Capability | Result | Evidence |
| --- | --- | --- |
| `NET_RAW` | Not needed | No `SOCK_RAW`, ICMP or `ip4:` listener in the Go source. The `monitor` widget checks sites with HTTP requests (`internal/nuglance/widget-monitor.go`), not ping. The only other dials are TCP (`widget-reddit.go`) and the Docker unix socket. |
| `MKNOD` | Not needed | No `mknod` in `run.sh` or either Dockerfile. |
| `AUDIT_WRITE` | Not needed | No `sshd`, `su`, `login` or PAM in the image; `run.sh` `exec`s the binary directly as root. |
| `SETFCAP` | Not needed | No `setcap` anywhere; the image adds only `tzdata` and `curl` to the Alpine base. |

The multicast plugin deprecation (developer blog, "The multicast plugin is
being deprecated", 2026-11-17) does not apply. NuGlance runs on the
internal network and does no mDNS, SSDP or multicast discovery: the only
multicast reference in the source is `isDisallowedIP` in
`internal/nuglance/sse.go`, which rejects multicast addresses.

Not verified: file capabilities on binaries in the built image. No
Dockerfile sets one and `iputils` is not installed, but the image itself
was not inspected. The device test below settles it. It has not been run.

Device test (Supervisor 2026.09.3 or newer, `ha` CLI 5.1.0 or newer):

1. Run
   `ha supervisor options --feature-flag app_drop_net_raw=true --feature-flag app_reduced_capabilities=true`
   and confirm both flags with `ha supervisor info`.
2. Restart the app.
3. In the container, `grep CapBnd /proc/1/status` should print
   `00000000000405fb`, the post's value for an app that requests nothing,
   which this app does. Bits 13 (`NET_RAW`), 27 (`MKNOD`), 29
   (`AUDIT_WRITE`) and 31 (`SETFCAP`) must be clear.
4. If `getcap` is available, `getcap -r /` should print nothing.
5. Load a page with `monitor`, `server-stats`, `dns-stats` and a Home
   Assistant `custom-api` widget, and watch the log for
   `Operation not permitted`.
6. To go back, set both flags to `false` and restart the app.
