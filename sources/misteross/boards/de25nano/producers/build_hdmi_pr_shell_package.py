#!/usr/bin/env python3
"""Build and verify sealed DE25 persistent HDMI+PR shell + persona bundles."""
from __future__ import annotations

QUARTUS_NEEDS_VENDOR = 'de25'

import argparse
import base64
import hashlib
import io
import json
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess
import sys
import tarfile
import tempfile

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[3]))

from boards.de25nano.package.export_core_package import (
    _is_read_only, _publish_no_replace, _snapshot_regular, _write_sealed,
    build_identity, encode_build_record, source_input_closure,
)
from boards.de25nano.pc386 import build as pc386_build
from boards.de25nano.producers import build_menu_package as common
from boards.de25nano.producers import build_zx81_package as zx81_pkg
from boards.de25nano.zx81 import firmware as zx81_firmware
from scripts import pc386_quartus
from scripts.fes_build_common import AuthenticatedTool, BuildError, _require_clean_source as require_clean_source
from scripts.quartus_tools import quartus_lease
from scripts.input_identity import with_identities

ROOT = Path(__file__).resolve().parents[3]
RECIPE = 'boards/de25nano/producers/build_hdmi_pr_shell_package.py'
ABI = 'cores/fes-common/generated/fes_computer.vh'
SHELL_DIR = 'boards/de25nano/hdmi_pr_shell'
EXPLORE_SCRIPT = 'boards/de25nano/link-proof/hdmi-shell-explore/explore.py'
CONTRACT = 'de25-hdmi-pr-shell-v1'
# manifest.json schema version. Format 2 derives control_build_id from the
# static shell identity (manifest `static_shell`), not from the full build_id.
BUNDLE_FORMAT = 2
STATIC_SHELL_FORMAT = 1
STATIC_SHELL_KIND = 'de25-hdmi-pr-static-shell'
CONTROL_DOMAIN = b'fes-de25-hdmi-pr-static-control-v1'
VENDOR_LOCK = 'boards/de25nano/hps/vendor.lock.toml'
QUARTUS_LOCK = 'boards/de25nano/quartus.lock'
PROGRAMMING_PROFILE = 'de25-linux-computer-v1'
DEVICE = 'A5EB013BB23BE4SCS'
REVIEWED_PLACEMENT = 'X2 Y5 X100 Y49'
REVIEWED_ROUTING = 'X1 Y4 X101 Y50'
EXPECTED_REGION_ID = '0x01000000'
MAX_BUNDLE_FILE_BYTES = 33_554_432
MAX_ARCHIVE_BYTES = 64 * 1024 * 1024
MAX_KEY_BYTES = 16 * 1024
HEX16_RE = re.compile(r'[0-9a-f]{16}\Z')
HEX32_RE = re.compile(r'[0-9a-f]{32}\Z')
HEX64_RE = re.compile(r'[0-9a-f]{64}\Z')
ED25519_SPKI_PREFIX = bytes.fromhex('302a300506032b6570032100')
SIGNATURE_DOMAIN = b'FES-HDMI-PR-SHELL-V1\n'
SIGNATURE_KEYS = {
    'algorithm',
    'build_inputs_sha256',
    'format',
    'key_id',
    'package_id',
    'signature',
    'timing_signoff_sha256',
}
REGION_RE = re.compile(r'(?:X[0-9]+ Y[0-9]+ X[0-9]+ Y[0-9]+(?:\s*;\s*|\s+|$))+')

CSR_OFFSETS = {
    'fes_pr_control': '0x10700',
    'fes_pr_bridge_computer': '0x10300',
    'fes_pr_bridge_win_ctrl': '0x10400',
}

PERSONA_ORDER = ('idle', 'zx81', '486sx', 'pong', 'riscv', 'spectrum', 'c64', 'pcxt', 'atari_st')
PERSONAS = {
    'idle': {
        'hardware_id': 0xc0030001,
        'core_id': 'fes.menu',
        'revision': 'persona_idle_b2',
        'entity': 'hdmi_pr_realcore_slot_idle',
    },
    'zx81': {
        'hardware_id': 0xc0030002,
        'core_id': 'fes.zx81',
        'revision': 'persona_zx81_b2',
        'entity': 'hdmi_pr_realcore_slot_zx81',
    },
    '486sx': {
        'hardware_id': 0xc0030003,
        'core_id': 'fes.pc386',
        'revision': 'persona_486sx_b2',
        'entity': 'hdmi_pr_realcore_slot_486sx',
    },
    'pong': {
        'hardware_id': 0xc0030004,
        'core_id': 'fes.pong',
        'revision': 'persona_pong_b2',
        'entity': 'hdmi_pr_realcore_slot_pong',
    },
    'riscv': {
        'hardware_id': 0xc0030005,
        'core_id': 'fes.riscv',
        'revision': 'persona_riscv_b2',
        'entity': 'hdmi_pr_realcore_slot_riscv',
    },
    'spectrum': {
        'hardware_id': 0xc0030006,
        'core_id': 'fes.spectrum',
        'revision': 'persona_spectrum_b2',
        'entity': 'hdmi_pr_realcore_slot_spectrum',
    },
    'c64': {
        'hardware_id': 0xc0030007,
        'core_id': 'fes.c64',
        'revision': 'persona_c64_b2',
        'entity': 'hdmi_pr_realcore_slot_c64',
    },
    'pcxt': {
        'hardware_id': 0xc0030008,
        'core_id': 'fes.pcxt-dos',
        'revision': 'persona_pcxt_b2',
        'entity': 'hdmi_pr_realcore_slot_pcxt',
    },
    'atari_st': {
        'hardware_id': 0xc0030009,
        'core_id': 'fes.atari-st',
        'revision': 'persona_atari_st_b2',
        'entity': 'hdmi_pr_realcore_slot_atari_st',
    },
}

# Roots the static shell (pr_base_b2 plus its idle slot) reads whatever
# personas are selected. SHELL_DIR also holds files only persona revisions
# stage; PERSONA_SHELL_FILES takes those out of the static identity. Any other
# file under these roots, including one added later, counts as static.
STATIC_SOURCE_ROOTS = (
    RECIPE,
    ABI,
    SHELL_DIR,
    EXPLORE_SCRIPT,
    'boards/de25nano/build.py',
    QUARTUS_LOCK,
    'boards/de25nano/link-proof/fpga/shell.v',
    'boards/de25nano/link-proof/fpga/fes_de25_pr_control_hw.tcl',
    'boards/de25nano/link-proof/generated/fes_de25_pr_control.vh',
    'boards/de25nano/link-proof/clocks.sdc',
    'boards/de25nano/scanout',
    'boards/de25nano/hps',
    'boards/de25nano/package/core_package.py',
    'boards/de25nano/package/export_core_package.py',
    'boards/de25nano/producers/build_menu_package.py',
)

# Persona tooling the recipe always records but the static shell never reads:
# the zx81 producer (imported for its source roots) and the 486sx firmware
# builder. They stay in every build record, outside the static identity.
PERSONA_TOOL_ROOTS = (
    'boards/de25nano/producers/build_zx81_package.py',
    'scripts/build_pc386_firmware.py',
)

# Files under SHELL_DIR that only explore.stage_<persona>_sources copies in.
PERSONA_SHELL_FILES = {
    'zx81': ('persona_zx81_wrapper.v',),
    '486sx': ('persona_486sx_wrapper.v', 'persona_486sx_b2.sdc'),
    'pong': ('persona_pong_wrapper.v', 'persona_pong_b2.sdc'),
    'riscv': ('persona_riscv_wrapper.v', 'persona_riscv_b2.sdc'),
    'spectrum': ('spectrum_pr_tape_store.v', 'persona_spectrum_wrapper.v', 'persona_spectrum_b2.sdc'),
    'c64': ('c64_pr_disk_store.v', 'persona_c64_wrapper.v', 'persona_c64_b2.sdc'),
    'pcxt': ('pcxt_pr_video_dpram.v', 'pcxt_pr_window_memory.v', 'persona_pcxt_wrapper.v', 'persona_pcxt_b2.sdc'),
    'atari_st': ('atari_st_pr_window_memory.v', 'persona_atari_st_wrapper.v', 'persona_atari_st_b2.sdc'),
    # Synchronous-reset PR-slot mailbox/firmware variants staged by the
    # spectrum, c64, pcxt, and atari_st persona revisions only.
    'spectrum+c64+pcxt+atari_st': ('fes_pr_computer_mailbox.v', 'fes_pr_firmware_upload.v'),
}
PERSONA_ONLY_PATHS = frozenset(
    f'{SHELL_DIR}/{name}' for names in PERSONA_SHELL_FILES.values() for name in names
)

# Build-record parameters that set up the static shell. `personas` is a
# persona input. `execution_sha256` hashes the build host (kernel, helper and
# stdlib bytes), so it would tie the id to one host; the Quartus binaries are
# bound by `tools` and quartus.lock instead.
STATIC_PARAMETERS = (
    'clock_reset_sha256',
    'contract',
    'device',
    'hps_initialization',
    'interface_sha256',
    'pixel_clock_hz',
    'placement',
    'programming_profile',
    'routing',
    'source_closure_policy',
    'system_clock_hz',
)
STATIC_SHELL_KEYS = frozenset({'format', 'kind', 'parameters', 'source_inputs', 'tools'})

INTERFACE_SPEC = {
    'contract': CONTRACT,
    'control': {
        'name': 'fes.de25.registered-pr-control',
        'version': 1,
        'clock_hz': 100_000_000,
        'offset': CSR_OFFSETS['fes_pr_control'],
        'allow_core_personas': True,
    },
    'bridge': {
        'computer_offset': CSR_OFFSETS['fes_pr_bridge_computer'],
        'window_control_offset': CSR_OFFSETS['fes_pr_bridge_win_ctrl'],
        'f2sdram_window_bytes': 0x1000_0000,
        'pixel_mux': 'fes_hdmi_pr_video_mux',
    },
}

CLOCK_RESET_SPEC = {
    'system_clock': 'pll_inst|iopll_0_outclk0',
    'system_clock_hz': 100_000_000,
    'pixel_clock_hz': 74_250_000,
    'freeze_sequence': ['freeze-slot', 'drain-window', 'partial-reconfig', 'resume-id'],
    'window_veto': 'kernel-static-pending',
}

sha = common.sha


def _canonical_json(value: object) -> bytes:
    return json.dumps(value, sort_keys=True, separators=(',', ':'), ensure_ascii=True).encode('ascii')


def interface_sha256() -> str:
    return hashlib.sha256(_canonical_json(INTERFACE_SPEC)).hexdigest()


def clock_reset_sha256() -> str:
    return hashlib.sha256(_canonical_json(CLOCK_RESET_SPEC)).hexdigest()


def selected_personas(names) -> tuple[str, ...]:
    """Validate selected persona names and return them in canonical order."""
    if isinstance(names, str):
        raw = [part.strip() for part in names.split(',') if part.strip()]
    else:
        raw = list(names)
    if not raw or len(raw) != len(set(raw)):
        raise BuildError('personas must be a nonempty set without duplicates')
    unknown = set(raw) - set(PERSONAS)
    if unknown:
        raise BuildError('unknown HDMI+PR persona(s): ' + ', '.join(sorted(unknown)))
    if 'idle' not in raw:
        raise BuildError('persistent HDMI+PR bundle must include the idle persona')
    return tuple(name for name in PERSONA_ORDER if name in raw)


def _under(path: str, roots) -> bool:
    return any(path == prefix or path.startswith(prefix + '/') for prefix in roots)


def static_shell_projection(source_inputs: dict, tools: dict, parameters: dict, static_roots) -> dict:
    """Project build-record fields onto the static shell identity.

    Keeps the source inputs under the static roots except persona-only shell
    files, every tool identity and STATIC_PARAMETERS. Revision, repository,
    source roots and persona selection are left out.
    """
    static_inputs = {
        path: digest for path, digest in source_inputs.items()
        if _under(path, static_roots) and path not in PERSONA_ONLY_PATHS
    }
    for required in (RECIPE, ABI, QUARTUS_LOCK, VENDOR_LOCK):
        if required not in static_inputs:
            raise BuildError('static shell identity lacks ' + required)
    missing = [name for name in STATIC_PARAMETERS if name not in parameters]
    if missing:
        raise BuildError('static shell identity lacks parameter(s): ' + ', '.join(missing))
    return {
        'format': STATIC_SHELL_FORMAT,
        'kind': STATIC_SHELL_KIND,
        'source_inputs': dict(sorted(static_inputs.items())),
        'tools': dict(sorted(tools.items())),
        'parameters': {name: parameters[name] for name in STATIC_PARAMETERS},
    }


def static_shell_for_record(root: Path, record_bytes: bytes) -> dict:
    """Return the static shell identity of a build record made by create_build_record."""
    record = json.loads(record_bytes)
    return static_shell_projection(record['source_inputs'], record['tools'], record['parameters'],
                                   static_source_roots(Path(root).resolve()))


def control_build_id_for(static_shell: dict) -> str:
    """Derive the 32-hex PR controller BUILD_ID from the static shell identity only."""
    if not isinstance(static_shell, dict) or set(static_shell) != STATIC_SHELL_KEYS:
        raise BuildError('static shell identity keys differ from schema')
    return hashlib.sha256(CONTROL_DOMAIN + b'\0' + _canonical_json(static_shell)).hexdigest()[:32]


def _verify_static_shell(static_shell, record: dict) -> None:
    """Check the manifest static shell is a faithful projection of build-inputs.json."""
    if not isinstance(static_shell, dict) or set(static_shell) != STATIC_SHELL_KEYS:
        raise BuildError('HDMI+PR bundle static_shell keys differ from schema')
    if static_shell['format'] != STATIC_SHELL_FORMAT or static_shell['kind'] != STATIC_SHELL_KIND:
        raise BuildError('HDMI+PR bundle static_shell format or kind differs')
    inputs = static_shell['source_inputs']
    record_inputs = record.get('source_inputs') or {}
    if not isinstance(inputs, dict) or not inputs:
        raise BuildError('HDMI+PR bundle static_shell has no source inputs')
    for path, digest in inputs.items():
        if HEX64_RE.fullmatch(digest if isinstance(digest, str) else '') is None or record_inputs.get(path) != digest:
            raise BuildError('HDMI+PR bundle static_shell source input differs from build-inputs.json: ' + path)
        if path in PERSONA_ONLY_PATHS:
            raise BuildError('HDMI+PR bundle static_shell holds a persona-only input: ' + path)
    for required in (RECIPE, ABI, QUARTUS_LOCK, VENDOR_LOCK):
        if required not in inputs:
            raise BuildError('HDMI+PR bundle static_shell lacks ' + required)
    if static_shell['tools'] != record.get('tools'):
        raise BuildError('HDMI+PR bundle static_shell tools differ from build-inputs.json')
    params = static_shell['parameters']
    record_params = record.get('parameters') or {}
    if not isinstance(params, dict) or set(params) != set(STATIC_PARAMETERS):
        raise BuildError('HDMI+PR bundle static_shell parameter set differs from schema')
    for name, value in params.items():
        if name not in record_params or record_params[name] != value:
            raise BuildError('HDMI+PR bundle static_shell parameter differs from build-inputs.json: ' + name)


def _require_clean_source(root, *, identity_version=2, pinned_inputs=(RECIPE, ABI)):
    if tuple(pinned_inputs) != (RECIPE, ABI):
        raise BuildError('DE25 HDMI+PR shell requires its pinned recipe and ABI inputs')
    return require_clean_source(Path(root), identity_version=identity_version, pinned_inputs=pinned_inputs)


def _authenticate_tools(root, *, cache_root=None):
    return common._authenticate_tools(root, cache_root=cache_root)


def _repo_rel(path: str) -> str:
    prefix = 'sources/misteross/'
    return path[len(prefix):] if path.startswith(prefix) else path


def static_source_roots(root: Path) -> list[str]:
    """Return sorted source roots read by the static shell build, whatever personas are selected."""
    roots = set(STATIC_SOURCE_ROOTS)
    for module in ('quartus_tools', 'fes_build_common', 'functional_execution',
                   'source_closure', 'compiler_read_audit'):
        roots.update(common.script_imports(module, root))
    return sorted(roots)


def persona_tool_roots(root: Path) -> set[str]:
    """Return the persona tooling roots every build record carries outside the static shell."""
    return set(PERSONA_TOOL_ROOTS) | set(common.script_imports('build_pc386_firmware', root))


def source_roots_for(root: Path, personas: tuple[str, ...]) -> list[str]:
    """Return sorted closed source roots covering the shell and selected personas."""
    roots = set(static_source_roots(root))
    roots.update(persona_tool_roots(root))
    for pid in personas:
        roots.update(persona_source_roots(pid))
    return sorted(roots)


def persona_source_roots(pid: str) -> set[str]:
    """Return the source roots one persona adds to the shell; the idle slot adds none."""
    if pid not in PERSONAS:
        raise BuildError('unknown HDMI+PR persona: ' + str(pid))
    roots: set[str] = set()
    if pid == 'zx81':
        roots.update(zx81_pkg.SOURCE_ROOTS)
        roots.update(('boards/de25nano/zx81', 'boards/de25nano/zx81-hps', 'cores/fes-zx81/openrom'))
        roots.update(_repo_rel(path) for path in zx81_firmware.INPUTS)
        # explore.stage_zx81_sources copies these beside the zx81 producer roots.
        roots.update(('boards/de25nano/shared-rtl/fes_zx81_core.v', 'cores/fes-zx81/rtl/zx81_video_720p.v'))
    if pid == '486sx':
        roots.update((
            'boards/de25nano/pc386',
            'cores/fes-pc386/rtl',
            'cores/fes-pc386/vendor/opl2_fpga',
            'cores/fes-pc386/firmware',
            'cores/fes-pc386/toolchain.lock',
            'cores/fes-common/rtl/i386',
            'cores/fes-common/vendor/kf8253',
            'cores/fes-common/vendor/kf8259',
            'cores/fes-common/rtl/fes_dma8237.sv',
            'cores/fes-common/rtl/fes_hps_ddr_guard.v',
            'cores/fes-common/generated/fes_application.vh',
            'scripts/pc386_quartus.py',
            'scripts/yosys_netlist.py',
            'scripts/fit_i386_device.py',
            'scripts/build_pc386_firmware.py',
        ))
        roots.update(pc386_quartus.MACHINE_SOURCES)
        roots.update(_repo_rel(path) for path in pc386_build.SOURCES)
    if pid == 'pong':
        roots.update((
            'cores/pong/rtl/pong_game.sv',
            'cores/fes-pong/rtl/fes_gp.v',
            'cores/fes-pong/generated/fes_gp.vh',
            'cores/fes-common/rtl/fes_video_720p.v',
            'boards/de25nano/shared-rtl/fes_gp_crossing.v',
        ))
    if pid == 'riscv':
        roots.update((
            'cores/fes-riscv/rtl',
            'cores/fes-riscv/firmware',
            'cores/fes-common/rtl/riscv',
            'cores/fes-common/rtl/fes_video_720p.v',
            'cores/fes-common/rtl/fes_application_gp.v',
            'cores/fes-common/generated/fes_application.vh',
            'boards/de25nano/shared-rtl/fes_gp_crossing.v',
        ))
    if pid == 'spectrum':
        roots.update((
            'boards/de25nano/spectrum/derive.py',
            'boards/de25nano/shared-rtl/fes_computer_mailbox.v',
            'boards/de25nano/shared-rtl/fes_firmware_upload.v',
            'boards/de25nano/shared-rtl/fes_spectrum_firmware_rom.v',
            'boards/de25nano/shared-rtl/generated/fes_firmware_upload.vh',
            'cores/fes-common/rtl/z80',
            'cores/fes-spectrum/rtl',
            'cores/fes-zx81/expansions/zonx_ay.v',
        ))
    if pid == 'c64':
        roots.update((
            'boards/de25nano/c64/derive.py',
            'boards/de25nano/shared-rtl/fes_computer_mailbox.v',
            'boards/de25nano/shared-rtl/fes_firmware_upload.v',
            'boards/de25nano/shared-rtl/fes_c64_firmware_rom.v',
            'boards/de25nano/shared-rtl/generated/fes_firmware_upload.vh',
            'cores/fes-common/generated/fes_computer.vh',
            'cores/fes-common/rtl/cpu6502',
            'cores/fes-c64/rtl',
        ))
    if pid == 'pcxt':
        roots.update((
            'boards/de25nano/pcxt/derive.py',
            'boards/de25nano/shared-rtl/fes_computer_mailbox.v',
            'boards/de25nano/shared-rtl/fes_firmware_upload.v',
            'boards/de25nano/shared-rtl/fes_pcxt_firmware.v',
            'boards/de25nano/shared-rtl/generated/fes_firmware_upload.vh',
            'cores/fes-pcxt/rtl',
            'cores/fes-pcxt/expansions',
            'cores/fes-pcxt/vendor/kf8255',
            'cores/fes-pcxt/vendor/mcl86',
            'cores/fes-common/vendor/kf8253',
            'cores/fes-common/vendor/kf8259',
            'cores/fes-common/rtl/fes_dma8237.sv',
            'cores/fes-common/rtl/fes_video_part_direct.v',
            'cores/fes-common/generated/fes_computer.vh',
            'cores/fes-common/generated/fes_pcxt_isa.vh',
            'cores/fes-common/generated/fes_video_part.vh',
        ))
    if pid == 'atari_st':
        roots.update((
            'boards/de25nano/atari-st/derive.py',
            'boards/de25nano/shared-rtl/fes_computer_mailbox.v',
            'boards/de25nano/shared-rtl/fes_firmware_upload.v',
            'boards/de25nano/shared-rtl/fes_st_rom_sdram.v',
            'boards/de25nano/shared-rtl/generated/fes_firmware_upload.vh',
            'cores/fes-common/generated/fes_computer.vh',
            'cores/fes-common/generated/fes_video_part.vh',
            'cores/fes-common/rtl/fes_video_part_direct.v',
            'cores/fes-common/rtl/fx68k',
            'cores/fes-atari-st/rtl',
            'cores/fes-zx81/expansions/zonx_ay.v',
        ))
    if pid != 'idle' and not roots:
        # Without roots its cache key would bind only the persona tooling.
        raise BuildError('HDMI+PR persona has no declared source roots: ' + pid)
    return roots


def persona_source_inputs(root: Path, record_inputs: dict, static_shell: dict, pid: str) -> dict:
    """Return the build-record inputs one persona owns beyond the static shell.

    That is the persona's own roots, its persona-only shell files and the
    persona tooling every record carries. Static inputs are left out: the
    persona cache key binds them through the static cache key.
    """
    static_inputs = static_shell['source_inputs']
    roots = persona_tool_roots(Path(root)) | persona_source_roots(pid)
    own_names = list(PERSONA_SHELL_FILES.get(pid, ()))
    # Shared persona-only shell files are keyed by the personas that stage them,
    # e.g. 'spectrum+c64+pcxt' for the fes_pr_ mailbox/firmware variants.
    for group, names in PERSONA_SHELL_FILES.items():
        if '+' in group and pid in group.split('+'):
            own_names.extend(names)
    own_shell = {f'{SHELL_DIR}/{name}' for name in own_names}
    return {
        path: digest for path, digest in sorted(record_inputs.items())
        if path in own_shell or (path not in static_inputs and path not in PERSONA_ONLY_PATHS
                                 and _under(path, roots))
    }


def create_build_record(root, repository, revision, identities, execution,
                        *, personas=PERSONA_ORDER,
                        placement=REVIEWED_PLACEMENT, routing=REVIEWED_ROUTING) -> bytes:
    """Create the deterministic pre-synthesis build record for the persistent shell bundle."""
    personas = selected_personas(personas)
    if execution.get('toolchain') != 'quartus' or set(identities) != {'quartus', 'qsys', 'ipgenerate', 'pfg'}:
        raise BuildError('HDMI+PR shell requires controlled Quartus execution inputs')
    for region in (placement, routing):
        if not isinstance(region, str) or REGION_RE.fullmatch(region) is None:
            raise BuildError(f'invalid Logic Lock region: {region!r}')
    root = Path(root).resolve()
    top = Path(subprocess.check_output(['git', 'rev-parse', '--show-toplevel'], cwd=root, text=True).strip())
    roots = source_roots_for(root, personas)
    closure = source_input_closure(root, roots, policy=common.SOURCE_POLICY)
    fields = {
        'format': 2,
        'toolchain': 'quartus',
        'repository': repository,
        'revision': revision,
        'source_path': root.relative_to(top).as_posix(),
        'source_roots': roots,
        'source_inputs': closure,
        'recipe': RECIPE,
        'recipe_sha256': sha(root / RECIPE),
        'abi_definition': ABI,
        'abi_definition_sha256': sha(root / ABI),
        'dependencies': {},
        'tools': dict(identities),
        'parameters': {
            'contract': CONTRACT,
            'device': DEVICE,
            'programming_profile': PROGRAMMING_PROFILE,
            'hps_initialization': 'HPS FIRST',
            'source_closure_policy': common.SOURCE_POLICY,
            'personas': ','.join(personas),
            'placement': placement,
            'routing': routing,
            'interface_sha256': interface_sha256(),
            'clock_reset_sha256': clock_reset_sha256(),
            'pixel_clock_hz': 74_250_000,
            'system_clock_hz': 100_000_000,
            'execution_sha256': common.execution_digest(execution),
        },
    }
    return encode_build_record(with_identities(fields, root=root))


def base_pof_identity(base: dict) -> tuple[str, str]:
    """Return the base revision's (region_id, hash) POF0 identity, or refuse it."""
    base_sof = (base.get('pfg') or {}).get('sof') or {}
    base_pof = (base_sof.get('region_id'), base_sof.get('hash'))
    if (base.get('status') != 'pass'
            or base_pof[0] != EXPECTED_REGION_ID
            or HEX64_RE.fullmatch(base_pof[1] or '') is None
            or base_pof[1] == '0' * 64):
        raise BuildError('base revision lacks a valid POF0 region identity')
    return base_pof


def signoff_row(rev: str, row: dict, base_pof: tuple[str, str]) -> dict:
    """Check one compiled revision row and return its timing sign-off entry."""
    rows = row.get('sta_rows') or 0
    neg = row.get('sta_negative_rows')
    worst = row.get('sta_worst_slack')
    if row.get('status') != 'pass' or type(rows) is not int or rows <= 0 or neg != [] or worst is None or worst < 0.0:
        raise BuildError(f'{rev} failed STA timing closure (worst={worst!r}, neg={len(neg or [])})')
    entry = {
        'status': 'pass',
        'sta_rows': rows,
        'sta_worst_slack': worst,
        'sta_negative_rows': 0,
        'critical_warnings': row.get('critical_warnings', 0),
    }
    if rev == 'pr_base_b2':
        entry['pof0'] = {'region_id': base_pof[0], 'hash': base_pof[1]}
        return entry
    if row.get('root_partition_reused') is not True:
        raise BuildError(f'{rev} did not reuse final root_partition snapshot')
    slot = (row.get('pfg') or {}).get('slot0_rbf') or {}
    if (slot.get('integrity') != 'OK'
            or slot.get('device') != DEVICE
            or (slot.get('region_id'), slot.get('hash')) != tuple(base_pof)):
        raise BuildError(f'{rev} failed slot0 integrity or POF0 identity check')
    entry['root_partition_reused'] = True
    entry['integrity'] = 'OK'
    entry['pof0'] = {'region_id': slot['region_id'], 'hash': slot['hash']}
    return entry


def signoff_check(revisions: dict, personas: tuple[str, ...]) -> dict:
    """Validate closed timing, root_partition snapshot reuse, POF0 identity, and integrity."""
    personas = selected_personas(personas)
    expected_revs = ['pr_base_b2', *(PERSONAS[name]['revision'] for name in personas)]
    if set(revisions) != set(expected_revs):
        raise BuildError('compiled revisions differ from selected shell and personas')
    base_pof = base_pof_identity(revisions['pr_base_b2'])
    checked = {rev: signoff_row(rev, revisions[rev], base_pof) for rev in expected_revs}
    return {
        'format': 1,
        'contract': CONTRACT,
        'package_timing_admission': True,
        'pof0': {'region_id': base_pof[0], 'hash': base_pof[1]},
        'revisions': checked,
    }


def _manifest_package_id(body: dict) -> str:
    payload = {k: v for k, v in body.items() if k != 'package_id'}
    return hashlib.sha256(b'fes-hdmi-pr-shell-bundle-v1\0' + _canonical_json(payload)).hexdigest()


def signing_payload(package_id: str, build_inputs_sha256: str, timing_signoff_sha256: str) -> bytes:
    """Return exact domain-separated UTF-8 payload signed in signature.json."""
    for field_name, val in (('package_id', package_id),
                            ('build_inputs_sha256', build_inputs_sha256),
                            ('timing_signoff_sha256', timing_signoff_sha256)):
        if HEX64_RE.fullmatch(val or '') is None:
            raise BuildError(f'signing payload {field_name} must be 64-char lowercase hex')
    return (
        SIGNATURE_DOMAIN +
        f'package_id={package_id}\n'
        f'build_inputs_sha256={build_inputs_sha256}\n'
        f'timing_signoff_sha256={timing_signoff_sha256}\n'.encode('ascii')
    )


def _spki_pem_from_raw_pubkey(raw_pub: bytes) -> bytes:
    if len(raw_pub) != 32:
        raise BuildError('Ed25519 public key must be exactly 32 bytes')
    der = ED25519_SPKI_PREFIX + raw_pub
    b64 = base64.b64encode(der).decode('ascii')
    lines = [b64[i:i + 64] for i in range(0, len(b64), 64)]
    return ('-----BEGIN PUBLIC KEY-----\n' + '\n'.join(lines) + '\n-----END PUBLIC KEY-----\n').encode('ascii')


def _raw_pubkey_from_spki_der(der: bytes) -> bytes:
    if len(der) != 44 or not der.startswith(ED25519_SPKI_PREFIX):
        raise BuildError('public key is not an Ed25519 SPKI key')
    return der[len(ED25519_SPKI_PREFIX):]


def _key_id_for_raw_pubkey(raw_pub: bytes) -> str:
    return hashlib.sha256(raw_pub).hexdigest()[:16]


def _private_key_pubkey(priv_path: Path) -> tuple[bytes, str, str]:
    priv_path = Path(priv_path)
    _snapshot_regular(priv_path, MAX_KEY_BYTES, 'Ed25519 private key')
    res = subprocess.run(
        ['openssl', 'pkey', '-in', str(priv_path), '-pubout', '-outform', 'DER'],
        capture_output=True, check=False,
    )
    if res.returncode != 0:
        raise BuildError('failed loading Ed25519 private key: ' + res.stderr.decode('utf-8', 'replace').strip())
    raw_pub = _raw_pubkey_from_spki_der(res.stdout)
    return _spki_pem_from_raw_pubkey(raw_pub), raw_pub.hex(), _key_id_for_raw_pubkey(raw_pub)


def _load_verify_key(spec: str | Path) -> tuple[bytes, str, str]:
    if isinstance(spec, str):
        candidate = spec.strip()
        if re.fullmatch(r'[0-9a-fA-F]{64}', candidate):
            raw_pub = bytes.fromhex(candidate.lower())
            return _spki_pem_from_raw_pubkey(raw_pub), raw_pub.hex(), _key_id_for_raw_pubkey(raw_pub)
    path = Path(spec)
    raw = _snapshot_regular(path, MAX_KEY_BYTES, 'Ed25519 public key')
    text = raw.decode('utf-8', 'strict').strip()
    if re.fullmatch(r'[0-9a-fA-F]{64}', text):
        raw_pub = bytes.fromhex(text.lower())
        return _spki_pem_from_raw_pubkey(raw_pub), raw_pub.hex(), _key_id_for_raw_pubkey(raw_pub)
    res = subprocess.run(
        ['openssl', 'pkey', '-pubin', '-in', str(path), '-pubout', '-outform', 'DER'],
        capture_output=True, check=False,
    )
    if res.returncode != 0:
        raise BuildError('failed loading Ed25519 public key: ' + res.stderr.decode('utf-8', 'replace').strip())
    raw_pub = _raw_pubkey_from_spki_der(res.stdout)
    return _spki_pem_from_raw_pubkey(raw_pub), raw_pub.hex(), _key_id_for_raw_pubkey(raw_pub)


def _parse_signature_doc(sig_bytes: bytes, *, expected_package_id: str,
                         build_inputs_sha256: str, timing_signoff_sha256: str) -> tuple[dict, bytes]:
    try:
        doc = json.loads(sig_bytes.decode('utf-8', 'strict'))
    except (UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise BuildError('HDMI+PR bundle signature.json is invalid JSON: ' + str(exc)) from exc
    if not isinstance(doc, dict) or set(doc) != SIGNATURE_KEYS:
        raise BuildError('HDMI+PR bundle signature.json keys differ from v1 schema')
    if (doc.get('format') != 1
            or doc.get('algorithm') != 'ed25519'
            or HEX16_RE.fullmatch(doc.get('key_id') or '') is None
            or doc.get('package_id') != expected_package_id
            or doc.get('build_inputs_sha256') != build_inputs_sha256
            or doc.get('timing_signoff_sha256') != timing_signoff_sha256):
        raise BuildError('HDMI+PR bundle signature.json metadata or digest bindings differ')
    sig_b64 = doc.get('signature')
    if not isinstance(sig_b64, str) or not sig_b64:
        raise BuildError('HDMI+PR bundle signature.json missing signature bytes')
    try:
        raw_sig = base64.b64decode(sig_b64.encode('ascii'), validate=True)
    except Exception as exc:
        raise BuildError('HDMI+PR bundle signature.json base64 is invalid') from exc
    if len(raw_sig) != 64:
        raise BuildError('HDMI+PR bundle Ed25519 signature must decode to 64 bytes')
    return doc, raw_sig


def _verify_ed25519_signature(payload: bytes, sig_doc: dict, raw_sig: bytes, verify_keys) -> None:
    keys = list(verify_keys or ())
    if not keys:
        raise BuildError('HDMI+PR bundle signature verification requested without any trusted public key')
    loaded = [_load_verify_key(spec) for spec in keys]
    matching = [entry for entry in loaded if entry[2] == sig_doc['key_id']]
    if not matching:
        raise BuildError(f'HDMI+PR bundle signature key_id {sig_doc["key_id"]} is not in trusted keys')
    with tempfile.TemporaryDirectory(prefix='fes-hdmi-pr-verify-') as td:
        work = Path(td)
        payload_path = work / 'payload.bin'
        sig_path = work / 'sig.bin'
        payload_path.write_bytes(payload)
        sig_path.write_bytes(raw_sig)
        for index, (pub_pem, _, _) in enumerate(matching):
            pub_path = work / f'pub-{index}.pem'
            pub_path.write_bytes(pub_pem)
            res = subprocess.run(
                ['openssl', 'pkeyutl', '-verify', '-pubin', '-inkey', str(pub_path),
                 '-rawin', '-in', str(payload_path), '-sigfile', str(sig_path)],
                capture_output=True, check=False,
            )
            if res.returncode == 0:
                return
    raise BuildError('HDMI+PR bundle Ed25519 signature verification failed')


def verify_bundle(bundle: Path, *, verify_keys=None, require_signature: bool = False) -> dict:
    """Offline fail-closed verification of a sealed DE25 persistent HDMI+PR shell bundle."""
    bundle = Path(bundle)
    if bundle.is_symlink() or not bundle.is_dir():
        raise BuildError('HDMI+PR bundle must be a regular directory')
    manifest_bytes = _snapshot_regular(bundle / 'manifest.json', MAX_BUNDLE_FILE_BYTES, 'manifest.json')
    manifest = json.loads(manifest_bytes)
    if manifest.get('format') == 1:
        raise BuildError('HDMI+PR bundle format 1 is no longer accepted: format 2 derives '
                         'control_build_id from the static shell identity')
    if (manifest.get('format') != BUNDLE_FORMAT
            or manifest.get('kind') != 'de25-hdmi-pr-shell-bundle'
            or manifest.get('contract') != CONTRACT
            or manifest.get('device') != DEVICE
            or manifest.get('programming_profile') != PROGRAMMING_PROFILE
            or manifest.get('csr_offsets') != CSR_OFFSETS
            or manifest.get('interface_sha256') != interface_sha256()
            or manifest.get('clock_reset_sha256') != clock_reset_sha256()):
        raise BuildError('HDMI+PR bundle header or contract metadata differs')
    if manifest.get('package_id') != _manifest_package_id(manifest):
        raise BuildError('HDMI+PR bundle package_id mismatch')

    record_bytes = _snapshot_regular(bundle / 'build-inputs.json', MAX_BUNDLE_FILE_BYTES, 'build-inputs.json')
    record = json.loads(record_bytes)
    expected_build_id = build_identity(record_bytes)
    if manifest.get('build_id') != expected_build_id:
        raise BuildError('HDMI+PR bundle build_id differs from build-inputs.json')
    _verify_static_shell(manifest.get('static_shell'), record)
    if manifest.get('control_build_id') != control_build_id_for(manifest['static_shell']):
        raise BuildError('HDMI+PR bundle control_build_id differs from its static shell identity')
    for key in ('root_qdb_sha256',):
        if HEX64_RE.fullmatch(manifest.get(key, '') or '') is None:
            raise BuildError('HDMI+PR bundle missing valid ' + key)

    pof0 = manifest.get('pof0') or {}
    if pof0.get('region_id') != EXPECTED_REGION_ID or HEX64_RE.fullmatch(pof0.get('hash', '') or '') is None:
        raise BuildError('HDMI+PR bundle POF0 identity is invalid')

    personas = selected_personas([p['id'] for p in manifest.get('personas', [])])
    if personas != selected_personas(record.get('parameters', {}).get('personas', '')):
        raise BuildError('HDMI+PR bundle persona set differs from build-inputs.json')

    signoff_bytes = _snapshot_regular(bundle / 'timing-signoff.json', MAX_BUNDLE_FILE_BYTES, 'timing-signoff.json')
    signoff = json.loads(signoff_bytes)
    if (signoff.get('package_timing_admission') is not True
            or signoff.get('contract') != CONTRACT
            or signoff.get('pof0') != pof0):
        raise BuildError('HDMI+PR bundle lacks qualified timing sign-off')
    expected_revs = {'pr_base_b2', *(PERSONAS[name]['revision'] for name in personas)}
    if set(signoff.get('revisions', {})) != expected_revs:
        raise BuildError('HDMI+PR timing sign-off revision set differs')
    for rev, row in signoff['revisions'].items():
        if (row.get('status') != 'pass'
                or (row.get('sta_rows') or 0) <= 0
                or row.get('sta_negative_rows') != 0
                or row.get('sta_worst_slack', -1.0) < 0.0
                or row.get('pof0') != pof0):
            raise BuildError('HDMI+PR timing sign-off rejected for ' + rev)
        if rev != 'pr_base_b2' and (row.get('root_partition_reused') is not True or row.get('integrity') != 'OK'):
            raise BuildError('HDMI+PR persona sign-off rejected for ' + rev)

    expected_files = {'manifest.json', 'build-inputs.json', 'timing-signoff.json', 'shell.core.rbf'}
    shell = manifest.get('shell') or {}
    if shell.get('file') != 'shell.core.rbf':
        raise BuildError('HDMI+PR shell payload name differs')
    shell_bytes = _snapshot_regular(bundle / 'shell.core.rbf', MAX_BUNDLE_FILE_BYTES, 'shell.core.rbf')
    if (len(shell_bytes) != shell.get('size')
            or hashlib.sha256(shell_bytes).hexdigest() != shell.get('sha256')):
        raise BuildError('HDMI+PR shell payload size or digest differs')

    for entry in manifest['personas']:
        pid = entry['id']
        spec = PERSONAS[pid]
        fname = f'persona_{pid}.rbf'
        expected_files.add(fname)
        if (entry.get('file') != fname
                or entry.get('core_id') != spec['core_id']
                or entry.get('hardware_id') != spec['hardware_id']):
            raise BuildError('HDMI+PR persona metadata differs for ' + pid)
        rbf_bytes = _snapshot_regular(bundle / fname, MAX_BUNDLE_FILE_BYTES, fname)
        if len(rbf_bytes) != entry.get('size') or hashlib.sha256(rbf_bytes).hexdigest() != entry.get('sha256'):
            raise BuildError('HDMI+PR persona RBF differs for ' + pid)
        sel = entry.get('selection') or {}
        expected_sel = {
            'base_sha256': shell['sha256'],
            'persona_sha256': entry['sha256'],
            'control_build_id': manifest['control_build_id'],
            'hardware_id': spec['hardware_id'],
            'root_qdb_sha256': manifest['root_qdb_sha256'],
            'interface_sha256': manifest['interface_sha256'],
            'clock_reset_sha256': manifest['clock_reset_sha256'],
            'pof0_hash': pof0['hash'],
        }
        if sel != expected_sel:
            raise BuildError('HDMI+PR persona selection binding differs for ' + pid)

    actual_files = {p.name for p in bundle.iterdir()}
    has_signature = 'signature.json' in actual_files
    if has_signature:
        expected_files.add('signature.json')
    if actual_files != expected_files:
        raise BuildError('HDMI+PR bundle file set differs')
    for name in sorted(expected_files):
        path = bundle / name
        if path.is_symlink() or not path.is_file() or not _is_read_only(path):
            raise BuildError('HDMI+PR bundle file is writable or not regular: ' + name)

    if require_signature and not verify_keys:
        raise BuildError('HDMI+PR bundle --require-signature requires at least one --verify-key')
    if (require_signature or verify_keys) and not has_signature:
        raise BuildError('HDMI+PR bundle lacks signature.json')
    if has_signature:
        sig_bytes = _snapshot_regular(bundle / 'signature.json', MAX_KEY_BYTES, 'signature.json')
        record_sha = hashlib.sha256(record_bytes).hexdigest()
        signoff_sha = hashlib.sha256(signoff_bytes).hexdigest()
        sig_doc, raw_sig = _parse_signature_doc(
            sig_bytes,
            expected_package_id=manifest['package_id'],
            build_inputs_sha256=record_sha,
            timing_signoff_sha256=signoff_sha,
        )
        if verify_keys or require_signature:
            payload = signing_payload(manifest['package_id'], record_sha, signoff_sha)
            _verify_ed25519_signature(payload, sig_doc, raw_sig, verify_keys)

    return manifest


def sign_bundle(source: Path, destination: Path, signing_key: Path) -> Path:
    """Verify a sealed bundle and publish a fresh Ed25519-signed read-only copy."""
    source = Path(source).resolve()
    destination = Path(destination).resolve()
    if destination.is_symlink() or destination.exists():
        raise BuildError('signed bundle destination must be a new path')
    manifest = verify_bundle(source)
    if (source / 'signature.json').exists():
        raise BuildError('source HDMI+PR bundle already contains signature.json')

    pub_pem, pub_hex, key_id = _private_key_pubkey(Path(signing_key))
    record_sha = hashlib.sha256(_snapshot_regular(source / 'build-inputs.json', MAX_BUNDLE_FILE_BYTES, 'build-inputs.json')).hexdigest()
    signoff_sha = hashlib.sha256(_snapshot_regular(source / 'timing-signoff.json', MAX_BUNDLE_FILE_BYTES, 'timing-signoff.json')).hexdigest()
    payload = signing_payload(manifest['package_id'], record_sha, signoff_sha)

    with tempfile.TemporaryDirectory(prefix='.hdmi-pr-sign-', dir=destination.parent) as temp:
        work = Path(temp)
        payload_path = work / 'payload.bin'
        sig_path = work / 'sig.bin'
        payload_path.write_bytes(payload)
        res = subprocess.run(
            ['openssl', 'pkeyutl', '-sign', '-inkey', str(Path(signing_key).resolve()),
             '-rawin', '-in', str(payload_path), '-out', str(sig_path)],
            capture_output=True, check=False,
        )
        if res.returncode != 0:
            raise BuildError('failed signing HDMI+PR bundle: ' + res.stderr.decode('utf-8', 'replace').strip())
        raw_sig = sig_path.read_bytes()
        if len(raw_sig) != 64:
            raise BuildError('openssl produced unexpected Ed25519 signature size')

        sig_doc = {
            'algorithm': 'ed25519',
            'build_inputs_sha256': record_sha,
            'format': 1,
            'key_id': key_id,
            'package_id': manifest['package_id'],
            'signature': base64.b64encode(raw_sig).decode('ascii'),
            'timing_signoff_sha256': signoff_sha,
        }
        sig_bytes = (json.dumps(sig_doc, indent=2, sort_keys=True) + '\n').encode('utf-8')

        stage = work / 'bundle'
        stage.mkdir(mode=0o755)
        for entry in sorted(source.iterdir(), key=lambda p: p.name):
            data = _snapshot_regular(entry, MAX_BUNDLE_FILE_BYTES, entry.name)
            _write_sealed(stage / entry.name, data)
        _write_sealed(stage / 'signature.json', sig_bytes)
        destination.parent.mkdir(parents=True, exist_ok=True)
        _publish_no_replace(stage, destination)

    verify_bundle(destination, verify_keys=[pub_hex], require_signature=True)
    return destination


def pack_archive(bundle: Path, archive_path: Path, *, signing_key: Path | None = None) -> Path:
    """Pack a verified (optionally freshly signed) sealed bundle into a deterministic .fhshell tar archive."""
    bundle = Path(bundle).resolve()
    archive_path = Path(archive_path).resolve()
    if archive_path.is_symlink() or archive_path.exists():
        raise BuildError('archive destination must be a new path')
    verify_bundle(bundle)

    archive_path.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix='.hdmi-pr-pack-', dir=archive_path.parent) as temp:
        work = Path(temp)
        source_dir = bundle
        verify_keys = None
        require_sig = False
        if signing_key is not None:
            signed_dir = work / 'signed-bundle'
            sign_bundle(bundle, signed_dir, Path(signing_key))
            _, pub_hex, _ = _private_key_pubkey(Path(signing_key))
            source_dir = signed_dir
            verify_keys = [pub_hex]
            require_sig = True

        staged = work / 'archive.fhshell.tmp'
        members = sorted((p for p in source_dir.iterdir()), key=lambda p: p.name)
        with staged.open('xb') as stream:
            with tarfile.open(fileobj=stream, mode='w', format=tarfile.USTAR_FORMAT) as tf:
                for path in members:
                    data = _snapshot_regular(path, MAX_BUNDLE_FILE_BYTES, path.name)
                    info = tarfile.TarInfo(name=path.name)
                    info.size = len(data)
                    info.mode = 0o444
                    info.uid = 0
                    info.gid = 0
                    info.uname = ''
                    info.gname = ''
                    info.mtime = 0
                    info.type = tarfile.REGTYPE
                    tf.addfile(info, io.BytesIO(data))
            stream.flush()
            os.fsync(stream.fileno())
        if staged.stat().st_size > MAX_ARCHIVE_BYTES:
            raise BuildError('HDMI+PR archive exceeds 64 MiB limit')
        os.chmod(staged, 0o444)
        _publish_no_replace(staged, archive_path)
    verify_archive(archive_path, verify_keys=verify_keys, require_signature=require_sig)
    return archive_path


def verify_archive(archive_path: Path, *, verify_keys=None, require_signature: bool = False) -> dict:
    """Strictly unpack and verify a canonical .fhshell tar archive in memory-bounded scratch space."""
    archive_path = Path(archive_path)
    if archive_path.is_symlink() or not archive_path.is_file():
        raise BuildError('HDMI+PR archive must be a regular file')
    total = archive_path.stat().st_size
    if total <= 0 or total > MAX_ARCHIVE_BYTES:
        raise BuildError('HDMI+PR archive size out of bounds')
    with tempfile.TemporaryDirectory(prefix='fes-hdmi-pr-unpack-') as temp:
        dest = Path(temp) / 'bundle'
        dest.mkdir(mode=0o755)
        seen = set()
        extracted_bytes = 0
        try:
            with archive_path.open('rb') as stream:
                with tarfile.open(fileobj=stream, mode='r:') as tf:
                    for member in tf:
                        name = member.name
                        if (not name or name in {'.', '..'} or '/' in name or '\\' in name
                                or '\x00' in name or name in seen):
                            raise BuildError('HDMI+PR archive contains invalid or duplicate member name: ' + repr(name))
                        if not member.isreg() or member.issym() or member.islnk():
                            raise BuildError('HDMI+PR archive member is not a regular file: ' + name)
                        if (member.mode & 0o777) != 0o444:
                            raise BuildError('HDMI+PR archive member lacks 0444 permissions: ' + name)
                        if member.size <= 0 or member.size > MAX_BUNDLE_FILE_BYTES:
                            raise BuildError('HDMI+PR archive member size out of bounds: ' + name)
                        extracted_bytes += member.size
                        if extracted_bytes > MAX_ARCHIVE_BYTES:
                            raise BuildError('HDMI+PR archive unpacked size exceeds 64 MiB')
                        reader = tf.extractfile(member)
                        if reader is None:
                            raise BuildError('HDMI+PR archive missing regular file stream: ' + name)
                        data = reader.read(member.size + 1)
                        if len(data) != member.size:
                            raise BuildError('HDMI+PR archive member truncated or oversized: ' + name)
                        seen.add(name)
                        _write_sealed(dest / name, data)
        except tarfile.TarError as exc:
            raise BuildError('invalid .fhshell tar archive: ' + str(exc)) from exc
        os.chmod(dest, 0o555)
        try:
            return verify_bundle(dest, verify_keys=verify_keys, require_signature=require_signature)
        finally:
            os.chmod(dest, 0o755)
            for p in dest.iterdir():
                os.chmod(p, 0o644)


def export_bundle(destination: Path, *, record_bytes: bytes, signoff: dict, shell_rbf: Path,
                  persona_rbfs: dict[str, Path], root_qdb_sha256: str, pof0: dict,
                  static_shell: dict, personas: tuple[str, ...]) -> Path:
    """Publish a deterministic read-only sealed shell + persona bundle atomically."""
    destination = Path(destination).resolve()
    if destination.is_symlink() or destination.exists():
        raise BuildError('sealed bundle destination must be a new path')
    build_id = build_identity(record_bytes)
    _verify_static_shell(static_shell, json.loads(record_bytes))
    control_build_id = control_build_id_for(static_shell)
    shell_bytes = _snapshot_regular(shell_rbf, MAX_BUNDLE_FILE_BYTES, 'shell.core.rbf')
    shell_sha = hashlib.sha256(shell_bytes).hexdigest()

    persona_entries = []
    files: dict[str, bytes] = {'shell.core.rbf': shell_bytes}
    for pid in selected_personas(personas):
        spec = PERSONAS[pid]
        fname = f'persona_{pid}.rbf'
        data = _snapshot_regular(persona_rbfs[pid], MAX_BUNDLE_FILE_BYTES, fname)
        psha = hashlib.sha256(data).hexdigest()
        files[fname] = data
        persona_entries.append({
            'id': pid,
            'core_id': spec['core_id'],
            'hardware_id': spec['hardware_id'],
            'file': fname,
            'size': len(data),
            'sha256': psha,
            'selection': {
                'base_sha256': shell_sha,
                'persona_sha256': psha,
                'control_build_id': control_build_id,
                'hardware_id': spec['hardware_id'],
                'root_qdb_sha256': root_qdb_sha256,
                'interface_sha256': interface_sha256(),
                'clock_reset_sha256': clock_reset_sha256(),
                'pof0_hash': pof0['hash'],
            },
        })

    manifest = {
        'format': BUNDLE_FORMAT,
        'kind': 'de25-hdmi-pr-shell-bundle',
        'contract': CONTRACT,
        'device': DEVICE,
        'programming_profile': PROGRAMMING_PROFILE,
        'build_id': build_id,
        'control_build_id': control_build_id,
        'static_shell': static_shell,
        'root_qdb_sha256': root_qdb_sha256,
        'interface_sha256': interface_sha256(),
        'clock_reset_sha256': clock_reset_sha256(),
        'pof0': pof0,
        'csr_offsets': CSR_OFFSETS,
        'shell': {'file': 'shell.core.rbf', 'size': len(shell_bytes), 'sha256': shell_sha},
        'personas': persona_entries,
    }
    manifest['package_id'] = _manifest_package_id(manifest)

    files['build-inputs.json'] = record_bytes
    files['timing-signoff.json'] = json.dumps(signoff, indent=2, sort_keys=True).encode('utf-8') + b'\n'
    files['manifest.json'] = json.dumps(manifest, indent=2, sort_keys=True).encode('utf-8') + b'\n'

    destination.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix='.hdmi-pr-bundle-', dir=destination.parent) as temp:
        stage = Path(temp) / 'bundle'
        stage.mkdir(mode=0o755)
        for name, data in files.items():
            _write_sealed(stage / name, data)
        _publish_no_replace(stage, destination)
    verify_bundle(destination)
    return destination


# Build cache ----------------------------------------------------------------
#
# The cache sits outside the source tree and holds two kinds of entry, both
# indexed by key under <cache>/static or <cache>/persona and pointing at
# content-addressed blobs under <cache>/blobs:
#
# * static/<key>.json: the final static snapshot (root_b2.qdb), the packaged
#   shell.core.rbf, the pr_base_b2 compile row (timing and SOF POF0 evidence)
#   and the shell.core.rbf PFG integrity row. key = static_cache_key(static
#   shell identity and installed Quartus contents).
# * persona/<key>.json: one persona's slot0 RBF and its compile row (timing,
#   root-partition reuse, slot0 integrity and POF0 evidence). key binds the
#   static key, root_qdb_sha256, the persona spec and the persona's own inputs.
#
# Entries are written only after the whole build has passed sign-off and the
# end-of-build input re-check. Every reuse re-hashes the blob it copies and
# re-runs the row checks; an entry that fails is rejected and rebuilt.
CACHE_FORMAT = 2
CACHE_ENV = 'FES_DE25_HDMI_PR_CACHE_DIR'
CACHE_DOMAIN = b'fes-de25-hdmi-pr-build-cache'
STATIC_CACHE_KIND = 'de25-hdmi-pr-static-snapshot'
PERSONA_CACHE_KIND = 'de25-hdmi-pr-persona'
MAX_CACHE_META_BYTES = 16 * 1024 * 1024


class CacheRejected(Exception):
    """A cache entry exists but cannot be reused; the part is rebuilt."""


def default_cache_dir() -> Path:
    base = os.environ.get('XDG_CACHE_HOME') or str(Path.home() / '.cache')
    return Path(base) / 'fes' / 'de25-hdmi-pr-shell'


def _within(path: Path, parent: Path) -> bool:
    return path == parent or parent in path.parents


def resolve_cache_dir(root: Path, cache_dir=None, *, toolchain_cache_root=None) -> Path:
    """Choose the build cache directory; refuse one inside the source tree or the toolchain cache."""
    chosen = Path(cache_dir or os.environ.get(CACHE_ENV) or default_cache_dir()).expanduser().resolve()
    top = Path(subprocess.check_output(['git', 'rev-parse', '--show-toplevel'],
                                       cwd=Path(root), text=True).strip()).resolve()
    if _within(chosen, top) or _within(top, chosen):
        raise BuildError(f'HDMI+PR build cache must live outside the source tree {top}: {chosen}')
    if toolchain_cache_root:
        toolchain = Path(toolchain_cache_root).expanduser().resolve()
        if _within(chosen, toolchain) or _within(toolchain, chosen):
            raise BuildError(f'HDMI+PR build cache must not overlap --toolchain-cache-root {toolchain}: {chosen}')
    return chosen


def _cache_key(kind: bytes, material: dict) -> str:
    return hashlib.sha256(CACHE_DOMAIN + b'\0' + kind + b'\0' + _canonical_json(material)).hexdigest()


def quartus_cache_fingerprint(identities: dict, execution: dict, paths: dict) -> dict:
    """Use the already recorded installation digest without its host-specific path."""
    install = str(paths['quartus'].parent.parent.parent)
    return {'version': identities['quartus'].split(' sha256:')[0],
            'installation_sha256': execution['installations'][install]}


def static_cache_key(static_shell: dict, quartus_fingerprint: dict) -> str:
    """Key of the static snapshot entry and the installed Quartus contents."""
    return _cache_key(b'static', {'format': CACHE_FORMAT, 'kind': STATIC_CACHE_KIND,
                                  'static_shell': static_shell, 'quartus_fingerprint': quartus_fingerprint})


def persona_cache_material(static_key: str, root_qdb_sha256: str, pid: str, source_inputs: dict) -> dict:
    """Everything a persona compile reads that its cache key must bind."""
    return {
        'format': CACHE_FORMAT,
        'kind': PERSONA_CACHE_KIND,
        'static_key': static_key,
        'root_qdb_sha256': root_qdb_sha256,
        'persona': pid,
        'spec': PERSONAS[pid],
        'source_inputs': source_inputs,
    }


def persona_cache_key(material: dict) -> str:
    return _cache_key(b'persona', material)


def _fsync_dir(path: Path) -> None:
    fd = os.open(path, os.O_RDONLY | getattr(os, 'O_DIRECTORY', 0))
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


class BuildCache:
    """Content-addressed blobs plus per-key JSON entries, written temp + fsync + rename."""

    def __init__(self, directory: Path):
        self.directory = Path(directory)
        for sub in ('blobs', 'static', 'persona', 'tmp'):
            (self.directory / sub).mkdir(parents=True, exist_ok=True)

    def _publish(self, temporary: Path, final: Path) -> None:
        os.chmod(temporary, 0o444)
        os.replace(temporary, final)
        _fsync_dir(final.parent)

    def _read_blob(self, ref, sink=None) -> None:
        if not isinstance(ref, dict):
            raise CacheRejected('blob reference is malformed')
        digest, size = ref.get('sha256'), ref.get('size')
        if HEX64_RE.fullmatch(digest if isinstance(digest, str) else '') is None or type(size) is not int or size <= 0:
            raise CacheRejected('blob reference is malformed')
        path = self.directory / 'blobs' / digest
        try:
            fd = os.open(path, os.O_RDONLY | getattr(os, 'O_CLOEXEC', 0) | getattr(os, 'O_NOFOLLOW', 0))
        except OSError as exc:
            raise CacheRejected(f'blob {digest} is unreadable: {exc.strerror}') from exc
        hasher = hashlib.sha256()
        count = 0
        with os.fdopen(fd, 'rb') as stream:
            if not stat.S_ISREG(os.fstat(stream.fileno()).st_mode):
                raise CacheRejected(f'blob {digest} is not a regular file')
            while chunk := stream.read(1 << 20):
                hasher.update(chunk)
                count += len(chunk)
                if sink is not None:
                    sink.write(chunk)
        if count != size or hasher.hexdigest() != digest:
            raise CacheRejected(f'blob {digest} hash or size differs from its entry (corrupt)')

    def verify_blob(self, ref) -> None:
        self._read_blob(ref)

    def restore_blob(self, ref, destination: Path) -> None:
        """Copy a blob to a new path, hashing the bytes as they are copied."""
        destination = Path(destination)
        destination.parent.mkdir(parents=True, exist_ok=True)
        with destination.open('xb') as out:
            try:
                self._read_blob(ref, out)
                out.flush()
                os.fsync(out.fileno())
            except BaseException:
                out.close()
                destination.unlink()
                raise

    def put_blob(self, source: Path) -> dict:
        fd, name = tempfile.mkstemp(prefix='.blob-', dir=self.directory / 'tmp')
        temporary = Path(name)
        try:
            hasher = hashlib.sha256()
            size = 0
            with os.fdopen(fd, 'wb') as out, Path(source).open('rb') as stream:
                while chunk := stream.read(1 << 20):
                    hasher.update(chunk)
                    size += len(chunk)
                    out.write(chunk)
                out.flush()
                os.fsync(out.fileno())
            ref = {'sha256': hasher.hexdigest(), 'size': size}
            try:
                self.verify_blob(ref)
                temporary.unlink()
            except CacheRejected:
                self._publish(temporary, self.directory / 'blobs' / ref['sha256'])
            return ref
        finally:
            temporary.unlink(missing_ok=True)

    def _entry_path(self, kind: str, key: str) -> Path:
        if kind not in ('static', 'persona') or HEX64_RE.fullmatch(key) is None:
            raise BuildError('invalid HDMI+PR cache entry reference')
        return self.directory / kind / f'{key}.json'

    def get_entry(self, kind: str, key: str) -> dict | None:
        path = self._entry_path(kind, key)
        if not os.path.lexists(path):
            return None
        try:
            doc = json.loads(_snapshot_regular(path, MAX_CACHE_META_BYTES, 'cache entry'))
        except (OSError, ValueError) as exc:
            raise CacheRejected(f'entry is unreadable: {exc}') from exc
        if not isinstance(doc, dict):
            raise CacheRejected('entry is not a JSON object')
        return doc

    def put_entry(self, kind: str, key: str, doc: dict) -> None:
        final = self._entry_path(kind, key)
        fd, name = tempfile.mkstemp(prefix='.entry-', dir=self.directory / 'tmp')
        temporary = Path(name)
        try:
            with os.fdopen(fd, 'wb') as out:
                out.write(json.dumps(doc, indent=2, sort_keys=True).encode('utf-8') + b'\n')
                out.flush()
                os.fsync(out.fileno())
            self._publish(temporary, final)
        finally:
            temporary.unlink(missing_ok=True)


def load_static_entry(cache: BuildCache, key: str, static_shell: dict, quartus_fingerprint: dict) -> dict | None:
    """Return a verified static snapshot entry, None on a miss, or raise CacheRejected."""
    doc = cache.get_entry('static', key)
    if doc is None:
        return None
    if (doc.get('format') != CACHE_FORMAT or doc.get('kind') != STATIC_CACHE_KIND or doc.get('key') != key
            or doc.get('static_shell') != static_shell or doc.get('quartus_fingerprint') != quartus_fingerprint
            or static_cache_key(doc['static_shell'], doc['quartus_fingerprint']) != key):
        raise CacheRejected('static entry identity differs from its key')
    row = doc.get('base_row')
    if not isinstance(row, dict):
        raise CacheRejected('static entry lacks its pr_base_b2 evidence')
    try:
        pof = base_pof_identity(row)
        signoff_row('pr_base_b2', row, pof)
    except BuildError as exc:
        raise CacheRejected('static entry evidence fails sign-off: ' + str(exc)) from exc
    shell_pfg = doc.get('shell_pfg')
    if (not isinstance(shell_pfg, dict) or shell_pfg.get('integrity') != 'OK'
            or (shell_pfg.get('region_id'), shell_pfg.get('hash')) != pof):
        raise CacheRejected('static entry shell.core.rbf integrity or POF0 evidence differs')
    cache.verify_blob(doc.get('root_qdb'))
    cache.verify_blob(doc.get('shell_rbf'))
    return doc


def load_persona_entry(cache: BuildCache, key: str, material: dict, base_pof: tuple[str, str]) -> dict | None:
    """Return a verified persona entry, None on a miss, or raise CacheRejected."""
    doc = cache.get_entry('persona', key)
    if doc is None:
        return None
    stored = doc.get('material')
    if not isinstance(stored, dict) or stored.get('root_qdb_sha256') != material['root_qdb_sha256']:
        raise CacheRejected('persona entry was compiled against root_qdb_sha256 '
                            f'{(stored or {}).get("root_qdb_sha256")!r}, not {material["root_qdb_sha256"]}')
    if (doc.get('format') != CACHE_FORMAT or doc.get('kind') != PERSONA_CACHE_KIND or doc.get('key') != key
            or stored != material or persona_cache_key(stored) != key):
        raise CacheRejected('persona entry identity differs from its key')
    row = doc.get('row')
    rev = PERSONAS[material['persona']]['revision']
    if not isinstance(row, dict):
        raise CacheRejected(f'persona entry lacks its {rev} evidence')
    try:
        signoff_row(rev, row, base_pof)
    except BuildError as exc:
        raise CacheRejected('persona entry evidence fails sign-off: ' + str(exc)) from exc
    cache.verify_blob(doc.get('rbf'))
    return doc


def _load_explore(root: Path):
    return common.scanout(root).load(Path(root) / EXPLORE_SCRIPT, 'de25_hdmi_pr_shell_explore')


def _note_rejected(part: str, key: str, reason: str) -> None:
    print(f'de25-hdmi-pr-shell: cache: rejected {part} entry {key}: {reason}; rebuilding it', file=sys.stderr)


def build(root=ROOT, *, quartus_root, vendor_archive, output=None, package_output=None,
          personas=PERSONA_ORDER, placement=REVIEWED_PLACEMENT,
          routing=REVIEWED_ROUTING, compile_only=False, license_file=None,
          toolchain_cache_root=None, cache_dir=None, use_cache=True):
    """Compile and seal the DE25 persistent HDMI+PR shell and selected core personas.

    With the build cache, the static shell compiles only when its snapshot is
    not cached, and only the personas without a cache entry compile.
    """
    root = Path(root).resolve()
    personas = selected_personas(personas)
    if vendor_archive is None:
        raise BuildError('DE25 HDMI+PR shell requires --vendor-archive or FES_DE25_VENDOR_ARCHIVE')
    if not compile_only and (placement, routing) != (REVIEWED_PLACEMENT, REVIEWED_ROUTING):
        raise BuildError('sealed HDMI+PR shell requires the reviewed placement and routing regions')
    if compile_only and package_output is not None:
        raise BuildError('compile-only cannot select a package destination')
    if '486sx' in personas:
        toolchain_dir = Path(toolchain_cache_root) if toolchain_cache_root else None
        if toolchain_dir is None or not toolchain_dir.is_dir():
            raise BuildError('486sx persona requires --toolchain-cache-root or FES_TOOLCHAIN_CACHE_ROOT')
    repository, revision = _require_clean_source(root, pinned_inputs=(RECIPE, ABI))
    cache = None
    if use_cache:
        cache = BuildCache(resolve_cache_dir(root, cache_dir, toolchain_cache_root=toolchain_cache_root))
    builder = common.scanout(root)
    paths, identities = common.authenticate_tools(builder, quartus_root)
    explore = _load_explore(root)
    tools = explore.resolve_quartus(paths['quartus'].parent.parent)
    hps = explore.load(root / 'boards/de25nano/hps/build.py', 'de25_hdmi_pr_hps')

    with tempfile.TemporaryDirectory(prefix='fes-de25-hdmi-pr-home-') as home:
        env = common.execution_environment(Path(home), paths, license_file=license_file)
        execution = common.execution_inputs(paths, env)
        record = create_build_record(root, repository, revision, identities, execution,
                                     personas=personas, placement=placement, routing=routing)
        selected_id = build_identity(record)
        static_shell = static_shell_for_record(root, record)
        ctrl_id = control_build_id_for(static_shell)
        quartus_fingerprint = quartus_cache_fingerprint(identities, execution, paths)
        static_key = static_cache_key(static_shell, quartus_fingerprint)
        record_inputs = json.loads(record)['source_inputs']
        persona_inputs = {pid: persona_source_inputs(root, record_inputs, static_shell, pid) for pid in personas}

        if output is None:
            parent = root / 'build/de25-hdmi-pr-shell' / selected_id
            parent.mkdir(parents=True, exist_ok=True)
            output = Path(tempfile.mkdtemp(prefix='attempt-', dir=parent))
        else:
            output = Path(output).resolve()
            output.mkdir(parents=True, exist_ok=False)
        (output / 'build-inputs.json').write_bytes(record)
        (output / 'execution.json').write_text(json.dumps(execution, sort_keys=True, indent=2) + '\n')

        run_env = dict(env)
        if '486sx' in personas:
            run_env['FES_TOOLCHAIN_CACHE_ROOT'] = str(Path(toolchain_cache_root).resolve())

        report = {
            'enabled': cache is not None,
            'directory': str(cache.directory) if cache is not None else None,
            'static': {'key': static_key},
            'personas': {pid: {} for pid in personas},
        }
        revisions = {}
        shell_rbf = output / 'shell.core.rbf'
        shell_pfg = None
        root_qdb_sha = None
        static_doc = None
        if cache is not None:
            try:
                static_doc = load_static_entry(cache, static_key, static_shell, quartus_fingerprint)
                if static_doc is not None:
                    cache.restore_blob(static_doc['shell_rbf'], shell_rbf)
            except CacheRejected as exc:
                static_doc = None
                report['static']['rejected'] = str(exc)
                _note_rejected('static snapshot', static_key, str(exc))
        if static_doc is not None:
            revisions['pr_base_b2'] = static_doc['base_row']
            shell_pfg = static_doc['shell_pfg']
            root_qdb_sha = static_doc['root_qdb']['sha256']
        report['static']['source'] = 'cache' if static_doc is not None else 'compiled'

        persona_rbfs: dict[str, Path] = {}
        persona_keys: dict[str, tuple[str, dict]] = {}
        cached_refs: dict[str, dict] = {}

        def lookup_personas(pids):
            base_pof = base_pof_identity(revisions['pr_base_b2'])
            for pid in pids:
                material = persona_cache_material(static_key, root_qdb_sha, pid, persona_inputs[pid])
                key = persona_cache_key(material)
                persona_keys[pid] = (key, material)
                report['personas'][pid]['key'] = key
                if cache is None:
                    continue
                rev = PERSONAS[pid]['revision']
                destination = output / 'persona-rbfs' / f'{rev}.slot0.rbf'
                try:
                    doc = load_persona_entry(cache, key, material, base_pof)
                    if doc is None:
                        continue
                    cache.restore_blob(doc['rbf'], destination)
                except CacheRejected as exc:
                    report['personas'][pid]['rejected'] = str(exc)
                    _note_rejected(f'persona {pid}', key, str(exc))
                    continue
                revisions[rev] = doc['row']
                persona_rbfs[pid] = destination
                cached_refs[pid] = doc['rbf']

        if static_doc is not None:
            lookup_personas(personas)
        pending = [pid for pid in personas if pid not in persona_rbfs]
        compiled: list[str] = []
        project = None
        if static_doc is None or pending:
            with quartus_lease('pro', label=f'de25 hdmi-pr-shell ({",".join(personas)})'):
                with common.controlled_environment(run_env):
                    project, meta = explore.prepare_minimal_hdmi_pr_project(
                        output, Path(vendor_archive).resolve(), tools,
                        ddr_bridge=True, realcore_shell=True, build_id_override=ctrl_id,
                    )
                    extra_qsf = {pid: getattr(explore, f'stage_{pid}_sources')(project, output)
                                 for pid in pending if pid != 'idle'}

                    common_qsf, partition_qsf, sdc_lines = explore.split_qsf((project / 'golden_top.qsf').read_text())
                    reserved = explore.region_qsf(placement, routing)
                    revs = ['pr_base_b2', *(PERSONAS[name]['revision'] for name in pending)]
                    (project / 'golden_top.qpf').write_text(
                        'QUARTUS_VERSION = "26.3"\n' + ''.join(f'PROJECT_REVISION = "{r}"\n' for r in revs)
                    )
                    idle_sdc = 'set_global_assignment -name SDC_FILE fes_link/persona_idle_b2.sdc\n'
                    (project / 'pr_base_b2.qsf').write_text(
                        common_qsf + 'set_global_assignment -name REVISION_TYPE PR_BASE\n' +
                        partition_qsf + reserved +
                        'set_instance_assignment -name EXPORT_PARTITION_SNAPSHOT_FINAL root_b2.qdb -to |\n' +
                        sdc_lines + idle_sdc
                    )
                    for pid in pending:
                        spec = PERSONAS[pid]
                        rev = spec['revision']
                        if pid == 'idle':
                            (project / f'{rev}.qsf').write_text(
                                common_qsf + 'set_global_assignment -name REVISION_TYPE PR_IMPL\n' +
                                'set_instance_assignment -name QDB_FILE_PARTITION root_b2.qdb -to |\n' +
                                partition_qsf + sdc_lines + idle_sdc
                            )
                        else:
                            (project / f'{rev}.qsf').write_text(
                                common_qsf + 'set_global_assignment -name REVISION_TYPE PR_IMPL\n' +
                                'set_instance_assignment -name QDB_FILE_PARTITION root_b2.qdb -to |\n' +
                                partition_qsf + extra_qsf[pid] +
                                f'set_instance_assignment -name ENTITY_REBINDING {spec["entity"]} -to slot_inst\n' +
                                sdc_lines
                            )

                    if static_doc is not None:
                        try:
                            cache.restore_blob(static_doc['root_qdb'], project / 'root_b2.qdb')
                        except CacheRejected as exc:
                            raise BuildError('cached root_b2.qdb changed after it was verified: ' + str(exc)) from exc
                    else:
                        revisions['pr_base_b2'] = explore.compile_and_analyze_rev(
                            tools, project, output, 'pr_base_b2', is_base=True,
                            base_pof=None, log_prefix='hdmi-pr-shell',
                        )
                        base_pof_identity(revisions['pr_base_b2'])
                        root_qdb_sha = sha(project / 'root_b2.qdb')

                        # Package static shell core.rbf with HPS FIRST bootloader image.
                        hps_work = output / 'hps-shell-work'
                        hps_proj = hps_work / 'project'
                        (hps_proj / 'software/u-boot/spl').mkdir(parents=True, exist_ok=True)
                        shutil.copy2(project / 'golden_top.qsf', hps_proj / 'golden_top.qsf')
                        shutil.copy2(project / 'software/u-boot/spl/u-boot-spl-dtb.hex',
                                     hps_proj / 'software/u-boot/spl/u-boot-spl-dtb.hex')
                        staged_sof = hps_work / 'pr_base_b2.sof'
                        shutil.copy2(project / 'output_files/pr_base_b2.sof', staged_sof)
                        hps.linux_configuration_artifacts(
                            hps_work, tools['quartus_sh'], staged_sof, hps_initialization='HPS FIRST',
                        )
                        shutil.copyfile(hps_work / 'linux-boot.core.rbf', shell_rbf)
                        shell_pfg = explore.inspect_pfg(tools, shell_rbf, output, output / 'pfg-shell-core',
                                                        check_integrity=True)

                        # A persona built against byte-identical root_b2.qdb
                        # under the same static key is still reusable.
                        lookup_personas(pending)
                        pending = [pid for pid in pending if pid not in persona_rbfs]

                    base_sof = revisions['pr_base_b2']['pfg']['sof']
                    for pid in pending:
                        rev = PERSONAS[pid]['revision']
                        revisions[rev] = explore.compile_and_analyze_rev(
                            tools, project, output, rev, is_base=False,
                            base_pof=base_sof, log_prefix='hdmi-pr-shell',
                        )
                        persona_rbfs[pid] = project / 'output_files' / f'{rev}.slot0.rbf'
                        compiled.append(pid)

        signoff = signoff_check(revisions, personas)
        (output / 'timing-signoff.json').write_text(json.dumps(signoff, indent=2, sort_keys=True) + '\n')
        if shell_pfg.get('integrity') != 'OK' or (shell_pfg.get('region_id'), shell_pfg.get('hash')) != (
                signoff['pof0']['region_id'], signoff['pof0']['hash']):
            raise BuildError('shell.core.rbf failed PFG integrity or POF0 identity check')

        if (_require_clean_source(root, pinned_inputs=(RECIPE, ABI)) != (repository, revision)
                or common.authenticate_tools(builder, quartus_root) != (paths, identities)
                or common.execution_inputs(paths, env) != execution
                or create_build_record(root, repository, revision, identities, execution,
                                       personas=personas, placement=placement, routing=routing) != record):
            raise BuildError('HDMI+PR shell source/tool/execution inputs changed during build')
        if project is not None and sha(project / 'root_b2.qdb') != root_qdb_sha:
            raise BuildError('root_b2.qdb changed while the personas compiled against it')

        parts = {'shell.core.rbf': sha(shell_rbf)}
        parts.update({f'persona_{pid}.rbf': sha(persona_rbfs[pid]) for pid in personas})
        if static_doc is not None and parts['shell.core.rbf'] != static_doc['shell_rbf']['sha256']:
            raise BuildError('restored shell.core.rbf differs from its cache entry')
        for pid, ref in cached_refs.items():
            if parts[f'persona_{pid}.rbf'] != ref['sha256']:
                raise BuildError(f'restored persona {pid} RBF differs from its cache entry')

        if cache is not None:
            if static_doc is None:
                qdb_ref = cache.put_blob(project / 'root_b2.qdb')
                shell_ref = cache.put_blob(shell_rbf)
                if qdb_ref['sha256'] != root_qdb_sha or shell_ref['sha256'] != parts['shell.core.rbf']:
                    raise BuildError('static snapshot changed while it was cached')
                cache.put_entry('static', static_key, {
                    'format': CACHE_FORMAT,
                    'kind': STATIC_CACHE_KIND,
                    'key': static_key,
                    'static_shell': static_shell,
                    'quartus_fingerprint': quartus_fingerprint,
                    'root_qdb': qdb_ref,
                    'shell_rbf': shell_ref,
                    'base_row': revisions['pr_base_b2'],
                    'shell_pfg': shell_pfg,
                })
            for pid in compiled:
                key, material = persona_keys[pid]
                ref = cache.put_blob(persona_rbfs[pid])
                if ref['sha256'] != parts[f'persona_{pid}.rbf']:
                    raise BuildError(f'persona {pid} RBF changed while it was cached')
                cache.put_entry('persona', key, {
                    'format': CACHE_FORMAT,
                    'kind': PERSONA_CACHE_KIND,
                    'key': key,
                    'material': material,
                    'rbf': ref,
                    'row': revisions[PERSONAS[pid]['revision']],
                })
        for pid in personas:
            report['personas'][pid]['source'] = 'compiled' if pid in compiled else 'cache'

        (output / 'build-summary.json').write_text(json.dumps({
            'build_id': selected_id,
            'control_build_id': ctrl_id,
            'revision': revision,
            'contract': CONTRACT,
            'personas': list(personas),
            'package_timing_admission': signoff['package_timing_admission'],
            'root_qdb_sha256': root_qdb_sha,
            'pof0': signoff['pof0'],
            'cache': report,
            'compiled_revisions': ([] if static_doc is not None else ['pr_base_b2']) +
                                  [PERSONAS[pid]['revision'] for pid in compiled],
            'parts_sha256': parts,
        }, indent=2, sort_keys=True) + '\n')

        if compile_only:
            return output
        destination = Path(package_output or (root / 'build/packages/de25-hdmi-pr-shell' / selected_id))
        bundle = export_bundle(
            destination,
            record_bytes=record,
            signoff=signoff,
            shell_rbf=shell_rbf,
            persona_rbfs=persona_rbfs,
            root_qdb_sha256=root_qdb_sha,
            pof0=signoff['pof0'],
            static_shell=static_shell,
            personas=personas,
        )
        manifest = json.loads((bundle / 'manifest.json').read_bytes())
        sealed = {'shell.core.rbf': manifest['shell']['sha256']}
        sealed.update({entry['file']: entry['sha256'] for entry in manifest['personas']})
        if sealed != parts:
            raise BuildError('sealed bundle payloads differ from the assembled parts')
        return bundle


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--root', type=Path, default=ROOT)
    parser.add_argument('--quartus-root', default=os.environ.get('QUARTUS_ROOTDIR', ''))
    parser.add_argument('--license-file', type=Path)
    parser.add_argument('--vendor-archive', type=Path, default=os.environ.get('FES_DE25_VENDOR_ARCHIVE') or None)
    parser.add_argument('--toolchain-cache-root', type=Path,
                        default=os.environ.get('FES_TOOLCHAIN_CACHE_ROOT') or None)
    parser.add_argument('--build-cache-dir', type=Path, default=None,
                        help=f'HDMI+PR build cache (default: ${CACHE_ENV}, else '
                             '$XDG_CACHE_HOME/fes/de25-hdmi-pr-shell); must be outside the source tree')
    parser.add_argument('--no-build-cache', action='store_true',
                        help='compile the static shell and every persona; neither read nor write the build cache')
    parser.add_argument('--personas', default=','.join(PERSONA_ORDER))
    parser.add_argument('--placement', default=REVIEWED_PLACEMENT)
    parser.add_argument('--routing', default=REVIEWED_ROUTING)
    parser.add_argument('--output', type=Path)
    parser.add_argument('--package-output', type=Path)
    parser.add_argument('--compile-only', action='store_true')
    parser.add_argument('--verify', type=Path)
    parser.add_argument('--verify-archive', type=Path)
    parser.add_argument('--sign', type=Path)
    parser.add_argument('--sign-output', type=Path)
    parser.add_argument('--pack', type=Path)
    parser.add_argument('--archive-output', type=Path)
    parser.add_argument('--signing-key', type=Path)
    parser.add_argument('--verify-key', action='append', default=[])
    parser.add_argument('--require-signature', action='store_true')
    args = parser.parse_args(argv)
    try:
        if args.verify:
            print(json.dumps(verify_bundle(
                args.verify.resolve(),
                verify_keys=args.verify_key or None,
                require_signature=args.require_signature,
            ), indent=2, sort_keys=True))
            return 0
        if args.verify_archive:
            print(json.dumps(verify_archive(
                args.verify_archive.resolve(),
                verify_keys=args.verify_key or None,
                require_signature=args.require_signature,
            ), indent=2, sort_keys=True))
            return 0
        if args.sign:
            if not args.sign_output or not args.signing_key:
                raise BuildError('--sign requires --sign-output and --signing-key')
            print(sign_bundle(args.sign.resolve(), args.sign_output.resolve(), args.signing_key.resolve()))
            return 0
        if args.pack:
            if not args.archive_output:
                raise BuildError('--pack requires --archive-output')
            print(pack_archive(
                args.pack.resolve(),
                args.archive_output.resolve(),
                signing_key=args.signing_key.resolve() if args.signing_key else None,
            ))
            return 0
        print(build(
            root=args.root,
            quartus_root=args.quartus_root,
            vendor_archive=args.vendor_archive,
            output=args.output,
            package_output=args.package_output,
            personas=selected_personas(args.personas),
            placement=args.placement,
            routing=args.routing,
            compile_only=args.compile_only,
            license_file=args.license_file,
            toolchain_cache_root=args.toolchain_cache_root,
            cache_dir=args.build_cache_dir,
            use_cache=not args.no_build_cache,
        ))
        return 0
    except (OSError, ValueError, RuntimeError, subprocess.CalledProcessError) as error:
        parser.exit(1, 'de25-hdmi-pr-shell: ' + str(error) + '\n')


if __name__ == '__main__':
    raise SystemExit(main())
