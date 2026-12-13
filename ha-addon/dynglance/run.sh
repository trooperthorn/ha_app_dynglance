#!/usr/bin/with-contenv bashio
# shellcheck shell=bash
set -e

CONFIG_DIR=/config
CONFIG_FILE="${CONFIG_DIR}/dynglance.yml"
DATA_DIR=/data

CONFIG_UPLOAD_BEGIN_MARKER="# BEGIN-DYNGLANCE-CONFIG-UPLOAD"
CONFIG_UPLOAD_END_MARKER="# END-DYNGLANCE-CONFIG-UPLOAD"

# Writes the "secrets" option to one file per entry for ${secret:name}.
# See "Secrets" in docs/docs/home-assistant.md. Reads options.json with jq
# rather than bashio::config so each value goes from jq straight into its
# file and never passes through a shell variable or a command line.
write_secrets() {
    local options_file=$1 dir=$2 count i name
    mkdir -p "${dir}"
    chmod 0700 "${dir}"
    # Start from an empty directory so removed entries don't linger.
    rm -f -- "${dir:?}"/*
    count=$(jq '.secrets // [] | length' "${options_file}")
    for ((i = 0; i < count; i++)); do
        # Checked in its JSON form, where a newline shows up as \n and fails.
        name=$(jq --argjson i "${i}" '.secrets[$i].name' "${options_file}")
        if [[ ! ${name} =~ ^\"[a-zA-Z0-9_-]+\"$ ]]; then
            bashio::log.warning "Skipping secrets entry $((i + 1)): a name may only use letters, digits, _ and -."
            continue
        fi
        name=${name:1:-1}
        if jq -e --argjson i "${i}" '.secrets[$i].value | test("[\r\n]")' "${options_file}" > /dev/null; then
            bashio::log.warning "Skipping secret '${name}': its value contains a line break."
            continue
        fi
        # A duplicate name replaces the earlier entry. Remove first: the file
        # is read-only and the AppArmor profile grants no capabilities.
        rm -f -- "${dir:?}/${name}"
        (umask 0377 && jq -j --argjson i "${i}" '.secrets[$i].value' "${options_file}" > "${dir}/${name}")
    done
}

mkdir -p "${CONFIG_DIR}" "${DATA_DIR}/cache"

if bashio::config.has_value 'timezone'; then
    export TZ
    TZ="$(bashio::config 'timezone')"
fi

case "$(bashio::config 'log_level')" in
    debug)   export LOG_LEVEL=DEBUG ;;
    warning) export LOG_LEVEL=WARN ;;
    error)   export LOG_LEVEL=ERROR ;;
    *)       export LOG_LEVEL=INFO ;;
esac

# See docs/docs/home-assistant.md.
HA_TOKEN=""
if bashio::config.has_value 'home_assistant_token'; then
    HA_TOKEN="$(bashio::config 'home_assistant_token')"
fi
export HA_TOKEN

# See "Config Upload" in docs/docs/authentication.md.
CONFIG_UPLOAD_PASSWORD=""
if bashio::config.has_value 'config_upload_password'; then
    CONFIG_UPLOAD_PASSWORD="$(bashio::config 'config_upload_password')"
fi

CONFIG_UPLOAD_ENABLED="false"
if [ "$(bashio::config 'config_upload_enabled')" = "true" ]; then
    if [ "${#CONFIG_UPLOAD_PASSWORD}" -ge 12 ]; then
        CONFIG_UPLOAD_ENABLED="true"
    else
        bashio::log.warning "Config Upload is enabled but its passphrase is missing or shorter than 12 characters; leaving it disabled until a valid passphrase is set."
    fi
fi
export CONFIG_UPLOAD_ENABLED CONFIG_UPLOAD_PASSWORD

if [ ! -f "${CONFIG_FILE}" ]; then
    bashio::log.info "No dynglance.yml found in /config, creating a starter configuration..."
    cat > "${CONFIG_FILE}" <<EOF
server:
  host: 0.0.0.0
  port: 8080
  cache-dir: ${DATA_DIR}/cache
  db-path: ${DATA_DIR}/dynglance.db

# Configuration reference: https://github.com/trooperthorn/ha_app_dynglance/blob/main/docs/docs/configuration.md
# This file is on the "addon_config" share (survives updates/reinstalls); edit it with the
# Studio Code Server / File editor add-ons.
pages:
  - name: Home
    columns:
      - size: full
        widgets:
          - type: clock
          - type: server-stats
EOF
fi

# See "Config Upload" in docs/docs/authentication.md for why a hand-written
# config-upload: section takes precedence over this managed block.
if grep -qF "${CONFIG_UPLOAD_BEGIN_MARKER}" "${CONFIG_FILE}"; then
    sed -i "/^${CONFIG_UPLOAD_BEGIN_MARKER}\$/,/^${CONFIG_UPLOAD_END_MARKER}\$/d" "${CONFIG_FILE}"
    # Trim the trailing blank line(s) left behind so repeated restarts don't
    # accumulate blank lines at the end of the file forever.
    printf '%s\n' "$(cat "${CONFIG_FILE}")" > "${CONFIG_FILE}"
fi

if grep -qE '^config-upload:' "${CONFIG_FILE}"; then
    bashio::log.warning "dynglance.yml already has its own 'config-upload:' section; the add-on's Config Upload option is ignored until you remove it."
else
    cat >> "${CONFIG_FILE}" <<EOF

${CONFIG_UPLOAD_BEGIN_MARKER}
# Managed by the add-on's "Config Upload" options - edits here are
# overwritten on every restart, use the Configuration page instead.
config-upload:
  enabled: \${env:CONFIG_UPLOAD_ENABLED}
  password: \${env:CONFIG_UPLOAD_PASSWORD}
${CONFIG_UPLOAD_END_MARKER}
EOF
fi

write_secrets "${DATA_DIR}/options.json" /run/secrets

# See "Settings" in docs/docs/home-assistant.md. The port must match
# ingress_port in config.yaml.
export DYNGLANCE_INGRESS_PORT=8099
DYNGLANCE_SETTINGS_EDITORS=$(jq -r '.settings_editors // [] | map(select(type == "string")) | join("\n")' "${DATA_DIR}/options.json")
export DYNGLANCE_SETTINGS_EDITORS

bashio::log.info "Starting DynGlance..."
exec /usr/bin/dynglance --config "${CONFIG_FILE}"
