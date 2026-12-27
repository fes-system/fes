"""Reviewed DE25 signoff findings for a machine compiled from a shared netlist.

pc386's machine is the DE10's pc386_system, compiled from the pc386 lock's
Yosys netlist, and Quartus Pro's design assistant does not recognise every
crossing in it. Deano chose (21 November 2026, #2029) to admit those findings
by reviewed bases, as the Spectrum's are admitted, without changing the
shared RTL and without widening any rule.

A basis admits rows of one rule. It names:

- the exact rows, by a node pattern for each column it binds;
- the constraint in the compiled pc386-clocks.sdc that bounds them, quoted
  verbatim from the file, and that file's digest;
- the synchroniser or handshake that qualifies them, with the source lines
  that show it.

Every row of a reviewed rule must match exactly one basis. A crossing
basis's row count is exact, and a crossing basis that matches nothing is
stale and refused. The advisory rules bind every row by hierarchy and record
the count, which moves from fit to fit. The gate itself is unchanged:
build_menu_package.timing_evidence still requires every failed rule to be
reviewed, and each rule once.
"""
import hashlib
import importlib.util
import json
from pathlib import Path
import re
import tomllib

from scripts.fes_build_common import BuildError

POLICY = 'de25-pc386-reviewed-signoff-findings-v1'
HERE = Path(__file__).resolve().parent
CORE = 'fes.pc386'
# Each core whose records may select the policy, and its basis table. fes.pcp5
# is the DE25 AT motherboard with the P5 CPU: pc386's bases plus its own
# (Deano, 7 Dec 2026, #38).
TABLES = {CORE: 'boards/de25nano/pc386/signoff_bases.py', 'fes.pcp5': 'boards/de25nano/pcp5/signoff_bases.py',
          'fes.c64': 'boards/de25nano/c64/signoff_bases.py',
          'fes.atari-st': 'boards/de25nano/atari-st/signoff_bases.py',
          'fes.pcxt-dos': 'boards/de25nano/pcxt/signoff_bases.py',
          'fes.ramtest': 'boards/de25nano/ramtest_managed/signoff_bases.py',
          'fes.core-pilot': 'boards/de25nano/core_pilot/signoff_bases.py',
          # The CD-i 490 (Deano, 20 Dec 2026): the minimal scanout's bases and two core advisories.
          'fes.cdi': 'boards/de25nano/cdi/signoff_bases.py'}
# A native family names its own table in its fes/core.toml [de25] (ADR 0015:
# fes keeps tables only for the cores it holds).


def table_path(core):
    """The core's basis table, from fes's TABLES or its family's fes/core.toml; None if it has none."""
    if core in TABLES:
        return TABLES[core]
    from scripts import core_family
    from scripts.functional_execution import read_execution_data
    try:
        family = core_family.de25_cores(REPOSITORY, reader=read_execution_data).get(core)
    except core_family.FamilyError as error:
        raise BuildError('DE25 signoff findings: ' + str(error)) from error
    return family and family['signoff_bases']


def reviewed(core):
    """Whether the core's records select the reviewed findings policy."""
    return table_path(core) is not None


# MiSTer ports (ADR 0011). Deano chose (11 Dec 2026) to admit a port's own
# findings, those inside its core (emu), by a reviewed table per port. Since
# fes became a leaf (ADR 0015) the table is in the port's fork, fes/signoff.toml
# (Deano, 21 Dec 2026), reviewed in the fork PR that changes it; the build
# copies the bytes it pinned into the project, and the review reads that copy.
# The shell's own findings, the upstream hps_io it supplies included, are in
# the shell's table. Every row of a port table's basis names nodes only inside
# emu, and each basis's row count is exact. A bus a rule names (FLP-40006's
# Bus Name) is a node column too (Deano, 16 Dec 2026).
PORT_POLICY = 'de25-mister-port-reviewed-signoff-findings-v1'
PORT_SHELL_TABLE = 'boards/de25nano/mister_shell/signoff_bases.py'
PORT_TABLE = 'fes/signoff.toml'
PORT_TABLE_COPY_NAME = 'fes-port-signoff.toml'
PORT_TABLE_COPY = 'combined/hps/project/' + PORT_TABLE_COPY_NAME
REPOSITORY = HERE.parents[4]
EMU_TOKEN = '<emu>'
# A port basis may leave out its count only for these rules, whose rows change
# from fit to fit. Endpoint tension (TMC-20602) and recoverable pipelining
# (FLP-40006) are placement and area advisories; timing is gated separately.
# Their bases name registers or buses inside emu (Deano, 16 Dec 2026).
UNCOUNTED = {'TMC-20602', 'FLP-40006'}
# A port basis names its rows inside emu in every one of these columns its rule's table has;
# 'Logical RAM Name' is FLP-10000's (a block RAM the fitter reports as mostly empty).
NODE_COLUMNS = {'From', 'To', 'Starting node', 'Driver', 'Source Nodes', 'Synchronization Nodes', 'Bus Name',
                'Register Name', 'Logical RAM Name'}
SDC = 'combined/hps/project/fes_mailbox/machine-clocks.sdc'
QSF = 'combined/hps/project/golden_top.qsf'
SYNTHESIS = 'combined/hps/project/output_files/golden_top.syn.rpt'
E = re.escape('soc_inst|subsys_periph|fes_scanout|fes_scanout|')
S = E + re.escape('system|')
MACHINE = 'fes_machine_pll|machine_pll_outclk0'
PIXEL = 'fes_video_inst|video_clock|iopll_0_outclk0'
CLOCKS = {'machine-to-pixel': (MACHINE, PIXEL), 'pixel-to-machine': (PIXEL, MACHINE)}


def require(condition, message):
    if not condition:
        raise BuildError('DE25 pc386 reviewed signoff findings: ' + message)


# A Design Assistant count: plain, or grouped by thousands as Quartus prints 1,000 and more.
COUNT = r'(\d{1,3}(?:,\d{3})+|\d+)'


def count(text):
    return int(text.replace(',', ''))


def nodes(pattern):
    """A pattern for one cell: one or more space-separated nodes, each matching pattern."""
    return r'(?:%s)(?:\s+(?:%s))*' % (pattern, pattern)


def bus(*names):
    return S + '(?:' + '|'.join(re.escape(n) for n in names) + r')(?:\[(?:\d+|\*)\])?'


def crossing(rule, name, sources, sinks, direction, count, sdc, qualifier):
    return {'rule': rule, 'name': name, 'count': count, 'sdc': sdc, 'qualifier': qualifier,
            'match': {0: nodes(sources), 1: nodes(sinks), 2: re.escape(CLOCKS[direction][0]),
                      3: re.escape(CLOCKS[direction][1])}}


def advisory(rule, name, column, pattern, qualifier):
    return {'rule': rule, 'name': name, 'count': None, 'sdc': (), 'qualifier': qualifier,
            'match': {column: pattern}}


def lint(name, driver, qualifier):
    # The driver, or a fitter duplicate of it: duplication varies from fit to fit.
    return {'rule': 'LNT-30010', 'name': name, 'count': None, 'sdc': (), 'qualifier': qualifier,
            'match': {0: S + re.escape(driver) + r'(?:~_Duplicate_\d+)?'}}


def port_core(core_id):
    return re.fullmatch(r'mister\.[a-z0-9][a-z0-9-]*', str(core_id)) is not None


def port_table_bytes(tree):
    """A port's reviewed table, fes/signoff.toml in its fork tree, or None when it has none."""
    path = Path(tree) / PORT_TABLE
    require(not path.is_symlink(), PORT_TABLE + ' is a link')
    return path.read_bytes() if path.is_file() else None


def port_bases(core_id, text):
    """The bases a port's table admits; each names only nodes inside the core's emu."""
    require(port_core(core_id), 'not a MiSTer port: ' + str(core_id))
    require(text is not None, core_id + ' has no reviewed table ' + PORT_TABLE)
    try:
        data = tomllib.loads(text.decode() if isinstance(text, bytes) else text)
    except tomllib.TOMLDecodeError as error:
        raise BuildError('DE25 MiSTer port reviewed signoff findings: ' + str(error)) from error
    require(set(data) <= {'version', 'basis'} and data.get('version') == 1, core_id + ' table must be version 1')
    emu = E + re.escape('emu|')
    result, names = [], set()
    for item in data.get('basis', []):
        fields = {'rule', 'name', 'count', 'match', 'qualifier'}
        require(isinstance(item, dict) and (set(item) - {'minimum'} == fields or
                                            (set(item) == fields - {'count'} and item.get('rule') in UNCOUNTED)),
                core_id + ' basis fields are rule, name, count, match and qualifier (and minimum)')
        require(isinstance(item['rule'], str) and re.fullmatch(r'[A-Z]+-\d+', item['rule']) is not None,
                core_id + ' basis rule')
        require(isinstance(item['name'], str) and re.fullmatch(r'[a-z0-9][a-z0-9-]*', item['name']) is not None and
                item['name'] not in names, core_id + ' basis names are unique lowercase words')
        names.add(item['name'])
        require('count' not in item or (type(item['count']) is int and item['count'] > 0),
                core_id + ' basis count is exact and positive')
        # As in the shell's table: a crossing some fits report and others do
        # not (a bounded bus Quartus forms in one fit and not the next) may
        # name the fewest rows it covers, down to none. It never covers more
        # than its count.
        require('minimum' not in item or (type(item['minimum']) is int and 0 <= item['minimum'] < item['count']),
                core_id + ' basis minimum is a whole number below its count')
        require(isinstance(item['qualifier'], str) and item['qualifier'].strip(), core_id + ' basis has no qualifier')
        require(isinstance(item['match'], dict) and item['match'] and
                all(isinstance(k, str) and k.isdigit() and isinstance(v, str) for k, v in item['match'].items()),
                core_id + ' basis match maps column numbers to patterns')
        inside = {int(k) for k, v in item['match'].items() if v.startswith(EMU_TOKEN)}
        result.append({'rule': item['rule'], 'name': 'port:' + item['name'], 'count': item.get('count'),
                       **({'minimum': item['minimum']} if 'minimum' in item else {}), 'sdc': (),
                       'qualifier': item['qualifier'], 'emu_columns': inside,
                       'match': {int(k): (emu + v[len(EMU_TOKEN):] if v.startswith(EMU_TOKEN) else v)
                                 for k, v in item['match'].items()}})
    return result


def bases(core=CORE):
    """A core's basis table (pc386's is boards/de25nano/pc386/signoff_bases.py), in its own source closure."""
    table = table_path(core)
    require(table is not None, 'no reviewed basis table for ' + str(core))
    path = HERE.parents[2] / table
    spec = importlib.util.spec_from_file_location('de25_%s_signoff_bases' % core.removeprefix('fes.'), path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def selected(directory):
    # Without a producer record nothing is reviewed, so every finding stays
    # unreviewed and the gate refuses: the absence can only make it stricter.
    path = Path(directory).parent / 'build-inputs.json'
    if not path.exists():
        return False
    record = json.loads(path.read_text())
    policy = record['parameters'].get('signoff_findings_review_policy')
    require(policy in (None, POLICY, PORT_POLICY), 'unknown policy ' + str(policy))
    if policy == PORT_POLICY:
        require(port_core(record['parameters']['core_id']), 'port policy selected for another core')
        return True
    require(policy is None or reviewed(record['parameters']['core_id']), 'policy selected for another core')
    return policy == POLICY


def table(drc, rule):
    """The header and data rows of one rule's detail table."""
    sections = [s for s in re.split(r'(?m)^Status:\s*', drc)[1:]
                if re.search('^; ' + re.escape(rule) + r' - [^;]+;', s, re.M)]
    require(len(sections) == 1, 'missing/ambiguous detail for ' + rule)
    lines = [[c.strip() for c in line.split(';')[1:-1]] for line in sections[0].splitlines()
             if line.startswith(';') and not line.startswith('; ' + rule + ' - ')]
    require(lines and lines[0] and lines[0][-1] == 'Waived', rule + ' detail columns changed')
    return lines[0], lines[1:]


def review(drc, sdc_text, bases, policy=POLICY):
    """Match every row of each rule the bases name; return one reviewed entry per failed rule."""
    summary = {r[0]: count(r[1]) for r in re.findall(
        r'^; ([A-Z]+-\d+) - [^;]+; (?:Critical|High|Medium|Low|Info)\s*;\s*' + COUNT + r'\s*;', drc, re.M)}
    sdc_lines = set(sdc_text.splitlines())
    entries = []
    for rule in sorted({b['rule'] for b in bases}):
        if not summary.get(rule):
            continue
        header, rows = table(drc, rule)
        require(len(rows) == summary[rule], rule + ' detail rows differ from its violation count')
        selected_bases = [b for b in bases if b['rule'] == rule]
        nodes_at = {i for i, name in enumerate(header) if name in NODE_COLUMNS}
        for basis in selected_bases:
            require('emu_columns' not in basis or (nodes_at and nodes_at <= basis['emu_columns']),
                    '%s %s must name its rows inside emu in every node column' % (rule, basis['name']))
        matched = {b['name']: [] for b in selected_bases}
        for row in rows:
            require(len(row) == len(header) and not row[-1], rule + ' row changed shape or is waived')
            hits = [b for b in selected_bases
                    if all(re.fullmatch(pattern, row[column]) for column, pattern in b['match'].items())]
            require(len(hits) == 1, rule + ' row matches %d bases: %s' % (len(hits), ' ; '.join(row)[:300]))
            matched[hits[0]['name']].append(row)
        groups = []
        for basis in selected_bases:
            found = matched[basis['name']]
            # A basis may name a minimum below its count where the fitter reports a reviewed
            # crossing in some fits and not in others; it never covers more than its count.
            if basis['count'] is not None:
                low = basis.get('minimum', basis['count'])
                require(low <= len(found) <= basis['count'],
                        '%s %s covers %d rows, reviewed %s' % (rule, basis['name'], len(found),
                        basis['count'] if low == basis['count'] else '%d..%d' % (low, basis['count'])))
            missing = [line for line in basis['sdc'] if line not in sdc_lines]
            require(not missing, '%s %s constraint not in the compiled SDC: %s' % (rule, basis['name'], missing))
            groups.append({'name': basis['name'], 'rows': len(found), 'constraint': list(basis['sdc']),
                           'qualifier': basis['qualifier']})
        entries.append({'id': rule, 'violations': summary[rule], 'basis': policy, 'columns': header,
                        'groups': groups})
    return entries


def assignments(qsf_text, names):
    """The toggle basis relies on the board naming the three chains synchronisers."""
    lines = {' '.join(line.split()) for line in qsf_text.splitlines()}
    missing = [name for name in names if
               'set_instance_assignment -name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS -to "%ssystem|%s"'
               % ('soc_inst|subsys_periph|fes_scanout|fes_scanout|', name) not in lines]
    require(not missing, 'compiled project lacks the synchroniser assignments: ' + ', '.join(missing))


def table_module(path, name):
    spec = importlib.util.spec_from_file_location(name, HERE.parents[2] / path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def sources(record, table):
    """The shared RTL the bases' arguments rest on, and the table itself, as the record captured them."""
    inputs = record['source_inputs']
    changed = [name for name, digest in table.SOURCES.items() if inputs.get(name) != digest]
    require(not changed, 'a handshake source the bases cite changed; review it again: ' + ', '.join(changed))
    require(inputs.get(table.TABLE) == hashlib.sha256((HERE.parents[2] / table.TABLE).read_bytes()).hexdigest(),
            'the basis table is not the one the record captured')
    return {name: inputs[name] for name in (*table.SOURCES, table.TABLE)}


def findings(directory, drc):
    directory = Path(directory)
    record = json.loads((directory.parent / 'build-inputs.json').read_text())
    if record['parameters'].get('signoff_findings_review_policy') == PORT_POLICY:
        return port_findings(directory, drc, record)
    table = bases(record['parameters']['core_id'])
    bound = sources(record, table)
    sdc, qsf = directory / SDC, directory / QSF
    if record['parameters']['core_id'] == 'fes.nds':
        from boards.de25nano.scanout import audio_reference, vendor_reference
        sdc = sdc.with_name('nds-clocks.sdc')
        require(vendor_reference.nds_audio(record) and sdc.is_file() and not sdc.is_symlink() and
                hashlib.sha256(sdc.read_bytes()).hexdigest() == audio_reference.NDS_SDC,
                'unreviewed DS clock constraints')
    require(all(p.is_file() and not p.is_symlink() for p in (sdc, qsf)), 'missing/linked compiled SDC or QSF')
    toggle = table.toggle_assignment(record) if hasattr(table, 'toggle_assignment') else table.TOGGLE_ASSIGNMENT
    selected_bases = table.select_bases(record) if hasattr(table, 'select_bases') else table.BASES
    assignments(qsf.read_text(), toggle)
    entries = review(drc, sdc.read_text(), selected_bases)
    digest = hashlib.sha256(sdc.read_bytes()).hexdigest()
    return [dict(entry, sdc_sha256=digest, sources_sha256=bound) for entry in entries]


def dropped_drivers(report):
    """Synthesis warnings that mean a net lost its driver, as (id, message) pairs.

    Quartus Pro makes an implicit net of a name used before its declaration,
    then drops the declaration with any value it assigns (16746): simulation
    passes and the hardware reads nothing. An undriven net (16788) counts
    unless it is in the port's own files, where upstream leaves unused ones.
    """
    found = re.findall(r'(?m)^\s*Warning \((16746|16788)\): (.*)$', report)
    # The report's message table repeats the ids. One the text above lacks is
    # a report this does not understand, so it counts as found.
    listed = set(re.findall(r'(?m)^; (16746|16788) ', report)) - {number for number, _ in found}
    return [(number, text.strip()) for number, text in found
            if number == '16746' or '/synth/port/' not in text] + \
           [(number, 'listed without its message') for number in sorted(listed)]


def port_findings(directory, drc, record):
    """A MiSTer port's findings: the shell's table and the port's own, both as the record pinned them."""
    synthesis = directory / SYNTHESIS
    require(synthesis.is_file() and not synthesis.is_symlink(), 'missing/linked synthesis report')
    dropped = dropped_drivers(synthesis.read_text(errors='replace'))
    require(not dropped, 'synthesis dropped a net\'s driver; declare each net before its first use: ' +
            '; '.join('%s %s' % entry for entry in dropped))
    core_id = record['parameters']['core_id']
    shell = table_module(PORT_SHELL_TABLE, 'de25_mister_shell_signoff_bases')
    bound = sources(record, shell)
    copy = directory / PORT_TABLE_COPY
    require(copy.is_file() and not copy.is_symlink(), 'the build kept no copy of the port table')
    table_bytes = copy.read_bytes()
    digest = hashlib.sha256(table_bytes).hexdigest()
    require(record['parameters'].get('port_signoff_sha256') == digest,
            'the port table is not the one the record captured')
    sdc = directory / SDC
    require(sdc.is_file() and not sdc.is_symlink(), 'missing/linked compiled SDC')
    entries = review(drc, sdc.read_text(), (*shell.select_bases(record), *port_bases(core_id, table_bytes)), PORT_POLICY)
    sdc_digest = hashlib.sha256(sdc.read_bytes()).hexdigest()
    return [dict(entry, sdc_sha256=sdc_digest, sources_sha256=bound, port_table_sha256=digest) for entry in entries]
