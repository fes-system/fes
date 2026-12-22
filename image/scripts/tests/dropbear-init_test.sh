#!/bin/sh
# Exercise S50dropbear against a stub server (no kit, no network).
set -eu
repo=$(CDPATH='' cd -- "$(dirname "$0")/../.." && pwd)
script=$repo/buildroot/board/fogcast-target/native-rootfs-overlay/etc/init.d/S50dropbear
fixture=$(mktemp -d "${TMPDIR:-/tmp}/fes-dropbear.XXXXXX")
trap 'if [ -f "$fixture/pid" ]; then kill "$(cat "$fixture/pid")" 2>/dev/null || :; fi; rm -rf "$fixture"' EXIT INT TERM

test -x "$script"
if command -v dash >/dev/null 2>&1; then dash -n "$script"; fi

fail() {
  printf 'dropbear-init_test: %s\n' "$1" >&2
  exit 1
}

# Like dropbear, the stub goes to the background and writes its own pid file.
cat > "$fixture/dropbear" <<'SCRIPT'
#!/bin/sh
[ "$1 $2" = '-R -P' ] || exit 1
sleep 30 >/dev/null 2>&1 &
printf '%s\n' "$!" >"$3"
SCRIPT
chmod 755 "$fixture/dropbear"

run() {
  FES_DEV_MODE_FILE=$fixture/dev-mode.json FES_DROPBEAR_PID=$fixture/pid \
    FES_DROPBEAR=$fixture/dropbear "$script" "$1" >/dev/null
}

run start
[ ! -e "$fixture/pid" ] || fail 'SSH started without a developer mode file'
for off in '{"enabled":false,"hold":false}' '{"enabled":' 'enabled:true' '' \
  '{"enabled":true,' '{"enabled":true,"hold":' '{"enabled":true,"enabled":false}'; do
  printf '%s' "$off" >"$fixture/dev-mode.json"
  run start
  [ ! -e "$fixture/pid" ] || fail "SSH started with: $off"
done

printf '{\n  "enabled": true,\n  "hold": true\n}\n' >"$fixture/dev-mode.json"
run start
pid=$(cat "$fixture/pid")
kill -0 "$pid" || fail 'SSH is not running in developer mode'
run start
[ "$(cat "$fixture/pid")" = "$pid" ] || fail 'a second start replaced the server'

printf '{"enabled":false,"hold":false}\n' >"$fixture/dev-mode.json"
run restart
[ ! -e "$fixture/pid" ] || fail 'pid file left after developer mode ended'
tries=50
while kill -0 "$pid" 2>/dev/null && [ "$tries" -gt 0 ]; do sleep 0.1; tries=$((tries - 1)); done
! kill -0 "$pid" 2>/dev/null || fail 'SSH still running after developer mode ended'

printf '{"enabled":true,"hold":false}\n' >"$fixture/dev-mode.json"
run restart
kill -0 "$(cat "$fixture/pid")" || fail 'SSH did not start when developer mode began'
