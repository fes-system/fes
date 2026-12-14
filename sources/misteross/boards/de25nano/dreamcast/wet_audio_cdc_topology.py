"""Exact physical control and bundled PCM crossing topology on reviewed wet fits."""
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
CITY = {
    'physical.tsv': (971, '8ed44829a8d8a4ce547bc0b890b24383583cdbeee82e535ab89a8246189736ce'),
    'timing.tsv': (2581, 'fa4c2b02be24efcfcca8f0eb3df11b25b44e060b79bd589f90b009ca2ec82af5'),
}
ROAD = {
    'physical.tsv': (971, '88e45316344a78bc573606980ec470d819327250e8540acb8480b97f4af106a9'),
    'timing.tsv': (2589, '1061d69028e83dba48cae05cd63dc40167b7375cd58f39db91c616f074c7c7fa'),
}
OPB = {
    'physical.tsv': (971, '227bfb25d5e80653ef98badeb277cedccbdf95d35a053c01339244809af669c6'),
    'timing.tsv': (2591, 'e0f389f05045fbed7b6b063c648e0f0627dff1e1990ffc1129e3c45dba913ed9'),
}
DISC = {
    'physical.tsv': (979, '4af886dda6053913ca4e531de7bf91bb427dd567f57fe9acdfeee900d85d03f1'),
    'timing.tsv': (2587, '465b783ea1b90eb946f719e38f5e6c0c35fc93de6d6a2c169e7a249a8d68ff3e'),
}

OPB_PHASES = {BASE+'serializer|phase[0]': BASE+'serializer|phase[0]~xsyn_combout',
              BASE+'serializer|phase[5]': BASE+'serializer|add_0~11_sumout'}
OPB_TICK = {BASE+'lock_sync'} | {BASE+f'serializer|phase[{i}]'+('~DUPLICATE' if i in (0,5) else '')
                                 for i in range(8)}
PHASE_2 = BASE + 'serializer|phase[2]'
ROAD_TICK = {BASE + 'lock_sync', PHASE_2 + '~DUPLICATE'} | {
    BASE + f'serializer|phase[{i}]' for i in range(8) if i != 2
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


COMBINED = {
    'physical.tsv': (973,'10b711c0b308f8136ca9d654fd7fb91f3edb0383501acd9bedbde9ed69ee6102'),
    'timing.tsv': (2590,'f959fafa20b098fe826da648f1fc1e7ae536c68fd386d2d823afa0ac0614d074'),
}
COMBINED_TICK = {BASE+'lock_sync'} | {BASE+f'serializer|phase[{i}]'+('~DUPLICATE' if i==6 else '')
                                      for i in range(8)}


def verify_request_roots(roots, *, opb=False, disc=False, combined=False):
    """Match the serializer and the held sample clear to the fitted Holly registers."""
    ready = {'dreamcast_guest|' + n for n in ('controller_sync[1]~DUPLICATE', 'calibration_sync[1]',
             'console|boot_loader|running', 'fabric_reset|sync_regs[1]', 'console|wave_service|reset_pending')}
    if opb:
        ready = {'dreamcast_guest|' + n for n in ('controller_sync[1]', 'calibration_sync[1]',
                 'console|boot_loader|running', 'fabric_reset|sync_regs[1]', 'console|wave_service|reset_pending~DUPLICATE')}
    if combined:
        ready = {'dreamcast_guest|' + n for n in ('controller_sync[1]', 'calibration_sync[1]',
                 'console|boot_loader|running~DUPLICATE', 'fabric_reset|sync_regs[1]', 'console|wave_service|reset_pending')}
    valid = ready | {BASE + 'lock_source[1]', BASE + ('rate|pair_valid~DUPLICATE' if opb or disc or combined else 'rate|pair_valid')}
    request, hold = BASE + 'request', BASE + 'source_hold'
    need(roots[request, request + '|d'] == (COMBINED_TICK if combined else DISC_TICK if disc else OPB_TICK if opb else ROAD_TICK) | {request, BASE + 'ack_sync'},
         'wrong request timing roots')
    need(roots[hold, hold + '|d'] == valid | {hold, BASE + 'request_sync', BASE + 'acknowledge'},
         'wrong source hold timing roots')
    for bit in range(32):
        held = BASE + f'held_sample[{bit}]'
        need(roots[held, held + '|sclr'] == valid, 'wrong sample clear roots on ' + held)


def inspect(report_dir, *, area=False, city=False, road=False, opb=False, disc=False, combined=False):
    """Check native topology only. Caller authenticates source, fit and numeric timing."""
    need(sum((city,area,opb,combined))<=1 and (not (road or disc) or city) and not (road and disc), 'conflicting audio fit identities')
    expected = COMBINED if combined else DISC if disc else OPB if opb else ROAD if road else CITY if city else AREA if area else PINNED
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
        ff(source, launch, ('D','ENA') if combined and source=='acknowledge' else ('D',))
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
    if combined:
        bind('acknowledge','ENA',TAKE)
        need(roots[BASE+'acknowledge',BASE+'acknowledge|ena']=={BASE+'request_sync',BASE+'acknowledge'},
             'unexpected acknowledge enable roots')
    bind('request', 'D', 'request~0')
    hold_driver = 'i14~1' if (city and not disc) or opb or combined else 'i14~0'
    bind('source_hold', 'D', hold_driver)

    guards = {EQ: {'DATAD': 'ack_sync', 'DATAE': 'request'},
              TAKE: {'DATAC': 'acknowledge', 'DATAE': 'request_sync'}}
    if area:
        guards = {EQ: {'DATAC': 'request', 'DATAE': 'ack_sync'},
                  TAKE: {'DATAB': 'request_sync', 'DATAC': 'acknowledge'}}
    if city:
        guards = {EQ: {'DATAD': 'request', 'DATAE': 'ack_sync'},
                  TAKE: {'DATAC': 'request_sync', 'DATAE': 'acknowledge'}}
    if road:
        # The equality LUT is symmetric. Require the actual assignment of
        # each physical driver even though swapping them leaves EQ unchanged.
        guards[EQ] = {'DATAD': 'ack_sync', 'DATAE': 'request'}
    if opb:
        guards = {EQ: {'DATAC': 'ack_sync', 'DATAF': 'request'},
                  TAKE: {'DATAD': 'request_sync', 'DATAE': 'acknowledge'}}
    if disc:
        guards = {EQ: {'DATAD': 'ack_sync', 'DATAE': 'request'},
                  TAKE: {'DATAD': 'request_sync', 'DATAE': 'acknowledge'}}
    if combined:
        guards = {EQ: {'DATAD':'request','DATAE':'ack_sync'},
                  TAKE: {'DATAC':'request_sync','DATAE':'acknowledge'}}
    if road or opb or disc or combined:
        verify_request_roots(roots, opb=opb, disc=disc, combined=combined)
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
            **({'source_hold_driver': BASE+hold_driver} if city or opb or combined else {}),
            'guard_lut_masks': {lut: f'{mask:016X}' for lut, (_, mask) in sorted(masks.items())},
            'physical_inventory_sha256': expected['physical.tsv'][1],
            'timing_inventory_sha256': expected['timing.tsv'][1]}


DISC_PHASES = OPB_PHASES | {PHASE_2: BASE+'serializer|add_0~6_sumout',
                             BASE+'serializer|phase[6]': BASE+'serializer|add_0~31_sumout',
                             BASE+'serializer|phase[7]': BASE+'serializer|add_0~16_sumout'}
DISC_TICK = {BASE+'lock_sync'} | {BASE+f'serializer|phase[{i}]'+('~DUPLICATE' if i in (0,2,6) else '')
                                  for i in range(8)}


def verify_sample_tick(net, tick, *, opb=False, disc=False, combined=False):
    """Prove the asynchronous lock clear and the exact serializer phase tap."""
    pll, index = PLL[AUDIO]
    pins = {'clk': pll + '~O_OUT_CLK' + index,
            'asdata': 'vcc', 'clrn': BASE + 'lock_sync~q', 'aload': 'gnd', 'sclr': 'gnd',
            'sload': 'gnd', 'ena': 'vcc', 'sclr1': 'gnd', 'devclrn': 'devclrn', 'devpor': 'devpor'}
    phases = DISC_PHASES if disc else OPB_PHASES if opb else {PHASE_2: BASE + 'serializer|add_0~6_sumout'}
    if combined:
        phases = {BASE+f'serializer|phase[{i}]':BASE+f'serializer|add_0~{adder}_sumout'
                  for i,adder in ((2,6),(5,11),(6,31))}
    for phase, data in phases.items():
        for n, q in ((phase, phase), (phase + '~DUPLICATE', phase + '~DUPLICATE_q')):
            kind, params, ports = net.cell(n)
            need(kind == 'tennm_ff' and params == {'is_wysiwyg': '"true"', 'power_up': '"low"'} and
                 ports == {**pins, 'd': data, 'q': q}, 'wrong serializer phase register ' + n)
    # fes_audio_i2s asserts sample_tick only while locked at phase 0xff.
    need(net.signal(net.cell(tick)[2]['combout']) == net.b.both(*(net.b.var(n) for n in sorted(COMBINED_TICK if combined else DISC_TICK if disc else OPB_TICK if opb else ROAD_TICK))),
         'wrong serializer sample tick')


def inspect_city_function(net, *, road=False, opb=False, disc=False, combined=False):
    """Check the City register equations on the same final export as the controller.

    The physical source_hold bit is active low. Treat serializer tick and
    the wave service run enable as independent inputs on every edge.
    """
    b = net.b
    def var(name):
        return b.var(BASE+name)
    muted = 'dreamcast_guest|console|wave_service|audio_muted~0'
    tick = BASE+'serializer|sample_tick~1'
    need(sum((road,opb,disc,combined)) <= 1, 'ambiguous fitted audio logic')
    if opb or disc or combined:
        net.replicas({BASE+'rate|pair_valid'}, PLL[HOLLY][0]+'~O_OUT_CLK1')
    if road or opb or disc or combined:
        verify_sample_tick(net, tick, opb=opb, disc=disc, combined=combined)
    for name in (muted,tick):
        net.cutpoints[net.cell(name)[2]['combout']] = name
    net.signal.cache_clear()
    live = b.both(b.var(muted),var('lock_source[1]'))
    valid = b.both(live,var('rate|pair_valid~DUPLICATE' if opb or disc or combined else 'rate|pair_valid'))
    take = b.select(var('request_sync'),b.invert(var('acknowledge')),var('acknowledge'))
    capture = b.select(var('ack_sync'),var('request'),b.invert(var('request')))

    def verify(name, clock, data, enable=1, clear=0):
        pll,index = PLL[clock]
        pins = net.clocked(BASE+name,pll+'~O_OUT_CLK'+index)
        need(net.cell(BASE+name)[1]['power_up']=='"low"', 'wrong audio power-up '+name)
        for pin,want in [('d',data),('ena',enable),('sclr',clear)]:
            need(net.signal(pins[pin])==want, 'wrong fitted audio equation '+name+'/'+pin)

    for src,meta,sync,_,clk in CHAINS:
        verify(meta,clk,var(src))
        verify(sync,clk,var(meta))
    toggle = b.both(capture,b.var(tick))
    verify('request',AUDIO,b.select(toggle,b.invert(var('request')),var('request')))
    if combined:
        # ENA is request_sync XOR acknowledge. When disabled, the held
        # value is already exactly the next acknowledge.
        need(b.select(take,var('request_sync'),var('acknowledge'))==var('request_sync'),
             'changed acknowledge next state')
    verify('acknowledge',HOLLY,var('request_sync'),take if combined else 1)
    verify('source_hold',HOLLY,b.both(live,b.either(var('source_hold'),b.both(take,valid))))
    verify('pcm_current',AUDIO,capture)
    for bit in range(32):
        held = f'held_sample[{bit}]'
        verify(held,HOLLY,var(f'rate|pair_{"r" if bit<16 else "l"}[{bit%16}]'),take,b.invert(valid))
        verify(f'pcm[{bit}]',AUDIO,var(held),capture)
    def driver(name,pin):
        inverse,_,source = net.resolve(net.cell(BASE+name)[2][pin])
        need(not inverse and source and source[1]=='combout', 'invalid City audio LUT driver '+name+'/'+pin)
        return source[0]

    return {'held_enable':driver('held_sample[0]','ena'),'capture_enable':driver('pcm[0]','ena'),
            'held_sync_clear':driver('held_sample[0]','sclr'),
            'pcm_lanes':32,'control_chains':len(CHAINS),'source_hold_driver':driver('source_hold','d')}
