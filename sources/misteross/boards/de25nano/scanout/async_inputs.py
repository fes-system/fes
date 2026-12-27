"""Fitted evidence for the two explicitly reviewed asynchronous HDMI inputs.

This policy accepts only their missing-input-delay findings. It does not change
constraints, waive Design Assistant rules or qualify external/reset timing.
"""
from decimal import Decimal, InvalidOperation
import hashlib
import json
from pathlib import Path
import re
import shutil
import subprocess

# The DE25 producers encode their records with this board's exporter, so read
# them back with the same one. Both derive a format-2 identity identically.
from boards.de25nano.package.export_core_package import build_identity
from boards.de25nano.scanout import vendor_reference, video_outputs, output_reset, bridge_reset
from scripts.fes_build_common import BuildError

POLICY = 'de25-menu-reviewed-async-inputs-v1'
PORTS = {'HDMI_I2C_SDA': 'hdmi_sda_sync', 'HDMI_TX_INT': 'hdmi_int_sync'}
# Approved by Deano on 2026-12-22 for builds with the EDID reader, and only
# there: the registers of fes_de25_edid_reader that each synchronizer feeds.
EDID_CONSUMERS = {'HDMI_I2C_SDA': {'fes_video_inst|g_edid.reader|sda_sample'},
                  'HDMI_TX_INT': {'fes_video_inst|g_edid.reader|irq_n_seen', 'fes_video_inst|g_edid.reader|busy'}}
CLOCK = 'fes_video_inst|video_clock|iopll_0_refclk'
HERE = Path(__file__).resolve().parent
REPORTS = ('inventory.tsv', 'metastability.rpt', *(
    f'{head}-{kind}.rpt' for head in PORTS.values() for kind in ('setup', 'hold')))


def sha(path):
    with Path(path).open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def require(condition, message):
    if not condition:
        raise BuildError('DE25 asynchronous-input review: ' + message)


def verify_query_sources(command, digests, output, stem, retained_source_inputs=None):
    """Bind the tool, query arguments and collector bytes for a native review."""
    require(isinstance(command, list) and len(command) == 5,
            f'{stem} query command shape changed')
    query = Path(command[2])
    collector = query.with_suffix('.py')
    sta = Path(command[0])
    require(sta.is_absolute() and query.is_absolute() and query.name == f'{stem}.tcl'
            and command[1] == '-t'
            and command[3:] == [str(output.parent / 'project-inputs/combined/hps/project'),
                                 str(output / 'reports')]
            and set(digests) == {str(sta), str(query), str(collector)}
            and sha(sta) == digests[str(sta)],
            f'{stem} query or tool binding changed')
    for source in (query, collector):
        if retained_source_inputs is None:
            expected = sha(HERE / source.name)
            require(source.parent == HERE, f'{stem} collector path changed')
        else:
            expected = retained_source_inputs.get('boards/de25nano/scanout/' + source.name)
        require(expected is not None and digests[str(source)] == expected,
                f'{stem} collector bytes changed')


def rows(text):
    return [[c.strip() for c in line.split(';')[1:-1]]
            for line in text.splitlines() if line.startswith(';')]


def value(table, name, *, count=1):
    found = [r[1] for r in table if len(r) >= 2 and r[0] == name]
    require(len(found) == count and len(set(found)) == 1, 'missing/ambiguous property ' + name)
    return found[0]


def number(text, name):
    try:
        result = Decimal(text)
        require(result.is_finite() and result >= 0, 'nonpassing ' + name)
        return result
    except InvalidOperation as error:
        raise BuildError('DE25 asynchronous-input review: invalid ' + name) from error


def edid_build(directory):
    record = json.loads((Path(directory).parent / 'build-inputs.json').read_bytes())
    return record['parameters'].get('edid') is True


def review_reports(directory, *, edid=False):
    directory = Path(directory)
    topology = {}
    for line in (directory / 'inventory.tsv').read_text().splitlines():
        fields = line.split('\t')
        require(len(fields) == 3 and (fields[0], fields[1]) not in topology, 'invalid topology row')
        topology[fields[0], fields[1]] = fields[2]
    fields = {'input-fanout', 'stage0-fanout', 'stage1-fanin-synch',
              'stage1-fanout', 'stage0-location', 'stage1-location'}
    require(set(topology) == {(p, f) for p in PORTS for f in fields}, 'unexpected topology inventory')
    mtbf = (directory / 'metastability.rpt').read_text()
    chains = [rows(s) for s in re.split(r'(?m)^Synchronizer Chain #\d+:', mtbf)[1:]]
    result = {}
    for port, head in PORTS.items():
        zero, one = (f'fes_video_inst|{head}[{i}]' for i in range(2))
        for field, expected in [('input-fanout', zero), ('stage0-fanout', one), ('stage1-fanin-synch', zero)]:
            require(topology[port, field] == expected, port + ' unreviewed ' + field)
        consumers = topology[port, 'stage1-fanout'].split(',')
        require(len(set(consumers)) == len(consumers), port + ' duplicate consumer')
        if edid:
            require(EDID_CONSUMERS[port] <= {c.removesuffix('~DUPLICATE') for c in consumers},
                    port + ' lacks the EDID reader')
        setup = [c for c in consumers
                 if not (edid and c.removesuffix('~DUPLICATE') in EDID_CONSUMERS[port])]
        if port == 'HDMI_I2C_SDA':
            matched = [re.fullmatch(r'fes_video_inst\|hdmi_config\|u0\|ACK([1-3])(?:~DUPLICATE)?', c)
                       for c in setup]
            require(all(matched) and {m[1] for m in matched} == set('123'),
                    port + ' unreviewed controller consumer')
        else:
            matched = [re.fullmatch(r'fes_video_inst\|hdmi_config\|LUT_INDEX\[([0-5])\](?:~DUPLICATE)?', c)
                       for c in setup]
            require(all(matched) and {m[1] for m in matched} == set('012345'),
                    port + ' unreviewed controller consumer')
        locations = [re.fullmatch(r'(FF_X\d+_Y\d+)_N\d+', topology[port, f'stage{i}-location']) for i in range(2)]
        require(all(locations) and locations[0][1] == locations[1][1] and
                topology[port, 'stage0-location'] != topology[port, 'stage1-location'],
                port + ' synchronizer registers must be distinct in one tile')
        timing = {}
        for kind in ('setup', 'hold'):
            text = (directory / f'{head}-{kind}.rpt').read_text()
            table = [r for r in rows(text) if len(r) == 2]
            require(re.search(r'Snapshot:\s*\n\s*final\b', text) is not None,
                    port + ' requires final fitted timing')
            for name, expected in [('From Node', zero), ('To Node', one), ('Launch Clock', CLOCK),
                                   ('Latch Clock', CLOCK), ('SDC Exception', 'No SDC Exception on Path')]:
                require(value(table, name) == expected, port + ' changed timed path ' + name)
            slack = value(table, 'Slack')
            number(slack, port + ' ' + kind + ' slack')
            corner = value(table, 'Worst-Case Operating Conditions')
            require(corner.endswith(' Model'), port + ' missing worst-case model')
            timing[kind] = {'slack_ns': slack, 'worst_case_model': corner}
        selected = [c for c in chains if ['Source Node', port] in c]
        require(len(selected) == 1, port + ' missing/duplicate MTBF chain')
        chain = selected[0]
        for name, expected, count in [
                ('Source Node', port, 1), ('Synchronization Node', zero, 1),
                ('Included in Design MTBF', 'Yes', 1),
                ('Method of Synchronizer Identification', 'Forced If Asynchronous', 1),
                ('Number of Synchronization Registers in Chain', '2', 2),
                ('Worst-Case MTBF (years)', 'Greater than 1 Billion', 2)]:
            require(value(chain, name, count=count) == expected, port + ' changed MTBF ' + name)
        for name, expected in [('Clock Period (ns)', '20'), ('Active Edge Rate (MHz)', '50'),
                ('Fastest Synchronization Clock Frequency - Fc (MHz)', '50'),
                ('Data Toggle Rate Used in MTBF Calculation - Fd (millions of transitions / sec)', '6.25')]:
            require(number(value(chain, name), name) == Decimal(expected), port + ' changed ' + name)
        note = 'The MTBF calculation used a default data toggle rate which is 12.5% of the fastest source clock frequency.'
        require([note, '', ''] in chain and [CLOCK, '', ''] in chain and
                [zero, '', ''] in chain and [one, '', ''] in chain, port + ' changed clock/register/default-toggle assumptions')
        for node in (zero, one):
            number(value(chain, f'Output Slack - Tmet_{node} (ns)'), port + ' MTBF settling slack')
        number(value(chain, 'Available Settling Time - Total Tmet (ns)'), port + ' MTBF total settling time')
        result[port] = {'registers': [zero, one], 'consumers': consumers,
            'locations': [topology[port, f'stage{i}-location'] for i in range(2)],
            'timing': timing, 'clock_mhz': 50, 'default_toggle_million_per_second': '6.25',
            'modeled_worst_case_mtbf_years': 'Greater than 1 Billion', 'included_in_design_mtbf': True}
    return result


def input_findings(drc):
    sections = [s for s in re.split(r'(?m)^Status:\s*', drc)[1:]
                if re.search(r'^; TMC-20011 - [^;]+;', s, re.M)]
    require(len(sections) == 1, 'missing/ambiguous TMC-20011 detail')
    table = rows(sections[0])
    require(['Port', 'Reason', 'Waived'] in table, 'missing input finding columns')
    findings = [r for r in table if len(r) == 3 and r[0] != 'Port']
    require(len(findings) == 2 and {r[0] for r in findings} == set(PORTS) and
            all(r[1] == 'No input delay was set on the input port.' and not r[2] for r in findings),
            'only the two reviewed, unwaived missing-input-delay findings are allowed')
    return sorted(PORTS)


def native_spectrum48(params):
    return (params.get("core_id"), params.get("model"), params.get("programming_profile"),
            params.get("firmware_bytes")) == ("fes.spectrum", "native48", "de25-native-spectrum48-v1", 16384)


def native_c64(params):
    return (
        params.get("core_id"), params.get("model"), params.get("programming_profile"),
        params.get("firmware_bytes")) == ("fes.c64", "nativepal", "de25-native-c64-v1", 36864)


def native_upload_shell(params):
    return native_spectrum48(params) or native_c64(params)


MISTER_PORT_RECIPE = 'boards/de25nano/producers/build_mister_port_package.py'


def mister_port(params):
    """A MiSTer port on the DE25 MiSTer shell (ADR 0011): one producer builds every mister.* core."""
    return (re.fullmatch(r'mister\.[a-z0-9][a-z0-9-]*', str(params.get('core_id'))) is not None and
            params.get('programming_profile') == 'de25-mister-shell-v1')


def dreamcast_parameters(params):
    return (params.get('core_id'), params.get('diagnostic')) == ('fes.menu', 'dreamcast-lpddr4-readback') or (
        params.get('core_id'), params.get('programming_profile'), params.get('firmware_transport'),
        params.get('gdrom_transport'), params.get('dreamcast_video')) == (
        'fes.dreamcast', 'de25-linux-dreamcast-v1', 'de25-hps-boot-v1',
        'de25-hps-readonly-v1', 'bank-b-rgb565-rgb888-xrgb8888-720p-v3')


def _dreamcast_record(fields):
    params = fields['parameters']
    return ((fields['recipe'], params.get('hps_initialization')) ==
            ('boards/de25nano/dreamcast/managed.py', 'HPS FIRST') and dreamcast_parameters(params))


def managed_dreamcast(directory):
    path = Path(directory).parent / 'build-inputs.json'
    return path.is_file() and _dreamcast_record(json.loads(path.read_bytes()))

def _family_selection(core_id):
    """A native family's (profile, producer), from its fes/core.toml [de25] (ADR 0015)."""
    from scripts import core_family
    from scripts.functional_execution import read_execution_data
    try:
        family = core_family.de25_cores(Path(__file__).resolve().parents[5], reader=read_execution_data).get(core_id)
    except core_family.FamilyError as error:
        raise BuildError('DE25 asynchronous inputs: ' + str(error)) from error
    return family and (family['input_profile'], family['producer'])


def bindings(directory, *, retained_source_inputs=None):
    directory = Path(directory)
    hps = directory / 'combined/hps'
    record = (directory.parent / 'build-inputs.json').read_bytes()
    fields = json.loads(record)
    params = fields['parameters']
    selection = {'fes.menu': ('scanout', 'boards/de25nano/producers/build_menu_package.py'),
                 'fes.zx81': ('computer', 'boards/de25nano/producers/build_zx81_package.py'),
                 'fes.zx80': ('computer', 'boards/de25nano/producers/build_zx81_package.py'),
                 'fes.ts1000': ('computer', 'boards/de25nano/producers/build_zx81_package.py'),
                 'fes.ts1500': ('computer', 'boards/de25nano/producers/build_zx81_package.py'),
                 'fes.atari-st': ('computer', 'boards/de25nano/producers/build_atari_st_package.py'),
                 'fes.pc386': ('computer', 'boards/de25nano/producers/build_pc386_package.py'),
                 'fes.pcp5': ('computer', 'boards/de25nano/producers/build_pcp5_package.py'),
                 'fes.c64': ('computer', 'boards/de25nano/producers/build_c64_package.py'),
                 'fes.pcxt-dos': ('computer', 'boards/de25nano/producers/build_pcxt_package.py'),
                 'fes.ramtest': ('computer', 'boards/de25nano/producers/build_ramtest_package.py'),
                 'fes.core-pilot': ('computer', 'boards/de25nano/producers/build_core_pilot_package.py'),
                 'fes.cdi': ('computer', 'boards/de25nano/producers/build_cdi_package.py'),
                 }.get(params['core_id']) or _family_selection(params['core_id'])
    if mister_port(params):
        selection = ('computer', MISTER_PORT_RECIPE)
    if _dreamcast_record(fields):
        selection = ('scanout', fields['recipe'])
    require(selection is not None and fields['recipe'] == selection[1], 'unsupported canonical input-review core/recipe')
    profile = 'standard_zx81' if params.get('standard_core') is True else selection[0]
    inputs = json.loads((hps / 'inputs.json').read_text())
    if profile == 'standard_zx81':
        require((fields['parameters'].get('programming_profile') in ('de25-linux-computer-v1', 'de25-core-v2') or
                 native_upload_shell(fields['parameters']) or mister_port(fields['parameters'])) and
                inputs['scanout']['build_identity_scheme'] == 'canonical-standard-computer-v2' and
                inputs['scanout']['build_id'] == build_identity(record), 'standard profile/scanout identity mismatch')
    require(inputs['fes_revision'] == fields['revision'] and
            inputs[profile]['build_id'] == build_identity(record), 'source/BUILD_ID mismatch')
    database = hps / 'project/qdb'
    files = sorted(p for p in database.rglob('*') if p.is_file())
    require(files and not any(p.is_symlink() for p in database.rglob('*')), 'missing/linked compiled database')
    def reviewer_digest(name):
        if retained_source_inputs is None:
            return sha(HERE / name)
        return retained_source_inputs['boards/de25nano/scanout/' + name]

    return {'policy': POLICY, 'policy_sha256': reviewer_digest('async_inputs.py'),
        'tcl_sha256': reviewer_digest('async_inputs.tcl'),
        'build_record_sha256': hashlib.sha256(record).hexdigest(),
        'artifacts': {name: sha(hps / name) for name in ('inputs.json', 'generation.json',
            'linux-boot.core.rbf', 'project/golden_top.qsf',
            'project/output_files/golden_top.tq.drc.signoff.rpt', 'project/output_files/golden_top.sta.summary')},
        'compiled_database': {p.relative_to(database).as_posix(): sha(p) for p in files}}


def collect(directory, quartus_sta, *, vendor_archive=None):
    """Query a private copy, retaining the original fit and raw failed rules."""
    directory = Path(directory).resolve()
    output = directory.with_name(directory.name + '-async-input-review')
    output.mkdir(exist_ok=False)
    before = bindings(directory)
    copied = output / 'project-inputs'
    shutil.copytree(directory, copied)
    shutil.copyfile(directory.parent / 'build-inputs.json', output / 'build-inputs.json')
    require(bindings(copied) == before, 'copied project differs from fitted inputs')
    reports = output / 'reports'
    reports.mkdir()
    tool = Path(quartus_sta).resolve()
    tool_identity = {'path': str(tool), 'sha256': sha(tool)}
    command = [str(tool), '-t', str(HERE / 'async_inputs.tcl'),
               str(copied / 'combined/hps/project'), str(reports)]
    with (output / 'quartus-sta.log').open('wb') as stream:
        subprocess.run(command, stdout=stream, stderr=subprocess.STDOUT, check=True, timeout=240)
    require(bindings(directory) == before and sha(tool) == tool_identity['sha256'],
            'original fit or STA tool changed during review')
    review_reports(reports, edid=edid_build(directory))
    receipt = {'bindings': before, 'tool': tool_identity, 'command': command,
               'reports_sha256': {name: sha(reports / name) for name in REPORTS}}
    if vendor_archive is not None:
        receipt['vendor_hdmi_reference'] = vendor_reference.collect(
            directory, output / 'vendor-reference', vendor_archive)
    if video_outputs.selected(directory):
        video_outputs.collect(directory, copied / 'combined/hps/project',
                              output / 'video-outputs', tool)
    if output_reset.selected(directory):
        output_reset.collect(directory, copied / 'combined/hps/project',
                             output / 'output-reset', tool)
    if bridge_reset.selected(directory):
        require(output_reset.selected(directory), 'the window bridge review needs the output-reset review')
        bridge_reset.collect(directory, copied / 'combined/hps/project',
                             output / 'window-bridge-reset', tool)
        if bridge_reset.selected(directory) == bridge_reset.NDS_POLICY:
            from boards.de25nano.scanout import nds_bank
            nds_bank.collect(directory, copied / 'combined/hps/project', output / 'nds-bank', tool)
    (output / 'receipt.json').write_text(json.dumps(receipt, indent=2, sort_keys=True) + '\n')
    return output


def verify(directory, review, *, dreamcast_reset_rows=(), retained_source_inputs=None):
    receipt = json.loads((Path(review) / 'receipt.json').read_text())
    require(receipt['bindings'] == bindings(directory, retained_source_inputs=retained_source_inputs),
            'fitted input binding changed')
    require(sha(receipt['tool']['path']) == receipt['tool']['sha256'], 'STA tool binding changed')
    reports = Path(review) / 'reports'
    require(receipt['reports_sha256'] == {n: sha(reports / n) for n in REPORTS}, 'report binding changed')
    result = {'policy': POLICY, 'receipt_sha256': sha(Path(review) / 'receipt.json'),
              'fitted_inputs': review_reports(reports, edid=edid_build(directory))}
    if 'vendor_hdmi_reference' in receipt:
        reference = vendor_reference.verify(directory, Path(review) / 'vendor-reference')
        require(reference == receipt['vendor_hdmi_reference'], 'vendor HDMI reference binding changed')
        result['vendor_hdmi_reference'] = reference
    if video_outputs.selected(directory):
        result['video_output_timing'] = video_outputs.verify(directory, Path(review) / 'video-outputs',
            retained_source_inputs=retained_source_inputs)
    if output_reset.selected(directory):
        require(not dreamcast_reset_rows or managed_dreamcast(directory), 'Dreamcast reset rows on a different recipe')
        result['output_reset_review'] = output_reset.verify(directory, Path(review) / 'output-reset',
                                                            dreamcast_reset_rows=dreamcast_reset_rows,
                                                            retained_source_inputs=retained_source_inputs)
    if bridge_reset.selected(directory):
        require('output_reset_review' in result, 'the window bridge review needs the output-reset review')
        result['window_bridge_reset_review'] = bridge_reset.verify(
            directory, Path(review) / 'window-bridge-reset', result['output_reset_review']['finding'])
        if bridge_reset.selected(directory) == bridge_reset.NDS_POLICY:
            from boards.de25nano.scanout import nds_bank
            result['nds_bank_review'] = nds_bank.verify(
                directory, Path(review) / 'nds-bank', retained_source_inputs=retained_source_inputs)
    return result
