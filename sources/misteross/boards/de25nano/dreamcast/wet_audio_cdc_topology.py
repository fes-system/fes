"""Exact c2cc physical control and bundled PCM crossing topology."""
from collections import defaultdict
import hashlib
import re

BASE = 'dreamcast_guest|guest_audio|'
HOLLY = 'dreamcast_guest|fabric_pll|machine_pll_outclk1'
AUDIO = BASE + 'audio_clock|iopll_0_outclk0'
PLL = {HOLLY: ('dreamcast_guest|fabric_pll|machine_pll|tennm_ph2_iopll', '1'),
       AUDIO: (BASE + 'audio_clock|iopll_0|tennm_ph2_iopll', '0')}
PERIOD = {HOLLY: '10.000', AUDIO: '81.379'}
CHAINS = (
    ('request', 'request_meta', 'request_sync', AUDIO, HOLLY),
    ('acknowledge', 'ack_meta', 'ack_sync', HOLLY, AUDIO),
    ('source_hold', 'hold_meta', 'hold_sync', HOLLY, AUDIO),
)
EQ, TAKE, CLEAR = 'i92', 'source_take', 'rate|ready'
# Full, order-independent inventories include all fitted source/guard/PCM
# fanout, physical drivers, polarities, sites, and the expanded TQ roots.
# No wildcard alias admission. A new fitted topology needs separate review.
PINNED = {
    'physical.tsv': (982, 'f04f123bd7ea2f8e9bcde625e1cd8dae0a3baa28e469fec5e459868772ad8bbe'),
    'timing.tsv': (2581, '212714ea7ecd3bf7d3835ae8ab4a4a061d65029eb6b44adbac497cf88f972472'),
}
AREA = {
    'physical.tsv': (979, 'ba9799c12c15b24f9a823e2bf66d2c86138840ac3b31a1bbbc782020b3fdf904'),
    'timing.tsv': (2601, '361d2828601f7729cfaf214be32853d450476f25f271e3456f67401a6f0a9b5f'),
}


def need(ok, message):
    if not ok:
        raise ValueError('wet audio topology: ' + message)


def guard_mask(raw):
    value = raw.lower()
    if re.fullmatch(r"(?:64'b)?[01]{64}", value):
        return int(value.removeprefix("64'b"), 2)
    # CMP prints hex masks without leading zeroes. The fitted 64-bit truth
    # table is still matched exactly below, including those implicit zeroes.
    need(re.fullmatch(r"(?:64'h|0x)?[0-9a-f]{1,16}", value), 'malformed physical LUT mask')
    return int(value.removeprefix("64'h").removeprefix("0x"), 16)


def verify_guard(lut, pins, mask):
    """Evaluate every native LUT entry using the two bound physical input pins."""
    need(lut in (EQ, TAKE) and len(pins) == 2 and
         all(re.fullmatch(r'DATA[A-F]', role) for role in pins), 'invalid handshake LUT pins')
    first, second = (ord(role[-1])-ord('A') for role in pins)
    for address in range(64):
        equal = (address >> first & 1) == (address >> second & 1)
        need(bool(mask >> address & 1) == (equal if lut == EQ else not equal),
             'incorrect physical handshake LUT truth table')


def inspect(report_dir, *, area=False):
    """Check native topology only. Caller authenticates source, fit and numeric timing."""
    expected = AREA if area else PINNED
    need({p.name for p in report_dir.iterdir()} == expected.keys() and
         all((report_dir / n).is_file() and not (report_dir / n).is_symlink() for n in expected),
         'unexpected native report inventory')
    reports, masks = {}, {}
    for name, (count, sha) in expected.items():
        lines = (report_dir / name).read_text().splitlines()
        if name == 'physical.tsv':
            ordinary = []
            for line in lines:
                if not line.startswith('lut_mask\t'):
                    ordinary.append(line)
                    continue
                _, atom, lut, key, value = line.split('\t')
                need(lut in (BASE + EQ, BASE + TAKE) and lut not in masks and key == 'oport.lutmask',
                     'unknown or duplicate native guard LUT mask')
                masks[lut] = atom, guard_mask(value)
            lines = ordinary
        digest = hashlib.sha256(('\n'.join(sorted(lines)) + '\n').encode()).hexdigest()
        need((len(lines), digest) == (count, sha), 'changed exact native inventory ' + name)
        reports[name] = [row.split('\t') for row in lines]
    atoms, attrs, inputs, outputs, loads, roots = {}, defaultdict(dict), defaultdict(dict), {}, defaultdict(set), defaultdict(set)
    physical = reports['physical.tsv']
    tq = reports['timing.tsv']
    for label, atom, *row in physical:
        if label == 'atom':
            name, mode, site = row
            atoms[name.removeprefix(BASE)] = (atom, mode, site)
        elif label == 'attr':
            attrs[atom][row[0]] = row[1]
        elif label == 'input':
            pin, role, literal, gnd, vcc, invert, owner, driver, term = row
            inputs[atom][role] = pin, literal, gnd, vcc, invert, owner, driver, term
        elif label == 'output' and row[1] == 'Q':
            outputs[atom] = row
        elif label == 'sink':
            loads[atom].add(tuple(row))
    tqs = {tuple(r) for r in tq}
    for label, node, *row in tq:
        if label == 'pin_root':
            pin, source = row
            roots[node, pin].add(source)

    def ff(name, clock, roles):
        atom, mode, _ = atoms[name]
        need(mode == 'FF' and attrs[atom] == {
            'ENUM_PHYS_MODE': 'LAB', 'BOOL_FF_IS_BYPASSED': '0', 'BOOL_IS_LATCH': '0',
            'BOOL_IS_TRANSPARENT': '0', 'BOOL_IS_TBFF': '0'}, 'not an active LAB FF: ' + name)
        need({('reg', BASE + name, 'tennm_ff'), ('clock', BASE + name, clock, PERIOD[clock])} <= tqs,
             'wrong TimeQuest primitive or clock for ' + name)
        need(set(inputs[atom]) == {'CLK', *roles}, 'unexpected reset or data pins on ' + name)
        pll, index = PLL[clock]
        bind(name, 'CLK', pll, pll + '~O_OUT_CLK' + index)

    def bind(name, role, source, term=None):
        row = inputs[atoms[name][0]][role]
        full = source if source.startswith('dreamcast_guest|') else BASE + source
        need(row[1:5] == ('', '0', '0', '0') and row[-2:] == (full, term or full),
             'wrong direct driver, pin or polarity for ' + name + '/' + role)
        if source in atoms:
            need(row[-3] == atoms[source][0] + ' 0', 'wrong source physical atom for ' + name + '/' + role)

    def ff_data(name, source):
        bind(name, 'D', source)
        need(roots[BASE + name, BASE + name + '|d'] == {BASE + source}, 'changed timed D source for ' + name)

    chains = []
    for source, meta, sync, launch, capture in CHAINS:
        ff(source, launch, ('D',))
        for name in (meta, sync):
            ff(name, capture, ('D',))
        ff_data(meta, source)
        ff_data(sync, meta)
        mid, target = atoms[meta][0], atoms[sync][0]
        need(outputs[mid] == ['0', 'Q', BASE + meta, '1'] and
             loads[mid] == {('0', target, '1', BASE + sync, 'FF', 'D')} and
             ('meta_check', BASE + meta, BASE + sync, BASE + sync) in tqs and
             ('meta_only_q_to_sync_d', BASE + meta, BASE + sync) in map(tuple, physical),
             'meta output does not feed only the literal sync D')
        chains.append({'source': BASE + source, 'meta': BASE + meta, 'sync': BASE + sync,
                       'launch_clock': launch, 'capture_clock': capture})
    ff_data('acknowledge', 'request_sync')
    bind('request', 'D', 'request~0')
    bind('source_hold', 'D', 'i14~0')

    guards = {EQ: {'DATAD': 'ack_sync', 'DATAE': 'request'},
              TAKE: {'DATAC': 'acknowledge', 'DATAE': 'request_sync'}}
    if area:
        guards = {EQ: {'DATAC': 'request', 'DATAE': 'ack_sync'},
                  TAKE: {'DATAB': 'request_sync', 'DATAC': 'acknowledge'}}
    for lut, pins in guards.items():
        atom, kind, _ = atoms[lut]
        need(kind == 'LCELL_COMB' and set(inputs[atom]) == pins.keys(), 'extra handshake LUT input')
        for role, src in pins.items():
            bind(lut, role, src)
        need(BASE + lut in masks, 'missing native guard LUT mask for ' + lut)
        owner, mask = masks[BASE + lut]
        need(owner == atom, 'wrong native guard LUT atom for ' + lut)
        verify_guard(lut, pins, mask)
    ff('pcm_current', AUDIO, ('D',))
    bind('pcm_current', 'D', EQ)
    lanes = []
    for bit in range(32):
        held, pcm = f'held_sample[{bit}]', f'pcm[{bit}]'
        ff(held, HOLLY, ('D', 'ENA', 'SCLR'))
        ff(pcm, AUDIO, ('D', 'ENA'))
        ff_data(held, f'rate|pair_{"r" if bit < 16 else "l"}[{bit % 16}]')
        ff_data(pcm, held)
        bind(pcm, 'ENA', EQ)
        bind(held, 'ENA', TAKE)
        bind(held, 'SCLR', CLEAR)
        for node, peers in ((pcm, {'ack_sync', 'request'}), (held, {'request_sync', 'acknowledge'})):
            need(roots[BASE + node, BASE + node + '|ena'] == {BASE + p for p in peers},
                 'changed timed enable roots for ' + node)
        need(loads[atoms[held][0]] == {('0', atoms[pcm][0], '1', BASE + pcm, 'FF', 'D')},
             'unexpected held sample consumer')
        lanes.append({'bit': bit, 'held': BASE + held, 'capture': BASE + pcm})
    return {'control_chains': len(chains), 'pcm_lanes': len(lanes),
            'controls': chains, 'lanes': lanes, 'capture_enable': BASE + EQ,
            'held_enable': BASE + TAKE, 'held_sync_clear': BASE + CLEAR,
            'guard_lut_masks': {lut: f'{mask:016X}' for lut, (_, mask) in sorted(masks.items())},
            'physical_inventory_sha256': expected['physical.tsv'][1],
            'timing_inventory_sha256': expected['timing.tsv'][1]}
