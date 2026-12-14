#!/usr/bin/with-contenv bashio
# shellcheck shell=bash
set -e

CONFIG_DIR=/config
CONFIG_FILE="${CONFIG_DIR}/nuglance.yml"
DATA_DIR=/data
STARTER_DIR=/usr/share/nuglance/starter

CONFIG_UPLOAD_BEGIN_MARKER="# BEGIN-NUGLANCE-CONFIG-UPLOAD"
CONFIG_UPLOAD_END_MARKER="# END-NUGLANCE-CONFIG-UPLOAD"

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
# The defaults for cache-dir and db-path; the app can write only to /data and /config.
export NUGLANCE_DATA_DIR="${DATA_DIR}"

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

# See "The starter configuration" in docs/docs/home-assistant.md. An existing
# ui/pages.yml is kept, so a lost nuglance.yml doesn't cost the Settings pages.
if [ ! -f "${CONFIG_FILE}" ]; then
    bashio::log.info "No nuglance.yml found in /config, creating a starter configuration..."
    cp "${STARTER_DIR}/nuglance.yml" "${CONFIG_FILE}"
    if [ ! -e "${CONFIG_DIR}/ui/pages.yml" ]; then
        mkdir -p "${CONFIG_DIR}/ui"
        cp "${STARTER_DIR}/ui/pages.yml" "${CONFIG_DIR}/ui/pages.yml"
    fi
fi

# The app reads CONFIG_UPLOAD_ENABLED and CONFIG_UPLOAD_PASSWORD itself (see
# "Config Upload" in docs/docs/authentication.md). Earlier versions wrote a
# managed block into nuglance.yml on every start; remove it once if present.
if grep -qF "${CONFIG_UPLOAD_BEGIN_MARKER}" "${CONFIG_FILE}"; then
    bashio::log.info "Removing the old managed config-upload block from nuglance.yml"
    sed -i "/^${CONFIG_UPLOAD_BEGIN_MARKER}\$/,/^${CONFIG_UPLOAD_END_MARKER}\$/d" "${CONFIG_FILE}"
    printf '%s\n' "$(cat "${CONFIG_FILE}")" > "${CONFIG_FILE}"
fi

write_secrets "${DATA_DIR}/options.json" /run/secrets

# See "Settings" in docs/docs/home-assistant.md. The port must match
# ingress_port in config.yaml.
export NUGLANCE_INGRESS_PORT=8099
NUGLANCE_SETTINGS_EDITORS=$(jq -r '.settings_editors // [] | map(select(type == "string")) | join("\n")' "${DATA_DIR}/options.json")
export NUGLANCE_SETTINGS_EDITORS

bashio::log.info "Starting NuGlance..."
exec /usr/bin/nuglance --config "${CONFIG_FILE}"
