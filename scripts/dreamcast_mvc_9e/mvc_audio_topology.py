"""Placement-specific additions to wet_audio_cdc_topology for the Marvel polygon-read fit."""
from boards.de25nano.dreamcast.wet_audio_cdc_topology import *


COMBINED = {
    'physical.tsv': (973,'d711b7772ff2a9c27aa37c6c2a9c8a9040f0425ebd6a6f49d38bd165e7bae03e'),
    'timing.tsv': (2570,'f0534e833a06af0a6502c8409a4264395577e904383901cf20afcd0b7fc1b467'),
}

COMBINED_TICK = {BASE + 'lock_sync'} | {BASE + f'serializer|phase[{i}]' for i in range(8)}

def verify_request_roots(roots, *, opb=False, disc=False, combined=False):
    """Match the serializer and the held sample clear to the fitted Holly registers."""
    ready = {'dreamcast_guest|' + n for n in ('controller_sync[1]~DUPLICATE', 'calibration_sync[1]',
             'console|boot_loader|running', 'fabric_reset|sync_regs[1]', 'console|wave_service|reset_pending')}
    if opb:
        ready = {'dreamcast_guest|' + n for n in ('controller_sync[1]', 'calibration_sync[1]',
                 'console|boot_loader|running', 'fabric_reset|sync_regs[1]', 'console|wave_service|reset_pending~DUPLICATE')}
    if combined:
        ready = {'dreamcast_guest|' + n for n in (
            'controller_sync[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X80_Y27_N0_I25_dff',
            'calibration_sync[1]', 'console|boot_loader|running', 'fabric_reset|sync_regs[1]',
            'console|wave_service|reset_pending~DUPLICATE')}
    valid = ready | {BASE + 'lock_source[1]', BASE + ('rate|pair_valid~DUPLICATE' if opb or disc else 'rate|pair_valid')}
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
        guards = {EQ: {'DATAD':'ack_sync','DATAE':'request'},
                  TAKE: {'DATAD':'request_sync','DATAE':'acknowledge'}}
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
