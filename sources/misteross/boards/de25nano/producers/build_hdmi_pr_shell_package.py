#!/usr/bin/env python3
"""Build and verify sealed DE25 persistent HDMI+PR shell + persona bundles."""
from __future__ import annotations

QUARTUS_NEEDS_VENDOR = 'de25'

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess
import sys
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
PROGRAMMING_PROFILE = 'de25-linux-computer-v1'
DEVICE = 'A5EB013BB23BE4SCS'
REVIEWED_PLACEMENT = 'X2 Y5 X100 Y49'
REVIEWED_ROUTING = 'X1 Y4 X101 Y50'
EXPECTED_REGION_ID = '0x01000000'
MAX_BUNDLE_FILE_BYTES = 33_554_432
HEX32_RE = re.compile(r'[0-9a-f]{32}\Z')
HEX64_RE = re.compile(r'[0-9a-f]{64}\Z')
REGION_RE = re.compile(r'(?:X[0-9]+ Y[0-9]+ X[0-9]+ Y[0-9]+(?:\s*;\s*|\s+|$))+')

CSR_OFFSETS = {
    'fes_pr_control': '0x10700',
    'fes_pr_bridge_computer': '0x10300',
    'fes_pr_bridge_win_ctrl': '0x10400',
}

PERSONA_ORDER = ('idle', 'zx81', '486sx', 'pong', 'riscv')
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
}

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


def control_build_id_for(build_id: str) -> str:
    """Derive the 32-hex PR controller BUILD_ID cleanly from package build_id."""
    if HEX32_RE.fullmatch(build_id or '') is None or build_id == '0' * 32:
        raise BuildError('build_id must be nonzero 32-hex lowercase')
    return hashlib.sha256(b'fes-de25-hdmi-pr-control-v1\0' + build_id.encode('ascii')).hexdigest()[:32]


def _require_clean_source(root, *, identity_version=2, pinned_inputs=(RECIPE, ABI)):
    if tuple(pinned_inputs) != (RECIPE, ABI):
        raise BuildError('DE25 HDMI+PR shell requires its pinned recipe and ABI inputs')
    return require_clean_source(Path(root), identity_version=identity_version, pinned_inputs=pinned_inputs)


def _authenticate_tools(root, *, cache_root=None):
    return common._authenticate_tools(root, cache_root=cache_root)


def _repo_rel(path: str) -> str:
    prefix = 'sources/misteross/'
    return path[len(prefix):] if path.startswith(prefix) else path


def source_roots_for(root: Path, personas: tuple[str, ...]) -> list[str]:
    """Return sorted closed source roots covering the shell and selected personas."""
    roots = {
        RECIPE,
        ABI,
        SHELL_DIR,
        EXPLORE_SCRIPT,
        'boards/de25nano/build.py',
        'boards/de25nano/quartus.lock',
        'boards/de25nano/link-proof/fpga/shell.v',
        'boards/de25nano/link-proof/fpga/fes_de25_pr_control_hw.tcl',
        'boards/de25nano/link-proof/generated/fes_de25_pr_control.vh',
        'boards/de25nano/link-proof/clocks.sdc',
        'boards/de25nano/scanout',
        'boards/de25nano/hps',
        'boards/de25nano/package/core_package.py',
        'boards/de25nano/package/export_core_package.py',
        'boards/de25nano/producers/build_menu_package.py',
        'boards/de25nano/producers/build_zx81_package.py',
    }
    if 'zx81' in personas:
        roots.update(zx81_pkg.SOURCE_ROOTS)
        roots.update(('boards/de25nano/zx81', 'boards/de25nano/zx81-hps', 'cores/fes-zx81/openrom'))
        roots.update(_repo_rel(path) for path in zx81_firmware.INPUTS)
    if '486sx' in personas:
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
    if 'pong' in personas:
        roots.update((
            'cores/pong/rtl/pong_game.sv',
            'cores/fes-pong/rtl/fes_gp.v',
            'cores/fes-pong/generated/fes_gp.vh',
            'cores/fes-common/rtl/fes_video_720p.v',
            'boards/de25nano/shared-rtl/fes_gp_crossing.v',
        ))
    if 'riscv' in personas:
        roots.update((
            'cores/fes-riscv/rtl',
            'cores/fes-riscv/firmware',
            'cores/fes-common/rtl/riscv',
            'cores/fes-common/rtl/fes_video_720p.v',
            'cores/fes-common/rtl/fes_application_gp.v',
            'cores/fes-common/generated/fes_application.vh',
            'boards/de25nano/shared-rtl/fes_gp_crossing.v',
        ))
    for module in ('quartus_tools', 'fes_build_common', 'functional_execution',
                   'source_closure', 'compiler_read_audit', 'build_pc386_firmware'):
        roots.update(common.script_imports(module, root))
    return sorted(roots)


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


def signoff_check(revisions: dict, personas: tuple[str, ...]) -> dict:
    """Validate closed timing, root_partition snapshot reuse, POF0 identity, and integrity."""
    personas = selected_personas(personas)
    expected_revs = ['pr_base_b2', *(PERSONAS[name]['revision'] for name in personas)]
    if set(revisions) != set(expected_revs):
        raise BuildError('compiled revisions differ from selected shell and personas')
    base = revisions['pr_base_b2']
    base_sof = (base.get('pfg') or {}).get('sof') or {}
    base_pof = (base_sof.get('region_id'), base_sof.get('hash'))
    if (base.get('status') != 'pass'
            or base_pof[0] != EXPECTED_REGION_ID
            or HEX64_RE.fullmatch(base_pof[1] or '') is None
            or base_pof[1] == '0' * 64):
        raise BuildError('base revision lacks a valid POF0 region identity')

    checked = {}
    for rev in expected_revs:
        row = revisions[rev]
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
        else:
            if row.get('root_partition_reused') is not True:
                raise BuildError(f'{rev} did not reuse final root_partition snapshot')
            slot = (row.get('pfg') or {}).get('slot0_rbf') or {}
            if (slot.get('integrity') != 'OK'
                    or slot.get('device') != DEVICE
                    or (slot.get('region_id'), slot.get('hash')) != base_pof):
                raise BuildError(f'{rev} failed slot0 integrity or POF0 identity check')
            entry['root_partition_reused'] = True
            entry['integrity'] = 'OK'
            entry['pof0'] = {'region_id': slot['region_id'], 'hash': slot['hash']}
        checked[rev] = entry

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


def verify_bundle(bundle: Path) -> dict:
    """Offline fail-closed verification of a sealed DE25 persistent HDMI+PR shell bundle."""
    bundle = Path(bundle)
    if bundle.is_symlink() or not bundle.is_dir():
        raise BuildError('HDMI+PR bundle must be a regular directory')
    manifest_bytes = _snapshot_regular(bundle / 'manifest.json', MAX_BUNDLE_FILE_BYTES, 'manifest.json')
    manifest = json.loads(manifest_bytes)
    if (manifest.get('format') != 1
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
    if manifest.get('control_build_id') != control_build_id_for(expected_build_id):
        raise BuildError('HDMI+PR bundle control_build_id differs from build_id')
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
    if actual_files != expected_files:
        raise BuildError('HDMI+PR bundle file set differs')
    for name in sorted(expected_files):
        path = bundle / name
        if path.is_symlink() or not path.is_file() or not _is_read_only(path):
            raise BuildError('HDMI+PR bundle file is writable or not regular: ' + name)
    return manifest


def export_bundle(destination: Path, *, record_bytes: bytes, signoff: dict, shell_rbf: Path,
                  persona_rbfs: dict[str, Path], root_qdb_sha256: str, pof0: dict,
                  control_build_id: str, personas: tuple[str, ...]) -> Path:
    """Publish a deterministic read-only sealed shell + persona bundle atomically."""
    destination = Path(destination).resolve()
    if destination.is_symlink() or destination.exists():
        raise BuildError('sealed bundle destination must be a new path')
    build_id = build_identity(record_bytes)
    if control_build_id != control_build_id_for(build_id):
        raise BuildError('control_build_id differs from build_id')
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
        'format': 1,
        'kind': 'de25-hdmi-pr-shell-bundle',
        'contract': CONTRACT,
        'device': DEVICE,
        'programming_profile': PROGRAMMING_PROFILE,
        'build_id': build_id,
        'control_build_id': control_build_id,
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


def _load_explore(root: Path):
    return common.scanout(root).load(Path(root) / EXPLORE_SCRIPT, 'de25_hdmi_pr_shell_explore')


def build(root=ROOT, *, quartus_root, vendor_archive, output=None, package_output=None,
          personas=PERSONA_ORDER, placement=REVIEWED_PLACEMENT,
          routing=REVIEWED_ROUTING, compile_only=False, license_file=None,
          toolchain_cache_root=None):
    """Compile and seal the DE25 persistent HDMI+PR shell and selected core personas."""
    root = Path(root).resolve()
    personas = selected_personas(personas)
    if vendor_archive is None:
        raise BuildError('DE25 HDMI+PR shell requires --vendor-archive or FES_DE25_VENDOR_ARCHIVE')
    if not compile_only and (placement, routing) != (REVIEWED_PLACEMENT, REVIEWED_ROUTING):
        raise BuildError('sealed HDMI+PR shell requires the reviewed placement and routing regions')
    if compile_only and package_output is not None:
        raise BuildError('compile-only cannot select a package destination')
    if '486sx' in personas:
        cache_dir = Path(toolchain_cache_root) if toolchain_cache_root else None
        if cache_dir is None or not cache_dir.is_dir():
            raise BuildError('486sx persona requires --toolchain-cache-root or FES_TOOLCHAIN_CACHE_ROOT')
    repository, revision = _require_clean_source(root, pinned_inputs=(RECIPE, ABI))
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
        ctrl_id = control_build_id_for(selected_id)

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

        with quartus_lease('pro', label=f'de25 hdmi-pr-shell ({",".join(personas)})'):
            with common.controlled_environment(run_env):
                project, meta = explore.prepare_minimal_hdmi_pr_project(
                    output, Path(vendor_archive).resolve(), tools,
                    ddr_bridge=True, realcore_shell=True, build_id_override=ctrl_id,
                )
                extra_qsf = {}
                if 'zx81' in personas:
                    extra_qsf['zx81'] = explore.stage_zx81_sources(project, output)
                if '486sx' in personas:
                    extra_qsf['486sx'] = explore.stage_486sx_sources(project, output)
                if 'pong' in personas:
                    extra_qsf['pong'] = explore.stage_pong_sources(project, output)
                if 'riscv' in personas:
                    extra_qsf['riscv'] = explore.stage_riscv_sources(project, output)

                common_qsf, partition_qsf, sdc_lines = explore.split_qsf((project / 'golden_top.qsf').read_text())
                reserved = explore.region_qsf(placement, routing)
                revs = ['pr_base_b2', *(PERSONAS[name]['revision'] for name in personas)]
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
                for pid in personas:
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

                revisions = {}
                base_pof = None
                for rev in revs:
                    res = explore.compile_and_analyze_rev(
                        tools, project, output, rev, is_base=(rev == 'pr_base_b2'),
                        base_pof=base_pof, log_prefix='hdmi-pr-shell',
                    )
                    if rev == 'pr_base_b2':
                        base_pof = res['pfg']['sof']
                    revisions[rev] = res

                signoff = signoff_check(revisions, personas)
                (output / 'timing-signoff.json').write_text(json.dumps(signoff, indent=2, sort_keys=True) + '\n')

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
                shell_rbf = output / 'shell.core.rbf'
                shutil.copyfile(hps_work / 'linux-boot.core.rbf', shell_rbf)
                shell_pfg = explore.inspect_pfg(tools, shell_rbf, output, output / 'pfg-shell-core', check_integrity=True)
                if shell_pfg.get('integrity') != 'OK' or (shell_pfg.get('region_id'), shell_pfg.get('hash')) != (
                        signoff['pof0']['region_id'], signoff['pof0']['hash']):
                    raise BuildError('shell.core.rbf failed PFG integrity or POF0 identity check')

        if (_require_clean_source(root, pinned_inputs=(RECIPE, ABI)) != (repository, revision)
                or common.authenticate_tools(builder, quartus_root) != (paths, identities)
                or common.execution_inputs(paths, env) != execution
                or create_build_record(root, repository, revision, identities, execution,
                                       personas=personas, placement=placement, routing=routing) != record):
            raise BuildError('HDMI+PR shell source/tool/execution inputs changed during build')

        root_qdb_sha = sha(project / 'root_b2.qdb')
        persona_rbfs = {pid: project / 'output_files' / f'{PERSONAS[pid]["revision"]}.slot0.rbf' for pid in personas}
        (output / 'build-summary.json').write_text(json.dumps({
            'build_id': selected_id,
            'control_build_id': ctrl_id,
            'revision': revision,
            'contract': CONTRACT,
            'personas': list(personas),
            'package_timing_admission': signoff['package_timing_admission'],
            'root_qdb_sha256': root_qdb_sha,
            'pof0': signoff['pof0'],
        }, indent=2, sort_keys=True) + '\n')

        if compile_only:
            return output
        destination = Path(package_output or (root / 'build/packages/de25-hdmi-pr-shell' / selected_id))
        return export_bundle(
            destination,
            record_bytes=record,
            signoff=signoff,
            shell_rbf=shell_rbf,
            persona_rbfs=persona_rbfs,
            root_qdb_sha256=root_qdb_sha,
            pof0=signoff['pof0'],
            control_build_id=ctrl_id,
            personas=personas,
        )


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--root', type=Path, default=ROOT)
    parser.add_argument('--quartus-root', default=os.environ.get('QUARTUS_ROOTDIR', ''))
    parser.add_argument('--license-file', type=Path)
    parser.add_argument('--vendor-archive', type=Path, default=os.environ.get('FES_DE25_VENDOR_ARCHIVE') or None)
    parser.add_argument('--toolchain-cache-root', type=Path,
                        default=os.environ.get('FES_TOOLCHAIN_CACHE_ROOT') or None)
    parser.add_argument('--personas', default=','.join(PERSONA_ORDER))
    parser.add_argument('--placement', default=REVIEWED_PLACEMENT)
    parser.add_argument('--routing', default=REVIEWED_ROUTING)
    parser.add_argument('--output', type=Path)
    parser.add_argument('--package-output', type=Path)
    parser.add_argument('--compile-only', action='store_true')
    parser.add_argument('--verify', type=Path)
    args = parser.parse_args(argv)
    try:
        if args.verify:
            print(json.dumps(verify_bundle(args.verify.resolve()), indent=2, sort_keys=True))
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
        ))
        return 0
    except (OSError, ValueError, RuntimeError, subprocess.CalledProcessError) as error:
        parser.exit(1, 'de25-hdmi-pr-shell: ' + str(error) + '\n')


if __name__ == '__main__':
    raise SystemExit(main())
