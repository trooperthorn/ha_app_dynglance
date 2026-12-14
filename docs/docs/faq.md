# FAQ
## Does the information on the page update automatically?
Yes! That's the whole point of NuGlance

## Can I create my own widgets?

Yes, there are multiple ways to create custom widgets:
* `iframe` widget - allows you to embed things from other websites
* `html` widget - allows you to insert your own static HTML
* `extension` widget - fetch HTML from a URL
* `custom-api` widget - fetch JSON from a URL and render it using custom HTML

## How can I change the title of a widget?

The title of all widgets can be changed by specifying the `title` property in the widget's configuration:

```yaml
- type: rss
  title: My custom title

- type: markets
  title: My custom title

- type: videos
  title: My custom title

# and so on for all widgets...
```

## A widget shows ERROR, or my icons don't load in the Home Assistant app

See [Troubleshooting](troubleshooting.md) for widget errors, logs and testing whether the app can reach a service, and [Using your own icons, images and CSS](home-assistant.md#9-using-your-own-icons-images-and-css) for local icons.

## I get an error: nuglance.yml: no such file or directory

Rename your file `glance.yml` into `nuglance.yml` if you are transitioning from Glance. 

If you're not make sure you copied the installation command correctly:

```bash
mkdir nuglance && cd nuglance && \
curl -sL https://github.com/glanceapp/docker-compose-template/archive/refs/heads/main.tar.gz | tar -xzf - --strip-components 2 && \
sed -i \
  -e 's/^  glance:/  nuglance:/' \
  -e 's/^    container_name: glance/    container_name: nuglance/' \
  -e 's/^    image: glanceapp\/glance/    image: ghcr.io\/trooperthorn\/ha_app_nuglance/' \
  docker-compose.yml && \
mv config/glance.yml config/nuglance.yml
```