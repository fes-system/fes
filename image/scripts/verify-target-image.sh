#!/bin/sh
set -eu

repo=$(CDPATH='' cd -- "$(dirname "$0")/.." && pwd)
native_mode=${NATIVE_RUNTIME_MODE:-package-only}
case "$native_mode" in
  package-only) : ;;
  *)
    printf '%s\n' 'verify-target-image: native runtime mode must be package-only' >&2
    exit 2
    ;;
esac
cleanup_manifest_tmp=
cleanup_library_tmp=
cleanup_inspect_root=
cleanup_inspect_parent=
cleanup_inspect_name=
cleanup_inspect_device=
cleanup_inspect_inode=
cleanup_native_inputs_tmp=
verify_rootfs_headroom() {
  image=$1
  configured_mib=$(sed -n 's/^BR2_TARGET_ROOTFS_EXT2_SIZE="\([0-9][0-9]*\)M"$/\1/p' "$repo/buildroot/configs/fogcast_target_native_dev_defconfig")
  case "$configured_mib" in
    ''|*[!0-9]*)
      printf '%s\n' 'verify-target-image: invalid configured rootfs size' >&2
      return 1 ;;
  esac
  test "$configured_mib" -gt 0 || return 1
  configured_bytes=$(( configured_mib * 1024 * 1024 ))
  size=$(/usr/bin/stat -c %s "$image")
  test "$size" -le "$configured_bytes" || {
    printf 'verify-target-image: rootfs image exceeds configured %s MiB: %s bytes\n' "$configured_mib" "$size" >&2
    return 1
  }
  stats=$(/usr/sbin/dumpe2fs -h "$image" 2>/dev/null)
  blocks=$(printf '%s\n' "$stats" | awk -F: '/^Block count:/ {gsub(/[[:space:]]/, "", $2); print $2}')
  free=$(printf '%s\n' "$stats" | awk -F: '/^Free blocks:/ {gsub(/[[:space:]]/, "", $2); print $2}')
  block_size=$(printf '%s\n' "$stats" | awk -F: '/^Block size:/ {gsub(/[[:space:]]/, "", $2); print $2}')
  case "$blocks:$free:$block_size" in *[!0-9:]*|::*|*::*)
    printf '%s\n' 'verify-target-image: could not read ext filesystem block usage' >&2
    return 1 ;;
  esac
  "$repo/scripts/check-rootfs-headroom.sh" "$blocks" "$free" "$block_size" "$configured_bytes"
}
canonical_native_input_lock=${NATIVE_RUNTIME_INPUT_LOCK:-${FOGCAST_DIR:+$FOGCAST_DIR/build/native-runtime.inputs.lock.toml}}
canonical_native_input_lock=${canonical_native_input_lock:-$repo/../sources/FogCast/build/native-runtime.inputs.lock.toml}
native_input_lock=$canonical_native_input_lock

cleanup() {
	status=$?
	trap - EXIT INT TERM
	cleanup_status=0
	[ -z "$cleanup_manifest_tmp" ] || /bin/rm -f "$cleanup_manifest_tmp" || cleanup_status=$?
	[ -z "$cleanup_library_tmp" ] || /bin/rm -f "$cleanup_library_tmp" || cleanup_status=$?
	[ -z "$cleanup_inspect_root" ] || cleanup_inspection_root \
		"$cleanup_inspect_root" || cleanup_status=$?
	[ -z "$cleanup_native_inputs_tmp" ] || /bin/rm -f "$cleanup_native_inputs_tmp" || cleanup_status=$?
	if [ "$status" -ne 0 ]; then
		exit "$status"
	fi
	exit "$cleanup_status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

register_inspection_root() {
	registered_root=$1
	registered_variant=$2
	registered_parent=$(dirname -- "$registered_root")
	registered_name=$(basename -- "$registered_root")
	case "$registered_name" in
		"inspect-$registered_variant".*|"inspect-$registered_variant"-*) : ;;
		*) return 1 ;;
	esac
	[ -d "$registered_parent" ] && [ ! -L "$registered_parent" ] || return 1
	[ -d "$registered_root" ] && [ ! -L "$registered_root" ] || return 1
	[ "$(stat -c %u "$registered_root")" -eq "$(id -u)" ] || return 1
	cleanup_inspect_root=$registered_root
	cleanup_inspect_parent=$(CDPATH='' cd -- "$registered_parent" && pwd -P)
	cleanup_inspect_name=$registered_name
	cleanup_inspect_device=$(stat -c %d "$registered_root")
	cleanup_inspect_inode=$(stat -c %i "$registered_root")
}

inspection_package_id() {
	inspection_root=$1
	package_root=$inspection_root/usr/share/mister-runtime/core-packages
	if [ "$native_mode" = package-only ]; then
		[ -d "$package_root" ] && [ ! -L "$package_root" ] || return 1
		expected_ids=
		expected_count=0
		remaining=${FES_PACKAGE_IDS:-}
		[ -n "$remaining" ] || return 1
		while :; do
			case "$remaining" in
				*,*) package_id_name=${remaining%%,*}; remaining=${remaining#*,} ;;
				*) package_id_name=$remaining; remaining= ;;
			esac
			case "$package_id_name" in
				fes.menu) package_selection_path=${FES_MENU_PACKAGE_SELECTION:-} ;;
				fes.pong) package_selection_path=${FES_PONG_PACKAGE_SELECTION:-} ;;
				fes.zx81) package_selection_path=${FES_ZX81_PACKAGE_SELECTION:-} ;;
				fes.coleco) package_selection_path=${FES_COLECO_PACKAGE_SELECTION:-} ;;
				fes.sms) package_selection_path=${FES_SMS_PACKAGE_SELECTION:-} ;;
				fes.sg1000) package_selection_path=${FES_SG1000_PACKAGE_SELECTION:-} ;;
				fes.c64) package_selection_path=${FES_C64_PACKAGE_SELECTION:-} ;;
				fes.spectrum) package_selection_path=${FES_SPECTRUM_PACKAGE_SELECTION:-} ;;
				fes.ramtest) package_selection_path=${FES_RAMTEST_PACKAGE_SELECTION:-} ;;
				fes.atari-st) package_selection_path=${FES_ATARI_ST_PACKAGE_SELECTION:-} ;;
				*) return 1 ;;
			esac
			[ -f "$package_selection_path" ] && [ ! -L "$package_selection_path" ] || return 1
			package_id=$(awk -v wanted=package_id '
				$0 ~ "^[[:space:]]*" wanted "[[:space:]]*=" {
					value=$0
					sub(/^[^=]*=[[:space:]]*/, "", value)
					quote=substr(value, 1, 1)
					if ((quote == "\"" || quote == sprintf("%c", 39)) &&
						    substr(value, length(value), 1) == quote) {
						value=substr(value, 2, length(value) - 2)
					}
					print value
					exit
				}
			' "$package_selection_path")
			printf '%s\n' "$package_id" | grep -Eq '^[0-9a-f]{64}$' || return 1
			case " $expected_ids " in *" $package_id "*) return 1 ;; esac
			expected_ids="$expected_ids $package_id"
			expected_count=$((expected_count + 1))
			[ -n "$remaining" ] || break
		done
		expected_ids=${expected_ids# }
		package_entries=$(find -P "$package_root" -mindepth 1 -maxdepth 1 -printf '%f\n')
		package_count=$(printf '%s\n' "$package_entries" | sed '/^$/d' | wc -l | tr -d ' ')
		[ "$package_count" -eq "$expected_count" ] || return 1
		for package_entry in $package_entries; do
			case " $expected_ids " in *" $package_entry "*) ;; *) return 1 ;; esac
			[ -d "$package_root/$package_entry" ] && [ ! -L "$package_root/$package_entry" ] || return 1
		done
		printf '%s\n' "$package_entries"
		return 0
	fi
	if [ ! -e "$package_root" ] && [ ! -L "$package_root" ]; then
		return 0
	fi
	[ -d "$package_root" ] && [ ! -L "$package_root" ] || return 1
	package_entries=$(find -P "$package_root" -mindepth 1 -maxdepth 1 -printf '%f\n')
	[ "$(printf '%s\n' "$package_entries" | sed '/^$/d' | wc -l)" -le 1 ] || return 1
	[ -n "$package_entries" ] || return 0
	printf '%s\n' "$package_entries" | grep -Eq '^[0-9a-f]{64}$' || return 1
	[ -d "$package_root/$package_entries" ] && [ ! -L "$package_root/$package_entries" ] || return 1
	printf '%s\n' "$package_entries"
}

cleanup_inspection_root() {
	inspect_root=$1
	[ -n "$cleanup_inspect_parent" ] && [ -n "$cleanup_inspect_name" ] || return 1
	[ "$inspect_root" = "$cleanup_inspect_parent/$cleanup_inspect_name" ] || return 1
	[ -d "$cleanup_inspect_parent" ] && [ ! -L "$cleanup_inspect_parent" ] || return 1
	[ -d "$inspect_root" ] && [ ! -L "$inspect_root" ] || return 1
	[ "$(stat -c %d "$inspect_root")" = "$cleanup_inspect_device" ] || return 1
	[ "$(stat -c %i "$inspect_root")" = "$cleanup_inspect_inode" ] || return 1
	find -P "$inspect_root" -type d -exec /bin/chmod u+rwx {} \; || return 1
	/bin/rm -rf -- "$inspect_root" || return 1
	[ ! -e "$inspect_root" ] && [ ! -L "$inspect_root" ]
}

prepare_inspection_root() {
	prepared_root=$1
	prepared_variant=$2
	if [ -e "$prepared_root" ] || [ -L "$prepared_root" ]; then
		register_inspection_root "$prepared_root" "$prepared_variant" || return 1
		cleanup_inspection_root "$prepared_root" || return 1
		cleanup_inspect_root=
	fi
	/bin/mkdir "$prepared_root" || return 1
	register_inspection_root "$prepared_root" "$prepared_variant"
}

required_libraries() {
  printf '%s\n' \
    /lib/ld-linux-armhf.so.3 \
    /lib/libImlib2.so.1 \
    /lib/libbluetooth.so.3 \
    /lib/libbz2.so.1.0 \
    /lib/libc.so.6 \
    /lib/libdl.so.2 \
    /lib/libfreetype.so.6 \
    /lib/libgcc_s.so.1 \
    /lib/libm.so.6 \
    /lib/libpng16.so.16 \
    /lib/libpthread.so.0 \
    /lib/librt.so.1 \
    /lib/libstdc++.so.6 \
    /lib/libz.so.1
}

usage() {
	printf 'usage: verify-target-image.sh native-dev IMAGE MANIFEST LIBRARY_REPORT | --inside VARIANT IMAGE MANIFEST LIBRARY_REPORT | --root-fixture VARIANT ROOT MANIFEST LIBRARY_REPORT\n' >&2
  exit 2
}

validate_variant() {
  case "$1" in
    native-dev) : ;;
    *) usage ;;
  esac
}

reject_native_input_lock_override() {
  [ -z "${TARGET_IMAGE_ROOT_FIXTURE_NATIVE_INPUT_LOCK:-}" ] || {
    printf '%s\n' 'verify-target-image: native input lock override is only permitted with --root-fixture' >&2
    exit 2
  }
}

read_native_lock_value() {
  lock_section=$1
  lock_key=$2
  awk -v wanted_section="$lock_section" -v wanted_key="$lock_key" '
    /^\[/ {
      section=$0
      gsub(/^\[|\]$/, "", section)
      next
    }
    section == wanted_section && $0 ~ "^[[:space:]]*" wanted_key "[[:space:]]*=" {
      value=$0
      sub(/^[^=]*=[[:space:]]*/, "", value)
      quote=substr(value, 1, 1)
      if ((quote == "\"" || quote == sprintf("%c", 39)) &&
          substr(value, length(value), 1) == quote) {
        value=substr(value, 2, length(value) - 2)
      }
      print value
    }
  ' "$native_input_lock"
}

verify_package_only_native() {
  package_root=$1
  idle=$package_root/usr/share/mister-runtime/idle.rbf
  expected_idle_sha=$(read_native_lock_value idle_rbf sha256)
  expected_idle_size=$(read_native_lock_value idle_rbf size)
  [ -f "$idle" ] && [ ! -L "$idle" ] || {
    printf '%s\n' 'verify-target-image: native idle RBF must be a regular non-symlink file' >&2
    exit 1
  }
  [ "$(sha256sum "$idle" | awk '{print $1}')" = "$expected_idle_sha" ] || {
    printf '%s\n' 'verify-target-image: native idle RBF digest differs from the lock' >&2
    exit 1
  }
  [ "$(wc -c < "$idle" | tr -d ' ')" = "$expected_idle_size" ] || {
    printf '%s\n' 'verify-target-image: native idle RBF size differs from the lock' >&2
    exit 1
  }
  runtime_root=$package_root/usr/share/mister-runtime
  for stale_dir in "$runtime_root/cores"; do
    [ ! -e "$stale_dir" ] && [ ! -L "$stale_dir" ] || {
      printf 'verify-target-image: package-only image contains unmanaged runtime directory: %s\n' "$stale_dir" >&2
      exit 1
    }
  done

  extra_cores=$repo/scripts/native-extra-cores.sh
  native_cache=${NATIVE_RUNTIME_CACHE:-$repo/build/cache/target-image/native}
  NATIVE_RUNTIME_MODE=package-only "$extra_cores" verify-image \
    "$native_cache" "$package_root"
  expected_rbf_count=$(NATIVE_RUNTIME_MODE=package-only "$extra_cores" count)
  rbf_count=$(find "$package_root" -iname '*.rbf' | wc -l | tr -d ' ')
  [ "$rbf_count" -eq "$expected_rbf_count" ] || {
    printf 'verify-target-image: package-only RBF count differs from selected inputs, found %s\n' "$rbf_count" >&2
    exit 1
  }

  expected_inputs=$(mktemp "${TMPDIR:-/tmp}/fogcast-package-build-inputs.XXXXXX")
  cleanup_native_inputs_tmp=$expected_inputs
  {
    printf 'format=1\n'
    printf 'mister_runtime_commit=%s\n' "$(read_native_lock_value mister_runtime commit)"
    printf 'mister_agent_sha256=%s\n' "$(sha256sum "$package_root/usr/share/fes/software/bin/mister-agent" | awk '{print $1}')"
    printf 'fogcast_kit_sha256=%s\n' "$(sha256sum "$package_root/usr/share/fes/software/bin/fogcast-kit" | awk '{print $1}')"
    printf 'fogcast_tenfoot_sha256=%s\n' "$(sha256sum "$package_root/usr/share/fes/software/bin/fogcast-tenfoot" | awk '{print $1}')"
    printf 'idle_repository=%s\n' "$(read_native_lock_value idle_rbf repository)"
    printf 'idle_commit=%s\n' "$(read_native_lock_value idle_rbf commit)"
    printf 'idle_path=%s\n' "$(read_native_lock_value idle_rbf path)"
    printf 'idle_sha256=%s\n' "$expected_idle_sha"
    printf 'idle_size=%s\n' "$expected_idle_size"
    printf 'idle_install_path=%s\n' "$(read_native_lock_value idle_rbf install_path)"
    NATIVE_RUNTIME_MODE=package-only "$extra_cores" build-inputs \
      "$native_cache" "$package_root"
  } > "$expected_inputs"
  cmp "$expected_inputs" "$package_root/usr/share/mister-runtime/build-inputs" >/dev/null 2>&1 || {
    printf '%s\n' 'verify-target-image: package-only build-input record differs from the selected package' >&2
    exit 1
  }
  /bin/rm -f "$expected_inputs"
  cleanup_native_inputs_tmp=
}

verify_root() {
  variant=$1
  root=$2
  manifest=$3
  library_report=$4
  validate_variant "$variant"
  root=$(CDPATH='' cd -- "$root" && pwd -P)

  if [ "$variant" = native-dev ]; then
    required_paths='/sbin/init
/usr/bin/busybox
/usr/bin/readlink
/usr/bin/lsblk
/usr/bin/ntfs-3g
/usr/share/fes/software/bin/mister-runtime
/usr/share/fes/software/bin/fogcast-kit
/usr/share/fes/software/bin/fogcast-tenfoot
/usr/share/fes/software/bin/mister-agent
/usr/share/mister-runtime/idle.rbf
/usr/share/mister-runtime/core-packages
/usr/share/mister-runtime/build-inputs
/etc/init.d/S15fes-ethaddr
/etc/init.d/S20mister-network
/etc/init.d/S21fes-time
/etc/init.d/S22fes-provision
/usr/sbin/ntpd
/etc/init.d/S40fes-kit-software
/etc/init.d/S49fogcast-target-smoke
/usr/sbin/fes-kit-software
/usr/sbin/fes-kit-data
/etc/fes/software-base.json
/usr/share/fes/software/manifest.json
/usr/libexec/bluetooth/bluetoothd
/usr/bin/dbus-daemon
/usr/sbin/fes-bluetooth
/etc/init.d/S30dbus
/etc/init.d/S35fes-bluetooth
/etc/init.d/S40bluetooth
/etc/init.d/S41fes-bluetooth
/etc/bluetooth/main.conf
/lib/firmware/rtl_bt/rtl8821c_fw.bin
/lib/firmware/rtl_bt/rtl8821c_config.bin
/lib/firmware/rtl_bt/rtl8761bu_fw.bin
/lib/firmware/rtl_bt/rtl8761bu_config.bin
/lib/firmware/rtl_bt/LICENCE.rtlwifi_firmware.txt
/lib/modules/5.15.1-MiSTer/kernel/drivers/bluetooth/btusb.ko
/lib/modules/5.15.1-MiSTer/kernel/drivers/bluetooth/btrtl.ko
/lib/modules/5.15.1-MiSTer/kernel/drivers/bluetooth/btintel.ko
/lib/modules/5.15.1-MiSTer/kernel/drivers/bluetooth/btbcm.ko'
  fi
  printf '%s\n' "$required_paths" | while IFS= read -r required; do
    [ -n "$required" ] || continue
    [ -e "$root$required" ] || {
      printf 'verify-target-image: missing required path: %s\n' "$required" >&2
      exit 1
    }
  done

  for storage_tool in lsblk ntfs-3g; do
    [ -x "$root/usr/bin/$storage_tool" ] || {
      printf 'verify-target-image: storage tool is not executable: %s\n' "$storage_tool" >&2
      return 1
    }
  done

  library_count=0
  while IFS= read -r library; do
    library_count=$((library_count + 1))
    [ -e "$root$library" ] || {
      printf 'verify-target-image: missing required library: %s\n' "$library" >&2
      exit 1
    }
    resolved=$(readlink -f "$root$library")
    case "$resolved" in
      "$root"/*) : ;;
      *)
        printf 'verify-target-image: library escapes image: %s\n' "$library" >&2
        exit 1
        ;;
    esac
done <<EOF
$(required_libraries)
EOF
  test "$library_count" -eq 14

  fstab=$root/etc/fstab
  grep -Eq '^/dev/root[[:space:]]+/[[:space:]]+ext4[[:space:]]+ro([,[:space:]]|$)' "$fstab" || {
    printf '%s\n' 'verify-target-image: root filesystem is not declared read-only' >&2
    exit 1
  }
  for volatile_mount in /run /tmp /var/log; do
    test -d "$root$volatile_mount" && test ! -L "$root$volatile_mount" || {
      printf 'verify-target-image: %s is not a real mount-point directory\n' "$volatile_mount" >&2
      exit 1
    }
    grep -Eq "^[^#]+[[:space:]]+$volatile_mount[[:space:]]+tmpfs[[:space:]]" "$fstab" || {
      printf 'verify-target-image: %s is not tmpfs\n' "$volatile_mount" >&2
      exit 1
    }
  done

  if [ "$variant" = native-dev ]; then
    [ ! -e "$root/etc/init.d/S40mister-main" ] || {
      printf '%s\n' 'verify-target-image: native image contains the Main init service' >&2
      exit 1
    }
    [ ! -e "$root/usr/sbin/mister-disable-menu-blanking" ] || {
      printf '%s\n' 'verify-target-image: native image contains the legacy Menu configuration helper' >&2
      exit 1
    }
    [ -x "$root/usr/share/fes/software/bin/fogcast-kit" ] && [ -x "$root/usr/share/fes/software/bin/fogcast-tenfoot" ] && [ -x "$root/etc/init.d/S40fes-kit-software" ] || {
      printf '%s\n' 'verify-target-image: factory launchers and supervisor init must be executable' >&2
      exit 1
    }
    cmp "$root/etc/init.d/S40fes-kit-software" \
      "$repo/buildroot/board/fogcast-target/native-rootfs-overlay/etc/init.d/S40fes-kit-software" || exit 1
    for binary in mister-runtime mister-agent fogcast-kit fogcast-tenfoot; do
      [ -L "$root/usr/sbin/$binary" ] && [ "$(readlink "$root/usr/sbin/$binary")" = "/run/fogcast/software/current/bin/$binary" ] || {
        printf '%s\n' 'verify-target-image: software alias differs from managed selection' >&2
        exit 1
      }
    done
    for obsolete in S40mister-runtime S50mister-agent S60fogcast-kit; do
      [ ! -e "$root/etc/init.d/$obsolete" ] || exit 1
    done
    if grep -ERq '/dev/MiSTer_cmd|/tmp/CORENAME|/media/fat/MiSTer|load_core[[:space:]].*\.mgl' \
      "$root/etc/init.d"; then
      printf '%s\n' 'verify-target-image: native init contains conventional Main, MGL, or FIFO startup wiring' >&2
      exit 1
    fi
    bluetooth_link=$(readlink "$root/var/lib/bluetooth" || true)
    [ -L "$root/var/lib/bluetooth" ] && [ "$bluetooth_link" = /run/fogcast/fesdata3/bluetooth ] || {
      printf '%s\n' 'verify-target-image: bluetooth storage is not the ext4 appliance data link' >&2
      exit 1
    }
    dbus_link=$(readlink "$root/var/lib/dbus" || true)
    [ -L "$root/var/lib/dbus" ] && [ "$dbus_link" = ../../run/dbus ] || {
      printf '%s\n' 'verify-target-image: dbus directory is not the volatile link' >&2
      exit 1
    }
    (cd "$root/lib/firmware/rtl_bt" && /usr/bin/sha256sum -c "$repo/firmware/rtl_bt/SHA256SUMS") >/dev/null
    overlay=$repo/buildroot/board/fogcast-target/native-rootfs-overlay
    cmp "$root/etc/init.d/S35fes-bluetooth" "$overlay/etc/init.d/S35fes-bluetooth" || exit 1
    cmp "$root/etc/init.d/S41fes-bluetooth" "$overlay/etc/init.d/S41fes-bluetooth" || exit 1
    cmp "$root/etc/init.d/S50dropbear" "$overlay/etc/init.d/S50dropbear" || exit 1
    cmp "$root/etc/bluetooth/main.conf" "$overlay/etc/bluetooth/main.conf" || exit 1
    [ -x "$root/usr/sbin/fes-bluetooth" ] && \
      [ -x "$root/usr/libexec/bluetooth/bluetoothd" ] && \
      [ -x "$root/usr/bin/dbus-daemon" ] && \
      [ -x "$root/etc/init.d/S30dbus" ] && \
      [ -x "$root/etc/init.d/S35fes-bluetooth" ] && \
      [ -x "$root/etc/init.d/S40bluetooth" ] && \
      [ -x "$root/etc/init.d/S41fes-bluetooth" ] || {
      printf '%s\n' 'verify-target-image: bluetooth agent, daemon, or init is not executable' >&2
      exit 1
    }
  fi

  if [ "$variant" = native-dev ]; then
    software_tool=${FOGCAST_DIR:?FOGCAST_DIR is required}/bin/fes-kit-bundle-linux-amd64
    "$software_tool" verify-directory --root "$root/usr/share/fes/software" \
      --base "$root/etc/fes/software-base.json" >/dev/null
    verify_package_only_native "$root"
  fi
  server_resolved=$(find "$root" \( -type f -o -type l \) \
    \( -name dropbear -o -name dropbearmulti -o -name sshd \) \
    -exec sh -c '
      for candidate do
        [ -x "$candidate" ] || continue
        readlink -f "$candidate"
      done
    ' sh {} + | LC_ALL=C sort -u)
  if [ -n "$server_resolved" ]; then
    server_count=$(printf '%s\n' "$server_resolved" | wc -l | tr -d ' ')
  else
    server_count=0
  fi
  while IFS= read -r server; do
    [ -z "$server" ] && continue
    case "$server" in
      "$root"/*) : ;;
      *)
        printf 'verify-target-image: SSH server escapes image: %s\n' "$server" >&2
        exit 1
        ;;
    esac
  done <<EOF
$server_resolved
EOF
    test "$server_count" -eq 1 && test -x "$root/usr/sbin/dropbear" || {
      printf '%s\n' 'verify-target-image: development must contain exactly one Dropbear server' >&2
      exit 1
    }

  if [ "$variant" = native-dev ]; then
    # verify_package_only_native has already checked the selected notice's
    # exact path, contents and modes. Exempt that file from the Mega Drive
    # *.md payload ban; all other Markdown/game files remain forbidden.
    set -- "$root/usr/share/mister-runtime/core-notices/fes.ramtest/"*/SOURCE.md
    sh "$repo/scripts/check-native-payloads.sh" "$root" "$1"
  fi
  "$repo/scripts/scan-target-image-secrets.sh" "$root"
  for forbidden_tool in \
    /usr/bin/cc /usr/bin/gcc /usr/bin/g++ /usr/bin/c++ /usr/bin/make \
    /usr/bin/apk /usr/bin/dpkg /usr/bin/opkg /usr/bin/rpm; do
    [ ! -e "$root$forbidden_tool" ] || {
      printf 'verify-target-image: forbidden target tool found: %s\n' "$forbidden_tool" >&2
      exit 1
    }
  done

  agent=$root/usr/share/fes/software/bin/mister-agent
  agent_type=$(file "$agent")
  printf '%s\n' "$agent_type" | grep -Eq 'ELF 32-bit.*ARM.*EABI5'
  printf '%s\n' "$agent_type" | grep -Fq 'statically linked'
  printf '%s\n' "$agent_type" | grep -Fq 'stripped'
  agent_header=$(readelf -h "$agent")
  printf '%s\n' "$agent_header" | grep -Eq 'Class:[[:space:]]+ELF32'
  printf '%s\n' "$agent_header" | grep -Eq 'Machine:[[:space:]]+ARM'
  if strings -a "$agent" | grep -Eiq '(^|[[:space:]])(token|secret|bearer|api[_-]?key)[[:space:]]*(=|:)'; then
    printf '%s\n' 'verify-target-image: agent binary contains a token assignment' >&2
    exit 1
  fi

  if [ "$variant" = native-dev ]; then
    launcher_type=$(file "$root/usr/share/fes/software/bin/fogcast-kit")
    printf '%s\n' "$launcher_type" | grep -Eq 'ELF 32-bit.*ARM.*EABI5'
    printf '%s\n' "$launcher_type" | grep -Fq 'statically linked'
    printf '%s\n' "$launcher_type" | grep -Fq 'stripped'
    launcher_header=$(readelf -h "$root/usr/share/fes/software/bin/fogcast-kit")
    printf '%s\n' "$launcher_header" | grep -Eq 'Class:[[:space:]]+ELF32'
    printf '%s\n' "$launcher_header" | grep -Eq 'Machine:[[:space:]]+ARM'
    runtime=$root/usr/share/fes/software/bin/mister-runtime
    runtime_type=$(file "$runtime")
    printf '%s\n' "$runtime_type" | grep -Eq 'ELF 32-bit.*ARM.*EABI5'
    runtime_header=$(readelf -h "$runtime")
    printf '%s\n' "$runtime_header" | grep -Eq 'Class:[[:space:]]+ELF32'
    printf '%s\n' "$runtime_header" | grep -Eq 'Machine:[[:space:]]+ARM'
    runtime_needed=$(readelf -d "$runtime" | awk '
      /\(NEEDED\)/ {
        value=$0
        sub(/^.*\[/, "", value)
        sub(/\].*$/, "", value)
        print value
      }
    ')
    [ -n "$runtime_needed" ] || {
      printf '%s\n' 'verify-target-image: native runtime has no inspectable NEEDED closure' >&2
      exit 1
    }
    printf '%s\n' "$runtime_needed" | while IFS= read -r needed; do
      case "$needed" in
        ''|*/*)
          printf 'verify-target-image: invalid runtime NEEDED entry: %s\n' "$needed" >&2
          exit 1
          ;;
      esac
      required_path=$(required_libraries | awk -F/ -v wanted="$needed" '$NF == wanted { print; exit }')
      [ -n "$required_path" ] && [ -e "$root$required_path" ] || {
        printf 'verify-target-image: runtime NEEDED library is absent from the verified closure: %s\n' "$needed" >&2
        exit 1
      }
    done
  fi

  /bin/mkdir -p "$(dirname "$manifest")" "$(dirname "$library_report")"
  manifest_tmp=$manifest.new.$$
  library_tmp=$library_report.new.$$
  cleanup_manifest_tmp=$manifest_tmp
  cleanup_library_tmp=$library_tmp
  (
    while IFS= read -r library; do
      resolved=$(readlink -f "$root$library")
      resolved_path=${resolved#"$root"}
      digest=$(sha256sum "$resolved" | awk '{print $1}')
      printf '%s\t%s\t%s\n' "$library" "$resolved_path" "$digest"
    done <<EOF
$(required_libraries)
EOF
  ) | LC_ALL=C sort > "$library_tmp"
  test "$(wc -l < "$library_tmp" | tr -d ' ')" -eq 14
  LC_ALL=C sort -c "$library_tmp"

  (
    cd "$root"
    find . \( -type f -o -type l \) -print | LC_ALL=C sort | while IFS= read -r relative; do
      path=${relative#./}
      if [ -L "$relative" ]; then
        link=$(readlink "$relative")
        digest=$(printf '%s' "$link" | sha256sum | awk '{print $1}')
        printf '%s\tsymlink\t%s\n' "$path" "$digest"
      else
        digest=$(sha256sum "$relative" | awk '{print $1}')
        printf '%s\tfile\t%s\n' "$path" "$digest"
      fi
    done
  ) > "$manifest_tmp"
  LC_ALL=C sort -c "$manifest_tmp"
  /bin/mv "$library_tmp" "$library_report"
  cleanup_library_tmp=
  /bin/mv "$manifest_tmp" "$manifest"
  cleanup_manifest_tmp=
}

case "${1:-}" in
	--cleanup-fixture)
		[ "$#" -eq 5 ] || usage
		test "${TARGET_IMAGE_TEST_MODE:-0}" = 1 || usage
		validate_variant "$2"
		register_inspection_root "$3" "$2"
		exit "$5"
		;;
	--prepare-cleanup-fixture)
		[ "$#" -eq 4 ] || usage
		test "${TARGET_IMAGE_TEST_MODE:-0}" = 1 || usage
		validate_variant "$2"
		prepare_inspection_root "$3" "$2"
		cleanup_inspect_root=
		exit "$4"
		;;
  --root-fixture)
    [ "$#" -eq 5 ] || usage
    test "${TARGET_IMAGE_TEST_MODE:-0}" = 1 || {
      printf '%s\n' 'verify-target-image: root fixtures require test mode' >&2
      exit 2
    }
    if [ -n "${TARGET_IMAGE_ROOT_FIXTURE_NATIVE_INPUT_LOCK:-}" ]; then
      [ -f "$TARGET_IMAGE_ROOT_FIXTURE_NATIVE_INPUT_LOCK" ] || {
        printf '%s\n' 'verify-target-image: root-fixture native input lock does not exist' >&2
        exit 2
      }
      native_input_lock=$TARGET_IMAGE_ROOT_FIXTURE_NATIVE_INPUT_LOCK
    fi
    verify_root "$2" "$3" "$4" "$5"
    exit
    ;;
  --inside)
    [ "$#" -eq 5 ] || usage
    reject_native_input_lock_override
    variant=$2
    image=$3
    manifest=$4
    library_report=$5
    validate_variant "$variant"
    test -f "$image"
    image=$(readlink -f "$image")
    verify_rootfs_headroom "$image"
    file "$image" | grep -Eq 'ext[234] filesystem data'
    inspect_root=/target-image-output/inspect-$variant.$$
    case "$inspect_root" in
      /target-image-output/*) : ;;
      *)
        printf '%s\n' 'verify-target-image: unsafe inspection path' >&2
        exit 2
        ;;
    esac
		prepare_inspection_root "$inspect_root" "$variant" || {
			printf '%s\n' 'verify-target-image: inspection path is unsafe or cannot be reset' >&2
			exit 1
		}
		/usr/sbin/debugfs -R "rdump / $inspect_root" "$image" >/dev/null
		inspection_package_id "$inspect_root" >/dev/null
    verify_root "$variant" "$inspect_root" "$manifest" "$library_report"
		cleanup_inspection_root "$inspect_root"
		cleanup_inspect_root=
    exit
    ;;
  native-dev)
    [ "$#" -eq 4 ] || usage
    reject_native_input_lock_override
    variant=$1
    image=$2
    manifest=$3
    library_report=$4
    exec "$repo/scripts/target-image-container.sh" run \
      /work/scripts/verify-target-image.sh --inside \
      "$variant" "$image" "$manifest" "$library_report"
    ;;
  *) usage ;;
esac
