#!/bin/bash
# de25-source-clone.sh REPO: make the fes clone that DE25 tests and local seals
# take exact-head sources from, when it is missing. Installed beside
# hil-de25-core.sh and de25-seal-remote.sh, which both call it.
set -eu
REPO=$1; HOME_DIR=$(dirname -- "$REPO")
[ ! -e "$REPO/.git" ] || exit 0
mkdir -p "$HOME_DIR"
printf 'owner: FES / de25-source-clone.sh\npurpose: source clone of every DE25 core test and local seal\nexpires: never, keep\n' > "$HOME_DIR/OWNER"
# Clone beside it and rename, so two jobs starting together can't meet half a clone.
CLONE=$(mktemp -d "$HOME_DIR/clone.XXXXXX")
trap 'rm -rf "$CLONE"' EXIT
git clone --quiet https://github.com/fes-system/fes.git "$CLONE"
mv -T "$CLONE" "$REPO" || [ -e "$REPO/.git" ]
