#!/usr/bin/env python3
"""Build the DE25 MENU with a canonical pre-synthesis identity; never program it.

Compile-only retains a candidate. Package export additionally requires zero
unreviewed or waived signoff findings and every reported timing check to pass.
There is no byte-identical repeat compile: Quartus 26.3 Pro's fit is not
reproducible across threads or project paths. Physical qualification
and managed-kit acceptance remain separate gates.
"""
from __future__ import annotations

QUARTUS_NEEDS_VENDOR = "de25"

import argparse

from contextlib import contextmanager
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import platform
import re
import shutil
import stat
import subprocess
import sys
import sysconfig
import tempfile
from decimal import Decimal, InvalidOperation

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[3]))

from scripts.input_identity import with_identities
from boards.de25nano.package.core_package import encode_manifest
from boards.de25nano.package.export_core_package import build_identity, encode_build_record, export_package, source_input_closure
from scripts.fes_build_common import AuthenticatedTool, BuildError, _require_clean_source as require_clean_source
from scripts.functional_execution import execution_digest, execution_environment as base_execution_environment
from scripts.source_closure import imports as script_imports
from scripts.compiler_read_audit import POLICY as SOURCE_POLICY
from scripts import quartus_tools
from scripts.quartus_tools import tree_digest
from boards.de25nano.scanout import async_inputs, min_scanout_findings
from boards.de25nano.scanout.build import TIMED_RESET_RELEASE, MANAGED_FABRIC, SHARED_FIFO_RESETS

ROOT = Path(__file__).resolve().parents[3]
RECIPE = 'boards/de25nano/producers/build_menu_package.py'
ABI = 'boards/de25nano/scanout/generated/fes_de25_scanout.vh'
SOURCE_ROOTS = [
    'boards/de25nano/build.py',
    'boards/de25nano/quartus.lock',
    'boards/de25nano/shared-rtl/fes_menu_reader.v',
    'boards/de25nano/shared-rtl/fes_menu_video.v',
    'cores/fes-menu/rtl/fes_menu_pattern_memory.v',
    'cores/fes-splash/rtl',
]
REVIEW_INPUTS = ('boards/de25nano/scanout/async_inputs.py',
                 'boards/de25nano/scanout/async_inputs.tcl',
                 'boards/de25nano/scanout/video_outputs.py',
                 'boards/de25nano/scanout/video_outputs.tcl',
                 'boards/de25nano/scanout/output_reset.py',
                 'boards/de25nano/scanout/output_reset.tcl',
                 'boards/de25nano/scanout/vendor_reference.py',
                 'boards/de25nano/scanout/machine_findings.py',
                 'boards/de25nano/scanout/min_scanout_findings.py',
                 'boards/de25nano/scanout/bridge_reset.py',
                 'boards/de25nano/scanout/bridge_reset.tcl')
DEVICE = 'A5EB013BB23BE4SCS'


def _require_clean_source(root, *, identity_version=2, pinned_inputs=(RECIPE, ABI)):
    if tuple(pinned_inputs) != (RECIPE, ABI):
        raise BuildError('DE25 MENU requires its pinned recipe and ABI inputs')
    return require_clean_source(Path(root), identity_version=identity_version, pinned_inputs=pinned_inputs)


def sha(path):
    with Path(path).open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def scanout(root):
    path = Path(root) / 'boards/de25nano/scanout/build.py'
    spec = importlib.util.spec_from_file_location('de25_menu_scanout', path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def authenticate_tools(builder, quartus_root):
    board = builder.load(ROOT / 'boards/de25nano/build.py', 'de25_menu_tool_locator')
    try:
        with board.de25_quartus_tools():
            lock = quartus_tools.load_quartus_lock(ROOT, 'boards/de25nano/quartus.lock')
            _, tool, version = quartus_tools.locate_quartus(quartus_root, ROOT, lock)
    except quartus_tools.RebuildError as error:
        raise BuildError(str(error)) from error
    tool = tool.resolve()
    install = tool.parent.parent.parent
    paths = {'quartus': tool, 'qsys': install / 'qsys/bin/qsys-script'}
    paths.update({name: tool.with_name('quartus_' + name) for name in ('ipgenerate', 'pfg')})
    for name, path in paths.items():
        if not path.is_file() or not os.access(path, os.X_OK):
            raise BuildError('missing executable DE25 build tool: ' + name)
    identities = {name: version + ' sha256:' + sha(path) for name, path in paths.items()}
    return paths, identities


def _authenticate_tools(root, *, cache_root=None):
    # Quartus is an explicitly selected installed toolchain; the common
    # producer API's source-toolchain cache does not select or replace it.
    paths, identities = authenticate_tools(scanout(root), os.environ.get('QUARTUS_ROOTDIR', ''))
    return {name: AuthenticatedTool(path, identities[name]) for name, path in paths.items()}


_HOST_LICENSE = Path('.altera.quartus') / 'quartus2_lic.dat'
_LICENSE_FILE_ENV = 'FES_DE25_QUARTUS_LICENSE_FILE'


def _license_bytes(path):
    # Snapshot a selected local file. Ambient license servers never enter the
    # controlled compiler environment. Refuse devices and linked files.
    with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), 'rb') as stream:
        info = os.fstat(stream.fileno())
        if not stat.S_ISREG(info.st_mode) or not 0 < info.st_size <= 1024 * 1024:
            raise BuildError('Quartus license must be a nonempty regular file, at most 1 MiB')
        data = stream.read(1024 * 1024 + 1)
        after = os.fstat(stream.fileno())
        if (len(data) != info.st_size or
                (after.st_size, after.st_mtime_ns, after.st_ctime_ns) !=
                (info.st_size, info.st_mtime_ns, info.st_ctime_ns)):
            raise BuildError('Quartus license changed while reading')
        return data


def _existing_license_file(path):
    try:
        return Path(path).is_file()
    except OSError:
        return False


def _ambient_local_license_files():
    # FlexLM accepts colon-separated files and port@host servers. Keep only
    # readable local files; servers stay excluded from the controlled env.
    value = os.environ.get('LM_LICENSE_FILE', '')
    for entry in value.split(os.pathsep):
        entry = entry.strip()
        if entry and '@' not in entry:
            yield Path(entry)


def selected_license_file(license_file=None):
    """Choose the local Quartus license a DE25 compile should snapshot.

    An explicit ``--license-file`` wins. Otherwise use
    ``FES_DE25_QUARTUS_LICENSE_FILE``, a local file named by ``LM_LICENSE_FILE``,
    or the host default ``~/.altera.quartus/quartus2_lic.dat``. Discovery reads
    the caller's real home before the private build HOME replaces it. Missing
    host files leave the previous online-lookup path unchanged.
    """
    if license_file is not None:
        return Path(license_file)
    configured = os.environ.get(_LICENSE_FILE_ENV)
    if configured:
        path = Path(configured)
        if not path.is_absolute():
            raise BuildError(_LICENSE_FILE_ENV + ' must be absolute')
        return path
    for candidate in _ambient_local_license_files():
        if _existing_license_file(candidate):
            return candidate
    try:
        host = Path.home() / _HOST_LICENSE
    except (RuntimeError, OSError):
        return None
    return host if _existing_license_file(host) else None


def execution_environment(home, tools, *, license_file=None):
    env = base_execution_environment(home, tools)
    selected = selected_license_file(license_file)
    if selected is not None:
        # Snapshot the selected bytes once. Later source-file edits cannot change
        # the license the compile uses.
        data = _license_bytes(selected)
        target = Path(home) / 'quartus-license.dat'
        with target.open('xb') as stream:
            stream.write(data)
        target.chmod(0o400)
        env['LM_LICENSE_FILE'] = str(target)
    return env


def license_execution_inputs(env):
    normalized = dict(env, HOME='<private-build-home>')
    if 'LM_LICENSE_FILE' not in env:
        return normalized, None
    path = Path(env['HOME']) / 'quartus-license.dat'
    if env['LM_LICENSE_FILE'] != str(path):
        raise BuildError('Quartus license must be the selected private snapshot')
    data = _license_bytes(path)
    normalized['LM_LICENSE_FILE'] = '<private-build-home>/quartus-license.dat'
    return normalized, {'sha256': hashlib.sha256(data).hexdigest(), 'bytes': len(data)}


def execution_inputs(paths, env, _router_device=0):
    # Quartus reads device databases, Qsys, Tcl, Java and IP outside its shell
    # wrapper. Bind the complete explicitly selected installation, not just sh.
    install = paths['quartus'].parent.parent.parent
    helpers = {'python': Path(sys.executable), 'bash': Path('/bin/bash'), 'sh': Path('/bin/sh')}
    for name in ('as', 'ld', 'git', 'uname', 'dirname', 'basename', 'which',
                 'tail', 'grep', 'sed', 'uniq', 'env', 'locale', 'awk'):
        path = shutil.which(name, path=env['PATH'])
        if path is None:
            raise BuildError('missing DE25 build helper: ' + name)
        helpers[name] = Path(path)
    stdlib = Path(sysconfig.get_path('stdlib'))
    support = {str(p): sha(p) for p in sorted(stdlib.rglob('*')) if p.is_file()
               and not {'__pycache__', 'site-packages', 'dist-packages'} & set(p.relative_to(stdlib).parts)
               and p.suffix not in ('.pyc', '.pyo')}
    if not support:
        raise BuildError('missing Python standard-library support')
    native = paths['quartus'].parent.parent / 'linux64'
    executables = [*helpers.values(),
        *(native / ('quartus_' + name) for name in ('sh', 'map', 'fit', 'asm', 'sta', 'pfg')),
        *(Path(p) for p in support if p.endswith('.so'))]
    # Pro's actual adm/qenv.sh prepends BOTH directories. The 17.0 PC/XT
    # inspector uses only quartus/linux64 and cannot resolve Pro's qcore DLLs.
    loader_paths = (native, install / 'qcore/linux64')
    if not all(path.is_dir() for path in loader_paths):
        raise BuildError('missing Quartus Pro native/qcore loader directory')
    libraries = {}
    for binary in sorted(set(executables)):
        with binary.open('rb') as stream:
            if stream.read(4) != b'\x7fELF':
                continue
        probe_env = dict(env, LD_LIBRARY_PATH=':'.join(map(str, loader_paths))) if binary.parent == native else env
        result = subprocess.run(['/usr/bin/ldd', str(binary)], env=probe_env, capture_output=True, text=True)
        output = result.stdout + result.stderr
        if 'not found' in output or (result.returncode and
                'not a dynamic executable' not in output and 'statically linked' not in output):
            raise BuildError('cannot identify runtime libraries for ' + str(binary))
        for name in re.findall(r'(?:=>\s+|^\s*)(/[^\s]+)', result.stdout, re.M):
            libraries[name] = sha(name)
    for name in ('/etc/os-release', '/etc/ld.so.cache'):
        if Path(name).is_file():
            libraries[name] = sha(name)
    normalized_env, license_inputs = license_execution_inputs(env)
    return {'version': 2, 'toolchain': 'quartus',
        'installations': {str(install): tree_digest(install)},
        'quartus_native_loader_paths': list(map(str, loader_paths)),
        'helpers': {name: {'path': str(p), 'sha256': sha(p)} for name, p in helpers.items()},
        'python': {'executable': sys.executable, 'version': sys.version,
                   'prefix': sys.prefix, 'base_prefix': sys.base_prefix, 'support': support},
        'runtime_libraries': dict(sorted(libraries.items())),
        'system': platform.system(), 'machine': platform.machine(), 'kernel': platform.release(),
        'environment': normalized_env,
        **({'license_file': license_inputs} if license_inputs is not None else {})}


def captured_source_closure(root, source_roots, captured, recipe, review_inputs):
    """Bind the staged board bytes and producer/qualification dependencies.

    The captured builders explicitly materialize their HDL and IP inputs. Their
    capture declarations remain hashed, so selecting another file changes the
    identity. Unrelated board diagnostics and script entrypoints are not inputs.
    The ordinary exporter still re-enumerates and checks every declared root.
    """
    roots = set(source_roots) | set(review_inputs)
    helpers = {recipe, *(name for name in review_inputs if name.startswith('scripts/'))}
    for helper in helpers:
        if (root / 'scripts' / (Path(helper).stem + '.py')).is_file():
            roots.update(script_imports(Path(helper).stem, root))
    roots.update(helpers)
    # Bind this shared producer module, the package marker, and the board-local
    # codec directory without sweeping sibling core producers into every record.
    roots.update({RECIPE, 'boards/de25nano/producers/__init__.py', 'boards/de25nano/package'})
    for module in ('quartus_tools', 'fes_build_common', 'functional_execution',
                   'source_closure', 'compiler_read_audit'):
        roots.update(script_imports(module, root))
    paths = {Path(name).relative_to('sources/misteross').as_posix(): data
             for name, data in captured.items()}
    roots.update(paths)
    roots = sorted(roots)
    closure = source_input_closure(root, roots, policy=SOURCE_POLICY)
    for name, data in paths.items():
        if closure.get(name) != hashlib.sha256(data).hexdigest():
            raise BuildError('captured DE25 source differs from canonical closure: ' + name)
    return roots, closure


def create_build_record(root, repository, revision, identities, execution, captured=None, *, identity_version=2):
    if type(identity_version) is not int or identity_version != 2:
        raise BuildError('DE25 MENU requires functional build identity 2')
    if execution.get('toolchain') != 'quartus' or set(identities) != {'quartus', 'qsys', 'ipgenerate', 'pfg'}:
        raise BuildError('DE25 MENU requires actual controlled Quartus execution inputs')
    root = Path(root).resolve()
    if captured is None:
        captured = scanout(root).capture(revision, minimal_scanout=True, edid=True)
    top = Path(subprocess.check_output(['git', 'rev-parse', '--show-toplevel'], cwd=root, text=True).strip())
    roots, closure = captured_source_closure(root, SOURCE_ROOTS, captured, RECIPE, REVIEW_INPUTS)
    fields = {'format': 2, 'toolchain': 'quartus', 'repository': repository, 'revision': revision,
        'source_path': root.relative_to(top).as_posix(), 'source_roots': roots,
        'source_inputs': closure, 'recipe': RECIPE, 'recipe_sha256': sha(root / RECIPE),
        'abi_definition': ABI, 'abi_definition_sha256': sha(root / ABI), 'dependencies': {},
        'tools': dict(identities), 'parameters': {'core_id': 'fes.menu', 'device': DEVICE,
            'source_closure_policy': SOURCE_POLICY,
            'hps_initialization': 'HPS FIRST', 'linux_dma': True,
            'f2sdram_master_profile': 'scanout-only', 'seed': 1, 'threads': 8,
            'signoff_policy': async_inputs.POLICY,
            'hdmi_output_policy': async_inputs.vendor_reference.POLICY,
            'hdmi_video_timing_policy': async_inputs.video_outputs.POLICY,
            'hdmi_output_reset_review_policy': async_inputs.output_reset.POLICY,
            'reset_release_timing': TIMED_RESET_RELEASE,
            'fabric_initiator_policy': MANAGED_FABRIC,
            'minimal_scanout': True, 'edid': True,
            'minimal_scanout_cdc_review_policy': min_scanout_findings.POLICY,
            'menu_scanout_reset': async_inputs.output_reset.SPLIT_RELEASE,
            'pixel_clock_hz': 74250000, 'system_clock_hz': 100000000,
            'execution_sha256': execution_digest(execution)}}
    if execution.get("selection_only"):
        fields["parameters"]["selection_only"] = True
    return encode_build_record(with_identities(fields, root=root))


# A Design Assistant count: plain, or grouped by thousands as Quartus prints 1,000 and more.
COUNT = r'(\d{1,3}(?:,\d{3})+|\d+)'


def unreviewed_rules(reviewed, rows):
    """How many failed rules no reviewed entry covers.

    Coverage is per rule: each reviewed entry names one failed rule and
    accounts for every one of its rows, and no rule is reviewed twice, so one
    rule's bases can never stand in for another rule's absence.
    """
    reviewed_ids = [entry['id'] for entry in reviewed]
    failed_ids = {r[0] for r in rows if int(r[2])}
    if len(set(reviewed_ids)) != len(reviewed_ids) or not set(reviewed_ids) <= failed_ids:
        raise BuildError('DE25 reviewed signoff findings must each name one distinct failed rule')
    return len(failed_ids - set(reviewed_ids))


def timing_evidence(directory, *, async_review=None, audio_review=None, revision='golden_top'):
    if revision not in ('golden_top', 'base', 'persona_a', 'persona_b'):
        raise BuildError('unknown DE25 timing revision')
    if revision != 'golden_top' and (async_review is not None or audio_review is not None):
        raise BuildError('standard PR revisions cannot inherit internal16K timing reviews')
    directory = Path(directory)
    reports = directory / 'combined/hps/project/output_files'
    # The record selects policy, but it does not get to hide staged or fitted
    # Dreamcast audio. Look for its exclusive physical clock/hierarchy and
    # staged sources independently. Stock and other machine HDMI audio use
    # separate clock names and never stage these Dreamcast files.
    from boards.de25nano.dreamcast import audio as aica, audio_signoff, signoff
    record_path = directory.parent / 'build-inputs.json'
    record = json.loads(record_path.read_text()) if record_path.is_file() else {}
    parameters = record.get('parameters', {})
    audio_record = {'dreamcast_audio', 'dreamcast_aica_wet_dsp'} & parameters.keys()
    if audio_record and record_path.is_symlink():
        raise BuildError('DE25 Dreamcast stereo requires its canonical audio build record')
    dreamcast_audio = bool(audio_record) and signoff.record_audio(record)
    if dreamcast_audio and (revision != 'golden_top' or audio_review is not None):
        raise BuildError('DE25 Dreamcast stereo requires its native fitted audio sidecar')
    project = reports.parent
    audio_sources = ('dreamcast/' + aica.CDC_CONSTRAINTS, 'dreamcast/' + aica.MODULE + '.sv')
    qsf = project / 'golden_top.qsf'
    staged_audio = (any((project / name).exists() or (project / name).is_symlink() for name in audio_sources) or
                    (qsf.is_file() and any(name in qsf.read_text() for name in audio_sources)))
    if staged_audio and not dreamcast_audio:
        raise BuildError('DE25 Dreamcast stereo requires its canonical audio build record')
    drc = (reports / (revision + '.tq.drc.signoff.rpt')).read_text()
    declared = set(re.findall(r'Design Assistant \(Signoff\) Results - (\d+) of (\d+) Rules Failed', drc))
    if len(declared) != 1:
        raise BuildError('missing or inconsistent DE25 signoff summary')
    failed, total = map(int, next(iter(declared)))
    # Quartus groups a count of 1,000 or more with commas (TMC-20602: 4,673).
    rows = [(rule, severity, violations.replace(',', ''), waived.replace(',', '')) for rule, severity, violations, waived in
            re.findall(r'^; ([A-Z]+-\d+) - [^;]+; (Critical|High|Medium|Low|Info)\s*;\s*' + COUNT + r'\s*;\s*' + COUNT
                       + r'\s*;', drc, re.M)]
    expected_total = 85 if revision == 'golden_top' else 88
    if total != expected_total or len(rows) != total or len({r[0] for r in rows}) != total or failed != sum(int(r[2]) > 0 for r in rows):
        raise BuildError('incomplete or inconsistent DE25 signoff rule inventory')
    if revision != 'golden_top' and not {'BBD-60000', 'BBD-60001', 'BBD-60002'} <= {r[0] for r in rows}:
        raise BuildError('missing PR partition-boundary signoff rules')
    details = {}
    for section in re.split(r'(?m)^Status:\s*', drc)[1:]:
        match = re.search(r'^(PASS|FAIL)\s+Severity:\s*(Critical|High|Medium|Low|Info)\s+Number of violations:\s*'
                          + COUNT + r'(?![\d,])', section)
        rule = re.search(r'^; ([A-Z]+-\d+) - [^;]+;', section, re.M)
        if match is None or rule is None or rule[1] in details:
            raise BuildError('incomplete DE25 signoff rule detail')
        details[rule[1]] = (match[1], match[2], match[3].replace(',', ''))
    if len(details) != total or any(details.get(n) != ('FAIL' if int(v) else 'PASS', s, v) for n, s, v, _ in rows):
        raise BuildError('DE25 signoff summary differs from rule details')
    text = (reports / (revision + '.sta.summary')).read_text()
    blocks = re.findall(r'^Type\s*:\s*([^\n]+)\nSlack\s*:\s*([^\s]+)[ \t]*(?:\nTNS\s*:\s*([^\n]+)\nCorner:\s*([^\n]+))?', text, re.M)
    if len(blocks) != len(re.findall(r'^Type\s*:', text, re.M)):
        raise BuildError('unparsed DE25 timing check')
    checks = []
    standard = set()
    for label, slack, tns, corner in blocks:
        matched = re.fullmatch(r"(Setup|Setup Data Delay|Hold|Recovery|Removal|Minimum Pulse Width) '([^'\n]+)'", label)
        skew = re.fullmatch(r"(.+ Model) Max Skew 'set_max_skew'", label)
        if matched and tns and corner:
            key = matched.groups()
            if key in standard:
                raise BuildError('duplicate DE25 clock timing check')
            standard.add(key)
            checks.append((*key, slack, tns, corner))
        elif skew and not tns and not corner:
            checks.append(('Max Skew', 'set_max_skew', slack, '0', skew[1]))
        elif label == "Net Delay 'set_net_delay'" and not tns and not corner:
            checks.append(('Net Delay', 'set_net_delay', slack, '0', 'not-reported'))
        else:
            raise BuildError('unknown or incomplete DE25 timing check: ' + label)
    # Quartus emits Setup Data Delay only when the fitted design has paths
    # with that check. Apply the same completeness and numeric checks to it;
    # all seven common families remain required for every DE25 candidate.
    if {r[0] for r in checks} - {'Setup Data Delay'} != {'Setup', 'Hold', 'Recovery', 'Removal', 'Minimum Pulse Width', 'Max Skew', 'Net Delay'}:
        raise BuildError('missing DE25 timing check family')
    for clock in ('pll_inst|iopll_0_outclk0', 'fes_video_inst|video_clock|iopll_0_outclk0'):
        if not all(any(row[:2] == (kind, clock) for row in checks) for kind in ('Setup', 'Hold', 'Recovery', 'Removal')):
            raise BuildError('missing required DE25 clock timing: ' + clock)
    try:
        passing = all(Decimal(v).is_finite() and Decimal(v) >= 0 for r in checks for v in r[2:4])
    except InvalidOperation as error:
        raise BuildError('invalid DE25 timing number') from error
    fitted_audio = any(clock in {audio_signoff.BCLK, audio_signoff.BOUT} or
                       clock.startswith(audio_signoff.BASE + '|') for _, clock in standard)
    if fitted_audio and not dreamcast_audio:
        raise BuildError('DE25 Dreamcast stereo requires its canonical audio build record')
    reviewed = []
    proof = None
    audio_proof = None
    dreamcast_audio_proof = None
    if audio_review is not None:
        if async_review is None:
            raise BuildError('DE25 audio-clock reference requires the existing input/vendor review')
        from boards.de25nano.scanout import audio_reference
        audio_proof = audio_reference.verify(directory, audio_review)
    if async_review is not None:
        dreamcast = None
        if async_inputs.managed_dreamcast(directory):
            from boards.de25nano.dreamcast import signoff
            dreamcast = signoff.verify(directory, async_review)
        if dreamcast_audio:
            dreamcast_audio_proof = (dreamcast or {}).get('aica_audio_timing')
            if not dreamcast_audio_proof or dreamcast_audio_proof.get('policy') != audio_signoff.POLICY:
                raise BuildError('DE25 Dreamcast stereo requires its native fitted audio sidecar')
            if not {('Setup', audio_signoff.BOUT), ('Hold', audio_signoff.BOUT)} <= standard:
                raise BuildError('missing numerical Dreamcast HDMI audio-clock timing')
        retained_sources = record['source_inputs'] if dreamcast and signoff.mvc_record(record) else None
        proof = async_inputs.verify(directory, async_review,
                                    dreamcast_reset_rows=dreamcast['reset_rows'] if dreamcast else (),
                                    retained_source_inputs=retained_sources)
        if dreamcast:
            if 'output_reset_review' not in proof:
                raise BuildError('DE25 Dreamcast review requires the standard HDMI reset review')
            proof['dreamcast_sidecar_review'] = dreamcast
            for finding in dreamcast['findings']:
                if not any(row[0] == finding['id'] and row[2:] == (str(finding['violations']), '0') for row in rows):
                    raise BuildError('DE25 Dreamcast reviewed finding count/waivers changed')
                reviewed.append(finding)
        if 'output_reset_review' in proof:
            # One RDC-50003 entry: the HDMI output-reset row, and with a window
            # the bridge's two named rows beside it (bridge_reset.py).
            bridge = proof.get('window_bridge_reset_review')
            reset = next(r for r in rows if r[0] == 'RDC-50003')
            if reset[2:] != (('3', '0') if bridge or dreamcast else ('1', '0')):
                raise BuildError('DE25 output-reset RDC finding count/waivers changed')
            output_reset_finding = proof['output_reset_review']['finding']
            if dreamcast:
                reviewed.append({'id': 'RDC-50003', 'violations': 3, 'output_reset': output_reset_finding,
                                 'sidecar_rows': dreamcast['reset_rows'], 'basis': dreamcast['policy']})
            else:
                reviewed.append(bridge['finding'] if bridge else output_reset_finding)
        findings = next(r for r in rows if r[0] == 'TMC-20011')
        if int(findings[2]):
            if findings[2:] != ('2', '0'):
                raise BuildError('DE25 reviewed input finding count/waivers changed')
            reviewed.append({'id': 'TMC-20011', 'violations': 2,
                             'ports': async_inputs.input_findings(drc)})
        if dreamcast_audio:
            reference = proof.get('vendor_hdmi_reference', {})
            if reference.get('transmitter_audio', {}).get('policy') != aica.POLICY or 'video_output_timing' not in proof:
                raise BuildError('DE25 Dreamcast stereo requires the fitted HDMI video and stereo transmitter reviews')
        if 'vendor_hdmi_reference' in proof:
            timed_video = 'video_output_timing' in proof
            if timed_video and not {('Setup', 'HDMI_TX_CLK'), ('Hold', 'HDMI_TX_CLK')} <= standard:
                raise BuildError('missing numerical HDMI output-clock timing')
            outputs = next(r for r in rows if r[0] == 'TMC-20012')
            if int(outputs[2]) or dreamcast_audio:
                # Other profiles retain their original allowances. The
                # verified dry AICA profile adds only the forwarded HDMI_SCLK.
                count = (32 if audio_proof is not None else 31 if dreamcast_audio else 30) - (27 if timed_video else 0)
                if outputs[2:] != (str(count), '0'):
                    raise BuildError('DE25 vendor HDMI output finding count/waivers changed')
                if audio_proof is not None:
                    ports = audio_reference.output_findings(drc, timed_video=timed_video)
                    basis = audio_proof['policy']
                else:
                    ports = async_inputs.vendor_reference.output_findings(drc, timed_video=timed_video,
                                                                         dreamcast_stereo=dreamcast_audio)
                    basis = (dreamcast_audio_proof['policy'] if dreamcast_audio else async_inputs.vendor_reference.POLICY)
                reviewed.append({'id': 'TMC-20012', 'violations': count, 'ports': ports, 'basis': basis})
    from boards.de25nano.scanout import machine_findings
    nds = (parameters.get('core_id') == 'fes.nds' or record.get('recipe') == async_inputs.vendor_reference.NDS_RECIPE or
           parameters.get('audio_clock_reference_policy') == async_inputs.vendor_reference.NDS_AUDIO_POLICY)
    if nds and async_review is not None:
        bank = (proof or {}).get('nds_bank_review')
        bridge = (proof or {}).get('window_bridge_reset_review')
        if (revision != 'golden_top' or not bank or not bridge or not audio_proof or
                bridge['policy'] != async_inputs.bridge_reset.NDS_POLICY or
                'video_output_timing' not in proof or 'vendor_hdmi_reference' not in proof or
                not machine_findings.selected(directory) or not min_scanout_findings.selected(directory)):
            raise BuildError('DE25 DS requires all clock, reset, memory and scanout reviews')
        from boards.de25nano.scanout import nds_bank
        nds_bank.require_timing(standard)
        reviewed.extend(machine_findings.findings(directory, drc))
        reviewed.extend(bank['findings'])
        reviewed.extend(min_scanout_findings.findings(directory, drc, bank=bank, stereo=audio_proof))
        for finding in reviewed:
            if not any(r[0] == finding['id'] and r[2:] == (str(finding['violations']), '0') for r in rows):
                raise BuildError('DE25 DS reviewed finding count/waivers changed: ' + finding['id'])
    elif not nds:
        if machine_findings.selected(directory):
            reviewed.extend(machine_findings.findings(directory, drc))
        if revision == 'golden_top' and min_scanout_findings.selected(directory):
            reviewed.extend(min_scanout_findings.findings(directory, drc))
    unreviewed = unreviewed_rules(reviewed, rows)
    return {'signoff_rules': total, 'failed_rules': failed,
        'unreviewed_failed_rules': unreviewed, 'reviewed_findings': reviewed,
        **({'async_input_review': proof} if proof is not None else {}),
        **({'audio_clock_reference_review': audio_proof} if audio_proof is not None else {}),
        'rules': [{'id': n, 'severity': s, 'violations': int(v), 'waived': int(w)} for n, s, v, w in rows],
        'timing_checks': [{'type': t, 'clock': c, 'slack_ns': s,
            **({'tns_ns': n} if t not in ('Max Skew', 'Net Delay') else {}),
            **({'corner': k} if k != 'not-reported' else {})} for t, c, s, n, k in checks],
        'all_reported_timing_pass': passing,
        'package_timing_admission': (passing and unreviewed == 0 and all(int(r[3]) == 0 for r in rows) and
                                     (not nds or proof is not None) and
                                     (not dreamcast_audio or dreamcast_audio_proof is not None)),
        'reports_sha256': {name: sha(reports / name) for name in
                          (revision + '.sta.summary', revision + '.tq.drc.signoff.rpt')}}


def manifest(record, payload):
    fields = json.loads(record)
    repository = 'https://github.com/fes-system/fes'
    revision = fields['revision']
    notice = '\n\n'.join((
        'FES DE25 Menu Display RTL is licensed under GPL-2.0-or-later (recipients may choose GPL version 2 or a later version).',
        f'Corresponding source for this build: {repository}/tree/{revision}',
        f'Download the exact source archive: {repository}/archive/{revision}.tar.gz',
        f'Package build recipe: {repository}/blob/{revision}/sources/misteross/{RECIPE}',
        f'Full GNU GPL version 2 text: {repository}/blob/{revision}/image/licenses/fes.ramtest/COPYING',
        f'Full GNU GPL version 3 text: {repository}/blob/{revision}/LICENSE',
    ))
    return encode_manifest({'format': 2,
        'core': {'id': 'fes.menu', 'name': 'FES Menu Display', 'version': '1.0.0',
                 'description': 'Runtime-owned fixed 720p DE25 allocated-buffer menu display'},
        'target': {'platform': 'de25_nano', 'device': DEVICE, 'programming_profile': 'de25-linux-menu-v1'},
        'payload': {'file': 'core.rbf', 'size': payload.stat().st_size, 'sha256': sha(payload)},
        'abi': {'id': 'fes.application', 'major': 1, 'minor': 0},
        'interfaces': [{'id': n, 'major': 1, 'minor': m, 'required': True} for n, m in (
            ('fes.video.fixed-720p60', 0), ('fes.video.menu-display', 0), ('fes.fabric.de25-scanout', 3))],
        'build': {'id': build_identity(record), 'repository': fields['repository'], 'revision': fields['revision'],
            'recipe_sha256': fields['recipe_sha256'],
            'toolchain': '; '.join(f'{n} {v}' for n, v in sorted(fields['tools'].items()))},
        'source': {'license': 'GPL-2.0-or-later', 'repository': repository,
            'revision': revision, 'notice': notice}})


@contextmanager
def controlled_environment(env):
    original = dict(os.environ)
    try:
        os.environ.clear()
        os.environ.update(env)
        yield
    finally:
        os.environ.clear()
        os.environ.update(original)


def build(root=ROOT, *, quartus_root, vendor_archive, output=None, package_output=None, compile_only=False,
          license_file=None):
    root = Path(root).resolve()
    if vendor_archive is None:
        raise BuildError('DE25 MENU requires --vendor-archive or FES_DE25_VENDOR_ARCHIVE')
    if compile_only and package_output is not None:
        raise BuildError('compile-only cannot select a package destination')
    if output is not None and not compile_only and not Path(output).resolve().is_relative_to(root):
        raise BuildError('package build output must remain inside its declared source module')
    repository, revision = _require_clean_source(root, pinned_inputs=(RECIPE, ABI))
    builder = scanout(root)
    captured = builder.capture(revision, minimal_scanout=True, edid=True)
    paths, identities = authenticate_tools(builder, quartus_root)
    with tempfile.TemporaryDirectory(prefix='fes-de25-menu-home-') as home:
        env = execution_environment(Path(home), paths, license_file=license_file)
        execution = execution_inputs(paths, env)
        record = create_build_record(root, repository, revision, identities, execution, captured)
        selected_id = build_identity(record)
        if output is None:
            parent = root / 'build/de25-menu' / selected_id
            parent.mkdir(parents=True, exist_ok=True)
            output = Path(tempfile.mkdtemp(prefix='attempt-', dir=parent))
        else:
            output = Path(output).resolve()
            output.mkdir(parents=True, exist_ok=False)
        (output / 'build-inputs.json').write_bytes(record)
        (output / 'execution.json').write_text(json.dumps(execution, sort_keys=True, indent=2) + '\n')
        print('DE25 MENU build: ' + str(output), flush=True)
        with controlled_environment(env):
            selected, combined, hps, display = builder.prepare(vendor_archive, output / 'signoff', revision,
                hps_first=True, linux_dma=True, package_build_id=selected_id, minimal_scanout=True, edid=True)
            board = selected / 'combined/hps/project/fes_mailbox/fes_de25_scanout_board.v'
            board.write_text(async_inputs.output_reset.separate_scanout_reset(board.read_text()))
            receipt_path = selected / 'combined/hps/inputs.json'
            receipt = json.loads(receipt_path.read_text())
            receipt['scanout']['source_sha256'][board.name] = hps.digest(board)
            receipt['scanout']['split_first_lock'] = True
            receipt_path.write_text(json.dumps(receipt, indent=2, sort_keys=True) + '\n')
            version = identities['quartus'].split(' sha256:')[0]
            builder.generate(selected, combined, hps, display, paths['quartus'], version)
            builder.compile_project(selected, hps, display, paths['quartus'])
            review = async_inputs.collect(selected, paths['quartus'].with_name('quartus_sta'),
                                          vendor_archive=vendor_archive)
            timing = timing_evidence(selected, async_review=review)
            (output / 'timing.json').write_text(json.dumps(timing, sort_keys=True, indent=2) + '\n')
            if not compile_only:
                if not timing['package_timing_admission']:
                    raise BuildError('DE25 MENU package blocked by reported timing/signoff findings; candidate retained')
        if (_require_clean_source(root, pinned_inputs=(RECIPE, ABI)) != (repository, revision) or
                authenticate_tools(builder, quartus_root) != (paths, identities) or
                execution_inputs(paths, env) != execution or
                create_build_record(root, repository, revision, identities, execution,
                                    builder.capture(revision, minimal_scanout=True, edid=True)) != record):
            raise BuildError('DE25 MENU source/tool/execution inputs changed during build')
        # The generic exporter requires the payload under its declared module.
        payload = output / 'core.rbf'
        shutil.copyfile(selected / 'combined/hps/linux-boot.core.rbf', payload)
        (output / 'build-summary.json').write_text(json.dumps({'build_id': selected_id,
            'revision': revision, 'classification': 'de25-menu-compile-candidate' if compile_only else 'de25-menu-package-candidate',
            'rbf_sha256': sha(payload), 'package_timing_admission': timing['package_timing_admission'],
            'hardware_acceptance': False, 'normal_kit_acceptance': False}, sort_keys=True, indent=2) + '\n')
        if compile_only:
            return output
        encoded = manifest(record, payload)
        (output / 'manifest.toml').write_bytes(encoded)
        return export_package(encoded, payload, Path(package_output or root / 'build/packages'))


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--root', type=Path, default=ROOT)
    parser.add_argument('--quartus-root', default=os.environ.get('QUARTUS_ROOTDIR', ''))
    parser.add_argument('--license-file', type=Path,
                        help='explicit local Quartus license; otherwise discover the host file. '
                             'The private copy and hash are bound to execution')
    parser.add_argument('--vendor-archive', type=Path, default=os.environ.get('FES_DE25_VENDOR_ARCHIVE') or None)
    parser.add_argument('--cache-root', type=Path, help='shared producer API; Quartus uses the selected installed tools')
    parser.add_argument('--identity-version', type=int, choices=(2,), default=2)
    parser.add_argument('--output', type=Path)
    parser.add_argument('--package-output', type=Path)
    parser.add_argument('--compile-only', action='store_true')
    args = parser.parse_args(argv)
    try:
        print(build(root=args.root, quartus_root=args.quartus_root, vendor_archive=args.vendor_archive,
            output=args.output, package_output=args.package_output, compile_only=args.compile_only,
            license_file=args.license_file))
    except (OSError, ValueError, RuntimeError, subprocess.CalledProcessError) as error:
        parser.exit(1, 'de25-menu: ' + str(error) + '\n')


if __name__ == '__main__':
    main()
