#!/bin/sh
# S22fes-provision runs the base-image helper once and never blocks boot.
# S20mister-network names the kit after its own Ethernet address.
set -eu
repo=$(CDPATH='' cd -- "$(dirname "$0")/../.." && pwd)
init=$repo/buildroot/board/fogcast-target/native-rootfs-overlay/etc/init.d
fixture=$(mktemp -d "${TMPDIR:-/tmp}/fes-provision.XXXXXX")
trap 'rm -rf "$fixture"' EXIT INT TERM

fail() {
  printf 'provision-init_test: %s\n' "$1" >&2
  exit 1
}

test -x "$init/S22fes-provision" || fail 'script is not executable'
if command -v dash >/dev/null 2>&1; then dash -n "$init/S22fes-provision"; fi
cat > "$fixture/helper" <<SCRIPT
#!/bin/sh
printf '%s\n' "\$*" >> "$fixture/calls"
exit "\${HELPER_EXIT:-0}"
SCRIPT
chmod 755 "$fixture/helper"
export FES_PROVISION_HELPER="$fixture/helper"
"$init/S22fes-provision" start
HELPER_EXIT=1 "$init/S22fes-provision" start 2>/dev/null || fail 'a failed helper stopped boot'
"$init/S22fes-provision" stop
[ "$(cat "$fixture/calls")" = "$(printf 'provision\nprovision')" ] || fail 'unexpected helper calls'

# Extract the naming function and point it at fixture paths.
sed -n '/^set_kit_name() {/,/^}/p' "$init/S20mister-network" |
  sed "s|/etc/fes-board|$fixture/board|; s|/sys/class/net/eth0/address|$fixture/address|; s|/bin/hostname|record|" \
  > "$fixture/name.sh"
[ -s "$fixture/name.sh" ] || fail 'S20mister-network has no set_kit_name'
name_for() {
  printf '%s\n' "$1" > "$fixture/address"
  (
    record() { printf '%s\n' "$1"; }
    . "$fixture/name.sh"
    set_kit_name
  )
}
[ "$(name_for 02:46:43:a9:6a:37)" = fes-de10-a96a37 ] || fail 'DE10 name'
printf '%s\n' de25-nano > "$fixture/board"
[ "$(name_for 02:11:22:0a:0b:0c)" = fes-de25-0a0b0c ] || fail 'DE25 name'
for bad in '' 00:00:00:00:00:00 02:11:22:0a:0b 02:11:22:0a:0b:zz; do
  [ -z "$(name_for "$bad")" ] || fail "named the kit from address '$bad'"
done
rm "$fixture/address"
(set -e; . "$fixture/name.sh"; set_kit_name) || fail 'missing address stopped networking'

printf '%s\n' 'provision-init_test: ok'
