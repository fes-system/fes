"""Exact c2cc direct grant to registered video line RAM address proof."""
from collections import defaultdict
from decimal import Decimal
import hashlib
import re

GUEST = 'dreamcast_guest|'
MACHINE = GUEST + 'console|machine|'
VRAM = GUEST + 'console|vram|'
SOURCE = MACHINE + 'renderer.select_direct~C4_X70_Y21_N0_I3_dff'
RAM = VRAM + 'video_lines_rtl_0|auto_generated|altera_syncram_impl1|ram_block2a255'
SINK = RAM + '~reg0'
RAM_PIN = RAM + '|portbaddr[6]'
PORTS = {'hold': RAM_PIN, 'setup': RAM + '|portaaddr[6]'}
CLOCK = GUEST + 'fabric_pll|machine_pll_outclk1'
ADVISORY = (SOURCE, '(70, 21)', '5505', '(62, 22)', '18', '101134', '')
CORNERS = ('Slow fix4 100C Model', 'Slow fix4 0C Model', 'Slow fix4a 0C Model', 'Fast fix4 0C Model')
KINDS = ('setup', 'hold')
MUX = MACHINE + 'pvr_mem_address[5]~25'
LINE = VRAM + 'line_address[0]~'
# Order-independent fingerprints of the complete audited local CMP and TQ
# topology inventories. These are exact fitted-layout roles, not name heuristics.
CMP_INVENTORY = (342, 'be49c7e7534a7559a4369419983834fb733a393be1f8d5e88e9483233ff09922')
TQ_INVENTORY = (11603, '078512be848e690114c0421390baa7fc5264240b8e8da826347483fb93110aac')


def need(ok, message):
    if not ok:
        raise ValueError('wet PVR line: ' + message)


def fingerprint(lines):
    return len(lines), hashlib.sha256(('\n'.join(sorted(lines)) + '\n').encode()).hexdigest()


def path_nodes(kind):
    common = [SOURCE, SOURCE + '|q', MUX + '|datae', MUX + '|combout', LINE + '21|datae', LINE + '21|combout']
    if kind == 'setup':
        word = VRAM + 'word_address[5]~22'
        common.extend((word + '|datae', word + '|combout', word + '~cw_la_lab/lab_lut5outt[2]',
                       LINE + '22|dataf', LINE + '22|combout'))
    common.extend((LINE + ('23|datab' if kind == 'setup' else '23|datad'), LINE + '23|combout',
                   LINE + '23~cw_la_lab/laboutt[19]', PORTS[kind], SINK))
    return common


def detail(path, corner, kind, value):
    body = path.read_text()
    heading = f'Report Timing: Found 1 {kind} paths (0 violated).  Worst case slack is {value}'
    need(sum(l.rstrip() == heading for l in body.splitlines()) == 1, 'wrong full report heading')
    rows = [[x.strip() for x in l.split(';')[1:-1]] for l in body.splitlines() if l.startswith(';')]
    expected = {'From Node': SOURCE, 'To Node': SINK, 'Launch Clock': CLOCK, 'Latch Clock': CLOCK,
                'SDC Exception': 'No SDC Exception on Path', 'Slack': value,
                'Worst-Case Operating Conditions': corner}
    for key, want in expected.items():
        need([r[1:] for r in rows if len(r) == 2 and r[0] == key] == [[want]], 'wrong full report ' + key)
    need(sum(r[:5] == [value, SOURCE, SINK, CLOCK, CLOCK] for r in rows) == 1, 'wrong full report path summary')
    heading = [['Data Arrival Path'], ['Data Required Path']]
    need(all(rows.count(h) == 1 for h in heading), 'missing actual full report path detail')
    start, stop = (rows.index(h) for h in heading)
    actual = [r[5:] for r in rows[start:stop] if len(r) == 8]
    wanted = path_nodes(kind)[1:]
    positions = [i for i, row in enumerate(actual) if row[-1] == wanted[0]]
    need(len(positions) == 1, 'missing exact physical source Q')
    chain = actual[positions[0]:positions[0] + len(wanted)]
    need([r[-1] for r in chain] == wanted and chain[-1][:2] == chain[-2][:2] == ['EC_X65_Y23_N15', 'EC']
         and chain[0][:2] == ['C4_X70_Y21_N0_I3', 'Hyper-Register'], 'wrong exact physical arrival chain')


def inspect(report_dir):
    """Check exact native CMP and STA reports; caller authenticates producer and fitted copy."""
    names = {'physical.tsv', 'timing.tsv'} | {f'{i}-{k}.rpt' for i in range(1, 5) for k in KINDS}
    need({p.name for p in report_dir.iterdir()} == names and
         all((report_dir / n).is_file() and not (report_dir / n).is_symlink() for n in names),
         'wrong report inventory')
    physical = (report_dir / 'physical.tsv').read_text().splitlines()
    need(fingerprint(physical) == CMP_INVENTORY, 'changed fitted CMP pin, polarity, atom or scope')
    # Explicit checks name the precise roles bound by the full CMP census.
    atoms = {r[2]: r[1] for l in physical if (r := l.split('\t'))[0] == 'atom'}
    src, ram, carrier = (atoms[n] for n in (SOURCE, RAM, MACHINE + 'renderer.select_direct~.comb'))
    required = [
        ['attr', src, 'BOOL_FF_IS_BYPASSED', '0'],
        ['attr', carrier, 'BOOL_FF_IS_BYPASSED', '1'],
        ['output', src, '0', 'Q', SOURCE, '1'],
        ['sink', src, '0', '42527', '4', MUX, 'LCELL_COMB', 'DATAE', ''],
    ]
    for port, f in (('27', 'PORTAADDR'), ('37', 'PORTBADDR')):
        required.append(['input', ram, port, f, '6', '0', '0', '0', '45172 0', LINE + '23', LINE + '23'])
    need(all('\t'.join(r) in physical for r in required), 'missing active Q/carrier or RAM address role')
    topology, points, timings = [], defaultdict(list), {}
    for raw in (report_dir / 'timing.tsv').read_text().splitlines():
        row = raw.split('\t')
        if row[0] == 'timing':
            _, corner, kind, source, sink, launch, latch, value = row
            key = corner, kind
            need(corner in CORNERS and kind in KINDS and key not in timings and
                 (source, sink, launch, latch) == (SOURCE, SINK, CLOCK, CLOCK) and
                 re.fullmatch(r'[0-9]+\.[0-9]{3}', value) and Decimal(value) > 0, 'bad directed timing row')
            timings[key] = value
        elif row[0] == 'point':
            _, corner, kind, phase, node = row
            points[corner, kind, phase].append(node)
        else:
            topology.append(raw.rstrip(' '))
    need(fingerprint(topology) == TQ_INVENTORY, 'changed fitted TQ primitive, clock or connection census')
    expected = {(c, k) for c in CORNERS for k in KINDS}
    need(set(timings) == expected and set(points) == {(c, k, p) for c, k in expected
         for p in ('arrival', 'required')}, 'missing or unexpected corner timing')
    slack = {}
    for i, corner in enumerate(CORNERS, 1):
        slack[corner] = {}
        for kind in KINDS:
            need(points[corner, kind, 'arrival'] == path_nodes(kind) and points[corner, kind, 'required'] == [SINK],
                 'wrong directed physical arrival or latch terminal')
            value = timings[corner, kind]
            detail(report_dir / f'{i}-{kind}.rpt', corner, kind, value)
            slack[corner][kind] = value
    return {'advisory': list(ADVISORY), 'source': SOURCE, 'sink': SINK, 'clock': CLOCK,
            'source_site': 'C4_X70_Y21_N0_I3', 'source_mode': 'HIPI',
            'ram_site': 'EC_X65_Y23_N15', 'ram_primitive': 'tennm_ram_block',
            'ram_address_pins': PORTS.copy(), 'slack_ns': slack,
            'cmp_inventory_sha256': CMP_INVENTORY[1], 'tq_inventory_sha256': TQ_INVENTORY[1]}
