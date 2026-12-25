#!/bin/bash
# Copyright 2026 FogCast contributors
# SPDX-License-Identifier: GPL-3.0-or-later

set -euo pipefail

root=${1:-"$(cd "$(dirname "$0")/.." && pwd -P)"}
build=$root/build
archive=$build/libmister-runtime.a
daemon=$build/mister-runtime
temporary=$(mktemp -d /tmp/libmister-active-tree.XXXXXX)
trap 'rm -rf -- "$temporary"' EXIT

for active_path in fogcast runtime support lib releases; do
	if [[ -e "$root/$active_path" ]]; then
		echo "obsolete root active path exists: $active_path" >&2
		exit 1
	fi
done

# A PoC name begins a token or follows a nonletter (including C++ mangling's
# length digits). Do not match the interior of legitimate Epoch identifiers.
poc_pattern='(^|[^[:alpha:]])poc[0-9]*'
historic_pattern="stage[-_ ]?c0|$poc_pattern|fogcast-runtime|native[-_ ]personality|mister_runtime_linux_v2|NativeLinuxV2|HardwareBroker|OperationLease|CapabilityBundle|AuthorityView|BackendFence|ReplayTracker|native_recovery|native_containment|native_peripheral_session|native_resources|native_audio|native_av_io|native_video|native_input|native_save|native_scheduler|native_offload|native_snes|(^|[^[:alnum:]])v2([^[:alnum:]]|$)"

# Package schema guard versions are not the removed runtime-v2 lifecycle.
# Exempt only their exact generated preprocessor lines; other v2 names still fail.
# The shared multi-slot composition identity domain is likewise exempt only as
# the one literal that seeds its canonical hash in core_composition.cpp.
# The current opaque expansion-asset domain is allowed only in its two exact
# admission/recheck expressions; it introduces no alternate runtime lifecycle.
# The "de25-core-v2" DE25 programming profile literal is likewise masked only as
# an exact quoted string so other v2 tokens or extended literals still fail.
if grep -ERni --include='*.[ch]' --include='*.cpp' --include='*.hpp' \
	--include='Makefile' "$historic_pattern" \
	"$root/include" "$root/src" "$root/Makefile" |
	grep -Ev '/src/native/generated/[^/:]+\.hpp:[0-9]+:(#(ifndef|define) MISTER_PACKAGES_GENERATED_SYSTEM_TYPES_V2|#endif // MISTER_PACKAGES_GENERATED_SYSTEM_TYPES_V2)$' |
	grep -Ev '/src/native/core_composition\.cpp:[0-9]+:[[:space:]]*std::string canonical\("fes-composition-v2\\0",19\);$' |
	grep -Ev "/src/native/core_composition\.cpp:[0-9]+:[[:space:]]*(info->expansion_id=Hash\(std::string\(\"fes-expansion-v2\"\)\+std::string\(1,'\\\\0'\)\+asset\.manifest_bytes\);|Hash\(std::string\(\"fes-expansion-v2\"\)\+std::string\(1,'\\\\0'\)\+bytes\)!=info\.expansion_id\))$" \
	>"$temporary/source-names.raw"; then
	: >"$temporary/source-names.log"
	while IFS= read -r line; do
		content=${line#*:*:}
		if printf '%s\n' "${content//\"de25-core-v2\"/\"de25-core-profile\"}" | grep -Eqi "$historic_pattern"; then
			printf '%s\n' "$line" >>"$temporary/source-names.log"
		fi
	done <"$temporary/source-names.raw"
	if [[ -s "$temporary/source-names.log" ]]; then
		echo "historic compatibility term remains in the active tree" >&2
		cat "$temporary/source-names.log" >&2
		exit 1
	fi
fi

archive_list=$(find "$build" -maxdepth 1 -type f -name '*.a' | sed 's|^.*/||' | LC_ALL=C sort)
[[ "$archive_list" == 'libmister-runtime.a' ]] || {
	echo "canonical build must contain exactly build/libmister-runtime.a" >&2
	printf '%s\n' "$archive_list" >&2
	exit 1
}
executable_list=$(find "$build" -maxdepth 1 -type f \
	\( -perm -0100 -o -perm -0010 -o -perm -0001 \) |
	sed 's|^.*/||' | LC_ALL=C sort)
[[ "$executable_list" == 'mister-runtime' ]] || {
	echo "canonical build must contain exactly build/mister-runtime" >&2
	printf '%s\n' "$executable_list" >&2
	exit 1
}
[[ -s "$archive" && -x "$daemon" ]] || {
	echo "canonical archive or executable is empty or unusable" >&2
	exit 1
}

extract_non_exec_strings() {
	python3 - "$1" <<'PY' | strings -a
import pathlib, struct, sys

data = pathlib.Path(sys.argv[1]).read_bytes()

def emit_elf(blob):
    if len(blob) < 52 or blob[:4] != b"\x7fELF":
        sys.stdout.buffer.write(blob + b"\x00")
        return
    cls, order = blob[4], blob[5]
    if order not in (1, 2) or cls not in (1, 2):
        return
    end = "<" if order == 1 else ">"
    if cls == 2:
        if len(blob) < 64:
            return
        shoff, shentsize, shnum = struct.unpack_from(end + "Q", blob, 40)[0], *struct.unpack_from(end + "HH", blob, 58)
        if shoff == 0 or shentsize < 64:
            return
        if shnum == 0 and shoff + 64 <= len(blob):
            shnum = struct.unpack_from(end + "Q", blob, shoff + 32)[0]
        for i in range(shnum):
            off = shoff + i * shentsize
            if off + 64 > len(blob):
                break
            sh_type = struct.unpack_from(end + "I", blob, off + 4)[0]
            sh_flags, _, sh_offset, sh_size = struct.unpack_from(end + "QQQQ", blob, off + 8)
            if (sh_flags & 0x4) == 0 and sh_type not in (0, 4, 8, 9):
                sys.stdout.buffer.write(blob[sh_offset:sh_offset + sh_size] + b"\x00")
    else:
        shoff, shentsize, shnum = struct.unpack_from(end + "I", blob, 32)[0], *struct.unpack_from(end + "HH", blob, 46)
        if shoff == 0 or shentsize < 40:
            return
        if shnum == 0 and shoff + 40 <= len(blob):
            shnum = struct.unpack_from(end + "I", blob, shoff + 20)[0]
        for i in range(shnum):
            off = shoff + i * shentsize
            if off + 40 > len(blob):
                break
            sh_type, sh_flags, _, sh_offset, sh_size = struct.unpack_from(end + "IIIII", blob, off + 4)
            if (sh_flags & 0x4) == 0 and sh_type not in (0, 4, 8, 9):
                sys.stdout.buffer.write(blob[sh_offset:sh_offset + sh_size] + b"\x00")

if data.startswith(b"!<arch>\n"):
    pos = 8
    while pos + 60 <= len(data):
        hdr = data[pos:pos + 60]
        if hdr[58:60] != b"`\n":
            break
        pos += 60
        name = hdr[:16].rstrip(b" ")
        size = int(hdr[48:58].strip())
        member = data[pos:pos + size]
        pos += size + (size & 1)
        if name in (b"/", b"//") or name.startswith(b"__.SYMDEF"):
            continue
        emit_elf(member)
else:
    emit_elf(data)
PY
}

built_name_pattern="fogcast[-_ ]runtime|personality|stage[-_ ]?c0|$poc_pattern|broker|coordinator|backendfence|replay|(^|[^[:alnum:]])v2([^[:alnum:]]|$)"
# The generated ProgressTag constant's C++ mangling ends in "sTagE".
# Exclude only that exact generated symbol, retaining the historic-name guard.
# The exact shared composition identity domain string is likewise excluded.
# A compiler may coalesce the asset domain with other constant data in one
# strings record. Remove only that domain token and still check the rest of
# the record; a longer domain or an obsolete name beside it remains invalid.
for output in "$archive" "$daemon"; do
	extract_non_exec_strings "$output" >"$temporary/$(basename "$output").strings"
	sed -E -e 's/fes-expansion-v2([^[:alnum:]_-]|$)/fes-expansion-schema\1/g' \
		-e 's/de25-core-v2([^[:alnum:]_-]|$)/de25-core-profile\1/g' \
		"$temporary/$(basename "$output").strings" |
	grep -Fxv -e 'fes-composition-v2' |
	grep -Fv -e '__gxx_personality_v0' \
		-e '_ZN6mister6native9generatedL20FesGpPongProgressTagE' \
		>"$temporary/$(basename "$output").project-strings" || true
	if grep -Eai "$built_name_pattern" "$temporary/$(basename "$output").project-strings" \
		>"$temporary/built-names.log"; then
		echo "historic name remains in production output: ${output#$root/}" >&2
		cat "$temporary/built-names.log" >&2
		exit 1
	fi
done

cat >"$temporary/print-members.mk" <<'EOF'
.PHONY: __print_lib_members
__print_lib_members:
	@printf '%s\n' $(notdir $(LIB_OBJECTS))
EOF
env -u MAKEFLAGS make -s --no-print-directory -C "$root" -f Makefile -f "$temporary/print-members.mk" __print_lib_members |
	LC_ALL=C sort >"$temporary/expected-members"
[[ -s "$temporary/expected-members" ]] || {
	echo "failed to derive expected archive members from Makefile" >&2
	exit 1
}
ar t "$archive" | grep -v '^__\.SYMDEF' >"$temporary/archive-members"
LC_ALL=C sort -o "$temporary/archive-members" "$temporary/archive-members"
cmp "$temporary/expected-members" "$temporary/archive-members" || {
	echo "archive members do not exactly match the production source manifest" >&2
	diff -u "$temporary/expected-members" "$temporary/archive-members" >&2 || true
	exit 1
}
if grep -Eai 'fake|test|fixture' "$temporary/archive-members" >/dev/null; then
	echo "archive contains a fake or test object" >&2
	exit 1
fi

nm -g "$archive" >"$temporary/archive-symbols.raw"
c++filt <"$temporary/archive-symbols.raw" >"$temporary/archive-symbols"
if grep -E 'FakeHardware|FakeMmio|FakeSpi|FakeI2c|FakeInput|LinuxFramebufferTestOperations|LinuxI2cTestOperations|LinuxInputTestOperations|CartProfile|BiosProfile|mister_test' \
	"$temporary/archive-symbols" >/dev/null; then
	echo "archive contains fake hardware or profile symbols" >&2
	exit 1
fi
if grep -E '(^|[^[:alnum:]_])video_mode_adjust($|[^[:alnum:]_])' \
	"$temporary/archive-symbols" >/dev/null; then
	echo "archive contains Main mutation authority" >&2
	exit 1
fi

if strings "$daemon" | grep -Eai '(^|/)libi2c([.-]|$)' >/dev/null || \
	nm -g "$daemon" | c++filt | \
		grep -E '(^|[^[:alnum:]_])_?i2c_smbus_[[:alnum:]_]*($|[^[:alnum:]_])' \
		>/dev/null; then
	echo "executable links external libi2c" >&2
	exit 1
fi

nm -g "$daemon" >"$temporary/daemon-symbols.raw"
c++filt <"$temporary/daemon-symbols.raw" >"$temporary/daemon-symbols"
if grep -E '(^|[^[:alnum:]_])(fpga_load_rbf|user_io_|video_mode_adjust|scheduler_|offload_|Main|FakeHardware|FakeMmio|FakeSpi|FakeI2c|FakeInput|LinuxFramebufferTestOperations|LinuxI2cTestOperations|LinuxInputTestOperations|CartProfile|BiosProfile|mister_test)($|[^[:alnum:]_])' \
	"$temporary/daemon-symbols" >/dev/null; then
	echo "executable contains Main mutation or fake symbols" >&2
	exit 1
fi

check_header_rebuilds() {
	local header=$1
	local label=$2
	local marker=$temporary/$label.marker
	local timestamp=$temporary/$label.timestamp
	local dependencies=$temporary/$label.dependencies
	touch -r "$root/$header" "$timestamp"
	find "$build/src" -type f -name '*.d' -exec grep -Fl -- "$header" {} + \
		| while IFS= read -r dependency; do
			source=${dependency%.d}.cpp
			[[ $source != */linux_input.cpp ]] || source=${source%linux_input.cpp}input.cpp
			[[ -f ${source/$build\//$root\/} ]] && printf '%s\n' "$dependency"
		done | LC_ALL=C sort >"$dependencies"
	[[ -s "$dependencies" ]] || {
		echo "$label header has no recorded object dependencies" >&2
		exit 1
	}
	# GNU Make 3.81 compares modification times at one-second resolution.
	touch "$marker"
	sleep 1
	touch "$root/$header"
	make -C "$root" all >/dev/null
	touch -r "$timestamp" "$root/$header"
	while IFS= read -r dependency; do
		object=${dependency%.d}.o
		[[ -f "$object" && "$object" -nt "$marker" ]] || {
			echo "$label header did not rebuild dependent object: ${object#$root/}" >&2
			exit 1
		}
	done <"$dependencies"
}

check_header_rebuilds include/libmister-runtime/runtime.h public
check_header_rebuilds src/native/linux/mmio.hpp native

make -C "$root" clean >/dev/null
make -C "$root" all >/dev/null
first_hash=$(sha256sum "$archive" | cut -d' ' -f1)
make -C "$root" clean >/dev/null
make -C "$root" all >/dev/null
second_hash=$(sha256sum "$archive" | cut -d' ' -f1)
[[ "$first_hash" == "$second_hash" ]] || {
	echo "two clean archive builds are not deterministic" >&2
	printf 'first:  %s\nsecond: %s\n' "$first_hash" "$second_hash" >&2
	exit 1
}

printf 'active-tree checks passed; deterministic archive sha256: %s\n' "$second_hash"
