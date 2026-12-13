#!/usr/bin/env bash
# Tests write_secrets from ha-addon/dynglance/run.sh against a fake
# options.json. Needs bash and jq. Run: bash scripts/test_run_secrets.sh
set -euo pipefail

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "${work}"' EXIT

log="${work}/log"
bashio::log.warning() { printf '%s\n' "$*" >> "${log}"; }

# shellcheck source=/dev/null
source <(sed -n '/^write_secrets() {$/,/^}$/p' "${repo_root}/ha-addon/dynglance/run.sh")

failures=0
fail() { printf 'FAIL: %s\n' "$*"; failures=$((failures + 1)); }

dir="${work}/secrets"
mkdir -p "${dir}"
printf 'old' > "${dir}/stale"

cat > "${work}/options.json" <<'EOF'
{
  "log_level": "info",
  "secrets": [
    {"name": "unifi_api_key", "value": "abc123"},
    {"name": "with-dash", "value": "  quotes \" $HOME `x` \\ #: ü  "},
    {"name": "../escape", "value": "nope"},
    {"name": "bad\n", "value": "nope"},
    {"name": "multi", "value": "line1\nline2-sensitive"},
    {"name": "cr", "value": "a\rb"},
    {"name": "dup", "value": "first"},
    {"name": "dup", "value": "second"},
    {"name": "empty", "value": ""}
  ]
}
EOF

write_secrets "${work}/options.json" "${dir}"

expect_file() {
    local name=$1 want=$2 got mode
    if [ ! -f "${dir}/${name}" ]; then
        fail "${name}: file missing"
        return
    fi
    got=$(cat "${dir}/${name}"; printf x)
    if [ "${got%x}" != "${want}" ]; then
        fail "${name}: content is '${got%x}', want '${want}'"
    fi
    mode=$(stat -c %a "${dir}/${name}")
    [ "${mode}" = 400 ] || fail "${name}: mode is ${mode}, want 400"
}

expect_file unifi_api_key 'abc123'
# shellcheck disable=SC2016 # the $HOME and backticks are literal on purpose
expect_file with-dash '  quotes " $HOME `x` \ #: ü  '
expect_file dup 'second'
expect_file empty ''

listing=$(find "${dir}" -mindepth 1 -printf '%f\n' | sort | tr '\n' ' ')
[ "${listing}" = "dup empty unifi_api_key with-dash " ] || fail "directory holds '${listing}'"
[ ! -e "${work}/escape" ] || fail "../escape was written outside the directory"

dir_mode=$(stat -c %a "${dir}")
[ "${dir_mode}" = 700 ] || fail "directory mode is ${dir_mode}, want 700"

grep -qx "Skipping secrets entry 3: a name may only use letters, digits, _ and -." "${log}" || fail "no log line for entry 3"
grep -qx "Skipping secrets entry 4: a name may only use letters, digits, _ and -." "${log}" || fail "no log line for entry 4"
grep -qx "Skipping secret 'multi': its value contains a line break." "${log}" || fail "no log line for multi"
grep -qx "Skipping secret 'cr': its value contains a line break." "${log}" || fail "no log line for cr"
if grep -q -e sensitive -e nope -e abc123 "${log}"; then fail "a value reached the log"; fi

# An empty list, and options from before the option existed, clear the directory.
for options in '{"secrets": []}' '{"log_level": "info"}'; do
    printf '%s' "${options}" > "${work}/options.json"
    write_secrets "${work}/options.json" "${dir}"
    [ -z "$(ls -A "${dir}")" ] || fail "directory not emptied for ${options}"
done

if [ "${failures}" -ne 0 ]; then
    printf '%d failure(s)\n' "${failures}"
    exit 1
fi
printf 'ok\n'
