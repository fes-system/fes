#!/bin/sh
# build-fes-de25-coherent.sh KERNEL_SOURCE KERNEL_CONFIG SYMVERS BUILD_DIR OUTPUT_DIR CROSS_PREFIX HOST_DIR RELEASE
#
# Builds the out-of-tree fes_de25_coherent.ko driver (image/kernel/fes-de25-coherent)
# against the DE25 managed factory kernel config and Module.symvers, writing
# fes_de25_coherent.ko and its 16-hex source digest `version` to OUTPUT_DIR.
set -eu
[ "$#" -eq 8 ] || {
  printf '%s\n' 'usage: build-fes-de25-coherent.sh KERNEL_SOURCE KERNEL_CONFIG SYMVERS BUILD_DIR OUTPUT_DIR CROSS_PREFIX HOST_DIR RELEASE' >&2
  exit 2
}
kernel=$1
kconfig=$2
symvers=$3
build=$4
output=$5
cross=$6
host=$7
release=$8
export LC_ALL=C
source_dir=$(CDPATH='' cd -- "$(dirname "$0")/../kernel/fes-de25-coherent" && pwd)
version=$(cd "$source_dir" && find . -type f | sort | while read -r file; do
  printf '%s\0' "$file"
  cat "$file"
  printf '\0'
done | sha256sum | cut -c1-16)
/bin/rm -rf "$build"
/bin/mkdir -p "$build/kernel" "$build/module" "$output"
/bin/cp -r "$source_dir"/* "$build/module/"
/bin/cp "$kconfig" "$build/kernel/.config"
/bin/cp "$symvers" "$build/kernel/Module.symvers"
export KBUILD_BUILD_USER=fogcast KBUILD_BUILD_HOST=target-image KBUILD_BUILD_VERSION=1
export HOSTCXXFLAGS="-I$host/include"
export KCFLAGS="-fdebug-prefix-map=$kernel=/kernel -fdebug-prefix-map=$build=/build -fdebug-prefix-map=$host=/host"
unset MAKEFLAGS GNUMAKEFLAGS MAKELEVEL
kmake() {
  make -s -C "$kernel" O="$build/kernel" ARCH=arm64 CROSS_COMPILE="$cross" "$@"
}
kmake olddefconfig
actual=$(kmake kernelrelease)
[ "$actual" = "$release" ] || {
  printf 'build-fes-de25-coherent: kernel release is %s, expected %s\n' "$actual" "$release" >&2
  exit 1
}
kmake -j2 modules_prepare
kmake M="$build/module" FES_DE25_COHERENT_VERSION="$version" modules
"${cross}strip" --strip-debug "$build/module/fes_de25_coherent.ko"
/bin/cp "$build/module/fes_de25_coherent.ko" "$output/fes_de25_coherent.ko"
printf '%s\n' "$version" > "$output/version"
