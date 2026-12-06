#!/bin/bash
# B1 gate: build bundle N and images A' and B' from current main (de5d12e2).
set -euo pipefail
run_dir=/data/claude-b1-gate-ecd1d566
head=de5d12e2c24cc3cb17e6d92e0ed47f52dc852211
short=de5d12e2
card_dir="$run_dir/card-main-b"
cd "$run_dir/src"
test "$(git rev-parse HEAD)" = "$head"
mkdir -p "$card_dir/bin"
stage() { local s=$1; shift; echo "$(date -Is) start $s"; timeout --kill-after=45s 40m "$@" > "$card_dir/$s.log" 2>&1 || { echo "$(date -Is) FAIL $s"; tail -30 "$card_dir/$s.log"; exit 1; }; echo "$(date -Is) done $s"; }

install -m 0555 /data/claude-b1-gate-ecd1d566/card-main/bin/fes-kit-software "$card_dir/bin/fes-kit-software"
install -m 0555 /data/claude-b1-gate-ecd1d566/card-main/bin/fes-kit-data "$card_dir/bin/fes-kit-data"

tar -xf "$run_dir/kit-software-main-b/bundle.tar" -C "$card_dir" bin/fogcast-kit bin/fogcast-tenfoot bin/mister-agent bin/mister-runtime
original=/data/de25-s4w-image2/source/generations/2938520cc8897cc49161633838739b753837e96dcdb182f5170f99c9c84eeb17/artifacts
mapfile -t menu_packages < <(find "$original/core-packages" -mindepth 1 -maxdepth 1 -type d)
test "${#menu_packages[@]}" = 1
stage artifacts python3 scripts/image_artifacts.py pack --board de25-nano --bin-dir "$card_dir/bin" --menu-package "${menu_packages[0]}" --menu-selection "$original/fes-menu.package-selection.toml" --fogcast-revision "$head" --runtime-revision "$head" --output "$card_dir/artifacts"
stage factory python3 image/de25-nano/build.py managed-factory --kernel /data/fes-2246-2226-owner-10ae6d9d/owner-kernel --sdk /data/de25-s4w-image2/kimg/aarch64-sdk.tar.gz --artifacts "$card_dir/artifacts" --output "$card_dir/factory" --cache "$card_dir/factory-cache" --jobs 8
for v in b; do
  stage release-$v make release APPLIANCE_BOARD=de25-nano APPLIANCE_FACTORY="$card_dir/factory" RELEASE_VERSION=0.2.0-dev.b1gate.$short.$v
  rg -o '/data/[^ ]+/out/de25-nano/appliance/releases/[^ ]*-1pass' "$card_dir/release-$v.log" | tail -1 > "$card_dir/release-$v.path"
  d=$(cat "$card_dir/release-$v.path"); test -d "$d"; echo "release $v $d $(jq -r .image_sha256 "$d/release.json")"
done
echo "$(date -Is) ALL DONE"
