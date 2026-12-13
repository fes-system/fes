#!/bin/bash
# Copyright 2026 FogCast contributors
# SPDX-License-Identifier: GPL-3.0-or-later

set -euo pipefail

if [[ $# -ne 1 ]]; then
	echo "usage: active_tree_test.sh ROOT" >&2
	exit 2
fi

root=$1
fixture=$(mktemp -d /tmp/libmister-active-tree-test.XXXXXX)
trap 'rm -rf -- "$fixture"' EXIT
mkdir -p "$fixture/include" "$fixture/src" "$fixture/build"
: >"$fixture/Makefile"

expect_guard_success() {
	local expected=$1
	local checked_root=$2
	local log=$fixture/guard.log
	if ! "$root/scripts/check-active-tree.sh" "$checked_root" >"$log" 2>&1; then
		echo "active-tree guard rejected valid fixture: $expected" >&2
		cat "$log" >&2
		exit 1
	fi
}

grep -Fq 'kBksv2' "$root/src/native/adv7513.hpp" || {
	echo 'ADV7513 BKSV2 register fixture is missing' >&2
	exit 1
}
expect_guard_success 'ADV7513 BKSV2 register name and generated schema V2 guards' "$root"

expect_guard_failure() {
	local expected=$1
	local checked_root=${2:-$fixture}
	local log=$fixture/guard.log
	if "$root/scripts/check-active-tree.sh" "$checked_root" >"$log" 2>&1; then
		echo "active-tree guard accepted invalid fixture: $expected" >&2
		exit 1
	fi
	if ! grep -Fqx "$expected" "$log"; then
		echo "active-tree guard failed for the wrong reason; expected: $expected" >&2
		cat "$log" >&2
		exit 1
	fi
}

production_fixture() {
	local name=$1
	local destination=$fixture/$name
	mkdir -p "$destination"
	cp -a "$root/include" "$root/src" "$root/build" "$destination/"
	cp "$root/Makefile" "$destination/Makefile"
	printf '%s\n' "$destination"
}

mkdir "$fixture/runtime"
expect_guard_failure 'obsolete root active path exists: runtime'
rmdir "$fixture/runtime"
printf '%s\n' 'class HardwareBroker;' >"$fixture/src/legacy.hpp"
expect_guard_failure 'historic compatibility term remains in the active tree'
rm -f -- "$fixture/src/legacy.hpp"
printf '%s\n' 'constexpr int v2 = 2;' >"$fixture/src/legacy.hpp"
expect_guard_failure 'historic compatibility term remains in the active tree'
rm -f -- "$fixture/src/legacy.hpp"
printf '%s\n' 'class mister_runtime_linux_v2;' >"$fixture/src/legacy.hpp"
expect_guard_failure 'historic compatibility term remains in the active tree'
rm -f -- "$fixture/src/legacy.hpp"
mkdir -p "$fixture/src/native/generated"
printf '%s\n' 'constexpr int unrelated_v2 = 2;' >"$fixture/src/native/generated/invalid.hpp"
expect_guard_failure 'historic compatibility term remains in the active tree'
rm -f -- "$fixture/src/native/generated/invalid.hpp"
printf '%s\n' 'class NativeLinuxV2;' >"$fixture/src/legacy.hpp"
expect_guard_failure 'historic compatibility term remains in the active tree'
rm -f -- "$fixture/src/legacy.hpp"
for obsolete in 'class PoC;' 'class PoC12Hardware;' 'void run_poc3();'; do
	printf '%s\n' "$obsolete" >"$fixture/src/legacy.hpp"
	expect_guard_failure 'historic compatibility term remains in the active tree'
	rm -f -- "$fixture/src/legacy.hpp"
done
# The current asset hash domain cannot hide unrelated lifecycle names or be
# copied into another active source file. The production check above exercises
# the exact admission/recheck expressions and the independent binary filter.
printf '%s\n' 'const char* domain = "fes-expansion-v2";' >"$fixture/src/legacy.hpp"
expect_guard_failure 'historic compatibility term remains in the active tree'
rm -f -- "$fixture/src/legacy.hpp"
mkdir -p "$fixture/src/native"
printf '%s\n' 'const char* domain = "fes-expansion-v2"; class HardwareBroker;' \
	>"$fixture/src/native/core_composition.cpp"
expect_guard_failure 'historic compatibility term remains in the active tree'
rm -f -- "$fixture/src/native/core_composition.cpp"
expect_guard_failure 'canonical build must contain exactly build/libmister-runtime.a'

archive="$root/build/libmister-runtime.a"
[[ -s "$archive" ]] || {
	echo "production archive missing for active-tree test" >&2
	exit 1
}
if ar t "$archive" | grep -Ei 'fake|test|fixture' >/dev/null; then
	echo "production archive contains a test-only member" >&2
	exit 1
fi
if nm -g "$archive" | c++filt | \
	grep -E 'FakeHardware|FakeMmio|FakeSpi|FakeI2c|FakeInput|CartProfile|BiosProfile|mister_test' \
	>/dev/null; then
	echo "production archive contains fake hardware or profile symbols" >&2
	exit 1
fi

# A real C++ epoch symbol and source must pass both name checks. The extra
# member intentionally reaches the later archive-manifest rejection, giving
# this positive name fixture a bounded check without another clean rebuild.
mutated=$(production_fixture legitimate-epoch)
cat >"$mutated/src/native/epoch.cpp" <<'EOF'
struct SnapshotEpochField { static unsigned Epoch(); };
unsigned SnapshotEpochField::Epoch() { unsigned epoch = 7; return epoch; }
EOF
${CXX:-c++} -c "$mutated/src/native/epoch.cpp" -o "$mutated/build/epoch.o"
ar r "$mutated/build/libmister-runtime.a" "$mutated/build/epoch.o"
nm -g "$mutated/build/epoch.o" | c++filt | grep -F 'SnapshotEpochField::Epoch()' >/dev/null
expect_guard_failure 'archive members do not exactly match the production source manifest' "$mutated"

# Compilers can merge unrelated constant data into one strings record. Only
# the exact current asset domain is allowed, and the rest of that record must
# still pass the independent production-output name check.
for shape in coalesced-domain adjacent-obsolete extended-domain; do
	mutated=$(production_fixture "$shape")
	case "$shape" in
		coalesced-domain) literal='prefixfes-expansion-v2 valid suffix' ;;
		adjacent-obsolete) literal='prefixfes-expansion-v2 HardwareBroker' ;;
		extended-domain) literal='prefixfes-expansion-v2-legacy' ;;
	esac
	printf 'const char* IdentityDomain() { return "%s"; }\n' "$literal" \
		>"$mutated/domain.cpp"
	${CXX:-c++} -c "$mutated/domain.cpp" -o "$mutated/build/domain.o"
	ar r "$mutated/build/libmister-runtime.a" "$mutated/build/domain.o"
	if [[ "$shape" == coalesced-domain ]]; then
		expect_guard_failure 'archive members do not exactly match the production source manifest' "$mutated"
	else
		expect_guard_failure 'historic name remains in production output: build/libmister-runtime.a' "$mutated"
	fi
done

# The source is outside the scanned active tree so the actual mangled PoC
# symbols exercise the independent built-output name guard.
mutated=$(production_fixture obsolete-symbols)
cat >"$mutated/obsolete.cpp" <<'EOF'
struct PoC { static void Start(); };
struct PoC12 { static void Start(); };
void PoC::Start() {}
void PoC12::Start() {}
EOF
${CXX:-c++} -c "$mutated/obsolete.cpp" -o "$mutated/build/obsolete.o"
ar r "$mutated/build/libmister-runtime.a" "$mutated/build/obsolete.o"
expect_guard_failure 'historic name remains in production output: build/libmister-runtime.a' "$mutated"

# Machine instructions in executable sections (for instance x86-64 PLT RIP-relative
# displacements encoding ASCII bytes like "%~v2") must not trigger the string guard,
# while .rodata historic "v2" literals must still fail.
mutated=$(production_fixture plt-text-v2)
cat >"$mutated/plt_text.cpp" <<'EOF'
extern "C" void plt_offset_bytes() { asm volatile(".byte 0xff, 0x25, 0x7e, 0x76, 0x32, 0x00"); }
EOF
${CXX:-c++} -c "$mutated/plt_text.cpp" -o "$mutated/build/plt_text.o"
ar r "$mutated/build/libmister-runtime.a" "$mutated/build/plt_text.o"
expect_guard_failure 'archive members do not exactly match the production source manifest' "$mutated"

mutated=$(production_fixture rodata-v2)
printf 'const char* HistoricLabel() { return "legacy v2"; }\n' >"$mutated/rodata_v2.cpp"
${CXX:-c++} -c "$mutated/rodata_v2.cpp" -o "$mutated/build/rodata_v2.o"
ar r "$mutated/build/libmister-runtime.a" "$mutated/build/rodata_v2.o"
expect_guard_failure 'historic name remains in production output: build/libmister-runtime.a' "$mutated"

for member in video_recipe.o video.o i2c.o input.o linux_input.o media_data.o de25_pr_control.o de25_core_driver.o de25_fpga_manager.o de25_menu.o json.o; do
	mutated=$(production_fixture "missing-${member%.o}")
	ar d "$mutated/build/libmister-runtime.a" "$member"
	expect_guard_failure \
		'archive members do not exactly match the production source manifest' \
		"$mutated"
done

mutated=$(production_fixture fake-i2c)
printf '%s\n' 'namespace mister_test { void FakeI2c() {} }' \
	>"$mutated/src/native/linux/fake_i2c.cpp"
${CXX:-c++} -c "$mutated/src/native/linux/fake_i2c.cpp" \
	-o "$mutated/build/src/native/linux/i2c.o"
ar r "$mutated/build/libmister-runtime.a" \
	"$mutated/build/src/native/linux/i2c.o"
expect_guard_failure 'archive contains fake hardware or profile symbols' "$mutated"

mutated=$(production_fixture main-video)
printf '%s\n' 'void video_mode_adjust(bool) {}' \
	>"$mutated/src/native/main_video.cpp"
${CXX:-c++} -c "$mutated/src/native/main_video.cpp" \
	-o "$mutated/build/src/native/video.o"
ar r "$mutated/build/libmister-runtime.a" "$mutated/build/src/native/video.o"
expect_guard_failure 'archive contains Main mutation authority' "$mutated"

mutated=$(production_fixture external-libi2c)
printf '%s\n' 'extern "C" int i2c_smbus_read_byte_data(int) { return 0; }' \
	>"$mutated/libi2c.cpp"
${CXX:-c++} -c "$mutated/libi2c.cpp" -o "$mutated/libi2c.o"
${AR:-ar} rcs "$mutated/libi2c.a" "$mutated/libi2c.o"
[[ -f "$mutated/libi2c.a" ]] || {
	echo "external-libi2c fixture must use a portable static archive" >&2
	exit 1
}
printf '%s\n' 'extern "C" int i2c_smbus_read_byte_data(int); int main() { return i2c_smbus_read_byte_data(0); }' \
	>"$mutated/daemon.cpp"
${CXX:-c++} "$mutated/daemon.cpp" "$mutated/libi2c.a" \
	-o "$mutated/build/mister-runtime"
expect_guard_failure 'executable links external libi2c' "$mutated"

echo "active_tree_test: passed"
