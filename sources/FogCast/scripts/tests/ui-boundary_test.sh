#!/bin/sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)

test -d "$root/ui/tenfoot"
test ! -e "$root/ui/kitlauncher"
test ! -e "$root/ui/fbgrid"
test ! -e "$root/host/tenfoot"
test ! -e "$root/kitlauncher"

if rg -n 'github.com/fes-system/fes/sources/software/host/tenfoot|github.com/fes-system/fes/sources/software/(ui/)?kitlauncher|github.com/fes-system/fes/sources/software/ui/fbgrid' \
    "$root" --glob '*.go' --glob '!vendor/**'; then
  echo 'legacy UI import path remains' >&2
  exit 1
fi
