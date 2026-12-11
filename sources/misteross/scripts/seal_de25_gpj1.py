#!/usr/bin/env python3
"""Seal the reviewed, retained a5604a024 GPJ1 fit for private DE25 diagnostics.

This path never compiles or programs a board. It cannot admit another fit or
replace stock/wet signoff. The checked-in pins are for the completed native
review of this fit, not hashes supplied by the caller or computed at admission.
"""

import argparse
from collections import Counter
from decimal import Decimal
from hashlib import file_digest, sha256
import json
from pathlib import Path
import re
import stat
import subprocess
import sys
import tempfile
import tomllib

_here = Path(__file__).resolve().parent
if (_here.parent / 'boards').is_dir():
    sys.path.append(str(_here.parent))

from boards.de25nano.dreamcast import audio, audio_signoff, signoff, wet_hps_compat as boot
from boards.de25nano.package.core_package import encode_manifest, read_package
from boards.de25nano.package.export_core_package import (build_identity, export_package,
                                                         verify_record_source_at_revision)
from boards.de25nano.producers import build_menu_package as menu
from boards.de25nano.scanout import async_inputs
from scripts.functional_execution import execution_digest

POLICY = 'de25-gpj1-a5604a024-retained-fit-v1'
PINS_PATH = _here / 'seal_de25_gpj1_a5604a024.toml'
HPS = 'managed/combined/hps'
NATIVE = f'native/{HPS}'
ASSEMBLED = f'private-boot-preflight/{HPS}'
PLATFORM_REVIEW = 'private-boot-preflight/managed-async-input-review'
AUDIO_REVIEW = 'second-fit-qualification/native-audio'
OBS_REPORT = 'second-fit-qualification/native-verilog-receipt.json'
PVR_REPORTS = 'physical-probe-tools/reports'
PAYLOAD = f'{ASSEMBLED}/{boot.CORE}'
RECORD = 'native/build-inputs.json'
REG_PROFILE = 'gapc-joined-sh4-axi-v2'


def require(condition, message):
    if not condition:
        raise ValueError(f'GPJ1 retained seal: {message}')


def regular(path):
    path = path.absolute()
    require(path.resolve(strict=True) == path and stat.S_ISREG(path.stat().st_mode),
            f'not an unlinked regular input: {path}')
    return path


def digest(path):
    with regular(path).open('rb') as stream:
        return file_digest(stream, 'sha256').hexdigest()


def check_pin(root, name, expected):
    p = Path(name)
    require(not p.is_absolute() and '..' not in p.parts, 'invalid reviewed relative path')
    require(digest(root / p) == expected, f'changed reviewed input: {name}')


def check_database(directory, bound):
    require(directory.resolve(strict=True) == directory and directory.is_dir(), 'missing or linked fitted database')
    paths = sorted(directory.rglob('*'))
    require(not any(p.is_symlink() for p in paths), 'linked fitted database member')
    files = {p.relative_to(directory).as_posix(): digest(p) for p in paths if not p.is_dir()}
    canonical = json.dumps(files, sort_keys=True, separators=(',', ':')).encode()
    require([len(files), sha256(canonical).hexdigest()] == bound, 'changed fitted database inventory')


def pinned_fit(fit, review, pins):
    require(pins['policy'] == POLICY, 'not the exact reviewed GPJ1 profile')
    for key, root in (('fit', fit), ('review', review)):
        for name, value in pins[key].items():
            check_pin(root, name, value)
    for name, value in pins['qdb'].items():
        check_database(fit / name, value)
    record = (fit / RECORD).read_bytes()
    report = json.loads((fit / 'fit-report.json').read_bytes())
    syn = json.loads((fit / 'native/synthesis.json').read_bytes())
    require(build_identity(record) == report['build_id'] == syn['gapc_build_id'] == pins['build_id'] and
            report['revision'] == syn['revision'] == pins['revision'] and
            syn['gapc_diagnostic'] == REG_PROFILE and
            sha256(record).hexdigest() == report['synthesis_record_sha256'] == syn['build_inputs_sha256'],
            'unrelated fit, synthesis or canonical record')
    for name, value in report['reports'].items():
        check_pin(fit / NATIVE / 'project/output_files', name, value)
    for name in (boot.STA, 'project/output_files/golden_top.tq.drc.signoff.rpt', boot.QSF, boot.INPUTS, boot.GENERATION):
        require(digest(fit / NATIVE / name) == digest(fit / ASSEMBLED / name),
                f'assembled copy changed the reviewed design: {name}')
    require([phase['tool'] for phase in report['phases']] == ['quartus_fit', 'quartus_sta'], 'unexpected fit phases')
    for phase in report['phases']:
        check_pin(fit, phase['tool'] + '.log', phase['log_sha256'])
        require(phase['exit'] == 0 and phase['qsf_sha256'] == report['qsf_sha256'], 'failed or changed fit phase')
    check_pin(fit / NATIVE, boot.QSF, report['qsf_sha256'])
    return record


def timing(project):
    """Check every numeric row and the complete unwaived native rule inventory."""
    reports = project / 'output_files'
    sta = (reports / 'golden_top.sta.summary').read_text()
    entries = re.findall(r'^Type\s*:\s*([^\n]+)\nSlack\s*:\s*(\S+)[ \t]*(?:\nTNS\s*:\s*([^\n]+)\nCorner:\s*([^\n]+))?', sta, re.M)
    require(len(entries) == len(re.findall(r'^Type\s*:', sta, re.M)) == 174, 'incomplete numeric timing inventory')
    standard, families = set(), set()
    for label, slack, tns, corner in entries:
        m = re.fullmatch(r"(Setup|Setup Data Delay|Hold|Recovery|Removal|Minimum Pulse Width) '([^'\n]+)'", label)
        if m and tns and corner:
            require(m.groups() not in standard, 'duplicate clock timing check')
            standard.add(m.groups())
            families.add(m[1])
        elif re.fullmatch(r".+ Model Max Skew 'set_max_skew'", label) and not tns and not corner:
            families.add('Max Skew')
        elif label == "Net Delay 'set_net_delay'" and not tns and not corner:
            families.add('Net Delay')
        else:
            require(False, 'unparsed timing check: ' + label)
        for value in (slack, tns or '0'):
            n = Decimal(value)
            require(n.is_finite() and n >= 0, 'nonpassing numeric timing: ' + label)
    require(families - {'Setup Data Delay'} == {'Setup', 'Hold', 'Recovery', 'Removal', 'Minimum Pulse Width',
                                              'Max Skew', 'Net Delay'}, 'missing fitted timing family')
    required = {('Setup', signoff.CPU), ('Hold', signoff.CPU), ('Setup', signoff.BUS), ('Hold', signoff.BUS)}
    for clk in ('HDMI_TX_CLK', audio_signoff.BOUT, 'DRAM_CLK'):
        required.update({('Setup', clk), ('Hold', clk)})
    for clk in ('pll_inst|iopll_0_outclk0', 'fes_video_inst|video_clock|iopll_0_outclk0', 'adv7513_config'):
        required.update((role, clk) for role in ('Setup', 'Hold', 'Recovery', 'Removal'))
    require(required <= standard, 'missing required clock checks')

    drc = (reports / 'golden_top.tq.drc.signoff.rpt').read_text()
    inventory = re.findall(r'^; ([A-Z]+-\d+) - [^;]+; (Critical|High|Medium|Low|Info)\s*;\s*(\d+)\s*;\s*(\d+)\s*;', drc, re.M)
    require(len(inventory) == len({row[0] for row in inventory}) == 85 and
            all(w == '0' for _, _, _, w in inventory), 'incomplete or waived Design Assistant rule inventory')
    failures = {name: int(n) for name, _, n, _ in inventory if int(n)}
    titles = re.findall(r'Design Assistant \(Signoff\) Results - (\d+) of (\d+) Rules Failed', drc)
    require(set(titles) == {(str(len(failures)), '85')}, 'Design Assistant totals disagree')
    details = []
    for section in re.split(r'(?m)^Status:\s*', drc)[1:]:
        m = re.match(r'(PASS|FAIL)\s+Severity:\s*(Critical|High|Medium|Low|Info)\s+Number of violations:\s*(\d+)', section)
        name = re.search(r'^; ([A-Z]+-\d+) - [^;]+;', section, re.M)
        require(m and name, 'incomplete Design Assistant detail')
        details.append((name[1], *m.groups()))
    require(Counter(details) == Counter((n, 'FAIL' if int(v) else 'PASS', sev, v) for n, sev, v, _ in inventory),
            'Design Assistant summary differs from rule details')
    return drc, failures


def check_boot(fit, record, fields, pins):
    assembled = fit / ASSEMBLED
    pre = fit / 'private-boot-preflight'
    result = json.loads((pre / 'receipt.json').read_bytes())
    require(result['build_id'] == pins['build_id'] and result['revision'] == pins['revision'] and
            result['phase_pair_inspection'] == 'passed', 'phase-pair receipt for different native build')
    require(result['private_payload_sha256'] == pins['fit'][PAYLOAD] == digest(assembled / boot.CORE) and
            result['asm_report_sha256'] == digest(assembled / boot.ASM), 'assembly or phase-2 payload changed')
    raw_phase1, raw_phase2, raw_integrity = ((pre / n).read_bytes() for n in boot.LOGS)
    raw_asm = (assembled / boot.ASM).read_bytes()
    boot.integrity(raw_integrity)
    v = boot.evidence(raw_asm, raw_phase1, raw_phase2, tool_identity=fields['tools']['quartus'])
    require(v == result['quartus_version'] and result['assembler_hps_io_hash'] == result['required_hps_io_hash'] == boot.TARGET,
            'phase-pair boot identity changed')
    require(boot.checksum(raw_asm, rb'^;[ \t]*Checksum[ \t]*;[ \t]*(0x[0-9A-Fa-f]{8})[ \t]*;') ==
            boot.checksum(raw_phase2, rb'^SOF file checksum: (0x[0-9A-Fa-f]{8})$'),
            'PFG phase-2 lineage disagrees with assembler')
    tool = json.loads((fit / PLATFORM_REVIEW / 'receipt.json').read_bytes())['tool']['path']
    pfg = boot.pfg_digests(Path(tool).with_name('quartus_pfg'))
    require(fields['tools']['pfg'].endswith(' sha256:' + pfg['launcher']) and
            pfg['native'] == result['native_pfg_sha256'], 'PFG launcher or native executable changed')
    execution = json.loads((fit / 'native/execution.json').read_bytes())
    require(execution_digest(execution) == fields['parameters']['execution_sha256'], 'changed recorded tool execution')
    require(sha256(record).hexdigest() == pins['fit'][RECORD], 'conversion attached to a different source record')
    return result


def reviews(fit, review, pins):
    project = fit / NATIVE / 'project'
    drc, failures = timing(project)
    platform_receipt = json.loads((review / 'final-platform-receipt.json').read_bytes())
    observer = json.loads((fit / OBS_REPORT).read_bytes())
    func, pvr, egress, audio_cdc = [json.loads((review / n).read_bytes()) for n in (
        'pvr-functional-fa607.json', 'pvr-partition-review-fa607.json', 'gpj1-structural-fa607.json', 'audio-cdc-proof.json')]
    require(pins['build_id'] == pvr['build_id'] == platform_receipt['build_id'] == observer['build_id'] ==
            func['exact_fit_build_id'] == egress['build_id'], 'sidecar review came from another fit')
    require(observer['fitted_netlist_sha256'] == func['netlist_sha256'] == egress['netlist_sha256'] and
            func['formal_compare_all_cuts'] == 'pass' and func['inverted_bank_control'] == 'proved inequivalent' and
            func['soft_reset_cases'] == 4096 and func['same_edge_command_replica'] is True and
            (egress['observer_reg_count'], egress['not_mapped_observer_regs'], egress['terminal_count']) == (2659, 0, 32),
            'incomplete exact fitted functional/egress proof')
    for name in ('c2-structural-fa607.json', 'c2-snapshot-structural-fa607.json'):
        side = json.loads((review / name).read_bytes())
        require(side['build_id'] == pins['build_id'] and side['netlist_sha256'] == observer['fitted_netlist_sha256'] and
                all(re.fullmatch(r'dreamcast_guest\|console\|gdrom_readdata\[0\]~\d+', s) for s, _ in side['terminals']),
                'passive PVR peer has no bound fitted host read-data proof')
    endpoints = set(platform_receipt['new_pvr_tension'])
    paths = platform_receipt['checks']['new_pvr_endpoint_timing']['details']
    require(len(endpoints) == pvr['new_pvr_finished_formal'] == 9 and paths['native_paths'] == 144 and
            Decimal(paths['worst_slack_ns']) >= 0 and
            paths['timing_report_sha256'] == pins['fit']['second-fit-qualification/pvr-endpoint-reports/timing.tsv'] and
            paths['atom_readback_sha256'] == pins['fit']['second-fit-qualification/pvr-endpoint-reports/atoms.tsv'],
            'missing fitted PVR endpoint proof')
    require((pvr['ordinary_endpoints'], pvr['ordinary_paths'], pvr['diagnostic_new_worst_rows']) == (24, 384, 25) and
            Decimal(pvr['diagnostic_worst_row_slack_ns']) >= 0 and
            set(pvr['minimums_per_endpoint']) == set(signoff.pvr_tension_endpoints(drc)) and
            all(Decimal(n) >= 0 for n in pvr['minimums_per_endpoint'].values()),
            'missing ordinary all-corner PVR endpoint evidence')
    require(audio_cdc['review']['control_chains'] == 3 and audio_cdc['review']['pcm_lanes'] == 32 and
            all(platform_receipt['audio_cdc_native_report_hashes'][n] ==
                pins['fit'][f'second-fit-qualification/audio-cdc-reports/{n}'] for n in ('physical.tsv', 'timing.tsv')),
            'missing bound audio CDC topology proof')
    loads, _ = signoff.review_reports(fit / PVR_REPORTS, gdrom=True, wet=False)
    require(signoff.sdram_timing(fit / PVR_REPORTS) == pvr['sdram_review'], 'SDRAM timing review changed')
    findings = signoff.review_findings(drc, loads, endpoints | set(pvr['minimums_per_endpoint']))
    # These selectors select the exact external-reference reset and CDC rows,
    # also present on this dry layout. No wet recipe or manifest is selected.
    reset = signoff.reset_rows(drc, True, wet=True)
    findings.extend(signoff.wet_audio_cdc_rows(drc, wet=True))
    assembled = fit / 'private-boot-preflight/managed'
    platform = async_inputs.verify(assembled, fit / PLATFORM_REVIEW, dreamcast_reset_rows=reset)
    needed = {'vendor_hdmi_reference', 'video_output_timing', 'output_reset_review'}
    require(needed <= platform.keys() and
            platform['vendor_hdmi_reference']['transmitter_audio']['policy'] == audio.POLICY,
            'fitted HDMI and stereo transmitter review missing')
    a_path = fit / AUDIO_REVIEW
    audio_timing = audio_signoff.verify(project, a_path, json.loads((fit / PLATFORM_REVIEW / 'receipt.json').read_text())['tool']['path'],
                                      pins['fit'][f'{AUDIO_REVIEW}/receipt.json'])
    require(audio_timing['native_timing_paths'] == 352 and audio_timing['effective_exception_paths'] == 420 and
            audio_timing['fitted_corner_count'] == 4 and audio_timing['net_delay_pairs'] == 35,
            'fitted audio path/exception evidence incomplete')
    findings += [{'id': 'RDC-50003', 'violations': len(reset) + 1},
                 {'id': 'TMC-20011', 'violations': len(async_inputs.input_findings(drc))},
                 {'id': 'TMC-20012', 'violations': len(async_inputs.vendor_reference.output_findings(
                     drc, timed_video=True, dreamcast_stereo=True))}]
    require(len({f['id'] for f in findings}) == len(findings) and
            {f['id']: f['violations'] for f in findings} == failures, 'new or unreviewed signoff findings')
    return {'native_timing_checks': 174, 'reviewed_rules': failures, 'waived': 0}


def validate(fit, review, source):
    pins = tomllib.loads(PINS_PATH.read_text())
    record = pinned_fit(fit, review, pins)
    fields = verify_record_source_at_revision(source, record)
    require(fields['revision'] == pins['revision'] and fields['recipe'] == signoff.RECIPE, 'unexpected source record')
    p = fields['parameters']
    expect = {'dreamcast_gapc_diagnostic': REG_PROFILE, 'core_id': 'fes.dreamcast',
              'programming_profile': 'de25-linux-dreamcast-v1', 'dreamcast_audio': 'aica-dry-i2s-stereo-v1',
              'dreamcast_video': 'bank-b-rgb565-xrgb8888-720p-v2', 'hps_initialization': 'HPS FIRST',
              'cpu_clock_hz': 200_000_000, 'holly_clock_hz': 100_000_000, 'seed': 4}
    require(all(p.get(k) == v for k, v in expect.items()) and signoff.WET_WIP_KEY not in p,
            'not the reviewed dry GPJ1 with scanout')
    boot_info = check_boot(fit, record, fields, pins)
    checked = reviews(fit, review, pins)
    return record, {'policy': POLICY, 'revision': pins['revision'], 'build_id': pins['build_id'],
                    'review_profile_sha256': digest(PINS_PATH), 'sealer_sha256': digest(Path(__file__)),
                    'record_sha256': pins['fit'][RECORD], 'payload_sha256': pins['fit'][PAYLOAD],
                    'hps_io_hash': boot_info['assembler_hps_io_hash'], 'scanout': 'enabled', 'aica': 'dry',
                    'classification': 'private-core-only-diagnostic', **checked}


def package(fit, review, source, output):
    record, evidence = validate(fit, review, source)
    # The normal content-addressed exporter independently enforces the clean
    # exact source checkout and source closure. It does not own native signoff.
    # Never package directly from the retained vendor fit directory.
    stage_root = source / 'out'
    require(not stage_root.is_symlink(), 'linked managed staging directory')
    stage_root.mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(prefix='gpj1-export-', dir=stage_root) as tmp:
        scratch = Path(tmp)
        payload = scratch / 'core.rbf'
        payload.write_bytes(regular(fit / PAYLOAD).read_bytes())
        require(digest(payload) == evidence['payload_sha256'], 'reviewed payload changed during staging')
        (scratch / 'build-inputs.json').write_bytes(record)
        fields = tomllib.loads(menu.manifest(record, payload).decode())
        fields['core'].update(id='fes.dreamcast', system='dc', version='0.1.0',
                              name='Dreamcast GPJ1 (private dry timing diagnostic)',
                              description='Private scanout-on Dreamcast gap capture with user BIOS and read-only GDI')
        fields['target']['programming_profile'] = 'de25-linux-dreamcast-v1'
        fields['interfaces'] = [i for i in fields['interfaces'] if i['id'] != 'fes.video.menu-display']
        fields['interfaces'].append(dict(id='fes.gamepad.ports', major=1, minor=0, required=True))
        manifest = encode_manifest(fields)
        out = export_package(manifest, payload, output)
    archive = out.with_suffix('.fcore')
    result = read_package(archive)
    require(result.package_id == out.name and result.manifest_bytes == manifest and
            sha256(result.payload_bytes).hexdigest() == evidence['payload_sha256'], 'exported archive readback differs')
    return {**evidence, 'package_id': result.package_id, 'archive': str(archive), 'archive_sha256': digest(archive)}


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--fit', required=True, type=Path, help='retained native fit directory')
    parser.add_argument('--review', required=True, type=Path, help='retained exact fitted functional review')
    parser.add_argument('--source', required=True, type=Path, help='sources/misteross in the reviewed clean checkout')
    parser.add_argument('--seal-to', type=Path, help='explicitly export the private diagnostic into this directory')
    args = parser.parse_args(argv)
    try:
        inputs = [p.resolve(strict=True) for p in (args.fit, args.review, args.source)]
        if args.seal_to is None:
            _, result = validate(*inputs)
        else:
            require(not args.seal_to.is_symlink(), 'linked private package store')
            result = package(*inputs, args.seal_to.absolute())
    except (OSError, ValueError, ArithmeticError, subprocess.CalledProcessError) as exc:
        parser.exit(1, f'{exc}\n')
    print(json.dumps(result, indent=2, sort_keys=True))


if __name__ == '__main__':
    main()
