"""Plan software CI from a merge-base diff; never claim FPGA builds or kit acceptance."""
import argparse
from functools import lru_cache
import json
from pathlib import Path
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]

try:
    from scripts.hil_plan import GO_SOURCE_SUFFIXES
except ImportError:
    from hil_plan import GO_SOURCE_SUFFIXES

try:
    from scripts.test_policy import de25_combined_proof_captures, DE25_BOARD_DEFINITION, DE25_DDR_PROBE_DEFINITION, DE25_SCANOUT_DEFINITION, DE25_COMPUTER_DEFINITION, DE25_RAMTEST_DEFINITION, DE25_PR_CONTROL_DEFINITION, NATIVE_COMPUTER_CONTRACT_INPUTS, select_test_modes, validate_test_modes
except ImportError:
    from test_policy import de25_combined_proof_captures, DE25_BOARD_DEFINITION, DE25_DDR_PROBE_DEFINITION, DE25_SCANOUT_DEFINITION, DE25_COMPUTER_DEFINITION, DE25_RAMTEST_DEFINITION, DE25_PR_CONTROL_DEFINITION, NATIVE_COMPUTER_CONTRACT_INPUTS, select_test_modes, validate_test_modes

# Logical module names survive the monorepo move; update only these roots.
MODULE_ROOTS = {'host': 'sources/FogCast', 'runtime': 'sources/libmister-runtime',
                'contracts': 'sources/mister-packages', 'fpga': 'sources/misteross'}
LANES = ('parent', 'host', 'runtime', 'contracts', 'fpga', 'fesos')
FESOS_CI_ROOTS = (
    'platform/embedded/fesos',
    'platform/embedded/nano',
    'platform/embedded/runtime',
    'sources/misteross/expansion',
    'sources/libmister-runtime/include',
    'sources/libmister-runtime/src/native',
    'sources/libmister-runtime/third_party/toml11',
    'sources/libmister-runtime/third_party/tinysoundfont',
)
FESOS_CI_INPUTS = frozenset({
    'platform/embedded/experiment.py',
    'scripts/ci_tamago.sh',
    'scripts/fesos_ci.py',
    'tests/test_fesos_ci.py',
    'sources/FogCast/go.mod',
    'sources/FogCast/go.sum',
    'sources/FogCast/appliance/go.mod',
    'sources/FogCast/appliance/go.sum',
    'sources/misteross/scripts/core_package.py',
    'sources/misteross/scripts/rfc3986_validator.py',
    'sources/libmister-runtime/src/daemon/json.hpp',
    'sources/libmister-runtime/src/runtime.cpp',
})
FOGCAST_MODULE_PREFIX = 'github.com/fes-system/fes/sources/software'
_GO_KEYWORDS = frozenset({
    'break', 'default', 'func', 'interface', 'select', 'case', 'defer', 'go',
    'map', 'struct', 'chan', 'else', 'goto', 'package', 'switch', 'const',
    'fallthrough', 'if', 'range', 'type', 'continue', 'for', 'import', 'return', 'var',
})


def _unquote_go_string(literal, quote='"'):
    """Unquote one interpreted Go string or rune literal."""
    if len(literal) < 2 or literal[0] != quote or literal[-1] != quote:
        raise ValueError('invalid Go literal')
    result = []
    index = 1
    end = len(literal) - 1
    simple = {'a': '\a', 'b': '\b', 'f': '\f', 'n': '\n', 'r': '\r',
              't': '\t', 'v': '\v', '\\': '\\', '"': '"', "'": "'"}
    while index < end:
        char = literal[index]
        if char != '\\':
            if char == '\n' or 0xD800 <= ord(char) <= 0xDFFF:
                raise ValueError('invalid character in Go literal')
            result.append(char)
            index += 1
            continue

        index += 1
        if index >= end:
            raise ValueError('incomplete Go escape')
        escape = literal[index]
        if escape in simple:
            result.append(simple[escape])
            index += 1
            continue
        if escape in '01234567':
            digits = literal[index:index + 3]
            if len(digits) != 3 or any(digit not in '01234567' for digit in digits):
                raise ValueError('invalid Go octal escape')
            value = int(digits, 8)
            if value > 0xff:
                raise ValueError('Go octal escape is out of range')
            result.append(chr(value))
            index += 3
            continue
        if escape in 'xuU':
            width = {'x': 2, 'u': 4, 'U': 8}.get(escape)
            if width is None:
                raise ValueError('invalid Go escape')
            digits = literal[index + 1:index + 1 + width]
            if len(digits) != width or any(digit not in '0123456789abcdefABCDEF' for digit in digits):
                raise ValueError('invalid Go hexadecimal escape')
            value = int(digits, 16)
            if escape != 'x' and (value > 0x10ffff or 0xd800 <= value <= 0xdfff):
                raise ValueError('invalid Unicode code point in Go escape')
            result.append(chr(value))
            index += width + 1
            continue
        raise ValueError('unknown Go escape')
    return ''.join(result)


def _go_tokens(source):
    """Return Go lexical tokens, or None when a literal/comment is malformed."""
    tokens = []
    index = 0
    line = 1
    while index < len(source):
        char = source[index]
        if char in ' \t\r\n':
            if char == '\n':
                line += 1
            index += 1
            continue
        if source.startswith('//', index):
            end = source.find('\n', index)
            if end < 0:
                break
            index = end
            continue
        if source.startswith('/*', index):
            end = source.find('*/', index + 2)
            if end < 0:
                return None
            line += source[index:end + 2].count('\n')
            index = end + 2
            continue

        start = index
        start_line = line
        if char == '`':
            end = source.find('`', index + 1)
            if end < 0:
                return None
            literal = source[index:end + 1]
            value = literal[1:-1].replace('\r', '')
            line += literal.count('\n')
            tokens.append(('string', value, start_line, line))
            index = end + 1
            continue
        if char in ('"', "'"):
            index += 1
            escaped = False
            while index < len(source):
                current = source[index]
                if current == '\n':
                    return None
                if escaped:
                    escaped = False
                    index += 1
                    continue
                if current == '\\':
                    escaped = True
                    index += 1
                    continue
                if current == char:
                    break
                index += 1
            if index >= len(source):
                return None
            literal = source[start:index + 1]
            try:
                value = _unquote_go_string(literal, char)
            except ValueError:
                return None
            if char == "'":
                if len(value) != 1:
                    return None
                tokens.append(('other', '', start_line, start_line))
            else:
                tokens.append(('string', value, start_line, start_line))
            index += 1
            continue
        if char == '_' or char.isalpha():
            index += 1
            while index < len(source) and (
                    source[index] == '_' or source[index].isalpha() or source[index].isdecimal()):
                index += 1
            tokens.append(('ident', source[start:index], start_line, start_line))
            continue
        tokens.append(('punct', char, start_line, start_line))
        index += 1
    return tokens


def _parse_go_imports(source):
    """Parse import declarations and return paths, or None if they are ambiguous."""
    tokens = _go_tokens(source)
    if tokens is None:
        return None

    def parse_spec(index):
        if index >= len(tokens):
            return None
        token = tokens[index]
        if token[0] == 'string':
            return token[1], index + 1, token
        if ((token[0] == 'ident' and token[1] not in _GO_KEYWORDS) or
                token[:2] == ('punct', '.')):
            alias = token
            index += 1
            if index >= len(tokens) or tokens[index][0] != 'string':
                return None
            path = tokens[index]
            if path[2] != alias[3]:
                return None
            return path[1], index + 1, path
        return None

    imports = []
    index = 0
    while index < len(tokens):
        if tokens[index][:2] != ('ident', 'import'):
            index += 1
            continue
        index += 1
        if index < len(tokens) and tokens[index][:2] == ('punct', '('):
            index += 1
            while True:
                if index >= len(tokens):
                    return None
                if tokens[index][:2] == ('punct', ')'):
                    close = tokens[index]
                    index += 1
                    break
                spec = parse_spec(index)
                if spec is None:
                    return None
                path, index, path_token = spec
                imports.append(path)
                if index < len(tokens) and tokens[index][:2] == ('punct', ';'):
                    index += 1
                    continue
                if index < len(tokens) and tokens[index][:2] == ('punct', ')'):
                    continue
                if index < len(tokens) and tokens[index][2] > path_token[3]:
                    continue
                return None
            if index < len(tokens):
                if tokens[index][:2] == ('punct', ';'):
                    index += 1
                elif tokens[index][2] <= close[3]:
                    return None
            continue

        spec = parse_spec(index)
        if spec is None:
            return None
        path, index, path_token = spec
        imports.append(path)
        if index < len(tokens) and tokens[index][:2] == ('punct', ';'):
            index += 1
        elif index < len(tokens) and tokens[index][2] <= path_token[3]:
            return None
    return tuple(imports)


def _rel_dir(path, base):
    rel = path.relative_to(base).as_posix()
    return '' if rel == '.' else rel


@lru_cache(maxsize=1)
def fesos_fogcast_packages(root=ROOT):
    """Return (imported_pkgs, known_pkgs) under sources/FogCast, or None on error."""
    fesos_dir = root / 'platform/embedded/fesos'
    fg_root = root / 'sources/FogCast'
    embedded_host = fg_root / 'cmd/fogcast-embedded-host'
    if not fesos_dir.is_dir() or not embedded_host.is_dir():
        return None
    known_pkgs = set()
    for go_file in fg_root.rglob('*.go'):
        rel_dir = go_file.parent.relative_to(fg_root)
        if 'testdata' in rel_dir.parts:
            continue
        known_pkgs.add('' if rel_dir.as_posix() == '.' else rel_dir.as_posix())
    if not known_pkgs:
        return None

    queue = {'cmd/fogcast-embedded-host'}

    def add_imports(src):
        try:
            text = src.read_text(encoding='utf-8')
        except (OSError, UnicodeError):
            return False
        imports = _parse_go_imports(text)
        if imports is None:
            return False
        for imp in imports:
            if imp == FOGCAST_MODULE_PREFIX:
                queue.add('')
            elif imp.startswith(FOGCAST_MODULE_PREFIX + '/'):
                rel = imp[len(FOGCAST_MODULE_PREFIX) + 1:]
                if not rel or any(part in ('', '.', '..') for part in rel.split('/')):
                    return False
                queue.add(rel)
        return True

    for src in fesos_dir.rglob('*.go'):
        if not add_imports(src):
            return None
    for src in embedded_host.glob('*.go'):
        if src.name.endswith('_test.go'):
            continue
        if not add_imports(src):
            return None

    imported = set()
    while queue:
        pkg = queue.pop()
        if pkg in imported:
            continue
        imported.add(pkg)
        pkg_dir = fg_root / pkg if pkg else fg_root
        if not pkg_dir.is_dir():
            continue
        for src in pkg_dir.glob('*.go'):
            if src.name.endswith('_test.go'):
                continue
            if not add_imports(src):
                return None
    return frozenset(imported), frozenset(known_pkgs)


def fesos_fogcast_input(path):
    """True if a sources/FogCast path reaches TamaGo or fogcast-embedded-host, failing closed."""
    if path == 'sources/FogCast':
        return True
    if not path.startswith('sources/FogCast/'):
        return False
    rel = path.removeprefix('sources/FogCast/')
    parts = Path(rel).parts
    if not rel or '..' in parts or Path(rel).as_posix() != rel:
        return True
    closure = fesos_fogcast_packages()
    if closure is None:
        return True
    imported_pkgs, known_pkgs = closure
    parent = _rel_dir(Path(rel).parent, Path('.'))
    if rel.endswith('_test.go') and 'testdata' not in parts and parent in known_pkgs:
        return False
    cur = Path(rel).parent
    while True:
        cur_rel = _rel_dir(cur, Path('.'))
        if cur_rel in known_pkgs:
            return cur_rel in imported_pkgs
        if cur == cur.parent:
            return True
        cur = cur.parent


def fesos_input(path):
    """True when path is in the TamaGo CI runner or local Go/Python dependency closure."""
    return (any(path == root or path.startswith(root + '/') for root in FESOS_CI_ROOTS) or
            path in FESOS_CI_INPUTS or
            fesos_fogcast_input(path))
# Simulation-only families use the simulation planner rather than the generic
# build_fes_* package producer classifier.
CORES = ('application', 'pong', 'zx81', 'coleco', 'sg1000', 'sms', 'apple2', 'c64', 'menu', 'z80', 'm68000', 'atari-st', 'ramtest', 'riscv', 'pcxt',
         'pc286', 'pc386', 'pcp5', 'de25-x87', 'de25-ramtest', 'de25-clktest', 'clock', 'sh4', 'sdram',
         'de25-combined', 'm68070', 'm68020', 'm68882', 'arm', 'cdi')
# Simulations with runtime inputs: a runtime change selects them without the
# fpga lane, whose producer suites it does not need.
RUNTIME_SIMULATION_CORES = frozenset({'de25-combined'})
SIMULATION_ONLY_CORES = frozenset({'application', 'z80', 'm68000', 'pc286', 'pc386', 'pcp5', 'de25-x87', 'de25-ramtest', 'de25-clktest', 'clock', 'sh4', 'sdram',
                                   'de25-combined', 'm68070', 'm68020', 'm68882', 'arm', 'cdi'})
# The bench of the DE25 combined ZX81 client proof and the ZX81's own RTL. The
# nightly covers the shared Z80 it also compiles.
DE25_COMBINED_PROOF_ROOTS = tuple('sources/misteross/' + root for root in (
    'boards/de25nano/link-proof/', 'boards/de25nano/zx81-hps/', 'cores/fes-zx81/rtl/'))
EXPANSION_ROOT = 'sources/misteross/expansion'
EMBEDDED_CONTROL_INPUTS = frozenset({
    'sources/mister-packages/packages/fabric/fes_fabric_embedded_control.yaml',
    'sources/mister-packages/testdata/oracles/fes-embedded-control.json',
    'sources/misteross/cores/fes-common/generated/fes_embedded_control.vh',
    'sources/misteross/cores/fes-common/rtl/fes_embedded_control.sv',
})
EMBEDDED_BRIDGE_INPUTS = frozenset({
    'sources/mister-packages/packages/fabric/fes_fabric_embedded_mac.yaml',
    'sources/mister-packages/testdata/oracles/fes-embedded-mac.json',
    'sources/mister-packages/packages/fabric/fes_fabric_embedded_bridges.yaml',
    'sources/mister-packages/testdata/oracles/fes-embedded-bridges.json',
    'sources/mister-packages/packages/fabric/fes_fabric_embedded_sd.yaml',
    'sources/mister-packages/packages/fabric/fes_fabric_embedded_usb.yaml',
    'sources/mister-packages/testdata/oracles/fes-embedded-usb.json',
    'sources/mister-packages/testdata/oracles/fes-embedded-sd.json',
})
EMBEDDED_ROM_INPUTS = frozenset({
    'sources/mister-packages/packages/fabric/fes_fabric_embedded_rom.yaml',
    'platform/embedded/firmware/generated/fes_embedded_rom.h',
    'platform/embedded/firmware/nano_rom.c',
    'platform/embedded/firmware/nano_rom.h',
    'platform/embedded/firmware/nano_rom_platform.inc',
    'platform/embedded/firmware/nano_program.c',
    'platform/embedded/firmware/nano_program.h',
    'platform/embedded/firmware/nano_cold_platform.c',
    'platform/embedded/firmware/nano_computer_control.inc',
    'platform/embedded/firmware/nano_bridge_platform.h',
    'platform/embedded/firmware/prepare_nano_owned.py',
})
EMBEDDED_TAPE_INPUTS = frozenset({
    'sources/mister-packages/packages/fabric/fes_fabric_embedded_tape.yaml',
    'platform/embedded/firmware/generated/fes_embedded_tape.h',
    'platform/embedded/fesos/embeddedcontrol/generated/fes_embedded_tape.go',
})


def embedded_control_input(path):
    return (path in EMBEDDED_CONTROL_INPUTS or path in EMBEDDED_BRIDGE_INPUTS or
            path in EMBEDDED_ROM_INPUTS or path in EMBEDDED_TAPE_INPUTS or
            path.startswith('platform/embedded/firmware/'))


def native_computer_input(path):
    return (path.startswith('platform/embedded/fesos/computer/') or path in NATIVE_COMPUTER_CONTRACT_INPUTS)


def native_sd_input(path):
    return (path in EMBEDDED_BRIDGE_INPUTS or
            path.startswith(('platform/embedded/fesos/sdcontrol/',
                             'platform/embedded/fesos/packagestore/',
                             'platform/embedded/fesos/cmd/sdpackages/',
                             'platform/embedded/fesos/cmd/sdwrite/',
                             'platform/embedded/fesos/cmd/sdfile/',
                             'platform/embedded/fesos/fatcheck/',
                             'platform/embedded/fesos/storagepolicy/',
                             'platform/embedded/fesos/ext4/',
                             'platform/embedded/fesos/fat/',
                             'platform/embedded/fesos/sdhci/')) or
            path in ('platform/embedded/firmware/nano_sd.h',
                     'platform/embedded/firmware/nano_sd.c',
                     'platform/embedded/firmware/nano_owned_sip.inc',
                     'platform/embedded/firmware/nano_bridges.c',
                     'platform/embedded/firmware/nano_bridges.h',
                     'platform/embedded/firmware/tests/nano_sd_rpc.c',
                     'platform/embedded/firmware/tests/nano_sd_test.c',
                     'platform/embedded/fesos/embeddedcontrol/generated/fes_embedded_sd.go'))


def embedded_producer_input(path):
    return path.startswith('sources/misteross/prototypes/embedded_control/')


def embedded_board_control_input(path):
    return path.startswith('sources/misteross/prototypes/de25_board_control/')


def embedded_board_control_check_input(path):
    return (embedded_board_control_input(path) or path in EMBEDDED_CONTROL_INPUTS or
            path in EMBEDDED_ROM_INPUTS or
            path in ('platform/embedded/fesos/nativefabric/producer_integration_test.go',
                     'platform/embedded/fesos/embeddedcontrol/control.go',
                     'platform/embedded/fesos/embeddedcontrol/generated/fes_embedded_control.go'))


def embedded_menu_input(path):
    return (path.startswith('platform/embedded/fesos/scanout/menu') and path.endswith('.go')) or path in EMBEDDED_CONTROL_INPUTS or path in (
        'sources/misteross/prototypes/embedded_control/fes_embedded_menu_scanout.sv',
        'sources/misteross/prototypes/embedded_control/fes_embedded_menu_control.sv',
        'sources/misteross/prototypes/embedded_control/menu_bench.hpp',
        'sources/misteross/prototypes/embedded_control/menu_rpc.cpp',
        'sources/misteross/prototypes/embedded_control/embedded_menu_top.sv',
        'sources/misteross/prototypes/embedded_control/menu_probe.cpp',
        'sources/misteross/prototypes/embedded_control/verify_menu.py',
        'sources/misteross/prototypes/embedded_control/verify_window.py',
        'sources/misteross/prototypes/embedded_control/producer.py',
        'sources/misteross/prototypes/de25_board_control/fes_de25_read_width.sv',
        'sources/misteross/cores/fes-menu/rtl/fes_menu_video.v',
        'sources/misteross/cores/fes-menu/rtl/fes_menu_reader.v',
        'platform/embedded/fesos/scanout/surface.go',
        'platform/embedded/fesos/scanout/testdata/frame/main.go')


def embedded_producer_check_input(path):
    return (embedded_control_input(path) or embedded_producer_input(path) or
            path in ('platform/embedded/fesos/nativefabric/binding.go',
                     'platform/embedded/fesos/scanout/surface.go',
                     'platform/embedded/fesos/scanout/testdata/frame/main.go',
                     'platform/embedded/fesos/nativefabric/binding_test.go',
                     'platform/embedded/fesos/nativefabric/endpoint.go',
                     'platform/embedded/fesos/nativefabric/endpoint_test.go',
                     'platform/embedded/fesos/nativefabric/producer_integration_test.go',
                     'platform/embedded/fesos/nativefabric/verify_producer.py',
                     'platform/embedded/fesos/fabricmodel/model.go',
                     'platform/embedded/fesos/embeddedcontrol/control.go',
                     'platform/embedded/fesos/embeddedcontrol/generated/fes_embedded_control.go',
                     'sources/misteross/scripts/export_core_package.py',
                     'sources/misteross/scripts/core_package.py',
                     'sources/misteross/scripts/compiler_read_audit.py',
                     'sources/misteross/scripts/source_repository.py',
                     'sources/misteross/scripts/rfc3986_validator.py'))


def native_fabric_input(path):
    return (embedded_control_input(path) or
            path.startswith(('platform/embedded/fesos/embeddedcontrol/',
                             'platform/embedded/fesos/board/arm64map/',
                             'platform/embedded/fesos/board/de25nano/',
                             'platform/embedded/fesos/nativefabric/',
                             'platform/embedded/fesos/storagepolicy/',
                             'platform/embedded/fesos/ext4/',
                             'platform/embedded/fesos/packagestore/',
                             'platform/embedded/fesos/usbcontrol/',
                             'platform/embedded/fesos/nativefabriccheck/',
                             'platform/embedded/fesos/fabricmodel/',
                             'platform/embedded/fesos/framefixture/',
                             'platform/embedded/fesos/modelbackend/',
                             'platform/embedded/fesos/runtimeadmission/',
                             'sources/mister-packages/internal/emitgo/')) or
            path in ('sources/mister-packages/cmd/mister-packages/main.go',
                     'platform/embedded/fesos/cmd/fabric/main.go'))


def native_compatibility_input(path):
    if path.startswith(('platform/embedded/fesos/runtimeadmission/',
                        'platform/embedded/fesos/admissioncheck/',
                        'sources/FogCast/corepackage/')):
        return path.endswith('.go')
    return path in (
        'platform/embedded/runtime/verify_compatibility.py',
        'platform/embedded/runtime/admission_oracle.cpp',
        'platform/embedded/fesos/admission_fixtures.py',
        'platform/embedded/fesos/cmd/admission/main.go',
        'platform/embedded/fesos/computer/generated/fes_computer.go',
        'sources/libmister-runtime/src/native/core_package.cpp',
        'sources/libmister-runtime/src/native/core_package.hpp',
        'sources/mister-packages/packages/programming/de10_nano.yaml',
        'sources/mister-packages/packages/programming/de25_embedded.yaml',
        'platform/embedded/fesos/board/de25nano/generated/programming.go',
        *('sources/mister-packages/packages/abi/fes_' + name + '.yaml'
          for name in ('simple_game', 'simple_computer', 'application', 'computer')),
    )
# Parent-owned orchestration, test and assembly roots contain no component
# sources, so their changes select only the parent lane. Matching is the exact
# directory or directory + '/', keeping siblings like scripts-other unknown.
PARENT_ROOTS = ('scripts', 'tests', 'image', 'platform', 'profiles', 'containers')
# Actual simulation infrastructure changes exercise every simulation. Planner
# regressions and software runners are software: they do not change RTL.
CI_BROAD_INPUTS = frozenset({
    'scripts/ci_simulations.py', 'scripts/ci_verilator.sh',
})
SOFTWARE_CI_INPUTS = frozenset({
    'Makefile', '.github/workflows/check.yml', '.github/workflows/nightly.yml',
    '.github/workflows/long-simulations.yml',
    'scripts/test_changed.py',
    'scripts/test_policy.py',
})


# Keep this software suite shared with test_changed. A producer edit validates
# package/provenance behavior without recompiling unchanged RTL. The whole
# misteross unittest suite runs (about two minutes); tool-dependent cases skip.
FPGA_SOFTWARE_TESTS = ('test_*.py',)
FPGA_PRODUCER_HELPERS = {
    'bootstrap.sh', 'audit_fes_pcxt_cdc.py', 'quartus_fes_pcxt.py', 'build_fes_pcxt_quartus.py', 'pcxt_quartus_mailbox.py', 'pcxt_quartus_audio.py',
    'audit_fes_pcxt_hps_i2c.py', 'characterize_fes_pcxt_hps_i2c.py', 'screen_fes_pcxt_uncertainty.py',
    'synth_fes_native_video.py', 'synth_fes_pcxt.py', 'build_fes_pcxt.py', 'build_fes_coleco_socket_v2.py',
    'build_video_part.py', 'video_parts.py', 'native_video_parts.py', 'native_video_clock.py',
    'rom_map.py', 'rom_map_oracle.py',
    'fes_build_common.py', 'fes_de10nano_evidence.py', 'compiler_read_audit.py',
    'source_repository.py', 'source_provenance.py', 'functional_execution.py',
    'input_identity.py', 'source_closure.py', 'source_closures.json', 'build_fes_menu_package.py',
    'toolchain_cache_maintenance.py',
    'core_package.py', 'export_core_package.py', 'search_placer_qor.py', 'pnr_recipe.py',
}
# Directory ownership includes cross-core consumers: RISC-V imports Pong
# board models/constraints/PLL; SG-1000 and SMS still include Coleco generated headers.
# Shared implementation has moved into fes-common, but those edges remain.
COLECO_CONSUMERS = ('coleco', 'sg1000', 'sms')
CORE_DIRECTORIES = {
    'fes-pong': ('pong', 'riscv'), 'pong': ('pong',),
    'fes-zx81': ('zx81',), 'fes-coleco': COLECO_CONSUMERS,
    'fes-menu': ('menu',), 'fes-sg1000': ('sg1000',), 'fes-sms': ('sms',), 'fes-apple2': ('apple2',),
    'fes-c64': ('c64',), 'fes-atari-st': ('atari-st',),
    'fes-ramtest': ('ramtest',), 'fes-riscv': ('riscv',), 'fes-pcxt': ('pcxt',), 'fes-pc386': ('pc386',),
    'fes-pc286': ('pc286',), 'fes-pcp5': ('pcp5',), 'fes-cdi': ('cdi',),
}
# The shared session-display plane reuses these MENU scanout units and DDR model.
# Other MENU implementation files remain owned solely by the idle core.
MENU_SESSION_INPUTS = frozenset({
    'rtl/fes_menu_reader.v', 'rtl/fes_menu_control.v', 'rtl/fes_menu_video.v',
    'sim/ddr_model.v',
})
# ST reuses existing board clock and rate-0 SDRAM implementations (its PSG is
# the shared AY engine in fes-common rtl/ay).
ATARI_ST_SHARED_INPUTS = frozenset({
    'cores/fes-c64/rtl/c64_system_pll.v',
    'cores/fes-ramtest/rtl/sdram_addon_port.v',
})
SHARED_RTL = {
    'coleco_native_video.v': ('coleco',),
    'fes_native_cdc.v': ('coleco',),
    'fes_native_video.v': ('coleco',),
    'fes_native_video_cart.v': ('coleco',),
    'coleco_vdp.sv': COLECO_CONSUMERS,
    'coleco_dpram.v': COLECO_CONSUMERS,
    'coleco_video_dpram.v': (*COLECO_CONSUMERS, 'pcxt'),
    'coleco_video_720p.v': COLECO_CONSUMERS,
    'fes_computer_gp.v': COLECO_CONSUMERS,
    'fes_application_gp.v': ('application', 'coleco', 'sg1000', 'menu', 'ramtest', 'riscv'),
    'fes_video_720p.v': ('pong', 'ramtest', 'riscv'),
    'fes_audio_i2s.v': ('application', 'menu', 'zx81', 'coleco', 'sg1000', 'sms', 'apple2', 'c64', 'atari-st', 'pc286', 'pc386', 'pcxt'),
    'fes_audio_pll.v': ('menu', 'pcxt', 'pc286'),
    'fes_audio_output.v': ('application', 'menu', 'zx81', 'coleco', 'sg1000', 'sms', 'apple2', 'c64', 'atari-st', 'pc286', 'pc386', 'pcxt'),
    'fes_audio_capture_fifo.v': ('application',),
    'fes_menu_audio_fifo.v': ('application', 'menu'),
    'fes_sn76489.sv': ('coleco', 'sg1000'),
    'fes_z80_ce.sv': COLECO_CONSUMERS,
    'fes_machine_model.sv': ('zx81', 'c64', 'pc386'),
    'fes_computer_mailbox.v': ('apple2', 'c64', 'atari-st', 'zx81', 'pc286', 'pc386', 'pcp5', 'pcxt'),
    'fes_video_part_direct.v': ('coleco', 'atari-st', 'pcxt'),
    'fes_video_part_scanlines.v': ('coleco', 'atari-st', 'pcxt'),
    'fes_display_plane.v': ('zx81', 'c64', 'coleco', 'pc286', 'pc386', 'pcp5'),
    'fes_dma8237.sv': ('pcxt', 'pc386', 'pcp5'),
    'fes_display_cdc.v': ('zx81', 'c64', 'coleco', 'pc286', 'pc386', 'pcp5', 'cdi'),
}
# Apple II socket generator and card producer regenerate or build its RTL.
APPLE2_SCRIPTS = frozenset({'apple2_slots.py', 'build_apple2_slot_card.py'})
C64_SCRIPTS = frozenset({'c64_slots.py', 'build_c64_slot_card.py'})
ATARI_ST_SCRIPTS = frozenset({'atari_st_slot.py', 'build_atari_st_slot_card.py',
                             'fetch_atari_st_emutos.py'})
# These i386 audit, oracle, corpus, RTL-check and timing helpers use the
# existing FPGA software classification. The pc386 CPU profile reporter is
# classified separately below because its machine simulation consumes the report.
I386_SCRIPTS = frozenset({'audit_fes_i386_case.py', 'fes_i386_oracle.py', 'test_fes_i386_vectors.py', 'test_fes_i386_test386.py',
                          'test_fes_i386_frontend.py', 'test_fes_i386_lockstep.py', 'test_fes_i386_governor.py',
                          'test_fes_i386_latency.py', 'benchmark_fes_i386.py', 'quartus_fes_i386.py', 'quartus_x87_spike.py',
                          'fes_i386_ucode.py', 'i386_verilator.py',
                          'fes_i486_oracle.py', 'fes_i486_cases.py', 'test_fes_i486_lockstep.py'})


def fpga_cores(path):
    """Bounded source-family closure; unclassified graph inputs fail broad.

    These are consumer rules, not an inventory of source files. New files in a
    known core family inherit its consumers; new shared units, families, build
    graph files and toolchain configuration select every existing family.
    tests/test_affected.py checks current literal source/include references in
    simulation/producer recipes. Dynamically constructed or relative cross-family
    references require explicit review and corresponding rule/test updates.
    """
    relative = Path(path).relative_to(MODULE_ROOTS['fpga'])
    parts = relative.parts
    if parts[:2] == ('firmware', 'c64'):
        return ('c64',), 'C64 catalog firmware'
    if relative.as_posix() == 'tools/identity.py':
        return (), 'read-only build record report; no compiler or RTL consumer'
    if relative.as_posix() == 'tools/audit_video_part_reads.py':
        return (), 'standalone video-part read observer; no RTL consumer'
    if relative.as_posix() == 'tools/source_view.py':
        return (), 'standalone diagnostic source view; no producer or RTL consumer'
    if path in EMBEDDED_CONTROL_INPUTS or embedded_producer_input(path) or embedded_board_control_input(path):
        return (), 'standalone embedded-control endpoint; no shipped core consumer'
    if len(parts) >= 3 and parts[:2] == ('boards', 'de25nano') and '..' not in parts:
        if parts[2:4] == ('ramtest_managed', 'model_clocks.py'):
            return ('de25-ramtest', 'sdram'), 'DE25 RAM tester model clocks, which the SDRAM bench also reads'
        if parts[2] == 'ramtest_managed' or (parts[2] == 'ramtest' and len(parts) >= 4 and
                (parts[3] == 'managed' or parts[3] == 'scan.v')):
            return ('de25-ramtest',), 'DE25 managed SDRAM tester'
        if parts[2:4] == ('ramtest', 'sdram.v'):
            return ('de25-ramtest', 'atari-st', 'pcxt'), 'shared DE25 board SDRAM controller'
        if parts[2:4] == ('producers', 'build_ramtest_package.py'):
            return ('de25-ramtest',), 'DE25 managed RAM tester producer'
        if parts[2] == 'pcp5':
            return ('pcp5',), 'DE25 Pentium-class core diagnostics'
        if parts[2] == 'dreamcast':
            return ('sh4',), 'DE25 Dreamcast SH-4 and Holly simulation'
        if parts[2] == 'x87':
            return ('de25-x87',), 'standalone DE25 x87 arithmetic simulation'
        if parts[2] == 'clktest':
            return ('de25-clktest',), 'DE25 fractional-clock synthesis diagnostic'
        if parts[2] == 'hdmi_pr_shell':
            return ('zx81', 'pc386'), 'DE25 persistent HDMI+PR shell and core personas'
        if len(parts) >= 4 and parts[2] == 'producers':
            name = parts[3]
            if name in ('build_menu_package.py', 'core_package.py', 'export_core_package.py'):
                return ('menu', 'zx81', 'atari-st', 'c64', 'pcxt', 'pc386', 'pcp5', 'de25-ramtest', 'sh4'), 'DE25 package producer and format implementation'
            if name == 'build_zx81_package.py':
                return ('zx81',), 'DE25 ZX81 package producer'
            if name == 'review_audio_clocks.py':
                return ('zx81', 'atari-st', 'c64', 'pcxt', 'pc386', 'pcp5', 'de25-ramtest'), 'DE25 qualified audio clock review'
            if name == 'build_machine_package.py':
                return ('atari-st', 'c64', 'pcxt', 'pc386', 'pcp5', 'de25-ramtest'), 'DE25 standard machine package producer'
            if name == 'build_pcxt_package.py':
                return ('pcxt',), 'DE25 PC/XT package producer'
            if name == 'build_atari_st_package.py':
                return ('atari-st',), 'DE25 Atari ST package producer'
            if name == 'build_c64_package.py':
                return ('c64',), 'DE25 C64 package producer'
            if name == 'build_pc386_package.py':
                return ('pc386',), 'DE25 pc386 package producer'
            if name == 'build_cdi_package.py':
                return ('cdi',), 'DE25 CD-i package producer'
            if name in ('build_hdmi_pr_shell_package.py', 'build_hdmi_pr_shell_release.py',
                        'build_hdmi_pr_persona_package.py'):
                return ('zx81', 'pc386'), 'DE25 persistent HDMI+PR shell and core persona producer'
        if len(parts) >= 4 and parts[2] == 'package':
            return ('menu', 'zx81', 'atari-st', 'c64', 'pcxt', 'pc386', 'pcp5', 'de25-ramtest', 'sh4'), 'DE25 package format implementation'
        if len(parts) >= 4 and parts[3] == 'hdmi_pr_persona':
            # A family's HDMI+PR persona (ADR 0013); the shell producer suites stage it.
            # A family that has left fes (or never lived here) owns no core here.
            owner = DE25_BOARD_OWNERS.get(parts[2])
            return ((owner,) if owner else ()) + ('zx81', 'pc386'), 'DE25 family HDMI+PR shell persona'
        if parts[2] == 'atari-st':
            # The PC/XT takes the ST's SDRAM clock and transport derivations.
            if parts[3:] == ('derive.py',):
                return ('atari-st', 'pcxt'), 'DE25 Atari ST derivations, shared with the PC/XT'
            return ('atari-st',), 'DE25 Atari ST integration and its derivations'
        if parts[2] == 'c64':
            return ('c64',), 'DE25 C64 integration and its derivations'
        if parts[2] == 'pcxt':
            return ('pcxt',), 'DE25 PC/XT integration and its derivations'
        if parts[2] == 'cdi':
            return ('cdi',), 'DE25 CD-i shell and its simulation'
        if parts[2] == 'pc386':
            # The CD-i shell reads its disc through pc386's window and its derived guard.
            if parts[3:] in (('fes_de25_hps_window.v',), ('fes_de25_window_arbiter.v',),
                             ('fes_de25_window_unpack.v',), ('derive.py',)):
                return ('pc386', 'pcp5', 'cdi'), 'DE25 AT window and guard derivation, shared with the CD-i shell'
            if (relative.suffix in ('.v', '.sv', '.vh', '.svh')
                    or parts[3:] in (('derive.py',), ('sim.py',), ('build.py',))):
                return ('pc386', 'pcp5'), 'DE25 AT motherboard shared with the Pentium diagnostic'
            return ('pc386',), 'DE25 pc386 integration and its derivations'
        if parts[2:] == ('machine', 'transport.py'):
            # pc386 (so pcp5), the CD-i, the managed RAM test and the clock test slice the computer transport.
            return ('pc386', 'pcp5', 'cdi', 'de25-ramtest', 'de25-clktest'), 'DE25 computer register transport slice'
        if parts[2] == 'machine':
            # pcp5 builds through pc386's machine board; Dreamcast takes only the PLL.
            if parts[3:] == ('machine_pll.ip',):
                return ('atari-st', 'c64', 'pcxt', 'pc386', 'pcp5', 'sh4'), 'DE25 standard machine PLL, shared with Dreamcast'
            return ('atari-st', 'c64', 'pcxt', 'pc386', 'pcp5', 'cdi'), 'DE25 standard machine builder'
        if parts[2:] in (('ramtest', 'build.py'), ('ramtest', 'emif-b.tcl')):
            # The ramtest producer suite tests these; the Dreamcast build loads them.
            return ('de25-ramtest', 'sh4'), 'DE25 bank B EMIF helpers, shared with the Dreamcast build'
        if len(parts) >= 4 and parts[2] == 'shared-rtl':
            name = parts[3]
            if name in ('fes_menu_reader.v', 'fes_menu_video.v'):
                # The Dreamcast producer captures both and its combined shell builds the menu pattern.
                return ('menu', 'zx81', 'atari-st', 'c64', 'pcxt', 'pc386', 'pcp5', 'sh4'), 'DE25 local display, menu, standard machine and Dreamcast consumers'
            if name == 'fes_menu_control.v':
                return ('menu', 'zx81', 'atari-st', 'c64', 'pcxt', 'pc386', 'pcp5', 'cdi'), 'DE25 local display, menu and standard machine consumers'
            if name == 'fes_cdi_core.sv':
                return ('cdi',), 'DE25 CD-i machine shell'
            if name in ('fes_de25_hps_window_capture.v', 'fes_de25_raw_capture_dyn.v'):
                return ('zx81', 'atari-st', 'c64', 'pcxt', 'cdi'), 'DE25 HPS DDR video capture consumers'
            if name in ('fes_atari_st_core.v', 'fes_st_rom_sdram.v'):
                return ('atari-st',), 'DE25 Atari ST machine shell'
            if name in ('fes_c64_core.v', 'fes_c64_firmware_rom.v'):
                return ('c64',), 'DE25 C64 machine shell'
            if name in ('fes_pcxt_core.v', 'fes_pcxt_firmware.v'):
                return ('pcxt',), 'DE25 PC/XT machine shell'
            if name == 'fes_media_sdram.v':
                return ('atari-st',), 'DE25 board SDRAM media store'
            if (parts[3:] == ('generated', 'fes_firmware_upload.vh')
                    or name in ('fes_firmware_upload.v', 'fes_gp_crossing.v', 'fes_de25_machine_audio.v')):
                return ('atari-st', 'c64', 'pcxt', 'pc386', 'pcp5', 'cdi'), 'DE25 standard machine shell'
            if (parts[3:] == ('generated', 'fes_de25_hps_window.vh')
                    or name in ('fes_de25_hps_window_control.v', 'window_control_tb.cpp')):
                # Every DE25 machine's HPS DDR window, and the Dreamcast CPU HDMI capture.
                return ('zx81', 'atari-st', 'c64', 'pcxt', 'pc386', 'pcp5', 'sh4', 'cdi'), 'DE25 HPS window consumers'
            if name == 'fes_computer_mailbox.v':
                return ('zx81', 'atari-st', 'c64', 'pcxt', 'pc386', 'pcp5', 'cdi'), 'DE25 computer mailbox consumers'
            if name == 'fes_display_plane.v':
                return ('zx81', 'atari-st', 'c64', 'pcxt', 'pc386', 'pcp5'), 'DE25 display-plane consumers'
            if name in ('fes_zx81_core.v', 'zx81_machine_clock.v', 'zx81_top.v'):
                return ('zx81',), 'DE25 local ZX81 computer consumer'
        if parts[2] == 'zx81':
            # The machine board loads zx81/build.py; Dreamcast's scanout closure does not.
            return ('menu', 'zx81', 'atari-st', 'c64', 'pcxt', 'pc386', 'pcp5', 'de25-ramtest'), 'shared DE25 board, scanout, HPS and Quartus closure'
        if (parts[2] in ('scanout', 'zx81-hps', 'display', 'combined', 'hps')
                or parts[2:] in (('build.py',), ('quartus.lock',), ('producers', '__init__.py'))):
            return ('menu', 'zx81', 'atari-st', 'c64', 'pcxt', 'pc386', 'pcp5', 'de25-ramtest', 'sh4', 'cdi'), 'shared DE25 board, scanout, HPS and Quartus closure'
        return (), 'standalone DE25-Nano diagnostic; FPGA software tests; no existing core consumer'
    if relative.as_posix() == 'cores/fes-pong/rtl/pixel_pll.v':
        return ('pong', 'ramtest', 'riscv'), 'shared fixed-raster clock consumers'
    if relative.as_posix() == 'cores/fes-ramtest/rtl/sdram_cas3_capture.v':
        return ('ramtest', 'pcxt'), 'shared CAS-3 retained-word consumers'
    if relative.as_posix() == 'cores/fes-ramtest/rtl/sdram_addon_port.v':
        return ('ramtest', 'atari-st', 'pcxt'), 'shared SDRAM controller consumers'
    if parts[:2] == ('cores', 'fes-common') and parts[2:3] in (('rtl',), ('sim',)) and parts[3:4] == ('ay',):
        return ('zx81', 'atari-st'), 'shared AY/YM sound engine consumers'
    if relative.as_posix() in ATARI_ST_SHARED_INPUTS:
        original = CORE_DIRECTORIES.get(parts[1], CORES)
        return tuple(dict.fromkeys((*original, 'atari-st'))), 'shared ST motherboard input'
    if relative.as_posix() == 'cores/fes-ramtest/constraints.qsf':
        return ('ramtest', 'pcxt'), 'shared DE10-Nano SDRAM/HDMI diagnostic pins'
    if relative.as_posix() == 'cores/fes-common/generated/fes_pcxt_isa.vh':
        return ('pcxt',), 'PC/XT ISA fabric consumer'
    if relative.as_posix() == 'cores/fes-common/generated/fes_display_plane.vh':
        return ('menu', 'zx81', 'c64', 'coleco', 'pc286', 'pc386', 'pcp5'), 'display-plane fabric consumers'
    if relative.as_posix() in ('cores/fes-common/sim/cpu6502_arithmetic_tb.cpp',
                                'cores/fes-common/sim/cpu6502_vectors.py',
                                'cores/fes-common/sim/cpu6502_vectors_tb.cpp',
                                'cores/fes-common/sim/cpu6502_functional_tb.cpp'):
        return ('c64',), 'shared 6502 testbenches in the C64 CPU group'
    if relative.as_posix() in ('cores/fes-common/sim/hps_ddr_guard_tb.sv',
                                'tests/test_fes_hps_ddr_guard.py',
                                'tests/test_sim_fes_ramtest_hook.py'):
        return ('ramtest',), 'shared HPS DDR guard simulation'
    if parts[:3] == ('cores', 'fes-common', 'rtl') and parts[3:4] in {('sh4',), ('holly',)}:
        return ('sh4',), 'Dreamcast SH-4 and Holly simulation'
    if len(parts) >= 3 and parts[0] == 'cores':
        if parts[1:4] == ('fes-common', 'rtl', 'i386'):
            if parts[4:] in (('fes_i386_pkg.sv',), ('fes_i386_tlb.sv',)):
                return ('pc386', 'pcp5'), 'i386 bus and paging inputs used by both AT machines'
            if len(parts) == 5 and parts[4] in {
                    'fes_x87_pkg.sv', 'fes_x87_core.sv', 'fes_x87_fast.sv', 'fes_x87_slow.sv', 'fes_x87_round.sv',
                    'fes_x87_trans_pkg.sv', 'fes_x87_trans_rom.sv', 'fes_x87_trans.sv'}:
                return ('pc386', 'pcp5', 'de25-x87'), 'shared x87 arithmetic, rounding and transcendental inputs'
            if parts[4:] == ('fes_x87_pipe.sv',):
                return ('pc386', 'de25-x87'), 'i386 and standalone DE25 x87 pipeline'
        if parts[1] == 'fes-common' and '/'.join(parts[2:]) == 'rtl/fes_audio_capture_fifo.v':
            return ('application',), 'shared audio capture FIFO inputs'
        if parts[1] == 'fes-common' and '/'.join(parts[2:]) == 'rtl/fes_menu_audio_fifo.v':
            return ('application', 'menu'), 'shared menu audio FIFO inputs'
        if parts[1] == 'fes-common' and '/'.join(parts[2:]) in (
                'sim/gp_tb.cpp', 'sim/audio_tb.cpp', 'sim/audio_capture_fifo_tb.cpp',
                'sim/menu_audio_fifo_tb.cpp',
                'sim/menu_audio_i2s_top.v', 'sim/menu_audio_i2s_tb.cpp',
                'generated/exchanges.json', 'generated/controller-exchanges.json'):
            return ('application',), 'shared application and audio simulation inputs'
        if parts[1] == 'fes-common' and '/'.join(parts[2:]) in (
                'sim/native_video_top.v', 'sim/native_video_tb.cpp',
                'sim/native_socket_top.v', 'sim/native_socket_tb.cpp',
                'generated/fes_native_video.vh'):
            return ('coleco',), 'native video consumers'
        if parts[1] == 'fes-common' and '/'.join(parts[2:]) in (
                'sim/display_plane_top.v', 'sim/display_plane_tb.cpp'):
            return ('zx81',), 'shared session-display plane consumers'
        if (len(parts) >= 4 and parts[1] == 'fes-common'
                and parts[2] in ('rtl', 'sim') and parts[3] == 'z80'):
            if parts[2] == 'rtl':
                return ('z80', 'coleco', 'sg1000', 'sms', 'zx81'), 'shared original Z80 RTL consumers'
            return ('z80',), 'standalone Z80 simulation fixtures'
        if (len(parts) >= 4 and parts[1] == 'fes-common'
                and parts[2] in ('rtl', 'sim') and parts[3] == 'm68000'):
            if parts[2] == 'sim':
                return ('m68000',), 'shared 68000 tests'
            return ('m68000', 'atari-st'), 'shared 68000 and its consumers'
        if (len(parts) >= 4 and parts[1] == 'fes-common'
                and parts[2] in ('rtl', 'sim') and parts[3] == 'riscv'):
            return ('riscv',), 'original RV32I CPU and its fes.riscv consumer'
        if len(parts) >= 4 and parts[1] == 'fes-common' and parts[2] in ('rtl', 'sim') and parts[3] == 'sdram':
            # Dreamcast drives the DE25 PHY directly, without the tester's
            # Avalon adapter. It shares the timing-checking chip model.
            name = '/'.join(parts[2:])
            if name == 'rtl/sdram/fes_sdram_de25_avalon.v':
                return ('sdram', 'de25-ramtest'), 'shared SDRAM Avalon adapter and its DE25 RAM tester'
            if name == 'rtl/sdram/fes_sdram_de25_sweep.v':
                return ('sdram', 'de25-ramtest'), 'swept-capture DE25 PHY, its bench and the DE25 RAM tester'
            if name == 'rtl/sdram/fes_sdram_de25.v':
                return ('sdram', 'de25-ramtest', 'sh4', 'cdi'), 'shared SDRAM controller DE25 PHY, its bench and DE25 consumers'
            if name == 'rtl/sdram/fes_sdram.v':
                return ('sdram', 'ramtest', 'de25-ramtest', 'sh4', 'cdi'), 'shared SDRAM controller, its bench and consumers'
            if name in ('sim/sdram/fes_sdram_chip.v', 'sim/sdram/fes_sdram_bench.v'):
                return ('sdram', 'ramtest', 'sh4', 'cdi'), 'shared SDRAM timing model and its simulation consumers'
            if name in ('rtl/sdram', 'sim/sdram'):
                # The CD-i's core bench names both folders.
                return ('sdram', 'ramtest', 'cdi'), 'shared SDRAM controller folders and their consumers'
            return ('sdram', 'ramtest'), 'shared SDRAM controller, its bench and the DE10 RAM tester'
        if len(parts) >= 4 and parts[1] == 'fes-common' and parts[2] == 'rtl' and parts[3] == 'm68070':
            return ('m68070', 'cdi'), 'original SCC68070 CPU, its bench and the CD-i machine'
        if len(parts) >= 4 and parts[1] == 'fes-common' and parts[2] == 'sim' and parts[3] == 'm68070':
            return ('m68070',), 'original SCC68070 CPU bench'
        if len(parts) >= 4 and parts[1] == 'fes-common' and parts[2] in ('rtl', 'sim') and parts[3] == 'arm':
            return ('arm',), 'shared ARM processor and its bench'
        if len(parts) >= 4 and parts[1] == 'fes-common' and parts[2] in ('rtl', 'sim') and parts[3] == 'm68020':
            return ('m68020', 'm68882'), 'shared 68EC020 and 68EC030, their bench and that of the 68882'
        if len(parts) >= 4 and parts[1] == 'fes-common' and parts[2] in ('rtl', 'sim') and parts[3] == 'm68882':
            return ('m68882',), 'shared 68882 and its bench'
        if len(parts) >= 4 and parts[1] == 'fes-common' and parts[2] in ('rtl', 'sim') and parts[3] == 'clock':
            name = '/'.join(parts[2:])
            if name in ('rtl/clock/fes_dps_hvio_avl.v', 'rtl/clock/fes_clock_cascade_ctrl.v', 'rtl/clock/fes_hvio_cdiv_mod.v',
                        'rtl/clock/fes_clock_measure.v'):
                return ('clock', 'de25-clktest'), 'shared fractional-clock synthesis RTL, its bench and DE25 clock test'
            return ('clock',), 'shared fractional-clock synthesis unit bench'
        if parts[1:4] in (('fes-common', 'vendor', 'kf8253'), ('fes-common', 'vendor', 'kf8259')):
            return ('pcxt', 'pc286', 'pc386', 'pcp5'), 'shared PIT and PIC RTL consumers'
        if len(parts) >= 4 and parts[1:3] == ('fes-common', 'vendor'):
            return ('pcxt', 'pc386', 'pcp5'), 'shared PIC and PIT imports'
        if len(parts) >= 5 and parts[1:4] == ('fes-common', 'sim', 'i386'):
            return (), 'i386 oracle adapter, testbenches, timing spikes and divergence list; no core consumer'
        if len(parts) >= 5 and parts[1:4] == ('fes-common', 'rtl', 'i386'):
            return ('pc386',), 'i386 CPU RTL and its pc386 consumer'
        if parts[1] == 'fes-menu' and '/'.join(parts[2:]) in MENU_SESSION_INPUTS:
            # AT machines use the plane's RTL with their own DDR model.
            at = ('pc286', 'pc386', 'pcp5') if parts[2] == 'rtl' else ()
            return ('menu', 'zx81', 'c64', 'coleco', *at), 'idle and running-session display consumers'
        if parts[1:] == ('fes-pcxt', 'firmware', 'freedos-1.4-xt-360.img'):
            return ('pcxt', 'pc286'), 'PC/XT DOS disk and PC286 real-mode bootstrap fixture'
        if parts[1:4] == ('fes-pcxt', 'rtl', 'pcxt_machine_settings.sv'):
            return ('pcxt', 'pc386'), 'PC/XT machine settings RTL and shared storage exchange suite'
        if parts[1:] == ('fes-common', 'sim', 'machine_model_tb.sv'):
            return ('zx81',), 'family model setting bench, run with the ZX81 simulations'
        if parts[1:4] == ('fes-pc386', 'firmware', 'fes_at'):
            return ('pc286', 'pc386', 'pcp5'), 'Shared FES AT and VGA firmware'
        if parts[1] == 'fes-pc386' and parts[2:] in (
                ('rtl', 'pc386_vga.sv'), ('rtl', 'pc386_vga_scanout.sv'), ('rtl', 'pc386_presenter.sv'),
                ('rtl', 'pc386_plane_bridge.sv'), ('rtl', 'pc386_port2.sv'), ('rtl', 'pc386_disk.sv'),
                ('rtl', 'pc386_rom.sv'), ('sim', 'pc386_ddr_model.h'),
                ('rtl', 'pc386_rate.sv'), ('rtl', 'pc386_io.sv'), ('rtl', 'pc386_sysctl.sv'),
                ('rtl', 'pc386_ata.sv'), ('rtl', 'pc386_kbc.sv'), ('rtl', 'pc386_pic.sv'),
                ('rtl', 'pc386_ram.sv'), ('rtl', 'pc386_rtc.sv'), ('sim', 'pc386.vlt'),
                ('sim', 'pc386_verilator_5054.vlt')):
            return ('pc286', 'pc386', 'pcp5'), 'AT motherboard and ISA simulation inputs'
        if parts[1:] == ('fes-pc386', 'rtl', 'pc386_atapi_media.sv'):
            return ('pc386', 'pcp5', 'cdi'), 'AT ATAPI CD unit, also the CD-i shell\'s unit 3'
        if parts[1:] == ('fes-pc386', 'rtl', 'pc386_native_pcm.sv'):
            return ('pc386', 'pcp5', 'cdi'), 'AT sound record in the HPS window, also the CD-i shell\'s'
        if (parts[1] == 'fes-pc386' and (parts[2] in ('rtl', 'vendor', 'firmware')
                or parts[2:] == ('sim', 'system_tb.cpp'))):
            return ('pc386', 'pcp5'), 'AT motherboard hardware, firmware and system testbench'
        if parts[1] in CORE_DIRECTORIES:
            return CORE_DIRECTORIES[parts[1]], 'core family and dependent consumers'
        if parts[1:3] == ('fes-common', 'rtl'):
            if len(parts) >= 5 and parts[3] == 'cpu6502':
                return ('apple2', 'c64'), 'shared 6502 consumers'
            if len(parts) == 4 and parts[3] in SHARED_RTL:
                return SHARED_RTL[parts[3]], 'shared RTL consumers'
    if len(parts) == 2 and parts[0] == 'scripts':
        if parts[1] == 'quartus_jobs.py':
            return (), 'Quartus host dispatch; no RTL consumer'
        if parts[1] in ('sim_fes_native_video.py', 'sim_fes_coleco_native.py', 'sim_fes_native_socket.py',
                        'sim_fes_coleco_session.py'):
            return ('coleco',), 'native pixel/frame and Coleco source simulation recipes'
        producer = any(parts[1] == f'build_fes_{core.replace("-", "_")}{suffix}.py'
                       for core in CORES if core not in SIMULATION_ONLY_CORES
                       for suffix in ('', '_oss'))
        if producer or parts[1] in FPGA_PRODUCER_HELPERS:
            return (), 'FPGA producer/package software tests; RTL unchanged'
        if parts[1] in ('build_fes_pc286_quartus.py', 'pc286_diagnostic.py', 'pc286_pipeline.py', 'pc286_guests.py', 'build_pc286_vgabios.py'):
            return ('pc286',), 'PC286 package, simulation and firmware'
        if parts[1] in ('build_pc386_firmware.py', 'build_pc386_freedos_image.py'):
            return ('pc286', 'pc386', 'pcp5'), 'AT firmware and DOS image'
        if parts[1] == 'sim_fes_pc386.py':
            return ('pc386', 'pcp5'), 'AT simulation sources, firmware and DOS image'
        if parts[1] in ('sim_fes_application.py', 'sim_fes_menu.py', 'sim_fes_z80.py', 'sim_fes_riscv.py', 'sim_fes_pcxt.py',
                        'sim_fes_ramtest.py', 'sim_fes_sdram.py', 'sim_fes_clock.py', 'sim_fes_m68070.py',
                        'sim_fes_cdi.py'):
            core = parts[1][len('sim_fes_'):-len('.py')]
            return (core,), core + ' simulation recipe'
        if parts[1] == 'fes_68070_oracle.py':
            return ('m68070',), 'SCC68070 lockstep oracle provisioning'
        if parts[1] in ('pcxt_bios.py', 'build_fes_xt_bios.py', 'sim_fes_pcxt_fdc.py', 'sim_fes_pcxt_write.py',
                         'sim_fes_pcxt_dos.py', 'sim_fes_pcxt_media.py', 'sim_fes_pcxt_media_diag.py',
                         'sim_fes_pcxt_mailbox.py', 'build_pcxt_freedos_image.py', 'pcxt_acceptance_media.py'):
            return ('pcxt',), 'PC/XT BIOS, floppy and DOS simulation recipes'
        if parts[1] in ('benchmark_fes_z80.py', 'test_fes_z80_vectors.py', 'test_fes_z80_pin_trace.py'):
            return ('z80',), 'standalone Z80 diagnostic/qualification recipe'
        if parts[1] in ('sim_fes_zx81_session.py', 'sim_fes_display_plane.py'):
            return ('zx81',), 'session-display plane simulation recipe'
        if parts[1] in ('build_zx81_openrom.py', 'z80asm.py'):
            return ('zx81',), 'open ZX81 ROM and its assembler'
        if parts[1] in APPLE2_SCRIPTS:
            return ('apple2',), 'Apple II socket/card recipe'
        if parts[1] in ('build_c64_openrom.py', 'sim_c64_openrom.py', 'c64_tape.py'):
            return ('c64',), 'C64 open ROM and machine test'
        if parts[1] in C64_SCRIPTS:
            return ('c64',), 'Commodore 64 socket/card recipe'
        if parts[1] in ATARI_ST_SCRIPTS:
            return ('atari-st',), 'Atari ST socket/card/ROM test recipe'
        if parts[1] in ('build_pc386_game_drive.py',
                        'pc386_quartus.py', 'yosys_netlist.py'):
            return ('pc386',), 'pc386 firmware, simulation disk and producer (the system simulation takes its rates)'
        if parts[1] == 'synth_fes_pc386.py':
            return (), 'pc386 machine synthesis recipe; no simulation reads it'
        if parts[1] == 'pc386_cpu_profile.py':
            return ('pc386',), 'pc386 CPU profiling is consumed by its cpu-profile simulation'
        if parts[1] == 'pc386_wfw.py':
            return ('pc386',), "pc386 Windows screen checks are consumed by its wfw simulation"
        if parts[1] in ('pc386_wfw_kit_acceptance.py', 'pc386_cpu_status.py'):
            return (), 'pc386 kit acceptance/status tool; no simulation reads it'
        if parts[1] in I386_SCRIPTS:
            return (), 'i386 audit, oracle, corpus runners, RTL checks and timing harness; FPGA software classification'
    if parts and parts[0] == 'tests':
        if len(parts) == 2 and parts[1].startswith('test_de25_x87') and parts[1].endswith('.py'):
            return ('de25-x87',), 'DE25 x87 arithmetic and build regressions'
        # No simulation recipe reads misteross tests or their fixtures.
        return (), 'FPGA producer/package software tests; RTL unchanged'
    return CORES, 'unclassified FPGA/shared graph input; all core families'


# Unit benches: simulation-only families that test shared library units, and
# the exact shared inputs each one compiles (tests/test_affected.py checks every
# name against the bench's own recipe). A PR touching one of these runs its
# bench, not every machine that includes the unit.
COMMON = 'cores/fes-common/'
BENCH_INPUTS = {
    'application': frozenset({COMMON + 'rtl/fes_application_gp.v', COMMON + 'rtl/fes_audio_i2s.v',
                              COMMON + 'rtl/fes_audio_output.v', COMMON + 'rtl/fes_menu_audio_fifo.v',
                              COMMON + 'rtl/fes_audio_capture_fifo.v'}),
    'z80': frozenset(COMMON + 'rtl/z80/' + name for name in (
        'fes_z80_alu.sv', 'fes_z80_bus.sv', 'fes_z80_engine.sv', 'fes_z80_fast.sv', 'fes_z80_nmos.sv')),
    'm68000': frozenset(COMMON + 'rtl/m68000/' + name for name in (
        'm68000.sv', 'm68000_alu.sv', 'm68000_bus.sv', 'm68000_decode.sv', 'm68000_muldiv.sv',
        'm68000_pkg.sv', 'm68000_ucode.sv')),
    'arm': frozenset({COMMON + 'rtl/arm/fes_arm.sv'}),
    'm68020': frozenset(COMMON + 'rtl/m68020/' + name for name in (
        'm68020.sv', 'm68020_alu.sv', 'm68020_bus.sv', 'm68020_decode.sv', 'm68020_fetch.sv',
        'm68020_muldiv.sv', 'm68020_pkg.sv', 'm68030.sv', 'm68030_bus.sv', 'm68030_clocks.sv',
        'm68030_mmu.sv', 'm68030_ram.sv', 'm680x0.sv', 'm68ec030.sv')),
    # The FPU's bench runs programs on the shared 68030, so a change to that
    # runs this bench as well as the processor's own.
    'm68882': frozenset(COMMON + 'rtl/m68882/' + name for name in (
        'm68882.sv', 'm68882_engine.sv', 'm68882_rom.sv')) | frozenset(COMMON + 'rtl/m68020/' + name for name in (
        'm68020_alu.sv', 'm68020_bus.sv', 'm68020_decode.sv', 'm68020_fetch.sv', 'm68020_muldiv.sv',
        'm68020_pkg.sv', 'm68030.sv', 'm68030_bus.sv', 'm68030_clocks.sv', 'm68030_mmu.sv', 'm68030_ram.sv',
        'm680x0.sv')),
    'sdram': frozenset({COMMON + 'rtl/sdram/fes_sdram.v', COMMON + 'rtl/sdram/fes_sdram_de25.v',
                        COMMON + 'sim/sdram/fes_sdram_chip.v', COMMON + 'sim/sdram/fes_sdram_bench.v'}),
    'de25-x87': frozenset(COMMON + 'rtl/i386/' + name for name in (
        'fes_x87_pkg.sv', 'fes_x87_fast.sv', 'fes_x87_slow.sv', 'fes_x87_core.sv',
        'fes_x87_round.sv', 'fes_x87_pipe.sv')),
    'clock': frozenset(COMMON + 'rtl/clock/' + name for name in (
        'fes_clock_cascade_ctrl.v', 'fes_hvio_cdiv_mod.v', 'fes_dps_frac_stepper.v',
        'fes_dps_hvio_avl.v', 'fes_pll_reconfig_hvio.v', 'fes_dps_native_phy.v',
        'fes_clock_measure.v')),
    'm68070': frozenset({COMMON + 'rtl/m68070/' + name for name in (
        'fes_68070_cpu.sv', 'fes_68070.sv', 'fes_68070_onchip.sv', 'fes_68070_timer.sv', 'fes_68070_uart.sv',
        'fes_68070_i2c.sv', 'fes_68070_dma.sv')} | {
        COMMON + 'sim/m68070/cpu_tb.cpp', COMMON + 'sim/m68070/part_tb.cpp'}),
    # The CD-i machine bench compiles the whole SCC68070, so a change to it
    # runs that bench as well as the processor's own. Its DE25 shell sim
    # compiles pc386's window, guard derivation, ATAPI CD unit and sound record.
    'cdi': frozenset(COMMON + 'rtl/m68070/' + name for name in (
        'fes_68070_cpu.sv', 'fes_68070.sv', 'fes_68070_onchip.sv', 'fes_68070_timer.sv', 'fes_68070_uart.sv',
        'fes_68070_i2c.sv', 'fes_68070_dma.sv')) | frozenset('boards/de25nano/pc386/' + name for name in (
        'fes_de25_hps_window.v', 'fes_de25_window_arbiter.v', 'fes_de25_window_unpack.v', 'derive.py')) | {
        'cores/fes-pc386/rtl/pc386_atapi_media.sv', 'cores/fes-pc386/rtl/pc386_native_pcm.sv'},
}
# DE25 board directories and the family that owns each one.
DE25_BOARD_OWNERS = {
    'ramtest': 'de25-ramtest', 'ramtest_managed': 'de25-ramtest', 'clktest': 'de25-clktest', 'pcp5': 'pcp5',
    'dreamcast': 'sh4', 'x87': 'de25-x87', 'atari-st': 'atari-st',
    'c64': 'c64', 'pcxt': 'pcxt', 'pc386': 'pc386', 'zx81': 'zx81', 'zx81-hps': 'zx81', 'cdi': 'cdi',
}


def path_owner(path):
    """The core family whose own directory holds path, or None for shared units."""
    parts = Path(path).relative_to(MODULE_ROOTS['fpga']).parts
    if len(parts) >= 3 and parts[0] == 'cores' and parts[1] in CORE_DIRECTORIES:
        return CORE_DIRECTORIES[parts[1]][0]
    if len(parts) >= 4 and parts[:2] == ('boards', 'de25nano'):
        return DE25_BOARD_OWNERS.get(parts[2])
    return None


def pr_cores(path, consumers):
    """Narrow a path's consumers to what a change needs before merge.

    A change in a core's own directory runs that core. A shared input that a
    unit bench compiles runs that bench. Either way every other consumer is
    left to the nightly full suite, which plans from no base and selects all
    cores. A shared input with neither keeps every consumer, so the PR still
    simulates something that compiles it; unclassified inputs stay broad.
    """
    relative = Path(path).relative_to(MODULE_ROOTS['fpga']).as_posix()
    owner = path_owner(path)
    narrowed = tuple(core for core in consumers
                     if core == owner or relative in BENCH_INPUTS.get(core, ()))
    return narrowed or consumers

def changed_paths(root, base, head='HEAD'):
    def git(*args):
        return subprocess.check_output(['git', '-C', str(root), *args])
    ancestor = git('merge-base', base, head).decode().strip()
    # No rename detection: both old and new ownership must be considered.
    paths = git('diff', '--name-only', '--no-renames', '-z', ancestor, head)
    return sorted(set(p.decode('utf-8', 'surrogateescape') for p in paths.split(b'\0') if p))


def runtime_test_source(path):
    """Reviewed native-test sources have no deployed host/protocol consumers."""
    return (Path(path).as_posix() == path and '..' not in Path(path).parts and
            path.endswith(('.cpp', '.hpp', '.h')) and
            any(path.startswith(MODULE_ROOTS['runtime'] + '/tests/' + area + '/')
                for area in ('unit', 'integration', 'support')))


def de25_combined_proof_source(path):
    """Runtime files the DE25 combined client proof compiles.

    A pull request that changes one runs the proof (the `de25-combined`
    simulation) with the native client; the nightly runs it with the native and
    AArch64 clients. `scripts/test_policy.py` declares the set once.
    """
    return (path.startswith(MODULE_ROOTS['runtime'] + '/') and
            de25_combined_proof_captures(path))


def contract_package_software(path):
    """Closed package schemas/fixtures have no generated or simulated RTL input."""
    prefix = MODULE_ROOTS['contracts'] + '/'
    if not path.startswith(prefix):
        return False
    relative = path[len(prefix):]
    versions = ('2', '3', '4', '5')
    files = {'Makefile', 'scripts/core_bundle_fixtures.py',
             'tests/test_core_bundle_fixtures.py'}
    for version in versions:
        files.add('schema/core-bundle-v' + version + '.json')
        files.add('scripts/core_bundle_v' + version + '_fixtures.py')
        files.add('tests/test_core_bundle_v' + version + '_fixtures.py')
        root = 'testdata/core-bundle-v' + version
        if relative == root or relative.startswith(root + '/'):
            return True
    return relative in files


@lru_cache(maxsize=1)
def embedded_patterns():
    # CI must check the generated inventory even when the only changed file
    # is an embedded README. A broken inventory selects the lane, not a skip.
    try:
        try:
            from scripts.hil_plan import read_go_inventory
        except ImportError:
            from hil_plan import read_go_inventory
        return read_go_inventory()
    except (OSError, ValueError):
        return None


def documentation(path):
    parts = Path(path).parts
    if (path.startswith(('sources/FogCast/', 'sources/misteross/expansion/')) and
            path.endswith(GO_SOURCE_SUFFIXES) and
            not path.endswith('_test.go')):
        return False
    if 'docs' not in parts and not path.endswith('.md'):
        return False
    if path.startswith(('sources/FogCast/', 'sources/misteross/expansion/')):
        inventory = embedded_patterns()
        if inventory is None:
            return False
        try:
            from scripts.hil_plan import matches_embed
        except ImportError:
            from hil_plan import matches_embed
        if any(matches_embed(path, group) for entry in inventory.values() for group in entry['graphs']):
            return False
    return True


def plan(paths, producer=True):
    selected = set()
    cores = set()
    reasons = []
    for path in sorted(set(paths)):
        if documentation(path):
            continue
        if path in CI_BROAD_INPUTS:
            selected.update(('parent', 'fpga'))
            cores.update(CORES)
            reasons.append(f'{path}: simulation infrastructure; all core simulations')
            continue
        if path in SOFTWARE_CI_INPUTS:
            selected.update(LANES)
            reasons.append(f'{path}: software CI infrastructure; RTL unchanged')
            continue
        if fesos_input(path):
            selected.add('fesos')
        if path in ('scripts/runtime_tests.py', 'tests/test_runtime_tests.py'):
            selected.update(('parent', 'runtime'))
            reasons.append(f'{path}: runtime check selection and its regressions')
            continue
        if path == 'scripts/host_tests.py':
            selected.update(('parent', 'host'))
            reasons.append(f'{path}: host test runner and its regressions')
            continue
        if path == 'config/core-recipes.toml':
            selected.update(('parent', 'fpga'))
            reasons.append(f'{path}: core recipe and producer tests; RTL unchanged')
            continue
        if path in ('config/core-interfaces.toml', 'config/core-ownership.toml'):
            selected.add('parent')
            reasons.append(f'{path}: nightly rebuild rules; component sources unchanged')
            continue
        if path == 'config/hil-go-consumers.json':
            selected.add('parent')
            reasons.append(f'{path}: generated HIL planner inventory; component sources unchanged')
            continue
        if path in ('config/de25-conformance.json', 'config/de25-hil-games.toml'):
            selected.add('parent')
            reasons.append(f'{path}: DE25 kit test steps and games; component sources unchanged')
            continue
        if path == 'config/core-library.toml':
            selected.add('parent')
            reasons.append(f'{path}: published catalog metadata; component sources unchanged')
            continue
        if path in ('scripts/host_affected.py', 'tests/test_host_affected.py'):
            selected.update(('parent', 'host'))
            reasons.append(f'{path}: host package selection and its regressions')
            continue
        if path == EXPANSION_ROOT or path.startswith(EXPANSION_ROOT + '/'):
            selected.update(('parent', 'host'))
            reasons.append(f'{path}: shared Go expansion linker and host/target consumers; RTL unchanged')
            continue
        if native_compatibility_input(path):
            selected.add('parent')
        if native_computer_input(path):
            selected.add('parent')
            if path.startswith(MODULE_ROOTS['contracts'] + '/'):
                selected.add('contracts')
            reasons.append(f'{path}: native computer adapter; no shipped core or Linux runtime consumer')
            continue
        if embedded_control_input(path):
            selected.update(('parent', 'fpga'))
            if path.startswith(MODULE_ROOTS['contracts'] + '/'):
                selected.add('contracts')
            reasons.append(f'{path}: embedded firmware/RTL integration; no shipped core consumer')
            continue
        if embedded_producer_input(path) or embedded_board_control_input(path):
            selected.update(('parent', 'fpga'))
            reasons.append(f'{path}: standalone embedded producer simulation; no shipped core consumer')
            continue
        owner = next((module for module, prefix in MODULE_ROOTS.items()
                      if path == prefix or path.startswith(prefix + '/')), None)
        if (owner is None and path not in CI_BROAD_INPUTS and
                any(path == prefix or path.startswith(prefix + '/')
                    for prefix in PARENT_ROOTS)):
            selected.add('parent')
            reasons.append(f'{path}: parent orchestration/tests/assembly; component sources unchanged')
        elif path == DE25_BOARD_DEFINITION:
            selected.update(('parent', 'contracts'))
            reasons.append(f'{path}: descriptive DE25-Nano board; no emitted or deployed consumers')
        elif path == DE25_PR_CONTROL_DEFINITION:
            selected.update(('parent', 'contracts', 'fpga', 'runtime'))
            reasons.append(f'{path}: DE25 PR diagnostic RTL and native controller; no existing core consumer')
        elif path in (DE25_DDR_PROBE_DEFINITION, DE25_SCANOUT_DEFINITION, DE25_COMPUTER_DEFINITION, DE25_RAMTEST_DEFINITION):
            selected.update(('parent', 'contracts', 'fpga'))
            reasons.append(f'{path}: standalone DE25 diagnostic consumers; no existing core consumer')
        elif contract_package_software(path):
            selected.update(LANES)
            reasons.append(f'{path}: package schema/fixture or software test entrypoint; no RTL consumer')
        elif owner == 'contracts' and path.endswith(('.go', '/go.mod', '/go.sum')):
            selected.update(LANES)
            reasons.append(f'{path}: contract tooling software; generated RTL unchanged')
        elif owner is None or owner == 'contracts':
            selected.update(LANES)
            cores.update(CORES)
            reasons.append(f'{path}: shared contract or unknown/root input')
        elif owner == 'fpga':
            selected.update(('parent', 'fpga'))
            consumers, reason = fpga_cores(path)
            narrowed = pr_cores(path, consumers)
            cores.update(narrowed)
            if path.startswith(DE25_COMBINED_PROOF_ROOTS) and not path.endswith('.md'):
                cores.add('de25-combined')
            deferred = [core for core in consumers if core not in narrowed]
            if deferred:
                reason += '; nightly covers ' + ', '.join(deferred)
            reasons.append(f'{path}: {reason}')
        elif owner == 'runtime' and path.startswith(MODULE_ROOTS['runtime'] + '/src/native/dreamcast/'):
            selected.update(('parent', 'runtime', 'fpga'))
            cores.add('sh4')
            reasons.append(f'{path}: native Dreamcast media service and SH-4 simulation model')
        elif owner == 'runtime' and de25_combined_proof_source(path):
            selected.update(('parent', 'host', 'runtime'))
            cores.add('de25-combined')
            reasons.append(f'{path}: compiled by the DE25 combined client proof; '
                           'runtime, host protocol consumers and the native proof '
                           'run (the nightly adds the AArch64 client)')
        elif owner == 'runtime' and runtime_test_source(path):
            selected.update(('parent', 'runtime'))
            reasons.append(f'{path}: native runtime tests and parent integration; host inputs unchanged')
        else:
            selected.update(('parent', owner))
            if owner == 'runtime':
                selected.add('host')
                reasons.append(f'{path}: runtime, host protocol consumers and parent integration')
            else:
                reasons.append(f'{path}: {owner} and parent integration')
    lanes = {lane: lane in selected for lane in LANES}
    modes = select_test_modes(paths)
    # Modes can only run inside an enabled lane; lane masking keeps docs or
    # component-only plans from claiming extended coverage they cannot run.
    if not lanes['parent']:
        modes['video'] = modes['media'] = False
    if not lanes['host']:
        modes['full_race'] = False
    validate_test_modes(modes, lanes)
    result = {'lanes': lanes,
            'skipped': [lane for lane in LANES if lane not in selected],
            'cores': sorted(cores), 'test_modes': modes,
            'paths': sorted(set(paths)), 'reasons': reasons,
            'always': ['planner tests', 'diff whitespace checks'],
            'not_run': ['FPGA synthesis/place-and-route', 'cold image builds', 'hardware acceptance']}
    if producer:
        result['producer_tests'] = producer_tests(paths) if lanes['fpga'] else None
    return result


MISTEROSS_TEST = re.compile(r'sources/misteross/tests/(test_\w+)\.py')


def producer_tests(paths):
    """The misteross producer suites a change needs, or 'all'.

    A change confined to core-owned directories (path_owner) runs the shared
    suites plus those of every core that consumes the changed files
    (fpga_cores, before PR narrowing); an edited test module runs itself. Any
    other input that selects the fpga lane, including shared RTL, producer
    scripts, test fixtures, embedded and runtime inputs, runs every suite.
    Nightly always runs every suite. scripts/fpga_producer_tests.py maps suites
    to core families.
    """
    families, modules = set(), set()
    for path in sorted(set(paths)):
        if documentation(path) or not plan([path], producer=False)['lanes']['fpga']:
            continue
        test = MISTEROSS_TEST.fullmatch(path)
        if test:
            modules.add(test.group(1))
            continue
        if not path.startswith(MODULE_ROOTS['fpga'] + '/') or path_owner(path) is None:
            return 'all'
        consumers, _ = fpga_cores(path)
        if not consumers or set(consumers) == set(CORES):
            return 'all'
        families.update(consumers)
    return {'families': sorted(families), 'modules': sorted(modules)}


def widen_producer_tests(merged, other):
    """Union of two producer selections; 'all' if either is 'all', None ignored."""
    if merged == 'all' or other == 'all':
        return 'all'
    if merged is None:
        return other
    if other is None:
        return merged
    return {'families': sorted(set(merged['families']) | set(other['families'])),
            'modules': sorted(set(merged['modules']) | set(other['modules']))}


def skew_plan(merged, skew_paths, tested_head):
    """Narrow a merged pull request's plan to what main's later changes touch.

    The pull request's own CI already passed every lane in `merged` at
    `tested_head`. Main then moved by `skew_paths` (main's changes since its
    merge base with that head), and each of those changes ran its own push CI.
    The merged result can only differ from what either run tested where both
    reach the same lane, so a lane reruns when both plans select it, and a core
    simulation when both select that core. No skew reruns nothing; nightly still
    covers everything.
    """
    other = plan(skew_paths)
    lanes = {lane: merged['lanes'][lane] and other['lanes'][lane] for lane in LANES}
    cores = sorted(set(merged['cores']) & set(other['cores']))
    if not lanes['fpga']:
        cores = []
    modes = dict(merged['test_modes'])
    if not lanes['parent']:
        modes['video'] = modes['media'] = False
    if not lanes['host']:
        modes['full_race'] = False
    validate_test_modes(modes, lanes)
    widened = {}
    if 'producer_tests' in merged:
        # Main's later changes can reach producer suites the merged pull
        # request did not run; the rerun must cover both.
        widened['producer_tests'] = widen_producer_tests(merged['producer_tests'],
                                                         other.get('producer_tests'))
    return {**merged, **widened, 'lanes': lanes,
            'skipped': [lane for lane in LANES if not lanes[lane]],
            'cores': cores, 'test_modes': modes,
            'skew': {'tested_head': tested_head, 'paths': sorted(set(skew_paths))},
            'reasons': merged['reasons'] + [
                f'merged after passing CI at {tested_head}; rerunning only lanes and cores '
                f'that main\'s {len(set(skew_paths))} later path(s) also reach']}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--base', required=True)
    parser.add_argument('--head', default='HEAD')
    parser.add_argument('--root', type=Path, default=Path.cwd())
    parser.add_argument('--output', type=Path)
    parser.add_argument('--tested-head',
                        help='pull request head whose CI passed before this push merged it')
    parser.add_argument('--no-simulations', action='store_true',
                        help='select no core simulations (pushes to main; nightly qualification gates production)')
    args = parser.parse_args()
    # A new branch's all-zero before SHA has no ancestor: run every lane.
    new_branch = set(args.base) == {'0'}
    result = plan(['<new-branch>'] if new_branch else
                  changed_paths(args.root, args.base, args.head))
    if args.tested_head and not new_branch:
        # Main's changes since the tested head forked from it.
        try:
            result = skew_plan(result, changed_paths(args.root, args.tested_head, args.base),
                               args.tested_head)
        except Exception as error:  # narrowing is an optimisation; never fail the push
            print(f'push runs its full plan: skew narrowing against tested head '
                  f'{args.tested_head} failed: {error!r}', file=sys.stderr)
    if args.no_simulations and result['cores']:
        # Deano, 2026-12-10: core sims gate the pull request and production
        # (nightly qualification needs each family's full suite), not main.
        result = {**result, 'cores': [], 'reasons': result['reasons'] + [
            'push to main: core simulations ran on the pull request; nightly covers '
            + ', '.join(result['cores'])]}
    encoded = json.dumps(result, indent=2)
    if args.output:
        args.output.write_text(encoded + '\n')
    print(encoded)


if __name__ == '__main__':
    main()
