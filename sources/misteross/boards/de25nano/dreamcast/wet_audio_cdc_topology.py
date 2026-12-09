"""Exact c2cc physical control and bundled PCM crossing topology."""
from collections import Counter, defaultdict
from itertools import product
from pathlib import Path
import hashlib
import json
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


B4 = {
    'physical.tsv': (982, '9761049b99ea07ebb04af306287618193d3e2ad1a3b7b2adae82677b1f0f0d80'),
    'timing.tsv': (2577, 'bd75ea57cf60756ac8301d5c41ad33c3cf2c9cdd19c35c1b99768e004c06b66f'),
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


def inspect(report_dir, *, profile="legacy"):
    """Check native topology only. Caller authenticates source, fit and numeric timing."""
    need({p.name for p in report_dir.iterdir()} == PINNED.keys() and
         all((report_dir / n).is_file() and not (report_dir / n).is_symlink() for n in PINNED),
         'unexpected native report inventory')
    need(profile in {'legacy', 'b4'}, 'unknown native audio topology profile')
    expected = PINNED if profile == 'legacy' else B4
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

    pin_roles = ((EQ, {'DATAD': 'ack_sync', 'DATAE': 'request'}),
                 (TAKE, {'DATAC': 'acknowledge', 'DATAE': 'request_sync'})) if profile == 'legacy' else (
                 (EQ, {'DATAD': 'request', 'DATAE': 'ack_sync'}),
                 (TAKE, {'DATAC': 'request_sync', 'DATAE': 'acknowledge'}))
    for lut, pins in pin_roles:
        atom, kind, _ = atoms[lut]
        need(kind == 'LCELL_COMB' and set(inputs[atom]) == pins.keys(), 'extra handshake LUT input')
        for role, src in pins.items():
            bind(lut, role, src)
        need(BASE + lut in masks, 'missing native guard LUT mask for ' + lut)
        owner, mask = masks[BASE + lut]
        need(owner == atom and mask == {EQ: 0xFF0000FFFF0000FF, TAKE: 0x0F0FF0F00F0FF0F0}[lut],
             'wrong native guard mask for ' + lut)
        # Native C/E and D/E physical inputs have no CMP inversion.
        # Evaluate every LUT bit, including irrelevant inputs.
        first = 3 if lut == EQ else 2
        for address in range(64):
            same = (address >> first & 1) == (address >> 4 & 1)
            need(bool(mask >> address & 1) == (same if lut == EQ else not same),
                 'incorrect physical handshake LUT truth table')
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


def select_profile(report_dir):
    """Classify exact physical+timing report pair; no independent admission."""
    entries = {p.name: p for p in report_dir.iterdir()}
    need(entries.keys() == PINNED.keys() and
         all(p.is_file() and not p.is_symlink() for p in entries.values()),
         'unexpected native report inventory')
    actual = {}
    for name,p in entries.items():
        lines = p.read_text().splitlines()
        if name == 'physical.tsv':
            lines = [row for row in lines if not row.startswith('lut_mask\t')]
        actual[name] = (len(lines), hashlib.sha256(('\n'.join(sorted(lines))+'\n').encode()).hexdigest())
    need(actual == PINNED or actual == B4, 'changed exact native audio report pair')
    return 'legacy' if actual == PINNED else 'b4'


# Reviewed b4 fitted local cone. Out-of-cone HDL syntax is not interpreted.
START=re.compile(rb'(tennm_[a-z0-9_]+)\s*#\(')
CELL_DECL=re.compile(rb'\)\s*\\(\S+)\s+\(')
FIELD=re.compile(rb'\s*\.([a-z0-9_]+)\s*\(([^()]*)\)\s*(,|$)')
INST=re.compile(rb'(tennm_[a-z0-9_]+)\s*#\((.*?)\)\s*\\(\S+)\s+\((.*?)\);')
OUTPUTS={'q','combout','cout','sumout','shareout'}

def unique(rows,k,v):
    if k in rows: raise ValueError(f'duplicate {k}')
    rows[k]=v

def fields(s, connections):
    off=0; result={}
    while off<len(s):
        m=FIELD.match(s,off)
        if not m or bool(m[3]) != (m.end()<len(s)): raise ValueError(f'unparsed field {s[off:]!r}')
        value=m[2].strip().decode('ascii')
        if connections and not re.fullmatch(r'(?:~?\\[^\s()]+(?:\s+\[\d+\])?|gnd|vcc|devclrn|devpor)?',value):
            raise ValueError(f'unparsed connection {value!r}')
        unique(result,m[1].decode('ascii'),re.sub(r'\s+', '', value).replace('\\','') if connections else value)
        off=m.end()
    return result

def scan_b4_literals(path, wanted):
    digest = hashlib.sha256()
    size, cells, token = 0, {}, []
    wanted = {name.encode() for name in wanted}
    with path.open('rb') as stream:
        for i, raw in enumerate(stream, 1):
            digest.update(raw)
            size += len(raw)
            line = raw.partition(b'//')[0].strip()
            if not token and not START.match(line):
                continue
            if not token:
                first = i
            token.append(line)
            need(len(token) <= 4096, 'overlong native audio primitive')
            if not line.endswith(b');'):
                continue
            text = b' '.join(token)
            token = []
            name = CELL_DECL.search(text)
            if name is None or name[1] not in wanted:
                continue
            atom = INST.fullmatch(text)
            need(atom is not None, f'unparsed selected native audio primitive {first}')
            kind = atom[1].decode()
            need(kind in ('tennm_ff', 'tennm_lcell_comb'), 'unexpected selected native audio primitive type')
            unique(cells, atom[3].decode(), {'type': kind, 'params': fields(atom[2], False),
                                              'pins': fields(atom[4], True)})
    need(not token, 'truncated native audio Verilog')
    return digest.hexdigest(), size, cells

G='dreamcast_guest|guest_audio|'
M='dreamcast_guest|fabric_pll|machine_pll|tennm_ph2_iopll'
A=G+'audio_clock|iopll_0|tennm_ph2_iopll'
ALIASES={
 M+'~O_OUT_CLK1':(M+'_OUT_CLK_bus',1,M,'out_clk'),
 A+'~O_OUT_CLK0':(A+'_OUT_CLK_bus',0,A,'out_clk'),
 A+'~O_LOCK':(A+'_LOCK_driver',None,A,'lock'),
}
ATOM=re.compile(rb'(tennm_[a-z0-9_]+)\s*#\($')
NAME=re.compile(rb'\\(\S+)\s+\($')
PORT=re.compile(rb'\.([a-z0-9_]+)\s*\((.*)\)(?:,|;|\);|$)')
REF=re.compile(rb'\\([^\s]+)(?:\s*\[([0-9]+)(?::([0-9]+))?\])?')
ASSIGN=re.compile(rb'assign\s+\\([^\s]+)\s+=\s+\\([^\s]+)\s*(?:\[([0-9]+)\])?\s*;')
WIRE=re.compile(rb'wire\s+(?:\[([0-9]+):([0-9]+)\]\s+)?\\([^\s]+)\s*;')
DIRECTIONS={
 'tennm_ff': ({'q'}, {'d','clk','clrn','aload','sclr','sclr1','sload','asdata','ena','devclrn','devpor'}),
 'tennm_lcell_comb': ({'combout','cout','sumout','shareout'},
       {'dataa','datab','datac','datad','datae','dataf','datag','datah','cin','sharein'}),
 'tennm_ph2_iopll': ({'out_clk','lock'}, set()),
 'tennm_ph2_io_obuf':(set(),{'i'}),
 'tennm_ram_block':(set(),{'clk0','clk1'}),
 'tennm_mlab_cell':(set(),{'clk0','clk1'}),
 'tennm_mac':(set(),{'clk'}),
}

# These encrypted EMIF consumers occur on the core clock alias ONLY,
# never a backing PLL output array or any audio data/control leaf. Their
# exact counted occurrence census is part of the reviewed native identity.
# They are not used to derive any audio signal's electrical polarity.
CORE_CLOCK_OPAQUE={('tennm_hmc_p2c_fabric_adaptor','i_core_clk'),
 ('tennm_hmc_c2p_fabric_adaptor','i_core_clk'),('tennm_lane_c2p_fabric_adaptor','i_core_clk'),
 ('tennm_lane_p2c_fabric_adaptor','i_core_clk'),('tennm_hmc','i_fbr_axi_aclk'),
 ('tennm_clkgen','i_core_clk_in')}

def canonical(value):
    return json.dumps(value,ensure_ascii=True,sort_keys=True,separators=(',',':')).encode()

def sha(value): return hashlib.sha256(canonical(value)).hexdigest()

def b4_observations(path, protected, expected):
    bybase=defaultdict(dict)
    # Exact escaped scalar and escaped vector-select are distinct syntax;
    # normalize only for driver accounting, retain raw syntax in census.
    for n in protected:
        bybase[n.encode()][None]=n
        m=re.fullmatch(r'(.*)\[([0-9]+)\]',n)
        if m: bybase[m[1].encode()][int(m[2])]=n
    backing={base for base,*_ in ALIASES.values()}
    for base in backing:
        bybase[base.encode()][None]=base

    def references(line):
        result=[]
        for base,h,l in REF.findall(line):
            table=bybase.get(base)
            if table is None: continue
            hi=int(h) if h else None
            lo=int(l) if l else None
            if base.decode() in backing:
                result.append((base.decode(),hi,lo))
                continue
            if hi is None:
                result.extend((n,None,None) for bit,n in table.items() if bit is None)
                result.extend((n,-1,-1) for bit,n in table.items() if bit is not None)
            elif lo is None:
                if hi in table: result.append((table[hi],None,None))
            else:
                result.extend((n,hi,lo) for bit,n in table.items()
                              if bit is not None and min(hi,lo)<=bit<=max(hi,lo))
        return result
    assigned=Counter(); declarations=Counter(); pins=Counter()
    drivers=defaultdict(list); unknown=Counter()
    current=None; kind=None; digest=hashlib.sha256(); size=0
    with path.open('rb') as f:
        for i,raw in enumerate(f,1):
            digest.update(raw); size+=len(raw)
            line=raw.partition(b'//')[0].strip()
            a=ATOM.fullmatch(line)
            if a:
                kind=a[1].decode(); current=None
                continue
            if (n:=NAME.fullmatch(line)) and kind:
                current=n[1].decode()
                continue
            # Keep regex fast by excluding the many literal-only lines.
            # Escaped Verilog identifier is the declared net (array index
            # is lexically distinct only when it follows escaped whitespace).
            if b'\\' in line:
                hit=references(line)
                if hit:
                    if (m:=WIRE.fullmatch(line)):
                        declarations[(m[3].decode(),(m[1] or b'').decode(),(m[2] or b'').decode())]+=1
                    elif (m:=ASSIGN.fullmatch(line)):
                        left,right=(m[1] or b'').decode(),(m[2] or b'').decode()
                        idx=int(m[3]) if m[3] else None
                        assigned[(left,right,idx)]+=1
                        if left in protected or left.encode() in bybase:
                            drivers[left].append(('assign',right,idx))
                    elif current and (m:=PORT.fullmatch(line)):
                        port=m[1].decode()
                        direction=DIRECTIONS.get(kind)
                        if direction and port in direction[0]:
                            for base,h,l in hit:
                                drivers[base].append((kind,current,port,h,l))
                        elif (kind,port) in CORE_CLOCK_OPAQUE and hit==[(M+'~O_OUT_CLK1',None,None)]:
                            pass
                        elif not direction or port not in direction[1]:
                            unknown[(kind,port)]+=1
                        # Require exact source identity, complete expression
                        # and appearance count; not merely "one clock name".
                        pins[(kind,current,port,b' '.join(m[2].split()).decode())]+=1
                    else:
                        raise ValueError(f'unsupported protected VO use at line {i}: {line[:160]!r}')
            if line.endswith(b');'):
                current=None; kind=None
    need(not unknown, f'unknown protected pin directions {dict(unknown)}')
    for n,(name,port) in expected.items():
        use=drivers.pop(n,[])
        need(len(use)==1 and use[0][1:]==(name,port,None,None) and
             use[0][0] in ('tennm_ff','tennm_lcell_comb'),f'not sole native audio driver {n}: {use}')
    for alias,(source,index,instance,port) in ALIASES.items():
        need(drivers.pop(alias,[])==[('assign',source,index)],f'wrong or duplicate PLL alias {alias}')
        need(drivers.pop(source,[])==[('tennm_ph2_iopll',instance,port,None,None)],f'wrong or duplicate PLL backing driver {source}')
        want=('', '') if index is None else ('6','0')
        need(declarations[(source,*want)]==1, f'wrong PLL source array {source}')
        need(declarations[(alias,'','')]==1, f'wrong PLL alias declaration {alias}')
    need(not drivers, f'unexpected protected drivers {sorted(drivers)}')
    counts={n:sum(c.values()) for n,c in [('assignments',assigned),('declarations',declarations),('pins',pins)]}
    return {'vo_sha256':digest.hexdigest(),'vo_size':size,'counts':counts,
            'reference_sha256':sha({n:sorted((list(k),v) for k,v in c.items())
                for n,c in [('assignments',assigned),('declarations',declarations),('pins',pins)]})}


MUTE = 'dreamcast_guest|console|wave_service|audio_muted~0_combout'
MACHINE = 'dreamcast_guest|fabric_pll|machine_pll|tennm_ph2_iopll~O_OUT_CLK1'
HDMI = G + 'audio_clock|iopll_0|tennm_ph2_iopll~O_OUT_CLK0'
LOCK = G + 'audio_clock|iopll_0|tennm_ph2_iopll~O_LOCK'
def evaluate_b4(C, AT, PR):
    from boards.de25nano.dreamcast.signoff import ControllerFunctionalProof as P
    hashes, order, ff_table = P._models(AT, PR)
    atom, pr = (AT.read_text(), PR.read_text())
    need('defparam ff_inst.sclr_over_ena = "false";' in atom, 'native b4 audio cone mismatch at audited clause 17')
    udp = re.search('^primitive PRIM_GDFF_LOW \\(.*?^endprimitive', pr, re.M | re.S)[0]
    need(re.search('^\\s*\\?\\s+\\?\\s+0\\s+0\\s+0\\s+0\\s+\\?\\s+\\?\\s+\\?\\s+\\?\\s*:\\s*\\?\\s*:\\s*-;', udp, re.M), 'native b4 audio cone mismatch at audited clause 19')
    need(any((line.split('//')[0].split() == ['?', '?', '?', '1', '?', '?', '?', '?', '?', '?', ':', '?', ':', '0;'] for line in udp.splitlines())), 'native b4 audio cone mismatch at audited clause 20')

    def c(n):
        return C['cells'][G + n]

    def q(n):
        return c(n)['pins']['q']

    def out(n):
        return c(n)['pins']['combout']

    def ff(n, clock, power='low', **kwargs):
        x = c(n)
        need(x['type'] == 'tennm_ff' and x['params'] == {'is_wysiwyg': '"true"', 'power_up': f'"{power}"'}, 'native b4 audio cone mismatch at audited clause 28')
        k = {'aload': 'gnd', 'asdata': 'vcc', 'clk': clock, 'clrn': 'vcc', 'devclrn': 'devclrn', 'devpor': 'devpor', 'ena': 'vcc', 'sclr': 'gnd', 'sclr1': 'gnd', 'sload': 'gnd', 'q': q(n)}
        k.update(kwargs)
        need(x['pins'].keys() == k.keys() and x['pins'] == k, 'native b4 audio cone mismatch at audited clause 32')
    for chain, clks in ((('request', 'request_meta', 'request_sync', 'acknowledge', 'ack_meta', 'ack_sync'), (HDMI, MACHINE, MACHINE, MACHINE, HDMI, HDMI)), (('source_hold', 'hold_meta', 'hold_sync'), (MACHINE, HDMI, HDMI))):
        for i, (n, clk) in enumerate(zip(chain, clks)):
            ff(n, clk, d=q(chain[i - 1]) if i else out(n + '~0' if n == 'request' else 'i14~0'))
    for n, clk, dp in (('lock_source[0]', MACHINE, 'vcc'), ('lock_source[1]', MACHINE, q('lock_source[0]')), ('lock_meta', HDMI, 'vcc'), ('lock_sync', HDMI, q('lock_meta'))):
        ff(n, clk, clrn=LOCK, d=dp)
    ff('pcm_current', HDMI, d=out('i92'))
    duplicates = {2, 4, 6, 7}
    phase_names = [f'serializer|phase[{b}]' for b in range(8)]
    for bit, n in enumerate(phase_names):
        ff(n, HDMI, clrn=q('lock_sync'), d=c(n)['pins']['d'])
        if bit in duplicates:
            alias = n + '~DUPLICATE'
            ff(alias, HDMI, clrn=q('lock_sync'), d=c(n)['pins']['d'])
            need(q(n) != q(alias), 'native b4 audio cone mismatch at audited clause 49')
    ff('rate|pair_valid', MACHINE, 'dont_care', d=out('rate|i950~0'))
    need(q('serializer|phase[7]') != q('serializer|phase[7]~DUPLICATE'), 'native b4 audio cone mismatch at audited clause 51')

    def value(expr, signals):
        if expr in {'gnd', 'vcc'}:
            return int(expr == 'vcc')
        return signals[expr.lstrip('~')] ^ expr.startswith('~')
    mute_name = 'dreamcast_guest|console|wave_service|audio_muted~0'
    guard = ('i92', 'source_take', 'rate|ready', 'i14~0', 'serializer|sample_tick~0', 'serializer|sample_tick~1', 'request~0', mute_name)

    def cell(n):
        return C['cells'][n] if n.startswith('dreamcast_guest|') else c(n)
    for n in guard:
        x = cell(n)
        p = x['pins']
        need(x['type'] == 'tennm_lcell_comb' and set(x['params']) == {'extended_lut', 'shared_arith', 'lut_mask'}, 'native b4 audio cone mismatch at audited clause 61')
        need(x['params']['extended_lut'] == x['params']['shared_arith'] == '"off"', 'native b4 audio cone mismatch at audited clause 62')
        need(all((p[k] == 'gnd' for k in ('cin', 'sharein', 'datag', 'datah'))) and all((not p[k] for k in ('cout', 'shareout', 'sumout'))), 'native b4 audio cone mismatch at audited clause 63')

    def lut(n, s):
        x = cell(n)
        addr = sum((value(x['pins'][k], s) << i for i, k in enumerate(order)))
        return int(x['params']['lut_mask'][4:], 16) >> addr & 1
    mute_inputs = ['dreamcast_guest|' + n for n in ('calibration_sync[1]', 'console|wave_service|reset_pending~q', 'controller_sync[1]', 'console|boot_loader|running~q', 'fabric_reset|sync_regs[1]')]
    need(cell(mute_name)['pins']['combout'] == MUTE, 'native b4 audio cone mismatch at audited clause 69')
    for cal, pending, controller, running, release in product((0, 1), repeat=5):
        s = dict(zip(mute_inputs, (cal, pending, controller, running, release)))
        need(lut(mute_name, s) == (cal and (not pending) and controller and running and release), 'native b4 audio cone mismatch at audited clause 72')
    need(all((line in atom for line in ('p_out = p_mask[{datad_in, datac_in, datab_in, dataa_in}];', 'g_out = g_mask[{datad_in, datac_in, datab_in, dataa_in}];', 'sumout_tmp = cin_in ^ p_out;', 'cout_tmp = p_out ? cin : g_out;'))), 'native b4 audio cone mismatch at audited clause 73')
    phase_carry = [f'serializer|add_0~{i}' for i in (11, 16, 21, 26, 31, 1, 6)]
    phase_zero = 'serializer|phase[0]~xsyn'

    def arithmetic(n, s):
        x = c(n)
        pins = x['pins']
        need(x['type'] == 'tennm_lcell_comb' and set(x['params']) == {'extended_lut', 'shared_arith', 'lut_mask'}, 'native b4 audio cone mismatch at audited clause 82')
        need(x['params']['extended_lut'] == x['params']['shared_arith'] == '"off"', 'native b4 audio cone mismatch at audited clause 83')
        need(all((pins[k] == 'gnd' for k in ('sharein', 'datag', 'datah'))) and (not pins['shareout']), 'native b4 audio cone mismatch at audited clause 84')
        mask = int(x['params']['lut_mask'][4:], 16)
        addr = sum((value(pins[k], s) << i for i, k in enumerate(order[:4])))
        p = mask >> addr & 1
        g = mask >> 16 + addr & 1
        ci = value(pins['cin'], s)
        if pins['sumout']:
            s[pins['sumout']] = ci ^ p
        if pins['cout']:
            s[pins['cout']] = ci if p else g
    for ph in range(256):
        ss = {q(n): ph >> b & 1 for b, n in enumerate(phase_names)}
        ss.update({q(phase_names[b] + '~DUPLICATE'): ph >> b & 1 for b in duplicates})
        ss[out(phase_zero)] = lut(phase_zero, ss)
        for n in phase_carry:
            arithmetic(n, ss)
        nxt = sum((value(c(n)['pins']['d'], ss) << b for b, n in enumerate(phase_names)))
        need(nxt == (ph + 1) % 256, 'native b4 audio cone mismatch at audited clause 96')
    phase = [q(f'serializer|phase[{b}]') for b in range(8)]
    for req, ack, lock, *bits in product((0, 1), repeat=11):
        s = dict(zip(phase, bits))
        s.update({q('request'): req, q('ack_sync'): ack, q('lock_sync'): lock, q('serializer|phase[7]~DUPLICATE'): bits[7]})
        for n in ('serializer|sample_tick~0', 'serializer|sample_tick~1'):
            s[out(n)] = lut(n, s)
        need(lut('request~0', s) == req ^ (req == ack and lock and all(bits)), 'native b4 audio cone mismatch at audited clause 103')
        need(lut('i92', s) == (req == ack), 'native b4 audio cone mismatch at audited clause 104')
    for rs, a, mute, locked, pair, hold in product((0, 1), repeat=6):
        take = rs != a
        s = {q('request_sync'): rs, q('acknowledge'): a, MUTE: 1 ^ mute, q('lock_source[1]'): locked, q('rate|pair_valid'): pair, q('source_hold'): 1 ^ hold}
        s[out('source_take')] = lut('source_take', s)
        s[out('rate|ready')] = lut('rate|ready', s)
        need(s[out('source_take')] == take, 'native b4 audio cone mismatch at audited clause 111')
        need(s[out('rate|ready')] == (not locked or mute or (not pair)), 'native b4 audio cone mismatch at audited clause 112')
        need(1 ^ lut('i14~0', s) == (mute or not locked or (hold and (not (take and pair)))), 'native b4 audio cone mismatch at audited clause 113')
        for d, prev in product((0, 1), repeat=2):
            nxt = ff_table[d, s[out('rate|ready')]] if take else prev
            need(nxt == (d & int(locked and (not mute) and pair) if take else prev), 'native b4 audio cone mismatch at audited clause 116')
    for bit in range(32):
        side = 'r' if bit < 16 else 'l'
        hs = f'held_sample[{bit}]'
        pcm = f'pcm[{bit}]'
        ff(hs, MACHINE, d=G + f'rate|pair_{side}[{bit % 16}]', ena=out('source_take'), sclr=out('rate|ready'))
        ff(pcm, HDMI, d=q(hs), ena=out('i92'))
    return {'request_and_eq_cases': 2048, 'producer_guard_cases': 64, 'held_edge_cases': 256, 'exact_lanes': 32, 'mute_root_cases': 32, 'phase_replica_identical_ff': [2, 4, 6, 7], 'base_phase_increment_cases': 256, 'rail_and_phase_locks_checked': True, 'models': hashes, 'limits': ['mute Boolean cone checked at exact named shell register roots; their individual state recurrences are outside this slice', 'pair_valid logical validity and data are cutpoints; producer arithmetic and scheduling are not verified', 'phase counter arithmetic and alias recurrence checked; no whole serializer data-shift proof']}

B4_LITERAL_NAMES = frozenset((
    'dreamcast_guest|console|wave_service|audio_muted~0',
    'dreamcast_guest|guest_audio|ack_meta',
    'dreamcast_guest|guest_audio|ack_sync',
    'dreamcast_guest|guest_audio|acknowledge',
    'dreamcast_guest|guest_audio|held_sample[0]',
    'dreamcast_guest|guest_audio|held_sample[10]',
    'dreamcast_guest|guest_audio|held_sample[11]',
    'dreamcast_guest|guest_audio|held_sample[12]',
    'dreamcast_guest|guest_audio|held_sample[13]',
    'dreamcast_guest|guest_audio|held_sample[14]',
    'dreamcast_guest|guest_audio|held_sample[15]',
    'dreamcast_guest|guest_audio|held_sample[16]',
    'dreamcast_guest|guest_audio|held_sample[17]',
    'dreamcast_guest|guest_audio|held_sample[18]',
    'dreamcast_guest|guest_audio|held_sample[19]',
    'dreamcast_guest|guest_audio|held_sample[1]',
    'dreamcast_guest|guest_audio|held_sample[20]',
    'dreamcast_guest|guest_audio|held_sample[21]',
    'dreamcast_guest|guest_audio|held_sample[22]',
    'dreamcast_guest|guest_audio|held_sample[23]',
    'dreamcast_guest|guest_audio|held_sample[24]',
    'dreamcast_guest|guest_audio|held_sample[25]',
    'dreamcast_guest|guest_audio|held_sample[26]',
    'dreamcast_guest|guest_audio|held_sample[27]',
    'dreamcast_guest|guest_audio|held_sample[28]',
    'dreamcast_guest|guest_audio|held_sample[29]',
    'dreamcast_guest|guest_audio|held_sample[2]',
    'dreamcast_guest|guest_audio|held_sample[30]',
    'dreamcast_guest|guest_audio|held_sample[31]',
    'dreamcast_guest|guest_audio|held_sample[3]',
    'dreamcast_guest|guest_audio|held_sample[4]',
    'dreamcast_guest|guest_audio|held_sample[5]',
    'dreamcast_guest|guest_audio|held_sample[6]',
    'dreamcast_guest|guest_audio|held_sample[7]',
    'dreamcast_guest|guest_audio|held_sample[8]',
    'dreamcast_guest|guest_audio|held_sample[9]',
    'dreamcast_guest|guest_audio|hold_meta',
    'dreamcast_guest|guest_audio|hold_sync',
    'dreamcast_guest|guest_audio|i14~0',
    'dreamcast_guest|guest_audio|i92',
    'dreamcast_guest|guest_audio|lock_meta',
    'dreamcast_guest|guest_audio|lock_source[0]',
    'dreamcast_guest|guest_audio|lock_source[1]',
    'dreamcast_guest|guest_audio|lock_sync',
    'dreamcast_guest|guest_audio|pcm[0]',
    'dreamcast_guest|guest_audio|pcm[10]',
    'dreamcast_guest|guest_audio|pcm[11]',
    'dreamcast_guest|guest_audio|pcm[12]',
    'dreamcast_guest|guest_audio|pcm[13]',
    'dreamcast_guest|guest_audio|pcm[14]',
    'dreamcast_guest|guest_audio|pcm[15]',
    'dreamcast_guest|guest_audio|pcm[16]',
    'dreamcast_guest|guest_audio|pcm[17]',
    'dreamcast_guest|guest_audio|pcm[18]',
    'dreamcast_guest|guest_audio|pcm[19]',
    'dreamcast_guest|guest_audio|pcm[1]',
    'dreamcast_guest|guest_audio|pcm[20]',
    'dreamcast_guest|guest_audio|pcm[21]',
    'dreamcast_guest|guest_audio|pcm[22]',
    'dreamcast_guest|guest_audio|pcm[23]',
    'dreamcast_guest|guest_audio|pcm[24]',
    'dreamcast_guest|guest_audio|pcm[25]',
    'dreamcast_guest|guest_audio|pcm[26]',
    'dreamcast_guest|guest_audio|pcm[27]',
    'dreamcast_guest|guest_audio|pcm[28]',
    'dreamcast_guest|guest_audio|pcm[29]',
    'dreamcast_guest|guest_audio|pcm[2]',
    'dreamcast_guest|guest_audio|pcm[30]',
    'dreamcast_guest|guest_audio|pcm[31]',
    'dreamcast_guest|guest_audio|pcm[3]',
    'dreamcast_guest|guest_audio|pcm[4]',
    'dreamcast_guest|guest_audio|pcm[5]',
    'dreamcast_guest|guest_audio|pcm[6]',
    'dreamcast_guest|guest_audio|pcm[7]',
    'dreamcast_guest|guest_audio|pcm[8]',
    'dreamcast_guest|guest_audio|pcm[9]',
    'dreamcast_guest|guest_audio|pcm_current',
    'dreamcast_guest|guest_audio|rate|i950~0',
    'dreamcast_guest|guest_audio|rate|pair_l[0]',
    'dreamcast_guest|guest_audio|rate|pair_l[10]',
    'dreamcast_guest|guest_audio|rate|pair_l[11]',
    'dreamcast_guest|guest_audio|rate|pair_l[12]',
    'dreamcast_guest|guest_audio|rate|pair_l[13]',
    'dreamcast_guest|guest_audio|rate|pair_l[14]',
    'dreamcast_guest|guest_audio|rate|pair_l[15]',
    'dreamcast_guest|guest_audio|rate|pair_l[1]',
    'dreamcast_guest|guest_audio|rate|pair_l[2]',
    'dreamcast_guest|guest_audio|rate|pair_l[3]',
    'dreamcast_guest|guest_audio|rate|pair_l[4]',
    'dreamcast_guest|guest_audio|rate|pair_l[5]',
    'dreamcast_guest|guest_audio|rate|pair_l[6]',
    'dreamcast_guest|guest_audio|rate|pair_l[7]',
    'dreamcast_guest|guest_audio|rate|pair_l[8]',
    'dreamcast_guest|guest_audio|rate|pair_l[9]',
    'dreamcast_guest|guest_audio|rate|pair_r[0]',
    'dreamcast_guest|guest_audio|rate|pair_r[10]',
    'dreamcast_guest|guest_audio|rate|pair_r[11]',
    'dreamcast_guest|guest_audio|rate|pair_r[12]',
    'dreamcast_guest|guest_audio|rate|pair_r[13]',
    'dreamcast_guest|guest_audio|rate|pair_r[14]',
    'dreamcast_guest|guest_audio|rate|pair_r[15]',
    'dreamcast_guest|guest_audio|rate|pair_r[1]',
    'dreamcast_guest|guest_audio|rate|pair_r[2]',
    'dreamcast_guest|guest_audio|rate|pair_r[3]',
    'dreamcast_guest|guest_audio|rate|pair_r[4]',
    'dreamcast_guest|guest_audio|rate|pair_r[5]',
    'dreamcast_guest|guest_audio|rate|pair_r[6]',
    'dreamcast_guest|guest_audio|rate|pair_r[7]',
    'dreamcast_guest|guest_audio|rate|pair_r[8]',
    'dreamcast_guest|guest_audio|rate|pair_r[9]',
    'dreamcast_guest|guest_audio|rate|pair_valid',
    'dreamcast_guest|guest_audio|rate|ready',
    'dreamcast_guest|guest_audio|request',
    'dreamcast_guest|guest_audio|request_meta',
    'dreamcast_guest|guest_audio|request_sync',
    'dreamcast_guest|guest_audio|request~0',
    'dreamcast_guest|guest_audio|serializer|add_0~1',
    'dreamcast_guest|guest_audio|serializer|add_0~11',
    'dreamcast_guest|guest_audio|serializer|add_0~16',
    'dreamcast_guest|guest_audio|serializer|add_0~21',
    'dreamcast_guest|guest_audio|serializer|add_0~26',
    'dreamcast_guest|guest_audio|serializer|add_0~31',
    'dreamcast_guest|guest_audio|serializer|add_0~6',
    'dreamcast_guest|guest_audio|serializer|phase[0]',
    'dreamcast_guest|guest_audio|serializer|phase[0]~xsyn',
    'dreamcast_guest|guest_audio|serializer|phase[1]',
    'dreamcast_guest|guest_audio|serializer|phase[2]',
    'dreamcast_guest|guest_audio|serializer|phase[2]~DUPLICATE',
    'dreamcast_guest|guest_audio|serializer|phase[3]',
    'dreamcast_guest|guest_audio|serializer|phase[4]',
    'dreamcast_guest|guest_audio|serializer|phase[4]~DUPLICATE',
    'dreamcast_guest|guest_audio|serializer|phase[5]',
    'dreamcast_guest|guest_audio|serializer|phase[6]',
    'dreamcast_guest|guest_audio|serializer|phase[6]~DUPLICATE',
    'dreamcast_guest|guest_audio|serializer|phase[7]',
    'dreamcast_guest|guest_audio|serializer|phase[7]~DUPLICATE',
    'dreamcast_guest|guest_audio|serializer|sample_tick~0',
    'dreamcast_guest|guest_audio|serializer|sample_tick~1',
    'dreamcast_guest|guest_audio|source_hold',
    'dreamcast_guest|guest_audio|source_take',
))
B4_LITERAL_SHA = '29fae51956c1a6f6e73c2074bbf370856e560277a0c70b974a5e6e1d16838368'
B4_REFERENCE_SHA = '13280e453cb87b2fa480a94cccdce164f2529fe5bf6abb9bd3a32a96bca0853a'

def check_vendor_port_directions(path):
    model=path.read_text()
    for atom,(outputs,inputs) in DIRECTIONS.items():
        m=re.search(r'^module '+atom+r'\b.*?^endmodule',model,re.M|re.S)
        need(m is not None, f'missing vendor module declaration {atom}')
        for direction,ports in (('input',inputs),('output',outputs)):
            for port in ports:
                need(re.search(r'^\s*'+direction+r'\s+(?:wire\s+)?(?:\[[^\]\n]+\]\s*)?'+port+r'\b',m[0],re.M),
                     f'vendor native pin changed direction {atom}/{port}')

def inspect_b4_vo(vo, model, primitives):
    """Prove exact reviewed native logic inside caller-authenticated fitted EDA."""
    vo, model, primitives = (Path(p).absolute() for p in (vo, model, primitives))
    for p in (vo, model, primitives):
        need(p.is_file() and p.resolve() == p, 'missing or linked native EDA/model evidence')
    h, size, cells = scan_b4_literals(vo, B4_LITERAL_NAMES)
    need(cells.keys() == B4_LITERAL_NAMES, 'missing literal native b4 cell')
    shape = {name: {k: c[k] for k in ('type', 'params', 'pins')} for name, c in cells.items()}
    need(sha(shape) == B4_LITERAL_SHA, 'changed literal b4 connected cell or parameter')
    target = {}
    for name, cell in shape.items():
        for port, net in cell['pins'].items():
            if port in OUTPUTS and net:
                unique(target, net, (name, port))
    proof = b4_observations(vo, set(target) | ALIASES.keys(), target)
    need((proof['vo_sha256'], proof['vo_size']) == (h, size), 'native VO changed during validation')
    need(proof['reference_sha256'] == B4_REFERENCE_SHA, 'changed b4 native protected reference census')
    boolean = evaluate_b4({'cells': cells}, model, primitives)
    check_vendor_port_directions(model)
    need(all(hashlib.sha256(p.read_bytes()).hexdigest() == boolean['models'][k]
             for p,k in ((model,'tennm_atoms'),(primitives,'altera_primitives'))),
         'authenticated vendor model changed during proof')
    return {**proof, **boolean, 'phase_replicas': boolean['phase_replica_identical_ff'],
            'literal_cells': len(cells), 'literal_cell_sha256': B4_LITERAL_SHA,
            'unique_native_drivers': len(target), 'pll_aliases': sorted(ALIASES),
            'physical_and_boolean_audio_guards_proven': True}
