#!/usr/bin/env bash
# One pass of the experimental cores job (scripts/experimental_cores.py), from
# clones of its own at the newest main of fes and fes-distribution. A systemd
# user timer runs it: see docs/nightly-qualification.md, "Experimental cores".
# --dry-run, --retry CORE and --force go to the Python script.
set -euo pipefail

main() {
  local home="${FES_EXPERIMENTAL_HOME:-$HOME/.local/share/fes-catalog/experimental}"
  local keys="${FES_EXPERIMENTAL_KEYS:-$HOME/.config/fes-catalog/experimental}"
  local origin="${FES_CATALOG_ORIGIN:-fes-system.org}"
  mkdir -p "$home"
  exec 9>"$home/lock"
  if ! flock -n 9; then
    echo "another pass is running"
    exit 0
  fi
  local repo
  for repo in fes fes-distribution; do
    [ -d "$home/$repo/.git" ] || git clone -q "https://github.com/fes-system/$repo" "$home/$repo"
    git -C "$home/$repo" fetch -q origin main
    git -C "$home/$repo" checkout -q --detach --force FETCH_HEAD
  done
  cd "$home/fes"
  FES_DISTRIBUTION="$home/fes-distribution" python3 scripts/experimental_cores.py \
    --home "$home" --key "$keys/signing.pem" --channel-key "$keys" \
    --root-pubkey "$(sed -n 's/.*OfficialCatalogPublicKeyHex = "\([0-9a-f]*\)".*/\1/p' \
      sources/FogCast/corecatalog/official.go)" \
    --host "$origin" "$@"
}

# The checkout above can replace this file, so bash must have read all of it.
main "$@"
exit
