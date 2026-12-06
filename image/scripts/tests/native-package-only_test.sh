#!/bin/sh
set -eu

repo=$(CDPATH='' cd -- "$(dirname "$0")/../.." && pwd)
fixture=$(mktemp -d "/tmp/fogcast-native-package-only.XXXXXX")
trap 'chmod -R u+rwX "$fixture" 2>/dev/null || :; rm -rf "$fixture"' EXIT INT TERM
fogcast_make=$fixture/fogcast-make
mkdir "$fogcast_make"
printf '%s\n' 'build-target-image-lock-container:' >"$fogcast_make/Makefile"

selector=$fixture/target-image-lock
cat >"$selector" <<'SELECTOR'
#!/bin/sh
set -eu
printf '%s\n' "$*" >>"$SELECTOR_LOG"
command=$1
shift
package=
selection=
cache=
output=
print_inputs=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    --package|--selection|--cache|--output)
      key=$1
      value=$2
      shift 2
      case "$key" in
        --package) package=$value ;;
        --selection) selection=$value ;;
        --cache) cache=$value ;;
        --output) output=$value ;;
      esac
      ;;
    --print-inputs) print_inputs=1; shift ;;
    *) shift ;;
  esac
done
read_value() {
  awk -F"'" -v wanted="$1" \
    '$1 ~ "^[[:space:]]*" wanted "[[:space:]]*=" { print $2; exit }' "$selection"
}
case "$command" in
  verify-video-coverage) : ;;
  select-package)
    package_id=$(read_value package_id)
    core_id=$(read_value core_id)
    destination=$cache/core-packages/$package_id
    mkdir -p "$destination"
    cp "$package/manifest.toml" "$destination/manifest.toml"
    cp "$package/core.rbf" "$destination/core.rbf"
    if [ -f "$package/rom-map.json" ]; then
      cp "$package/rom-map.json" "$destination/rom-map.json"
      chmod 0444 "$destination/rom-map.json"
    fi
    chmod 0444 "$destination/manifest.toml" "$destination/core.rbf"
    chmod 0555 "$destination"
    cp "$selection" "$output"
    chmod 0444 "$output"
    printf 'selected %s\n' "$core_id" >>"$SELECTOR_LOG"
    ;;
  verify-package)
    package_id=$(read_value package_id)
    core_id=$(read_value core_id)
    test "$(basename "$package")" = "$package_id"
    grep -Fqx "core_id = '$core_id'" "$package/manifest.toml"
    grep -Fqx "package_id = '$package_id'" "$selection"
    if [ "$print_inputs" -eq 1 ]; then
      printf '%s_package_id=%s\n' "$core_id" "$package_id"
    else
      printf 'verify-package %s verified\n' "$core_id"
    fi
    ;;
  *)
    printf 'unsupported selector command: %s\n' "$command" >&2
    exit 2
    ;;
esac
SELECTOR
chmod +x "$selector"

# The corruption and multi-package tests below need these explicit fixtures;
# they must not depend on which cores the bootstrap image happens to ship.
package_ids=fes.menu,fes.pong,fes.zx81,fes.coleco,fes.sms,fes.sg1000,fes.c64,fes.spectrum,fes.ramtest,fes.atari-st
package_words=$(printf '%s' "$package_ids" | tr ',' ' ')
package_count=$(printf '%s' "$package_ids" | awk -F, '{print NF}')
package_id_for() {
  case "$1" in
    fes.atari-st) package_id=5555555555555555555555555555555555555555555555555555555555555555 ;;
    fes.ramtest) package_id=4444444444444444444444444444444444444444444444444444444444444444 ;;
    fes.menu) package_id=eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee ;;
    fes.pong) package_id=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa ;;
    fes.zx81) package_id=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb ;;
    fes.coleco) package_id=cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc ;;
    fes.sms) package_id=dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd ;;
    fes.sg1000) package_id=1111111111111111111111111111111111111111111111111111111111111111 ;;
    fes.c64) package_id=2222222222222222222222222222222222222222222222222222222222222222 ;;
    fes.spectrum) package_id=3333333333333333333333333333333333333333333333333333333333333333 ;;
    *) return 1 ;;
  esac
}
for core_id in $package_words; do
  core=$(printf '%s' "$core_id" | sed 's/^fes\.//')
  package_id_for "$core_id"
  package=$fixture/$core-package
  mkdir "$package"
  printf "core_id = '%s'\n" "$core_id" >"$package/manifest.toml"
  printf '%s payload\n' "$core" >"$package/core.rbf"
  if [ "$core_id" = fes.ramtest ]; then
    cat >>"$package/manifest.toml" <<EOF
[core]
id = 'fes.ramtest'
[payload]
sha256 = '$(sha256sum "$package/core.rbf" | awk '{print $1}')'
[build]
repository = 'https://github.com/fes-system/fes.git'
revision = '1111111111111111111111111111111111111111'
EOF
  fi
  chmod 0444 "$package/manifest.toml" "$package/core.rbf"
  if [ "$core_id" = fes.zx81 ] || [ "$core_id" = fes.atari-st ]; then
    printf '%s sealed map fixture\n' "$core_id" >"$package/rom-map.json"
    chmod 0444 "$package/rom-map.json"
  fi
  chmod 0555 "$package"
  selection=$fixture/$core.package-selection.toml
  cat >"$selection" <<EOF
format = 2
kind = 'core-package'
core_id = '$core_id'
package_id = '$package_id'
EOF
  chmod 0444 "$selection"
  case "$core_id" in
    fes.atari-st)
      export FES_ATARI_ST_PACKAGE_DIR=$package FES_ATARI_ST_PACKAGE_SELECTION=$selection ;;
    fes.ramtest)
      export FES_RAMTEST_PACKAGE_DIR=$package FES_RAMTEST_PACKAGE_SELECTION=$selection ;;
    fes.menu)
      export FES_MENU_PACKAGE_DIR=$package FES_MENU_PACKAGE_SELECTION=$selection ;;
    fes.pong)
      export FES_PONG_PACKAGE_DIR=$package FES_PONG_PACKAGE_SELECTION=$selection ;;
    fes.zx81)
      export FES_ZX81_PACKAGE_DIR=$package FES_ZX81_PACKAGE_SELECTION=$selection ;;
    fes.coleco)
      export FES_COLECO_PACKAGE_DIR=$package FES_COLECO_PACKAGE_SELECTION=$selection ;;
    fes.sms)
      export FES_SMS_PACKAGE_DIR=$package FES_SMS_PACKAGE_SELECTION=$selection ;;
    fes.sg1000)
      export FES_SG1000_PACKAGE_DIR=$package FES_SG1000_PACKAGE_SELECTION=$selection ;;
    fes.c64)
      export FES_C64_PACKAGE_DIR=$package FES_C64_PACKAGE_SELECTION=$selection ;;
    fes.spectrum)
      export FES_SPECTRUM_PACKAGE_DIR=$package FES_SPECTRUM_PACKAGE_SELECTION=$selection ;;
  esac
done
cache=$fixture/cache
mkdir "$cache"

export TARGET_IMAGE_LOCK_BIN=$selector SELECTOR_LOG=$fixture/selector.log
export NATIVE_RUNTIME_MODE=package-only FES_PACKAGE_IDS=$package_ids

test "$("$repo/scripts/native-extra-cores.sh" count)" = "$((package_count + 1))"
"$repo/scripts/native-extra-cores.sh" fetch "$cache"
for core_id in $package_words; do
  core=$(printf '%s' "$core_id" | sed 's/^fes\.//')
  package_id_for "$core_id"
  test -d "$cache/core-packages/$package_id"
  test -f "$cache/fes-$core.package-selection.toml"
done
for core_id in $package_words; do
  grep -Fq -- "select-package --core-id $core_id" "$SELECTOR_LOG"
  grep -Fq -- "verify-package --core-id $core_id" "$SELECTOR_LOG"
done

target=$fixture/target
mkdir -p "$target/usr/share/mister-runtime"
# Shared build disks propagate setgid to newly installed package directories.
# Installation must still produce the exact sealed mode checked below.
chmod 2755 "$target/usr/share/mister-runtime"
test "$(stat -c %a "$target/usr/share/mister-runtime")" = 2755
mkdir -p "$target/usr/share/mister-runtime/core-packages" \
  "$target/usr/share/mister-runtime/selections"
"$repo/scripts/native-extra-cores.sh" install "$cache" "$target"
test "$(find "$target/usr/share/mister-runtime/core-packages" -mindepth 1 -maxdepth 1 -type d | wc -l | tr -d ' ')" = "$package_count"
test "$(find "$target/usr/share/mister-runtime/selections" -maxdepth 1 -type f -name '*.package.toml' | wc -l | tr -d ' ')" = "$package_count"
for core_id in $package_words; do
  core=$(printf '%s' "$core_id" | sed 's/^fes\.//')
  package_id_for "$core_id"
  installed=$target/usr/share/mister-runtime/core-packages/$package_id
  test "$(stat -c %a "$installed")" = 555
  test "$(stat -c %a "$installed/manifest.toml")" = 444
  test "$(stat -c %a "$installed/core.rbf")" = 444
  if [ "$core_id" = fes.zx81 ] || [ "$core_id" = fes.atari-st ]; then
    case "$core_id" in
      fes.zx81) source_map=$FES_ZX81_PACKAGE_DIR/rom-map.json ;;
      fes.atari-st) source_map=$FES_ATARI_ST_PACKAGE_DIR/rom-map.json ;;
    esac
    cmp "$source_map" "$installed/rom-map.json"
    test "$(stat -c %a "$installed/rom-map.json")" = 444
  fi
  test "$(stat -c %a "$target/usr/share/mister-runtime/selections/fes-$core.package.toml")" = 444
done
"$repo/scripts/native-extra-cores.sh" verify-image "$cache" "$target"
unavailable=$fixture/unavailable-cores.json
printf '%s\n' '{"version":1,"cores":[{"core_id":"fes.atari-st","reason":"skipped"}]}' >"$unavailable"
FES_UNAVAILABLE_CORES=$unavailable "$repo/scripts/native-extra-cores.sh" install "$cache" "$target"
FES_UNAVAILABLE_CORES=$unavailable "$repo/scripts/native-extra-cores.sh" verify-image "$cache" "$target"
cmp "$unavailable" "$target/usr/share/mister-runtime/unavailable-cores.json"
test "$(stat -c %a "$target/usr/share/mister-runtime/unavailable-cores.json")" = 444
"$repo/scripts/native-extra-cores.sh" install "$cache" "$target"
test ! -e "$target/usr/share/mister-runtime/unavailable-cores.json"
printf '%s\n' leftover >"$target/usr/share/mister-runtime/unavailable-cores.json"
if "$repo/scripts/native-extra-cores.sh" verify-image "$cache" "$target"; then
  echo 'leftover unavailable manifest was accepted' >&2
  exit 1
fi
rm -f "$target/usr/share/mister-runtime/unavailable-cores.json"
# Buildroot puts its Python 3.9 ahead of the container's Python 3.11.
mkdir "$fixture/old-python"
printf '#!/bin/sh\nexit 99\n' >"$fixture/old-python/python3"
chmod 0755 "$fixture/old-python/python3"
PATH="$fixture/old-python:$PATH" "$repo/scripts/native-extra-cores.sh" verify-image "$cache" "$target"

build_inputs=$fixture/build-inputs
"$repo/scripts/native-extra-cores.sh" build-inputs "$cache" "$target" >"$build_inputs"
expected_build_inputs=$fixture/build-inputs.expected
: >"$expected_build_inputs"
for core_id in $package_words; do
  package_id_for "$core_id"
  printf '%s_package_id=%s\n' "$core_id" "$package_id" >>"$expected_build_inputs"
done
cmp "$expected_build_inputs" "$build_inputs"

records=$fixture/records
"$repo/scripts/native-extra-cores.sh" copy-records "$cache" "$records"
for core_id in $package_words; do
  core=${core_id#fes.}
  test "$(stat -c %a "$records/fes-$core.package-selection.toml")" = 444
done

chmod -R u+rwX "$target/usr/share/mister-runtime/core-packages"
rm -rf "$target/usr/share/mister-runtime/core-packages/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
if "$repo/scripts/native-extra-cores.sh" verify-image "$cache" "$target"; then
  echo 'package-only verifier accepted a missing selected package' >&2
  exit 1
fi
"$repo/scripts/native-extra-cores.sh" install "$cache" "$target"

mkdir "$target/usr/share/mister-runtime/core-packages/dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
cp "$cache/core-packages/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/manifest.toml" \
  "$target/usr/share/mister-runtime/core-packages/dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd/manifest.toml"
cp "$cache/core-packages/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/core.rbf" \
  "$target/usr/share/mister-runtime/core-packages/dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd/core.rbf"
chmod 0444 "$target/usr/share/mister-runtime/core-packages/dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"/*
chmod 0555 "$target/usr/share/mister-runtime/core-packages/dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
if "$repo/scripts/native-extra-cores.sh" verify-image "$cache" "$target"; then
  echo 'package-only verifier accepted an extra package' >&2
  exit 1
fi
"$repo/scripts/native-extra-cores.sh" install "$cache" "$target"

chmod -R u+rwX "$target/usr/share/mister-runtime/core-packages"
rm -rf "$target/usr/share/mister-runtime/core-packages/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
mkdir "$target/usr/share/mister-runtime/core-packages/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
cp "$cache/core-packages/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/manifest.toml" \
  "$target/usr/share/mister-runtime/core-packages/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/manifest.toml"
cp "$cache/core-packages/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/core.rbf" \
  "$target/usr/share/mister-runtime/core-packages/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/core.rbf"
chmod 0444 "$target/usr/share/mister-runtime/core-packages/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"/*
chmod 0555 "$target/usr/share/mister-runtime/core-packages/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
if "$repo/scripts/native-extra-cores.sh" verify-image "$cache" "$target"; then
  echo 'package-only verifier accepted a misidentified package' >&2
  exit 1
fi
"$repo/scripts/native-extra-cores.sh" install "$cache" "$target"

if FES_PACKAGE_IDS='fes.pong,fes.pong' "$repo/scripts/native-extra-cores.sh" validate; then
  echo 'package-only validator accepted duplicate package IDs' >&2
  exit 1
fi
if FES_PACKAGE_IDS='fes.pong,fes.unknown' "$repo/scripts/native-extra-cores.sh" validate; then
  echo 'package-only validator accepted an unknown package ID' >&2
  exit 1
fi
if FES_PACKAGE_IDS='fes.pong,,fes.coleco' "$repo/scripts/native-extra-cores.sh" validate; then
  echo 'package-only validator accepted an empty package ID' >&2
  exit 1
fi
if env -u FES_ZX81_PACKAGE_DIR -u FES_ZX81_PACKAGE_SELECTION \
  FES_PACKAGE_IDS="$package_ids" "$repo/scripts/native-extra-cores.sh" validate; then
  echo 'package-only validator accepted missing package inputs' >&2
  exit 1
fi
if FES_PACKAGE_IDS='fes.pong,fes.zx81' "$repo/scripts/native-extra-cores.sh" validate; then
  echo 'package-only validator accepted extra package inputs' >&2
  exit 1
fi

chmod 0644 "$fixture/zx81.package-selection.toml"
sed -i "s/core_id = 'fes.zx81'/core_id = 'fes.pong'/" "$fixture/zx81.package-selection.toml"
chmod 0444 "$fixture/zx81.package-selection.toml"
if "$repo/scripts/native-extra-cores.sh" validate; then
  echo 'package-only validator accepted a misidentified selection' >&2
  exit 1
fi
chmod 0644 "$fixture/zx81.package-selection.toml"
sed -i "s/core_id = 'fes.pong'/core_id = 'fes.zx81'/" "$fixture/zx81.package-selection.toml"
chmod 0444 "$fixture/zx81.package-selection.toml"

container=$fixture/container
export IMAGE_TEST_REPO=$repo
cat >"$container" <<'CONTAINER'
#!/bin/sh
set -eu
printf '%s\n' "$@" >>"$CONTAINER_LOG"
sh "$IMAGE_TEST_REPO/scripts/tests/fake-image-container.sh" "$@"
case "$1" in
  image|build) exit 0 ;;
  run) exit 0 ;;
  *) exit 1 ;;
esac
CONTAINER
chmod +x "$container"
export CONTAINER_LOG=$fixture/container.log
TARGET_IMAGE_CONTAINER_RUNTIME="$container" \
  sh "$repo/scripts/target-image-container.sh" fetch /work/test-fetch
grep -Fqx -- "FES_PACKAGE_IDS=$package_ids" "$CONTAINER_LOG"
previous_line=0
for core_id in $package_words; do
  core=${core_id#fes.}
  grep -Fqx -- "$fixture/$core-package:/fes-$core-package:ro" "$CONTAINER_LOG"
  grep -Fqx -- "$fixture/$core.package-selection.toml:/fes-$core-package-selection.toml:ro" "$CONTAINER_LOG"
  grep -Fqx -- "FES_$(printf '%s' "$core" | tr '[:lower:]-' '[:upper:]_')_PACKAGE_DIR=/fes-$core-package" "$CONTAINER_LOG"
  grep -Fqx -- "FES_$(printf '%s' "$core" | tr '[:lower:]-' '[:upper:]_')_PACKAGE_SELECTION=/fes-$core-package-selection.toml" "$CONTAINER_LOG"
  package_line=$(grep -nF -- "$fixture/$core-package:/fes-$core-package:ro" "$CONTAINER_LOG" | cut -d: -f1)
  test "$package_line" -gt "$previous_line"
  previous_line=$package_line
done

grep -Fq 'FES_PACKAGE_IDS' "$repo/Makefile"
for variable in FES_MENU_PACKAGE_DIR FES_MENU_PACKAGE_SELECTION \
  FES_PONG_PACKAGE_DIR FES_PONG_PACKAGE_SELECTION \
  FES_ZX81_PACKAGE_DIR FES_ZX81_PACKAGE_SELECTION \
  FES_COLECO_PACKAGE_DIR FES_COLECO_PACKAGE_SELECTION \
  FES_SMS_PACKAGE_DIR FES_SMS_PACKAGE_SELECTION \
  FES_SG1000_PACKAGE_DIR FES_SG1000_PACKAGE_SELECTION \
  FES_C64_PACKAGE_DIR FES_C64_PACKAGE_SELECTION \
  FES_RAMTEST_PACKAGE_DIR FES_RAMTEST_PACKAGE_SELECTION \
  FES_ATARI_ST_PACKAGE_DIR FES_ATARI_ST_PACKAGE_SELECTION \
  FES_SPECTRUM_PACKAGE_DIR FES_SPECTRUM_PACKAGE_SELECTION; do
  grep -Fq "$variable" "$repo/Makefile"
done
make -s -C "$repo" -n NATIVE_RUNTIME_MODE=package-only \
  FES_MENU_PACKAGE_DIR="$fixture/menu-package" \
  FES_MENU_PACKAGE_SELECTION="$fixture/menu.package-selection.toml" \
  FES_PACKAGE_IDS="$package_ids" \
  LIBMISTER_RUNTIME_DIR="$fixture/runtime" \
  FES_PONG_PACKAGE_DIR="$fixture/pong-package" \
  FES_PONG_PACKAGE_SELECTION="$fixture/pong.package-selection.toml" \
  FES_ZX81_PACKAGE_DIR="$fixture/zx81-package" \
  FES_ZX81_PACKAGE_SELECTION="$fixture/zx81.package-selection.toml" \
  FES_COLECO_PACKAGE_DIR="$fixture/coleco-package" \
  FES_COLECO_PACKAGE_SELECTION="$fixture/coleco.package-selection.toml" \
  FES_SMS_PACKAGE_DIR="$fixture/sms-package" \
  FES_SMS_PACKAGE_SELECTION="$fixture/sms.package-selection.toml" \
  FES_SG1000_PACKAGE_DIR="$fixture/sg1000-package" \
  FES_SG1000_PACKAGE_SELECTION="$fixture/sg1000.package-selection.toml" \
  FES_C64_PACKAGE_DIR="$fixture/c64-package" \
  FES_C64_PACKAGE_SELECTION="$fixture/c64.package-selection.toml" \
  FES_SPECTRUM_PACKAGE_DIR="$fixture/spectrum-package" \
  FES_SPECTRUM_PACKAGE_SELECTION="$fixture/spectrum.package-selection.toml" \
  FOGCAST_DIR="$fogcast_make" target-image-native-fetch >"$fixture/make.log"
grep -Fq 'LIBMISTER_RUNTIME_DIR= ' "$fixture/make.log"
grep -Fq "LIBMISTER_RUNTIME_DIR=\"$fixture/runtime\"" "$fixture/make.log"
grep -Fq 'NATIVE_RUNTIME_MODE="package-only"' "$fixture/make.log"
if grep -Eq 'MEGADRIVE_RBF_|PONG_RBF_BUNDLE|SNES_RBF_BUNDLE|NES_RBF_BUNDLE|NATIVE_RUNTIME_SYSTEMS|fetch-core|rebuild-core|export-core-bundle|megadrive\.selection\.toml' "$fixture/make.log"; then
  printf '%s\n' 'package-only make graph still exposes format-1 inputs' >&2
  exit 1
fi
make -s -C "$repo" -n NATIVE_RUNTIME_MODE=package-only \
  FES_PACKAGE_IDS="$package_ids" \
  FOGCAST_DIR="$fogcast_make" target-image-native-verify >"$fixture/verify.log"
if grep -Eq 'MEGADRIVE_RBF_|PONG_RBF_BUNDLE|SNES_RBF_BUNDLE|NES_RBF_BUNDLE|NATIVE_RUNTIME_SYSTEMS|megadrive\.selection\.toml' "$fixture/verify.log"; then
  printf '%s\n' 'package-only verify graph still exposes format-1 inputs' >&2
  exit 1
fi

# The real bootstrap selection must stage, install and verify with no
# playable package inputs.
for core_id in $package_words; do
  if [ "$core_id" != fes.menu ]; then
    name=$(printf '%s' "${core_id#fes.}" | tr '[:lower:]-' '[:upper:]_')
    unset "FES_${name}_PACKAGE_DIR" "FES_${name}_PACKAGE_SELECTION"
  fi
done
FES_PACKAGE_IDS=$(python3 -c 'import pathlib,tomllib,sys; p=tomllib.loads((pathlib.Path(sys.argv[1])/"profiles/native-integration-dev.toml").read_text()); print(",".join(x["core_id"] for x in p["fpga_packages"]))' "$repo/..")
export FES_PACKAGE_IDS
test "$FES_PACKAGE_IDS" = fes.menu
bootstrap_target=$fixture/bootstrap-target
bootstrap_cache=$fixture/bootstrap-cache
mkdir -p "$bootstrap_target" "$bootstrap_cache"
"$repo/scripts/native-extra-cores.sh" validate
"$repo/scripts/native-extra-cores.sh" fetch "$bootstrap_cache"
"$repo/scripts/native-extra-cores.sh" install "$bootstrap_cache" "$bootstrap_target"
"$repo/scripts/native-extra-cores.sh" verify-image "$bootstrap_cache" "$bootstrap_target"
test "$(find "$bootstrap_target/usr/share/mister-runtime/core-packages" -mindepth 1 -maxdepth 1 -type d | wc -l | tr -d ' ')" = 1
test -f "$bootstrap_target/usr/share/mister-runtime/selections/fes-menu.package.toml"
