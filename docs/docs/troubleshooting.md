# Troubleshooting

This page is for the Home Assistant app. Home Assistant OS has no built-in
way to open a shell inside the app's container, so `docker exec`, running
`curl` from inside the container and `dynglance diagnose` are normally not
available. The steps below use
what you do have: the widgets themselves, the app's log, and a test widget.

## Where to look first

1. **The widget.** When a widget can't load its data, it shows `ERROR` and
   the error text in place of its content. When a widget loaded before and a
   later update fails, it keeps the old content and shows a filled red dot
   in its header; hover over the dot to see the error. A red ring instead of
   a dot means part of the data couldn't be loaded (`failed to retrieve
   some of the content`).
2. **The app's log**, under **Settings** > **Apps** > **DynGlance** >
   **Log**. It has config errors, startup failures, and fetch errors from
   some widgets (RSS, releases, videos, markets and others). Many widgets
   report a failed fetch only on the widget, not in the log. If the app
   doesn't start at all, also check **Settings** > **System** > **Logs**
   with **Supervisor** selected.
3. **The browser's developer console.** Icons, images and custom CSS are
   loaded by the browser, so a missing file or a blocked stylesheet shows
   up there, not in the app's log.

### More detail in the log

Set **log_level** to `debug` on the app's **Configuration** tab and restart
the app; the level is read only when the app starts. Today `debug` adds only
a few messages (failed image caching in the `latest-media` widget), so the
widget's own error text is usually more useful. Set it back to `info`
afterwards.

## Config errors

DynGlance reloads `dynglance.yml` and its `$include` files when you save
them. If the new config has an error, the log shows `Config has errors` with
the reason, and the dashboard keeps running the previous config until you
fix it.

At startup there is no previous config to fall back on: a config error
stops the app, and the reason is in the last lines of its log.

## Testing whether the app can reach a service

Add a temporary `custom-api` widget that calls the address you want to test.
It runs inside the app, so it takes the same network path as your other
widgets:

```yaml
- type: custom-api
  title: Reachability test
  url: http://homeassistant:8123/api/
  headers:
    Authorization: "Bearer ${env:HA_TOKEN}"
  skip-json-validation: true
  template: |
    <p>HTTP status {{ .Response.StatusCode }}</p>
```

Change `url` to the service you are testing, and drop `headers` if it needs
none. `skip-json-validation: true` makes the widget show the status code for
any reply, even one that isn't JSON.

- **A status code** means the app reached the service. `200` is a working
  request; `401` means it was reached but the credentials were wrong.
- **`ERROR` with a message** means the request didn't get a reply. Look the
  message up in the table below.

Remove the widget when you are done.

## Common errors

| Error text contains | Likely cause | What to do |
| --- | --- | --- |
| `no such host` | The host name doesn't resolve inside the app. | Use the IP address. For Home Assistant itself, use `homeassistant` (see below). |
| `connection refused` | Nothing is listening on that address and port. | Check the port and that the service is running. |
| `Client.Timeout exceeded`, `context deadline exceeded`, `Timed Out` | No reply in time: 5 seconds for `custom-api`, 3 seconds by default for `monitor`. | Check firewalls and VLAN rules between Home Assistant and the service. `monitor` sites accept a `timeout` of up to 5 seconds; a longer value has no effect. |
| `x509:` or `tls: failed to verify certificate` | The service uses a self-signed certificate, or one issued for a different name. | Set `allow-insecure: true` on that widget (or `monitor` site). It turns off certificate checks for that widget only. |
| `401 Unauthorized` | The token or password is missing or wrong. | See [Home Assistant data](#home-assistant-data) for Home Assistant tokens. |
| `invalid response JSON` | The URL answered with something other than JSON, often an HTML login or error page. | Check the URL path. The log shows the start of the reply. |
| `response exceeds the maximum size of 16MB` | The reply is larger than DynGlance accepts. | Use an API endpoint that returns less data. |
| `cross-origin request rejected` | DynGlance refused a change (saving a to-do, logging in, uploading a config) because the request's `Origin` didn't match the host. This happens behind a reverse proxy that changes the `Host` header without setting `X-Forwarded-Host`. | Have the proxy keep the `Host` header or set `X-Forwarded-Host`. |

## Home Assistant data

- **Address.** From inside the app, `http://homeassistant:8123` reaches Home
  Assistant over the internal app network. `homeassistant.local` depends on
  `.local` name resolution, which may not work from inside the app; if you
  get `no such host`, switch to `homeassistant`. If you turned on SSL in
  Home Assistant's `http:` settings, use `https://homeassistant:8123` with
  `allow-insecure: true`, because your certificate is issued for your own
  domain, not for `homeassistant`.
- **Token.** Paste a long-lived access token into the app's **Home
  Assistant long-lived token** option and restart the app; the option is
  read only at startup. Widgets use it as `${env:HA_TOKEN}`. With the
  option empty, the header is just `Bearer ` and every request fails with
  `401 Unauthorized`.
- **Failed logins.** Each request with a wrong token counts as a failed
  login in Home Assistant, which shows a **Login attempt failed**
  notification naming the app's internal address. If you set
  `login_attempts_threshold` in Home Assistant's `http:` settings, Home
  Assistant bans that address after that many failures, and the widgets get
  `403 Forbidden` from then on. Fix the token, remove the address from
  `ip_bans.yaml` in your Home Assistant config folder, and restart Home
  Assistant.
- **Empty values but no error.** `custom-api` renders any reply that is
  valid JSON, whatever its HTTP status. An error reply in JSON (for example
  for a misspelled entity ID) shows up as empty values instead of `ERROR`.
  Add `{{ .Response.StatusCode }}` to the template to see the status.

## Sidebar (Ingress) and port 8080

Both open the same dashboard. The sidebar is behind your Home Assistant
login. Port 8080 has no login unless you add an `auth:` section to
`dynglance.yml` (with `require-auth: false`, only restricted pages need a
login); turn the port off on the app's **Network** tab if you don't
need it.

- **Port 8080 doesn't answer.** Check that the port is set on the app's
  **Network** tab, and use `http://`, not `https://`: the app serves plain
  HTTP on that port. If the sidebar shows "DynGlance can't load its
  configuration", the configuration has errors and port 8080 stays off
  until they are fixed; see
  [Settings](home-assistant.md#10-settings-for-chosen-home-assistant-users).
- **No Settings link.** Settings appears only in the sidebar, and only for
  users on the app's **Settings editors** option, after a restart. The log
  names each refused user, with the username to add.
- **Icons, images or custom CSS missing only in the sidebar.** Update to
  2026.12.13.1 or later, and leave `server.base-url` unset. See
  [Using your own icons, images and CSS](home-assistant.md#9-using-your-own-icons-images-and-css).
- **A file in `/assets/` doesn't load anywhere.** Check that
  `server.assets-path` is set to `/config/assets` and that the file name
  matches, including upper and lower case.

## Reporting a bug

First update to the latest version; the fix may already be in the
[changelog](changelog.md). If not, open an issue at
<https://github.com/trooperthorn/ha_app_dynglance/issues> with:

- the DynGlance version (on the app's **Info** tab, and in the dashboard's
  footer unless you hid it) and your Home Assistant version;
- whether you opened the dashboard from the sidebar or on port 8080;
- the widget's YAML and the exact error text;
- the relevant lines of the app's log.

Remove tokens, passwords and any addresses you don't want public before you
post. A widget's ERROR box and the tooltip on its red dot hide URL query
parameters whose names contain `token`, `key`, `secret`, `password` or
`auth`, but nothing else is hidden. A `monitor` site's status text shows the
full URL with nothing hidden, so check every URL, header and log line
yourself.
