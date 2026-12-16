#!/bin/sh
set -eu

repo=$(CDPATH='' cd -- "$(dirname "$0")/.." && pwd)
SMOKE_TIMEOUT_SECONDS=120
SMOKE_SETTLE_SECONDS=2
SMOKE_TERMINATE_SECONDS=10

usage() {
  printf 'usage: qemu-smoke-target-image.sh native-dev IMAGE | --inside VARIANT IMAGE | --verify-log VARIANT LOG | --verify-kernel-cache KEY OUTPUT\n' >&2
  exit 2
}

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    /usr/bin/shasum -a 256 "$1" | awk '{print $1}'
  fi
}

prepare_smoke_sd() {
  smoke_source=$1
  smoke_copy=$2
  test -s "$smoke_source" && test -f "$smoke_source" || return 1
  test -f "$smoke_copy" && test ! -L "$smoke_copy" || return 1
  cp "$smoke_source" "$smoke_copy" || return 1
  # QEMU's SD controller requires a power-of-two device size. Extend only
  # this disposable copy; its filesystem and every original byte stay intact.
  python3 - "$smoke_copy" <<'PY'
import os, sys
path = sys.argv[1]
size = os.stat(path).st_size
with open(path, 'r+b') as image:
    image.truncate(max(512, 1 << (size - 1).bit_length()))
PY
}

kernel_cache_valid() {
  cache_expected=$1
  cache_output=$2
  cache_provenance=$cache_output/provenance.txt
  cache_kernel=$cache_output/arch/arm/boot/zImage
  cache_dtb=$cache_output/arch/arm/boot/dts/vexpress-v2p-ca9.dtb
  [ -f "$cache_provenance" ] && [ -f "$cache_kernel" ] && [ -f "$cache_dtb" ] || return 1
  [ "$(wc -l < "$cache_provenance" | tr -d ' ')" -eq 4 ] || return 1
  grep -Fqx 'format=1' "$cache_provenance" || return 1
  cache_key=$(awk -F= '$1 == "base_key" { print $2 }' "$cache_provenance")
  cache_kernel_sha=$(awk -F= '$1 == "zimage_sha256" { print $2 }' "$cache_provenance")
  cache_dtb_sha=$(awk -F= '$1 == "dtb_sha256" { print $2 }' "$cache_provenance")
  [ "$cache_key" = "$cache_expected" ] || return 1
  [ "$cache_kernel_sha" = "$(sha256_file "$cache_kernel")" ] || return 1
  [ "$cache_dtb_sha" = "$(sha256_file "$cache_dtb")" ] || return 1
}

validate_variant() {
  case "$1" in
    native-dev) : ;;
    *) usage ;;
  esac
}

verify_smoke_log() {
  smoke_variant=$1
  smoke_log=$2
  grep -Fq 'TARGET_IMAGE_SMOKE_READY' "$smoke_log" || {
    printf 'qemu-smoke-target-image: %s did not reach the smoke sentinel\n' "$smoke_variant" >&2
    tail -n 80 "$smoke_log" >&2
    exit 1
  }
  failed_count=$(grep -Fc 'TARGET_IMAGE_SMOKE_FAILED' "$smoke_log" || true)
  test "$failed_count" -eq 0 || {
    printf 'qemu-smoke-target-image: %s reported smoke failure\n' "$smoke_variant" >&2
    tail -n 80 "$smoke_log" >&2
    exit 1
  }
  grep -Eq 'TARGET_IMAGE_SMOKE_ROOT options=([^,[:space:]]+,)*ro(,|[[:space:]]|$)' "$smoke_log"
  grep -Fq 'TARGET_IMAGE_SMOKE_VOLATILE /run /tmp /var/log writable tmpfs' "$smoke_log"
  # Serial consoles emit CRLF; retain the raw log and accept either line ending.
  dbus_sentinel='TARGET_IMAGE_SMOKE_DBUS machine-id and system bus ready'
  grep -Fqx "$dbus_sentinel" "$smoke_log" || \
    grep -Fqx "$dbus_sentinel$(printf '\r')" "$smoke_log"
  wait_count=$(grep -Fc 'mister-main: waiting for /media/fat payloads' "$smoke_log" || true)
  test "$wait_count" -eq 0 || {
    printf '%s\n' 'qemu-smoke-target-image: native-dev entered a Main payload wait' >&2
    exit 1
  }
}

observe_smoke() {
  python3 - "$@" <<'PY'
import os
import select
import signal
import subprocess
import sys
import time

variant, log_path = sys.argv[1], sys.argv[2]
timeout_s, settle_s, terminate_s = map(float, sys.argv[3:6])
cmd = sys.argv[6:]


def ascii_snippet(raw_bytes, limit=160):
    text = raw_bytes.decode('utf-8', 'replace')
    cleaned = ' '.join(''.join(ch if 32 <= ord(ch) < 127 else '?' for ch in text).split())
    return cleaned[:limit]


r_wake, w_wake = os.pipe()
os.set_blocking(w_wake, False)
old_wake = signal.set_wakeup_fd(w_wake)
interrupted = 0


def on_signal(signum, _frame):
    global interrupted
    if not interrupted:
        interrupted = signum


signal.signal(signal.SIGINT, on_signal)
signal.signal(signal.SIGTERM, on_signal)

start = time.monotonic()
deadline = start + timeout_s
stop_deadline = deadline
stop_reason = None
saw_ready = False
saw_failed = False
phases = []
seen_phases = set()
last_line = ''
last_line_at = None
buf = b''
eof = False
stop_sent = False

proc = subprocess.Popen(
    cmd,
    stdin=subprocess.DEVNULL,
    stdout=subprocess.PIPE,
    stderr=subprocess.STDOUT,
    start_new_session=True,
)
fd = proc.stdout.fileno()
os.set_blocking(fd, False)


def record_phase(name, now):
    if name not in seen_phases:
        seen_phases.add(name)
        phases.append(f'{name}:{now - start:.2f}s')


def process_line(raw_line, now):
    global stop_reason, stop_deadline, saw_ready, saw_failed, last_line, last_line_at
    text = raw_line.decode('utf-8', 'replace').replace('\r', '').strip()
    if text:
        last_line = ascii_snippet(raw_line)
        last_line_at = now - start
    for name, matched in (
        ('linux', 'Linux version ' in text),
        ('vfs_root', 'VFS: Mounted root' in text),
        ('mister_net', 'mister-network:' in text),
        ('dbus', 'Starting system message bus:' in text),
        ('bluetoothd', 'Starting bluetoothd:' in text),
        ('network', 'Starting network:' in text),
        ('smoke_root', text.startswith('TARGET_IMAGE_SMOKE_ROOT ')),
        ('smoke_dbus', text == 'TARGET_IMAGE_SMOKE_DBUS machine-id and system bus ready'),
        ('smoke_ready', text == 'TARGET_IMAGE_SMOKE_READY'),
        ('smoke_failed', text.startswith('TARGET_IMAGE_SMOKE_FAILED')),
    ):
        if matched:
            record_phase(name, now)
    if text.startswith('TARGET_IMAGE_SMOKE_FAILED') and not saw_failed:
        saw_failed = True
        stop_reason = 'failed-sentinel'
        stop_deadline = min(stop_deadline, now + min(settle_s, 0.5))
    elif text == 'TARGET_IMAGE_SMOKE_READY' and not saw_ready and not saw_failed:
        saw_ready = True
        stop_reason = 'sentinel'
        stop_deadline = min(stop_deadline, now + settle_s)


def stop_group():
    global stop_sent
    stop_sent = True
    if proc.poll() is not None:
        return proc.returncode
    try:
        os.killpg(proc.pid, signal.SIGTERM)
    except ProcessLookupError:
        return proc.poll()
    kill_at = time.monotonic() + terminate_s
    while proc.poll() is None and time.monotonic() < kill_at:
        time.sleep(0.05)
    if proc.poll() is None:
        try:
            os.killpg(proc.pid, signal.SIGKILL)
        except ProcessLookupError:
            pass
    return proc.wait()


try:
    with open(log_path, 'wb') as log_stream:
        while not interrupted and not eof:
            now = time.monotonic()
            remaining = stop_deadline - now
            if remaining <= 0:
                break
            try:
                readable, _, _ = select.select([fd, r_wake], [], [], remaining)
            except InterruptedError:
                continue
            if r_wake in readable:
                try:
                    os.read(r_wake, 256)
                except OSError:
                    pass
                if interrupted:
                    break
            if fd not in readable:
                continue
            try:
                chunk = os.read(fd, 4096)
            except BlockingIOError:
                continue
            except InterruptedError:
                continue
            if not chunk:
                eof = True
                if buf:
                    process_line(buf, time.monotonic())
                    buf = b''
                break
            log_stream.write(chunk)
            log_stream.flush()
            buf += chunk
            while b'\n' in buf:
                line, buf = buf.split(b'\n', 1)
                process_line(line, time.monotonic())
            if len(buf) > 65536:
                buf = buf[-65536:]

    if interrupted:
        stop_group()
        sys.exit(128 + interrupted)

    if eof and proc.poll() is None:
        remaining = max(0.0, stop_deadline - time.monotonic())
        if remaining > 0:
            try:
                proc.wait(timeout=remaining)
            except subprocess.TimeoutExpired:
                pass

    rc = proc.poll()
    if rc is None:
        if stop_reason is None:
            stop_reason = 'timeout'
        rc = stop_group()
    else:
        if stop_reason is None:
            stop_reason = f'exited-early(rc={rc})'
        elif not stop_sent and rc != 0:
            stop_reason = f'exited-nonzero(rc={rc})'
finally:
    try:
        proc.stdout.close()
    except OSError:
        pass
    signal.set_wakeup_fd(old_wake)
    os.close(r_wake)
    os.close(w_wake)

elapsed = time.monotonic() - start
phase_text = ','.join(phases) if phases else 'none'
tail = ''
if stop_reason != 'sentinel' and last_line_at is not None:
    tail = f" last_line_at={last_line_at:.2f}s last_line='{last_line}'"
summary = (
    f'qemu-smoke-target-image: {variant} observed reason={stop_reason} '
    f'elapsed={elapsed:.2f}s phases={phase_text}{tail}\n'
)
if stop_reason == 'sentinel':
    sys.stdout.write(summary)
    sys.stdout.flush()
    sys.exit(0)
sys.stderr.write(summary)
sys.stderr.flush()
sys.exit(1)
PY
}

run_observed_smoke() {
  smoke_variant=$1
  smoke_log=$2
  smoke_timeout=$3
  smoke_settle=$4
  smoke_terminate=$5
  shift 5
  observe_rc=0
  observe_smoke "$smoke_variant" "$smoke_log" "$smoke_timeout" "$smoke_settle" "$smoke_terminate" "$@" || observe_rc=$?
  if [ "$observe_rc" -eq 130 ] || [ "$observe_rc" -eq 143 ]; then
    exit "$observe_rc"
  fi
  verify_smoke_log "$smoke_variant" "$smoke_log"
  if [ "$observe_rc" -ne 0 ]; then
    tail -n 80 "$smoke_log" >&2
    exit "$observe_rc"
  fi
}

case "${1:-}" in
  --prepare-sd-copy)
    [ "$#" -eq 3 ] || usage
    test "${TARGET_IMAGE_TEST_MODE:-0}" = 1 || usage
    prepare_smoke_sd "$2" "$3"
    exit
    ;;
  --verify-kernel-cache)
    [ "$#" -eq 3 ] || usage
    test "${TARGET_IMAGE_TEST_MODE:-0}" = 1 || {
      printf '%s\n' 'qemu-smoke-target-image: kernel cache fixtures require test mode' >&2
      exit 2
    }
    printf '%s\n' "$2" | grep -Eq '^[0-9a-f]{64}$' || usage
    kernel_cache_valid "$2" "$3"
    exit
    ;;
  --verify-log)
    [ "$#" -eq 3 ] || usage
    test "${TARGET_IMAGE_TEST_MODE:-0}" = 1 || {
      printf '%s\n' 'qemu-smoke-target-image: log fixtures require test mode' >&2
      exit 2
    }
    validate_variant "$2"
    test -f "$3"
    verify_smoke_log "$2" "$3"
    exit
    ;;
  --observe-command)
    test "${TARGET_IMAGE_TEST_MODE:-0}" = 1 || {
      printf '%s\n' 'qemu-smoke-target-image: observe fixtures require test mode' >&2
      exit 2
    }
    [ "$#" -ge 8 ] && [ "$7" = '--' ] || usage
    variant=$2
    log=$3
    obs_timeout=$4
    obs_settle=$5
    obs_terminate=$6
    shift 7
    validate_variant "$variant"
    run_observed_smoke "$variant" "$log" "$obs_timeout" "$obs_settle" "$obs_terminate" "$@"
    exit
    ;;
  --inside)
    [ "$#" -eq 3 ] || usage
    variant=$2
    image=$3
    validate_variant "$variant"
    image=$(readlink -f "$image")
    case "$image" in
      /work/build/output/target-image/*) : ;;
      *)
        printf '%s\n' 'qemu-smoke-target-image: unsafe image path' >&2
        exit 2
        ;;
    esac
    test -f "$image"

    # The smoke kernel uses the native image compiler so the native build
    # is independently sufficient for packaging smoke.
    selected_work=${FES_IMAGE_WORK:-/target-image-output/work-1-native-dev}
    export CCACHE_DISABLE=1  # only image pass 1 and make dev use the shared ccache
    toolchain_root=$selected_work/host
    toolchain=$selected_work/host/bin/arm-buildroot-linux-gnueabihf-
    test -x "${toolchain}gcc" || {
      printf 'qemu-smoke-target-image: cross compiler is missing: %sgcc\n' "$toolchain" >&2
      exit 1
    }
    kernel_bare=/work/build/cache/target-image/linux-kernel.git
    kernel_source=/target-image-output/qemu-vexpress-source
    kernel_output=/target-image-output/qemu-vexpress-kernel
    /work/scripts/verify-target-image-source-cache.sh \
      /work/build/target-image.sources.lock.toml \
      /work/build/cache/target-image
    source_head=$(git --git-dir="$kernel_bare" rev-parse refs/target-image/pinned)
    source_marker=$kernel_source/.target-image-commit
    actual_source=
    if [ -f "$source_marker" ]; then
      IFS= read -r actual_source < "$source_marker"
    fi
    if [ "$actual_source" != "$source_head" ] || \
       [ ! -d "$kernel_source/.git" ]; then
      /bin/rm -rf "$kernel_source"
      /bin/mkdir -p "$kernel_source"
      git -C "$kernel_source" init
      git -C "$kernel_source" fetch --depth=1 "$kernel_bare" "$source_head"
      git -C "$kernel_source" checkout --detach FETCH_HEAD
      printf '%s\n' "$source_head" > "$source_marker"
    fi
    test "$(git -C "$kernel_source" rev-parse HEAD)" = "$source_head"
    test -z "$(git -C "$kernel_source" status --porcelain --untracked-files=all -- ':!/.target-image-commit')"
    toolchain_sha=$(
      cd "$toolchain_root"
      find . \( -type f -o -type l \) -print | LC_ALL=C sort | while IFS= read -r relative; do
        if [ -L "$relative" ]; then
          printf '%s\tsymlink\t%s\n' "$relative" "$(readlink "$relative")"
        else
          printf '%s\tfile\t%s\n' "$relative" "$(sha256sum "$relative" | awk '{print $1}')"
        fi
      done | sha256sum | awk '{print $1}'
    )
    script_sha=$(sha256sum "$0" | awk '{print $1}')
    expected_key=$(printf '%s\n%s\n%s\n' "$source_head" "$toolchain_sha" "$script_sha" | sha256sum | awk '{print $1}')

    if ! kernel_cache_valid "$expected_key" "$kernel_output"; then
      /bin/rm -rf "$kernel_output"
      /bin/mkdir -p "$kernel_output"
      make -C "$kernel_source" O="$kernel_output" ARCH=arm CROSS_COMPILE="$toolchain" vexpress_defconfig
      "$kernel_source/scripts/config" --file "$kernel_output/.config" \
        -e DEVTMPFS \
        -e DEVTMPFS_MOUNT \
        -e EXT4_FS \
        -d GCC_PLUGINS \
        -e BLK_DEV_LOOP \
        -e MMC \
        -e MMC_ARMMMCI \
        -d STACKPROTECTOR_PER_TASK \
        -e TMPFS
      make -C "$kernel_source" O="$kernel_output" ARCH=arm CROSS_COMPILE="$toolchain" olddefconfig
      make -C "$kernel_source" O="$kernel_output" ARCH=arm CROSS_COMPILE="$toolchain" -j4 zImage dtbs
      provenance=$kernel_output/provenance.txt
      kernel_sha=$(sha256_file "$kernel_output/arch/arm/boot/zImage")
      dtb_sha=$(sha256_file "$kernel_output/arch/arm/boot/dts/vexpress-v2p-ca9.dtb")
      printf 'format=1\nbase_key=%s\nzimage_sha256=%s\ndtb_sha256=%s\n' \
        "$expected_key" "$kernel_sha" "$dtb_sha" > "$provenance.new"
      /bin/mv "$provenance.new" "$provenance"
    fi

    log=/work/build/output/target-image/$variant/qemu-smoke.log
    /bin/rm -f "$log"
    smoke_disk=$(mktemp /target-image-output/qemu-sd.XXXXXX)
    trap '/bin/rm -f "$smoke_disk"' EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    prepare_smoke_sd "$image" "$smoke_disk"
    run_observed_smoke "$variant" "$log" "$SMOKE_TIMEOUT_SECONDS" "$SMOKE_SETTLE_SECONDS" "$SMOKE_TERMINATE_SECONDS" \
      qemu-system-arm \
        -M vexpress-a9 \
        -m 256M \
        -nographic \
        -no-reboot \
        -nic none \
        -audiodev none,id=noaudio \
        -kernel "$kernel_output/arch/arm/boot/zImage" \
        -dtb "$kernel_output/arch/arm/boot/dts/vexpress-v2p-ca9.dtb" \
        -drive "file=$smoke_disk,if=sd,format=raw" \
        -append 'root=/dev/mmcblk0 ro rootwait console=ttyAMA0,115200 init=/sbin/init printk.time=1 fogcast_target_smoke=1'
    printf 'target image %s QEMU smoke passed (vexpress-a9, not FPGA emulation)\n' "$variant"
    exit
    ;;
  native-dev)
    [ "$#" -eq 2 ] || usage
    variant=$1
    image=$2
    exec "$repo/scripts/target-image-container.sh" run \
      /work/scripts/qemu-smoke-target-image.sh --inside "$variant" "$image"
    ;;
  *) usage ;;
esac
