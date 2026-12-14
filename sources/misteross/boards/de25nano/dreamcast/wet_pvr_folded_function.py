"""Two-state proofs for the c2cc and City PVR soft-reset cones."""
from hashlib import sha256
from itertools import product
import json
from pathlib import Path
import re

POLICY = "de25-wet-pvr-c2cc-folded-functional-v1"
# EDA records the time of each export in exactly one header line.
# The receipt keeps the raw digest. Only that header line is normalized.
VO_NORMALIZED_SHA = "d577c2dc04fcf77f93f59470ff65c1ad8733ee30eaec1eb736f4a4a654ce73e3"
DATE = re.compile(rb'// DATE "[0-9]{2}/[0-9]{2}/[0-9]{4} [0-9]{2}:[0-9]{2}:[0-9]{2}"\n')
VO_BYTES = 247923007
G = "dreamcast_guest|"
PVR = G + "console|machine|pvr_display|"
BASE = PVR + "soft_reset[1]"
CARRIER = BASE + "~DUPLICATE.comb"
ALIASES = tuple(BASE + "~DUPLICATE_" + suffix + "_dff" for suffix in (
    "C4_X65_Y31_N0_I31", "C4_X63_Y27_N0_I11", "C4_X63_Y25_N0_I11",
    "BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I0", "BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I12",
    "BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I21", "BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I29",
    "BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y32_N0_I38", "BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y31_N0_I10",
    "BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y31_N0_I24", "BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y35_N0_I72",
))
CLOCK = G + "fabric_pll|machine_pll|tennm_ph2_iopll~O_OUT_CLK1"
D_LUT, E_LUT = PVR + "i1084~0", PVR + "i1084~1"
DECODE = (PVR + "Decoder_1~0", PVR + "Decoder_1~1")
R_LUT = G + "console|i433~0"
PENDING, PENDING_COPY = PVR + "write_pending", PVR + "write_pending~DUPLICATE"
PENDING_LUT = PVR + "i214~0"
READY = (G + "calibration_sync[1]", G + "console|boot_loader|running~q",
         G + "fabric_reset|sync_regs[1]", G + "controller_sync[1]")
CARRIER_Q = CARRIER + "_q"
D, ENA, R = (n + "_combout" for n in (D_LUT, E_LUT, R_LUT))
PENDING_D = PENDING_LUT + "_combout"
PENDING_Q, PENDING_COPY_Q = PENDING + "~q", PENDING_COPY + "_q"
NAMES = (BASE, CARRIER, *ALIASES, D_LUT, E_LUT, *DECODE, R_LUT, PENDING, PENDING_COPY, PENDING_LUT)
CONE_SHA = "4e8c66407adbc3f1d30d5385288aa42b7b5c4d0a7f534142fb4e32c2eb55a22b"


def need(ok, what):
    if not ok:
        raise ValueError("PVR folded functional proof: " + what)


def _sections(stream, parser):
    digest, normalized = sha256(), sha256()
    size = dates = 0
    prefix, active, body, found = [], None, [], {}
    wanted = {name.encode(): name for name in NAMES}
    start = re.compile(rb"(?:tennm_ff|tennm_lcell_comb)\s*#\(")
    named = re.compile(rb"\\(\S+)\s+\(")
    pin = re.compile(rb"^\.([a-z0-9_]+)\s*\(\s*\\([^\s()]+)\s+\)\s*(?:,|\);)$")
    carrier = CARRIER_Q.encode()
    local_carrier = re.compile(rb"\\" + re.escape(carrier) + rb"(?=\s|$)")
    declared = driven = False
    consumers = set()
    for raw in iter(lambda: stream.readline(1 << 20), b""):
        size += len(raw)
        need(size <= VO_BYTES and len(raw) < (1 << 20), "unexpected VO length or line")
        digest.update(raw)
        if raw.startswith(b"// DATE") and DATE.fullmatch(raw):
            need(size < 4096 and dates == 0, "unexpected fitted VO timestamp")
            dates += 1
            normalized.update(b'// DATE "00/00/0000 00:00:00"\n')
        else:
            normalized.update(raw)
        line = raw.split(b"//", 1)[0].strip()
        if carrier in line and local_carrier.search(line):
            if line == b"wire \\" + carrier + b" ;":
                need(not declared, "duplicate carrier-Q declaration")
                declared = True
            else:
                edge = pin.fullmatch(line)
                need(edge and edge[2] == carrier and local_carrier.findall(line) == [b"\\" + carrier],
                     "unexpected carrier-Q reference, inversion, or assignment")
                if edge[1] == b"q":
                    need(active == CARRIER and not driven, "extra carrier-Q driver")
                    driven = True
                else:
                    need(edge[1] == b"d" and active in ALIASES and active not in consumers,
                         "extra or wrong carrier-Q consumer")
                    consumers.add(active)
        if active is not None:
            if line:
                body.append(line)
                need(len(body) <= 64, "overlong fitted instance")
                if line.endswith(b");"):
                    found[active] = parser._instance(b" ".join(body).decode("ascii"), active)
                    active = None
            continue
        if start.fullmatch(line):
            prefix = [line]
            continue
        match = named.fullmatch(line) if line.startswith(b"\\") else None
        if match and match[1] in wanted:
            active = wanted[match[1]]
            need(active not in found and prefix, "missing or repeated literal fitted instance")
            body, prefix = [*prefix, line], []
        elif prefix and line.startswith(b".") and len(prefix) < 16:
            prefix.append(line)
        elif line:
            prefix = []
    need(size == VO_BYTES and dates == 1 and normalized.hexdigest() == VO_NORMALIZED_SHA,
         "unexpected complete fitted VO identity")
    need(active is None and found.keys() == set(NAMES) and declared and driven and consumers == set(ALIASES),
         "incomplete fitted cone or direct carrier-Q connectivity")
    return found, digest.hexdigest()


def _evaluate(cells, model_order, ff_table):
    def ff(name, *, d, ena, q, power, bypass=False):
        primitive, params, pins = cells[name]
        expected = {"is_wysiwyg": '"true"', "power_up": power}
        if bypass:
            expected["bypassed"] = '"true"'
        need(primitive == "tennm_ff" and params == expected and pins == {
            "clk": CLOCK, "d": d, "q": q, "ena": ena, "aload": "gnd", "asdata": "vcc",
            "clrn": "vcc", "sclr": "gnd", "sclr1": "gnd", "sload": "gnd",
            "devclrn": "devclrn", "devpor": "devpor",
        }, "different FF parameters or fitted pins: " + name)

    ff(BASE, d=D, ena=ENA, q=BASE, power='"dont_care"')
    ff(CARRIER, d=D, ena=ENA, q=CARRIER_Q, power='"low"', bypass=True)
    for n in ALIASES:
        ff(n, d=CARRIER_Q, ena="vcc", q=n + "_q", power='"dont_care"')
    ff(PENDING, d=PENDING_D, ena="vcc", q=PENDING_Q, power='"dont_care"')
    ff(PENDING_COPY, d=PENDING_D, ena="vcc", q=PENDING_COPY_Q, power='"dont_care"')

    def value(expr, signals):
        if expr in ("gnd", "vcc"):
            return int(expr == "vcc")
        return signals[expr.lstrip("~")] ^ int(expr.startswith("~"))

    def lut(name, signals):
        primitive, params, pins = cells[name]
        need(primitive == "tennm_lcell_comb" and set(params) == {"extended_lut", "lut_mask", "shared_arith"}
             and params["extended_lut"] == params["shared_arith"] == '"off"'
             and all(pins[k] == "gnd" for k in ("datag", "datah", "cin", "sharein"))
             and all(pins[k] == "" for k in ("sumout", "cout", "shareout"))
             and pins["combout"] == name + "_combout", "different normal-mode decode LUT: " + name)
        mask = int(params["lut_mask"][4:], 16)
        index = sum(value(pins[k], signals) << j for j, k in enumerate(model_order))
        signals[pins["combout"]] = (mask >> index) & 1

    for ready in product((0, 1), repeat=4):
        signals = dict(zip(READY, ready))
        lut(R_LUT, signals)
        need(signals[R] == int(not all(ready)), "fitted common reset equation changed")

    for slot in range(256):
        for reset, pending, data in product((0, 1), repeat=3):
            signals = {PVR + f"write_slot[{j}]": (slot >> j) & 1 for j in range(8)}
            signals.update({R: reset, PENDING_COPY_Q: pending, PVR + "write_data[1]": data})
            for n in (*DECODE, D_LUT, E_LUT):
                lut(n, signals)
            need(signals[D] == (reset | data) and signals[ENA] == (reset | (pending and slot == 2)),
                 "fitted SOFTRESET data or registered write decode changed")

    pending_ready = G + "console|machine|maple|i847~0_combout"
    pending_reject = PVR + "reg_selected~0_combout"
    def next_state(d, ena, previous):
        return ff_table[d, 0] if ena else previous

    for accept, reject in product((0, 1), repeat=2):
        signals = {pending_ready: accept, pending_reject: reject}
        lut(PENDING_LUT, signals)
        need(signals[PENDING_D] == (accept & (1 ^ reject)), "fitted pending recurrence input changed")
        for qa, qb in product((0, 1), repeat=2):
            # Neither fitted pending FF is bypassed or gated. Both take
            # the same D independent of their unrelated power-on state.
            need(next_state(signals[PENDING_D], 1, qa) == next_state(signals[PENDING_D], 1, qb) ==
                 (accept & (1 ^ reject)),
                 "vendor table changed pending recurrence")

    # The bypassed carrier still stores q at the same edge as BASE.
    # An ungated HIPI FF sees the combinational ENA?D:carrier_q at the
    # edge, never BASE.Q and never the newly scheduled carrier_q.
    initialized_cases = inductive_cases = 0
    for reset, pending, soft_slot, data, base_q, carrier_q, alias_q in product((0, 1), repeat=7):
        d = reset | data
        ena = reset | (pending & soft_slot)
        base_next = next_state(d, ena, base_q)
        carrier_next = next_state(d, ena, carrier_q)
        alias_next = next_state(d if ena else carrier_q, 1, alias_q)
        if reset:
            need(base_next == carrier_next == alias_next == 1, "sampled hard reset does not establish equality")
            initialized_cases += 1
        if base_q == carrier_q == alias_q:
            need(base_next == carrier_next == alias_next == (d if ena else base_q),
                 "hold/write induction differs")
            inductive_cases += 1
    return {"ready_input_cases": 16, "registered_write_cases": 2048, "pending_recurrence_cases": 16,
            "reset_establishment_cases_per_alias": initialized_cases,
            "hold_write_induction_cases_per_alias": inductive_cases}


def _checked_models(vendor_model, vendor_primitives):
    # Lazy import: signoff imports this policy as a sibling.
    from boards.de25nano.dreamcast.signoff import ControllerFunctionalProof as parser

    hashes, order, ff_table = parser._models(Path(vendor_model), Path(vendor_primitives))
    with parser._open(Path(vendor_model)) as model:
        data = model.read(4 << 20)
        need(sha256(data).hexdigest() == hashes["tennm_atoms"] and
             data.count(b'assign bypassed_q = ena ? (~sclr_in && d) : q_out;') == 1 and
             data.count(b'assign q = (bypassed == "true") ? bypassed_q : q_out;') == 1,
             "wrong vendor bypass equation")
    with parser._open(Path(vendor_primitives)) as model:
        data = model.read(4 << 20)
        primitive = re.findall(rb"^primitive PRIM_GDFF_LOW \(.*?^endprimitive", data, re.M | re.S)
        need(sha256(data).hexdigest() == hashes["altera_primitives"] and len(primitive) == 1 and
             re.search(rb"^\s*\?\s+\?\s+0\s+0\s+0\s+0\s+\?\s+\?\s+\?\s+\?\s*:\s*\?\s*:\s*-;",
                       primitive[0], re.M), "wrong vendor disabled FF hold table")
    return hashes, order, ff_table


def inspect(vo, vendor_model, vendor_primitives):
    """Read immutable fitted evidence only. Caller binds fit/EDA provenance and epoch."""
    from boards.de25nano.dreamcast.signoff import ControllerFunctionalProof as parser

    hashes, order, ff_table = _checked_models(vendor_model,vendor_primitives)
    with parser._open(Path(vo)) as stream:
        cells, raw_vo_sha = _sections(stream, parser)
    normalized = sha256(json.dumps(cells, sort_keys=True, separators=(",", ":"), ensure_ascii=True).encode()).hexdigest()
    need(normalized == CONE_SHA, "different normalized fitted instance records: " + normalized)
    cases = _evaluate(cells, order, ff_table)
    return {
        "policy": POLICY,
        "vo_sha256": raw_vo_sha,
        "normalized_vo_sha256": VO_NORMALIZED_SHA,
        "vo_bytes": VO_BYTES,
        "normalized_cone_sha256": normalized,
        "vendor_models_sha256": hashes,
        "alias_count": len(ALIASES),
        "alias_instances": sorted(ALIASES),
        "enumeration": cases,
        "requires_startup_reset_edge": True,
        "assumes_equal_power_up": False,
        "scope": "exact two-state cone after one Holly rising edge with common reset asserted and device POR/clear inactive; "
                 "caller proves epoch and fitted receiver/ownership provenance",
    }


CITY_NORMALIZED_SHA = '481aedc407b90a5620b9472f7993c319a761f3b584ff1f59a65fc486aa790fdb'
MACHINE = G+'console|machine|'
FRAME = MACHINE+'renderer.frame|'
CITY_SLOTS = (2,16,17,20,21,23,50,51,52,53,54,55,56,58,59,60,61,67,68,69)


ROAD_NORMALIZED_SHA = 'dd51969d8ff74bbdf5556d73b3dcea4bdc826d8160ce7f3afe2c573e9f39029c'


def city_equations(net, physical, *, road=False, opb=False, disc=False, combined=False):
    """Prove both reset words and the abort fanout from the registered SH-4 write.

    Use the checked vendor LUT order, FF mode and bypass equations. A bypass
    exposes the next D on an enabled edge and the retained Q otherwise.
    """
    from functools import cache
    from boards.de25nano.dreamcast.wet_pvr_folded_physical import CITY_TA, CITY_CARRIER, CITY_ABORT, ROAD_CARRIER
    need(not combined or not (road or opb or disc), 'ambiguous combined City reset')
    isp_carrier = ROAD_CARRIER if road or opb else CITY_CARRIER
    b = net.b
    var, inv, both, either = b.var, b.invert, b.both, b.either

    def comb(n):
        return net.signal(net.cell(n)[2]['combout'])

    def ff(n, *, bypass=False):
        pins = net.clocked(n,CLOCK,bypass=bypass)
        need(net.cell(n)[1]['power_up']==('"low"' if bypass and not n.startswith(FRAME) else '"dont_care"'),
             'unexpected City power-up mode '+n)
        return pins

    def driver(n, pin):
        neg, _, parent = net.resolve(pin)
        need(not neg and parent and parent[1]=='q', 'non-register predecessor for '+n)
        return parent[0]

    def follower(n, d):
        pins = ff(n)
        need(net.signal(pins['d'])==d and net.signal(pins['ena'])==1 and net.signal(pins['sclr'])==0,
             'wrong City register input or hold '+n)

    reset = inv(comb(G+'console|i397~0')) if combined else comb(R_LUT)
    if road or opb or disc or combined:
        ready = {n.removesuffix('~q') for n in READY}
        if combined:
            ready.remove(G+'console|boot_loader|running')
            ready.add(G+'console|boot_loader|running~DUPLICATE')
        if road or disc or combined:
            ready.remove(G+'controller_sync[1]')
            ready.add(G+'controller_sync[1]~DUPLICATE')
        need(reset==inv(both(*(var(n) for n in ready))), 'wrong City common reset')
        if combined:
            net.replicas({G+'console|boot_loader|running',G+'controller_sync[1]',MACHINE+'wstrb[2]'},CLOCK)
            alternate = inv(both(*(var(n.removesuffix('~DUPLICATE') if n.startswith(G+'controller_sync') else n)
                                   for n in ready)))
            need(comb(G+'console|i397~0_Duplicate')==alternate, 'changed second reset tree')
        else:
            net.replicas({MACHINE+f'system_cpu|wdt|reset_request[{i}]' for i in range(2 if disc else 1)},CLOCK)
        # Check every repeated address register before normalizing its Q.
        selected = inv(comb(PVR+('reg_selected~1' if disc or combined else 'reg_selected~0')))
        addr = {25:0}
        copies = set()
        for n in b.support(selected):
            m = re.fullmatch(re.escape(MACHINE)+r'addr\[(\d+)\](~DUPLICATE)?',n)
            need(m and int(m[1])!=25, 'unexpected road address input '+n)
            orig=n.removesuffix('~DUPLICATE')
            addr[int(m[1])] = var(orig)
            if m[2]:
                copies.add(orig)
        replicas = ((3,5,6,8,9,10,12,14,17,18,20,21,22,23,27) if combined else
                    (2,3,4,5,8,10,11,14,15,17,18,19,21,26,28) if disc else
                    (5,6,8,9,11,12,13,15,17,21,28) if opb else (5,6,8,9,10,18,20))
        need(copies=={MACHINE+f'addr[{i}]' for i in replicas}, 'wrong PVR decode copies')
        net.replicas(copies,CLOCK)
        # Fold replica variables only for the address-space comparison.
        # The pending FF must still follow the actual physical decoder.
        @cache
        def logical(t):
            if t<2:
                return t
            name,lo,hi=b.nodes[t]
            if name.removesuffix('~DUPLICATE') in copies:
                name=name.removesuffix('~DUPLICATE')
            return b.select(var(name),logical(hi),logical(lo))
        selected_logical=logical(selected)
    else:
        need(reset==inv(both(*(var(n.removesuffix('~q')) for n in READY))), 'wrong City common reset')
        net.replicas({MACHINE+f'system_cpu|wdt|reset_request[{i}]' for i in (0,1)},CLOCK)
        # Address bit 25 is tied low in the machine. Prove the bank and all
        # twenty implemented slots over the other 26 independent address bits.
        selected = comb(PVR+'reg_selected~0xsyn')
        addr = {25:0}
        copies = set()
        for n in b.support(selected):
            m = re.fullmatch(re.escape(MACHINE)+r'addr\[(\d+)\](~DUPLICATE)?',n)
            need(m and int(m[1]) not in addr, 'unexpected City address input '+n)
            addr[int(m[1])] = var(n)
            if m[2]:
                copies.add(n.removesuffix('~DUPLICATE'))
        selected_logical = selected
    need(set(addr)==set(range(2,29)), 'missing City address bits')

    def match(bits,value):
        return both(*(addr[i] if value & (1<<i) else inv(addr[i]) for i in bits))

    slots = either(*(match(range(2,10),slot<<2) for slot in CITY_SLOTS))
    need(selected_logical==both(slots,match(range(10,29),0x17e0<<10)), 'wrong City PVR register select')
    accept = comb(MACHINE+'c2dma|write_reg~0')
    full = both(*(var(MACHINE+f'wstrb[{i}]'+('~DUPLICATE' if combined and i==2 else '')) for i in range(4)))
    need(accept and not both(accept,either(reset,inv(full))), 'partial or reset write accepted')
    follower(PENDING,both(accept,selected))
    if road or combined:
        need(PENDING_COPY not in net.where,'unexpected pending copy')
    else:
        net.replicas({PENDING},CLOCK)

    def staged(n, source):
        # A registered route can replace a local staging FF. Trace the
        # exact one-edge path in either case, including the enable.
        pins = ff(n)
        upstream = driver(n,pins['d'])
        if upstream not in (source,source+'~DUPLICATE'):
            follower(n,var(upstream))
            pins = ff(upstream,bypass=True)
            upstream = driver(n,pins['d'])
        need(upstream in (source,source+'~DUPLICATE') and net.signal(pins['ena'])==accept and
             net.signal(pins['sclr'])==0, 'wrong City write staging '+n)
        if upstream!=source:
            copies.add(source)

    pending = PENDING_COPY if opb else PENDING
    enable = comb(PVR+('i1086~1' if combined else 'i1084~0' if road or opb or disc else 'i1083~1'))
    word = {}
    for n in b.support(enable) - b.support(reset) - {pending}:
        m = re.fullmatch(re.escape(MACHINE)+r'(?:g2\|write_word|pvr_config\|write_slot|pvr_display\|write_slot)\[(\d)\].*',n)
        need(m and int(m[1]) not in word, 'unexpected City staged address bit')
        i = int(m[1])
        staged(n,MACHINE+f'addr[{i+2}]')
        word[i] = var(n)
    need(set(word)==set(range(8)), 'incomplete City staged address')
    soft = both(*(v if i==1 else inv(v) for i,v in word.items()))
    write = both(var(pending),soft)
    need(enable==either(reset,write),'wrong City SOFTRESET write enable')

    if combined:
        from boards.de25nano.dreamcast.wet_pvr_folded_physical import COMBINED_FANOUT as fanout
        net.replicas({MACHINE+'g2|write_data[0]'},CLOCK)
        isp = PVR+'soft_reset[1]'
        regs = (CITY_TA,isp,PVR+'soft_reset[2]')
        for i,n in enumerate(regs):
            data = MACHINE+f'g2|write_data[{i}]'+('~DUPLICATE' if i==0 else '')
            staged(data,MACHINE+f'wdata[{i}]')
            expected = b.select(reset,1,b.select(write,var(data),var(n)))
            if i==1:
                follower(n,expected)
                next_isp = expected
            else:
                pins = ff(n)
                value = net.signal(pins['d'])
                need(net.signal(pins['ena'])==enable and net.signal(pins['sclr'])==0 and
                     value==either(reset,var(data)) and b.select(enable,value,var(n))==expected,
                     'wrong reset word recurrence '+n)
        net.replicas(copies,CLOCK)
        need({n for n in net.where if n.startswith(PVR+'soft_reset[')}==
             set(regs)|set(fanout)|set(fanout.values())|{isp+'~RTMUX'},'incomplete reset fanout')
        # Quantify independently over the port handshakes and texture validity.
        keys = [FRAME+'texture_valid~0', MACHINE+'renderer.port_done~0xsyn', MACHINE+'renderer.port_open~0']
        saved = net.cutpoints.copy()
        try:
            net.cutpoints.update({net.cell(n)[2]['combout']:n for n in keys})
            net.signal.cache_clear()
            valid_n,done,closed = map(var,keys)
            blocked = both(inv(valid_n),inv(both(done,inv(closed),var(MACHINE+'renderer.select_texture~_Duplicate_3'))))
            need(comb(FRAME+'i139')==blocked,'wrong flush interlock')
            held = var(FRAME+'abort_pending')
            flush = FRAME+'raster_flush~.comb'
            busy = both(inv(var(FRAME+'bin_owner~BLOCK_INPUT_MUX_PASSTHROUGH_X60_Y18_N0_I1_dff')),
                        var(FRAME+'scene_valid~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X60_Y18_N0_I3_dff'))
            outstanding = var(MACHINE+'renderer.framebuffer|write_valid~R4_X60_Y21_N0_I15_dff')
            retain = either(outstanding,busy,inv(var(FRAME+'raster_flush~_Duplicate_2')))
            pending_d = both(inv(alternate),either(var(isp),both(held,retain)))
            flush_d = both(inv(alternate),either(var(isp),held),inv(blocked))
            follower(FRAME+'abort_pending',pending_d)
            abort_d = either(next_isp,pending_d,flush_d)
            need(comb(CITY_ABORT)==abort_d, 'wrong retimed abort')
            for n in {flush,*fanout.values()}:
                pins = net.clocked(n,CLOCK,bypass=True)
                need(net.cell(n)[1]['power_up']=='"dont_care"' and (pins['ena'],pins['sclr'])==('vcc','gnd')
                     and net.signal(pins['d'])==(flush_d if n==flush else abort_d),'wrong bypass '+n)
            for n,driver_name in fanout.items():
                follower(n,var(driver_name))
            for tail in ('','_1','_2'):
                follower(FRAME+'raster_flush~_Duplicate'+tail,var(flush))
        finally:
            net.cutpoints = saved
            net.signal.cache_clear()
        need(set(physical['abort_receivers'])==set(fanout) and physical['isp_receivers']==[isp],
             'wrong physical abort receivers')
        return {'address_cases':1<<26,'slot_count':len(CITY_SLOTS),'registered_address_bits':len(word),
                'verified_replicas':sorted(copies),'reset_word_bits':3,'isp_receivers':[isp],
                'abort_receivers':sorted(fanout),'requires_startup_reset_edge':True,'assumes_equal_power_up':False}

    # The bypassed ISP source retains its previous value on a disabled
    # edge. Compare each next-state function with the RTL reset priority.
    reset_regs = (CITY_TA,isp_carrier,PVR+'soft_reset[2]')
    next_bits = []
    for i,n in enumerate(reset_regs):
        data = MACHINE+f'g2|write_data[{i}]'
        staged(data,MACHINE+f'wdata[{i}]')
        pins = ff(n,bypass=n==isp_carrier)
        need(net.signal(pins['ena'])==enable and net.signal(pins['sclr'])==0, 'wrong reset register controls')
        d = net.signal(pins['d'])
        actual = b.select(enable,d,var(n))
        expected = b.select(reset,1,b.select(write,var(data),var(n)))
        need(d==either(reset,var(data)) and actual==expected, 'wrong City soft reset recurrence '+n)
        next_bits.append(actual)
    if road or opb:
        primary = PVR+'soft_reset[1]'
        direct = ff(primary)
        alternate = ff(isp_carrier,bypass=True)
        need(all(net.resolve(direct[k])==net.resolve(alternate[k]) for k in direct if k!='q'),'ISP D, controls differ')
        net.replicas(copies,CLOCK)
        aliases = set(physical['isp_receivers'])
        need({n for n in net.where if n.startswith(PVR+'soft_reset[')}==set(reset_regs)|aliases|{primary},
             'wrong fitted SOFTRESET receiver inventory')
    else:
        net.replicas(copies,CLOCK)
        aliases = set(physical['isp_receivers'])
        need({n for n in net.where if n.startswith(PVR+'soft_reset[')}==set(reset_regs)|aliases,
             'wrong fitted SOFTRESET receiver inventory')
    for n in aliases:
        follower(n,var(isp_carrier))

    # The abort-pending and flush inputs are also supplied through
    # bypasses. Their active FFs capture the same D with synchronous clear.
    abort_inputs = []
    if road or opb or disc:
        for family,amount in (('abort_pending',2),('raster_flush',6 if disc else 4 if opb else 5)):
            prefix = FRAME+family
            name = prefix+'~.comb'
            pins = ff(name,bypass=True)
            branches = {name}
            if family=='raster_flush':
                second = prefix+'~DUPLICATE.comb'
                other = ff(second,bypass=True)
                need(all(net.resolve(other[k])==net.resolve(pins[k]) for k in pins if k!='q'),'flush branches differ')
                branches.add(second)
            need(net.signal(pins['sclr'])==reset and net.signal(pins['ena'])==1,'wrong abort controls')
            receivers={n for n in net.where if n.startswith(prefix) and n not in branches and net.cell(n)[0]=='tennm_ff'}
            need(len(receivers)==amount,'unexpected resolver count')
            for n in receivers:
                source=prefix+('~DUPLICATE.comb' if '~DUPLICATE_' in n else '~.comb')
                need(source in branches,'unexpected carrier')
                follower(n,var(source))
            abort_inputs.append(var(second if disc and family=='raster_flush' else name))
    else:
        flush = ('raster_flush','~.comb','~DUPLICATE')
        pending = ('abort_pending','~.comb','') if combined else ('abort_pending','~DUPLICATE.comb','')
        for family,carrier,direct in (pending,flush):
            prefix = FRAME+family
            name = prefix+carrier
            pins = ff(name,bypass=True)
            if combined and family=='abort_pending':
                need(prefix not in net.where and net.signal(pins['sclr'])==reset and net.signal(pins['ena'])==1,
                     'wrong joint abort controls')
                def leaf(suffix):
                    return var(FRAME+suffix)
                isp = var(PVR+'soft_reset[1]~BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y23_N0_I44_dff')
                old = leaf('abort_pending~BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y23_N0_I42_dff')
                flush_q = leaf('raster_flush~BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y23_N0_I45_dff')
                row = var(MACHINE+'renderer.framebuffer|write_valid~R4_X67_Y15_N0_I10_dff')
                scene = leaf('scene_valid~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y23_N0_I47_dff')
                owner = leaf('bin_owner~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y23_N0_I43_dff')
                need(net.signal(pins['d'])==either(isp,both(old,either(inv(flush_q),row,both(scene,inv(owner))))),
                     'joint abort pending recurrence')
            else:
                other = ff(prefix+direct)
                need(pins['d']==other['d'] and all(net.signal(p['sclr'])==reset and net.signal(p['ena'])==1
                     for p in (pins,other)), 'wrong City abort/flush source')
            routed = {n for n in net.where if n.startswith(prefix) and n not in (name,prefix+direct)
                      and net.cell(n)[0]=='tennm_ff'}
            need(routed,'missing registered City abort/flush peer')
            if combined:
                need(len(routed)==(2 if family=='abort_pending' else 6), 'combined abort/flush receiver inventory')
            for n in routed:
                follower(n,var(name))
            abort_inputs.append(var(name))
    abort = comb(CITY_ABORT)
    need(abort==either(var(isp_carrier),*abort_inputs), 'wrong combined ISP abort')
    targets = set(physical['abort_receivers'])
    need({n for n in net.where if n.startswith(CITY_ABORT+'~') and net.cell(n)[0]=='tennm_ff'}==targets,
         'changed abort receiver set')
    for n in targets:
        follower(n,abort)
    return {'address_cases':1<<26,'slot_count':len(CITY_SLOTS),'registered_address_bits':len(word),
            'verified_replicas':sorted(copies),'reset_word_bits':len(next_bits),
            'isp_receivers':sorted(aliases),'abort_receivers':sorted(targets),
            'requires_startup_reset_edge':True,'assumes_equal_power_up':False}


def inspect_city(vo, model, primitives, physical, sinks, advisories, edges, *, road=False, opb=False, disc=False, combined=False, fitter=None):
    from boards.de25nano.dreamcast import wet_area_netlist, wet_area_routes, wet_pvr_folded_physical

    hashes, _, _ = _checked_models(model,primitives)
    net = wet_area_netlist.Netlist(vo,model,primitives)
    try:
        # Only the single Quartus timestamp in the header can vary.
        header, count = DATE.subn(b'// DATE "00/00/0000 00:00:00"\n',net.raw[:4096])
        digest = sha256(header)
        digest.update(memoryview(net.raw)[4096:])
        size, expected = (263133345,ROAD_NORMALIZED_SHA) if road else (263847502,CITY_NORMALIZED_SHA)
        if opb:
            size, expected = 262902584, '73da2c3f95d314d93b135f6eb0555be20a7accefd76ff2c434e70e9bfc7acaf8'
        if disc:
            need(not (road or opb) and fitter is not None, 'disc reset needs its own packing report')
            size, expected = 259465212, '9cfcddab54c24e525e92e67a3ea00f9d56b231bfac732dacb83dbddece9849f8'
        if combined:
            need(not (road or opb or disc) and fitter is not None, 'combined reset needs a separate packing report')
            size, expected = 258770026, '85e15a0e0008100a4220255aef4e4d61af8ea512ea71e918b055739990ecf45e'
        need(count==1 and len(net.raw)==size and digest.hexdigest()==expected,
             'different City final export')
        function = city_equations(net,physical,road=road,opb=opb,disc=disc,combined=combined)
        packed = None
        if combined:
            packed = wet_pvr_folded_physical.disc_packed_inputs(net,fitter,combined=True)
            geometry = wet_pvr_folded_physical.mapped_geometry(
                net,{n:targets-{n} for n,targets in sinks.items()},
                wet_pvr_folded_physical.COMBINED_ADVISORIES,packed=packed)
            for n in (PVR+'soft_reset[1]',PVR+'soft_reset[1]~RTM_Duplicate'):
                geometry[n]['feedback_timed'] = n in sinks[n]
                need(geometry[n]['feedback_timed'], 'missing reset feedback')
        elif disc:
            packed = wet_pvr_folded_physical.disc_packed_inputs(net,fitter)
            geometry = wet_pvr_folded_physical.mapped_geometry(
                net,sinks,wet_pvr_folded_physical.DISC_ADVISORIES,packed=packed)
        elif opb:
            need(not road and edges is not None, 'missing OPB reset routes')
            geometry = wet_pvr_folded_physical.mapped_geometry(net,sinks,wet_pvr_folded_physical.OPB_ADVISORIES)
        else:
            geometry = wet_pvr_folded_physical.city_geometry(net,sinks,road=road)
        links = (combined_link_logic(net) if combined else disc_link_logic(net,physical['connections']) if disc else
                 road_link_logic(net,physical['connections'],opb=opb) if road or opb else city_link_logic(net))
        roles = wet_area_routes.city_route_function(net,edges,road=road,opb=opb,disc=disc,combined=combined)
        # Native register fanout includes feedback. The placement rule
        # counts only other destinations. Keep feedback in the cone and
        # timing checks, and remove it only from this distance calculation.
        for n in physical['routes']['feedback']:
            edges[n].remove(n)
        placed = wet_pvr_folded_physical.mapped_geometry(net,edges,advisories,packed=packed)
        return {**function,'geometry':geometry,'connections':links,'vendor_models_sha256':hashes,
                'routes':roles,'placement':placed,'vo_sha256':net.digest,
                'normalized_vo_sha256':digest.hexdigest()}
    finally:
        net.close()


def city_link_logic(net):
    """Prove the sampled data, capture strobe, synchronous read and bank copies."""
    from boards.de25nano.dreamcast.wet_pvr_folded_physical import CityLinks as c, PLL
    b = net.b
    var, both, inv = b.var, b.both, b.invert
    clk = PLL+'~O_OUT_CLK1'

    def ff(name, *, bypass=False):
        pins = net.clocked(name,clk,bypass=bypass)
        need(net.signal(pins['sclr'])==0 and net.signal(pins['ena'])==1,
             'unexpected control on '+name)
        return net.signal(pins['d'])

    # The command FIFO has its own output register clear. Each copy must
    # retain every input, including that clear and the same RAM output bit.
    for bit in (7,10,12,38,42,43):
        n = c.fifo+f'out_payload[{bit}]'
        kind,params,left = net.cell(n)
        other,mode,right = net.cell(n+'~DUPLICATE')
        need(kind==other=='tennm_ff' and params==mode and left.keys()==right.keys() and
             left['clk']==clk and net.signal(left['clrn'])==var(c.rel) and
             left['d']==c.fifo+f'altera_syncram_component|auto_generated|altera_syncram_impl1|q_b[{bit}]' and
             all(net.resolve(left[k])==net.resolve(right[k]) for k in left if k!='q'),
             'different command FIFO output or replica')
    accepted = both(var(c.rel),var(c.valid),inv(var(c.stop)))
    need(ff(c.cmd)==both(accepted,var(c.payload(38))), 'wrong synchronous GD-ROM host read')
    stream = c.vram+'stream_taken'
    carrier = stream+'~DUPLICATE.comb'
    need(ff(stream)==ff(carrier,bypass=True) and ff(c.stream)==var(carrier),
         'streamed reply has different inputs on the trace copy')
    sample = net.clocked(c.sample,clk)
    # Full byte enables, write at 0x2c, low byte 0x80.
    def field(start, width, value):
        return both(*(var(c.payload(i+start)) if value>>i&1 else inv(var(c.payload(i+start))) for i in range(width)))

    enable = both(accepted,var(c.payload(37)),field(1,4,15),field(42,4,0x2c>>2),field(5,8,0x80))
    data = b.either(var(c.vram+'single_rvalid'),both(*(var(n) for n in c.data if not n.endswith('single_rvalid'))))
    need(net.signal(sample['sclr'])==0 and net.signal(sample['d'])==data and net.signal(sample['ena'])==enable,
         'wrong AICA system-read sample data or enable')
    bank = [c.machine+f'renderer.port_bank[{i}]~.comb' for i in (1,3,4)]
    grant = c.machine+'renderer.select_port~.comb'
    for name in [*bank,grant]:
        net.clocked(name,clk,bypass=True)
    need(ff(c.bank)==ff(c.snoop)==inv(both(var(grant),b.either(*map(var,bank)))),
         'different retimed port bank or select')
    # The four retimed SH-4 state bits have distinct D functions. Their
    # recombination, followed by reset qualification, drives active-low
    # mem_valid on every measured CPU-to-DMA route.
    base = c.cpu+'bus_state.BUS_SEND~RTM'
    stages = [base,base+'_1',c.send,base+'_3']
    need({n for n in net.where if n.startswith(base)}==set(stages), 'different SEND register inventory')
    for n in stages:
        pins = net.clocked(n,PLL+'~O_OUT_CLK0')
        need(net.signal(pins['sclr'])==0 and net.signal(pins['ena'])==1, 'wrong SEND stage enable')
    state,first,second,third = map(var,stages)
    send = both(first,b.either(inv(third),both(second,state)))
    release = net.signal(net.cell(c.machine+'system_cpu|system_reset~0xsyn')[2]['combout'])
    need(net.signal(net.cell(base)[2]['d'])==send and
         net.signal(net.cell(c.cpu+'mem_valid')[2]['combout'])==inv(both(release,send)),
         'wrong SH-4 request on the retimed DMA issue paths')
    return {**city_live_read(net,c,clk), 'send':c.send}


def city_live_read(net,c,clk):
    """Check index 0x83 at read address 0x30, with all saved data arbitrary."""
    from functools import cache
    b = net.b
    need(not net.cutpoints, 'unexpected prior cuts in readback proof')
    net.replicas({c.gdrom+f'trace_index[{i}]' for i in (0,2)},clk)
    # Order the mux selectors first in the decision diagram. Even copies
    # retain independent variables until their inputs have been proved.
    fixed = {c.rel:1,c.valid:1,c.stop:0}

    def selector(name,value):
        pin = net.cell(name)[2]['q']
        inverted,wire,driver = net.resolve(pin)
        need(not inverted and driver==(name,'q') and wire not in net.cutpoints, 'invalid selector output')
        net.cutpoints[wire] = '!'+name
        fixed['!'+name] = value

    for i in range(8):
        name = c.gdrom+f'trace_index[{i}]'
        selector(name,(0x83>>i)&1)
        if i in (0,2):
            selector(name+'~DUPLICATE',(0x83>>i)&1)
    for i in (37,38,42,43,44,45):
        name = c.fifo+f'out_payload[{i}]'
        value = int(i in (38,44,45))
        selector(name,value)
        if i in (38,42,43):
            selector(name+'~DUPLICATE',value)
    for index in (11,41,73,101,131,160,192):
        wire = (c.gdrom+'aica_trace|samples_rtl_0|auto_generated|altera_syncram_impl1|'
                f'ram_block2a{index}_PORTBDATAOUT_bus')
        need(net.resolve(wire)==(False,wire,None), 'unexpected trace RAM driver')
        net.cutpoints[wire] = wire
    net.signal.cache_clear()

    def evaluate(wire,values):
        @cache
        def step(i):
            if i<2:
                return i
            name,low,high = b.nodes[i]
            if name in values:
                return step(high if values[name] else low)
            return b.node(name,step(low),step(high))
        return step(net.signal(wire))

    def stage(name):
        pins = net.clocked(name,clk)
        need(net.signal(pins['sclr'])==0 and net.signal(pins['ena'])==1, 'unexpected retimed mux gate')
        return evaluate(pins['d'],fixed)

    try:
        # Keep the unrelated profile-history mux unconstrained. During
        # this read it must have no influence on the final host bit.
        need(stage(c.readmux)==b.var(c.sample), 'word 3 does not read live trace bit 107')
        host = net.clocked(c.host,clk,bypass=True)
        suffix = 'BLOCK_INPUT_MUX_PASSTHROUGH_X89_Y34_N0_I'
        other = [c.gdrom+'i14327~45xsyn_'+suffix+'33_dff', c.gdrom+'reduce_nor_8~'+suffix+'36_dff',
                 G+'console|i564~'+suffix+'37_dff']
        controls = {n:stage(n) for n in other}
        need(all(v in (0,1) for v in controls.values()) and evaluate(host['d'],controls)==b.var(c.readmux),
             'another data source overrides the live host read')
        for pin,level in (('ena',1),('sclr',0)):
            reg = c.gdrom+'host_other_readdata[14]~'+pin.upper()+'_dff'
            need(net.signal(host[pin])==b.var(reg) and stage(reg)==level, 'wrong host trace control')
        return {'sample':c.sample, 'host':c.host, 'reply_bit':11, 'index':0x83,
                'address':0x30, 'command':c.cmd, 'readmux':c.readmux, 'bank_copies':[c.bank,c.snoop]}
    finally:
        net.cutpoints.clear()
        net.signal.cache_clear()


def road_roots(net, n, port):
    """Walk LUT inputs to the physical Q, RAM or device boundary."""
    found, visited = set(), set()

    def visit(pin):
        _, wire, driver = net.resolve(pin)
        if wire in visited or wire in ("1'b0","1'b1"):
            return
        visited.add(wire)
        if not driver:
            found.add(wire)
        elif driver[1]=='q':
            found.add(driver[0])
        else:
            kind,_,pins = net.cell(driver[0])
            if kind!='tennm_lcell_comb' or driver[1]!='combout':
                found.add(wire)
                return
            for key in ('dataa','datab','datac','datad','datae','dataf','datag','datah','cin','sharein'):
                visit(pins[key])
    visit(net.cell(n)[2][port])
    return found


def road_value(net, wire, fixed):
    """Restrict the decision diagram, leaving every other variable free."""
    from functools import cache
    b = net.b

    @cache
    def step(i):
        if i<2:
            return i
        n,lo,hi = b.nodes[i]
        if n in fixed:
            return step(hi if fixed[n] else lo)
        return b.node(n,step(lo),step(hi))
    return step(net.signal(wire))


def road_grants(net, c, *, opb=False):
    from boards.de25nano.dreamcast.wet_pvr_folded_physical import PLL
    b = net.b
    both,inv,either,var = b.both,b.invert,b.either,b.var

    def comb(n):
        return net.signal(net.cell(n)[2]['combout'])

    net.replicas({c.send.removesuffix('~DUPLICATE')},PLL+'~O_OUT_CLK0')
    net.replicas({c.owner},CLOCK)
    current = MACHINE+'system_cpu|system_reset~0xsyn'
    reset = inv(comb(current)) if opb else comb(current)
    need(comb(c.cpu+'mem_valid')==either(reset,inv(var(c.send))), 'wrong SH-4 SEND gate')
    if opb:
        need({n for n in net.where if n.startswith(G+'controller_sync[')}=={G+'controller_sync[0]',c.ready},
             'unexpected controller synchronizer copy')
        net.replicas({MACHINE+'system_cpu|wdt|reset_request[0]'},CLOCK)
        watchdog = either(var(MACHINE+'system_cpu|wdt|reset_request[0]~DUPLICATE'),
                          var(MACHINE+'system_cpu|wdt|reset_request[1]'))
        need(reset==either(comb(R_LUT),watchdog), 'wrong CPU reset or watchdog')
        for n in (*c.destinations, c.writer):
            p = net.clocked(n,CLOCK)
            carrier = n.partition('~')[0]+'~.comb'
            parent = net.clocked(carrier,CLOCK,bypass=True)
            need(net.signal(p['d'])==var(carrier) and net.signal(p['sclr'])==0 and net.signal(p['ena'])==1,
                 'wrong PVR address receiver '+n)
            if n==c.writer:
                need(net.signal(parent['d'])==var(MACHINE+'renderer.framebuffer|first_address[18]') and
                     net.signal(parent['sclr'])==0, 'wrong framebuffer address launch')
            else:
                need(net.signal(parent['sclr'])==comb(R_LUT), 'wrong C2 destination clear')
    g = MACHINE+'renderer.'
    bank = [g+f'port_bank[{i}]~.comb' for i in range(1,5)]
    replicas = ('direct','scene','writer') if opb else ('direct','port','texture')
    clients = [g+'select_'+n+('~DUPLICATE.comb' if n in replicas else '~.comb')
               for n in ('direct','port','scene','texture','writer')]
    for name in bank+clients:
        net.clocked(name,CLOCK,bypass=True)
    direct,port,scene,texture,writer = map(var,clients)
    one,two,three,four = map(var,bank)
    prior = inv(both(port,either(one,three,four)))
    other = either(scene,writer,both(two,port))
    grant = either(inv(prior),both(inv(direct),inv(texture),inv(other)))
    need(comb(MACHINE+'i2072~0')==prior and comb(MACHINE+'pvr_mem_address[26]~0')==other and
         comb(MACHINE+'i2072~1')==grant, 'wrong renderer grant')
    copies = {n for n in net.where if n.startswith(MACHINE+'i2072~1_') and n.endswith('_dff')}
    if opb:
        need(len(copies)==30 and {c.bank,c.snoop,c.third}<=copies, 'wrong OPB grant distribution')
        p = net.clocked(c.table,CLOCK)
        need(net.signal(p['d'])==prior and net.signal(p['ena'])==1 and net.signal(p['sclr'])==0,
             'wrong table grant')
    else:
        need(len(copies)==26 and {c.bank,c.snoop}<=copies, 'wrong renderer grant distribution')
    for n in copies:
        p = net.clocked(n,CLOCK)
        need(net.signal(p['d'])==grant and net.signal(p['ena'])==1 and net.signal(p['sclr'])==0,
             'wrong grant receiver '+n)
    return sorted(copies)


def road_capture(net, c, roots):
    b = net.b
    both,inv,var = b.both,b.invert,b.var

    def payload(i):
        return var(c.fifo+f'out_payload[{i}]'+('~DUPLICATE' if i in (43,45) else ''))

    def field(start,width,value):
        return both(*(payload(i+start) if value>>i&1 else inv(payload(i+start)) for i in range(width)))

    for bit in (11,43,44,45):
        n = c.fifo+f'out_payload[{bit}]'
        kind,params,left = net.cell(n)
        other,mode,right = net.cell(n+'~DUPLICATE')
        data = c.fifo+f'altera_syncram_component|auto_generated|altera_syncram_impl1|q_b[{bit}]'
        need(kind==other=='tennm_ff' and params==mode and left.keys()==right.keys() and
             left['clk']==CLOCK and left['d']==data and net.signal(left['clrn'])==var(c.rel) and
             all(net.resolve(left[k])==net.resolve(right[k]) for k in left if k!='q'),
             'wrong command FIFO copy '+n)
    write = both(var(c.rel),var(c.valid),inv(var(c.stop)),payload(37),field(1,4,15),field(42,4,0x2c>>2))
    net.replicas({c.gdrom+f'trace_index[{i}]' for i in (1,3,4)},CLOCK)
    net.replicas({G+'console|hps_boot|state.READ_DATA'},CLOCK)
    for i in range(8):
        name = c.gdrom+f'trace_index[{i}]'
        previous = var(name+('~DUPLICATE' if i==1 else ''))
        p = net.clocked(name,CLOCK)
        update = both(inv(net.signal(p['sclr'])),net.signal(p['d']))
        need(net.signal(p['ena'])==1 and update==both(var(c.rel),b.select(write,payload(i+5),previous)),
             'wrong trace index update '+name)
    for n,idx,src in ((c.sample,0x80,MACHINE+'pvr_mem_valid~combout'),
                      (c.snapshot,0x88,G+'console|core_pvr_mem_ready~2_combout')):
        p = net.clocked(n,CLOCK)
        clear = net.signal(p['sclr'])
        want = both(write,field(5,8,idx))
        need(net.signal(p['ena'])==b.either(want,clear) and clear==(0 if n==c.sample else inv(var(c.rel)))
             and p['d']==src, 'wrong road trace source or capture strobe '+n)
        for k in ('d','ena','sclr'):
            physical = {r.partition('\t')[2] for r in roots[n] if r.startswith(k+'\t')}
            need(road_roots(net,n,k)==physical, 'road trace inputs differ from TimeQuest '+n)


def opb_capture(net, c, roots, *, disc=False):
    # The two samples use different command FIFO replicas. Compare their
    # pins and asynchronous clear before treating their values as equal.
    b = net.b
    both,inv,var = b.both,b.invert,b.var
    copies = set()
    for bit in ((7,10,11,12,43) if disc else (6,10,12,42)):
        n = c.fifo+f'out_payload[{bit}]'
        kind,params,left = net.cell(n)
        other,mode,right = net.cell(n+'~DUPLICATE')
        data = c.fifo+f'altera_syncram_component|auto_generated|altera_syncram_impl1|q_b[{bit}]'
        need(kind==other=='tennm_ff' and params==mode and left.keys()==right.keys() and
             left['clk']==CLOCK and left['d']==data and net.signal(left['clrn'])==var(c.rel) and
             all(net.resolve(left[k])==net.resolve(right[k]) for k in left if k!='q'),
             'wrong command FIFO copy '+n)
        copies.add(n)
    indices = {c.gdrom+f'trace_index[{i}]' for i in ((0,6) if disc else (1,2,3,5))}
    net.replicas(indices,CLOCK)
    copies.update(indices)
    from functools import cache

    @cache
    def logical(t):
        if t<2:
            return t
        name,lo,hi=b.nodes[t]
        if name.removesuffix('~DUPLICATE') in copies:
            name=name.removesuffix('~DUPLICATE')
        return b.select(var(name),logical(hi),logical(lo))

    def payload(i):
        return var(c.fifo+f'out_payload[{i}]')

    def field(start,width,value):
        return both(*(payload(i+start) if value>>i&1 else inv(payload(i+start)) for i in range(width)))

    write = both(var(c.rel),var(c.valid),inv(var(c.stop)),payload(37),field(1,4,15),field(42,4,0x2c>>2))
    for i in range(8):
        name = c.gdrom+f'trace_index[{i}]'
        p = net.clocked(name,CLOCK)
        update = b.select(net.signal(p['ena']),both(inv(net.signal(p['sclr'])),net.signal(p['d'])),var(name))
        need(logical(update)==both(var(c.rel),b.select(write,payload(i+5),var(name))), 'wrong trace index update '+name)
    captures = [(c.snapshot,0x88,G+'console|core_pvr_mem_ready~2_combout')]
    if not disc:
        captures.append((c.sample,0x80,MACHINE+'pvr_mem_valid~combout'))
    for n,idx,src in captures:
        p = net.clocked(n,CLOCK)
        clear = net.signal(p['sclr'])
        want = both(write,field(5,8,idx))
        need(logical(net.signal(p['ena']))==b.either(want,clear) and
             clear==(0 if n==c.sample else inv(var(c.rel))) and p['d']==src,
             'wrong trace source or capture strobe '+n)
        for k in ('d','ena','sclr'):
            physical = {r.partition('\t')[2] for r in roots[n] if r.startswith(k+'\t')}
            need(road_roots(net,n,k)==physical, 'trace inputs differ from TimeQuest '+n)


def road_ram_inputs(net, c, name, pin, trace=False):
    """Expose unrelated memory outputs as distinct, unconstrained variables."""
    allowed = (c.gdrom+'gen_profile_history[',)
    if trace:
        allowed += (c.gdrom+'aica_trace|samples_rtl_0|',)
    inputs = road_roots(net,name,pin)
    for wire in inputs:
        if wire not in net.where:
            need(wire.startswith(allowed) and wire.endswith('_PORTBDATAOUT_bus') and
                 net.resolve(wire)==(False,wire,None), 'unrecognized trace cut point '+wire)
            net.cutpoints[wire] = wire
    return inputs


def road_read(net, c, *, opb=False, disc=False):
    """Check both reads at 0x30 without an outstanding loader transaction."""
    from boards.de25nano.dreamcast.wet_pvr_folded_physical import inventory
    var = net.b.var
    fixed = {c.rel:1,c.valid:1,c.stop:0}

    def selector(n,v):
        inverse,wire,d = net.resolve(net.cell(n)[2]['q'])
        need(not inverse and d==(n,'q'), 'wrong mailbox selector '+n)
        net.cutpoints[wire] = '!'+n
        fixed['!'+n] = v

    def index(idx):
        for i in range(8):
            n = c.gdrom+f'trace_index[{i}]'
            selector(n,(idx>>i)&1)
            if i in ((0,6) if disc else (1,2,3,5) if opb else (1,3,4)):
                selector(n+'~DUPLICATE',(idx>>i)&1)

    def stage(n):
        p = net.clocked(n,CLOCK)
        need(net.signal(p['ena'])==1 and net.signal(p['sclr'])==0, 'gated reply stage '+n)
        return road_value(net,p['d'],fixed)

    for i in (37,38,42,43,44,45):
        name = c.fifo+f'out_payload[{i}]'
        selector(name,int(i in (38,44,45)))
        if i in ((43,) if disc else (42,) if opb else (43,44,45)):
            selector(name+'~DUPLICATE',int(i in (38,44,45)))
    if disc:
        index(0x88)
        road_ram_inputs(net,c,c.host+'[26]','d',trace=True)
        net.signal.cache_clear()
    else:
        index(0x83)
        for n in (c.readmux,c.host+'[26]'):
            road_ram_inputs(net,c,n,'d',trace=True)
        net.signal.cache_clear()
        if opb:
            p = net.clocked(c.readmux,CLOCK)
            need(road_value(net,p['d'],fixed)==var(c.sample) and road_value(net,p['ena'],fixed)==1 and
                 road_value(net,p['sclr'],fixed)==0, 'wrong direct live read at bit 16')
        else:
            need(stage(c.readmux)==var(c.sample), 'live read misses sample 112')
            n = c.host+'[16]~.comb'
            p = net.clocked(n,CLOCK,bypass=True)
            controls = {x:stage(x) for x in road_roots(net,n,'d') if x!=c.readmux and not x.startswith(c.gdrom+'Mux_63')}
            need(road_value(net,p['d'],controls)==var(c.readmux), 'live read misses bit 16')
            for k,v in (('ena',1),('sclr',0)):
                orig = c.host+'[16]~'+k.upper()+'_dff'
                need(net.signal(p[k])==var(orig) and stage(orig)==v, 'wrong live read controls')
    index(0x88)
    p = net.clocked(c.host+'[26]',CLOCK)
    need(road_value(net,p['d'],fixed)==var(c.snapshot) and road_value(net,p['ena'],fixed)==1 and
         road_value(net,p['sclr'],fixed)==0, 'wrong C2 snapshot read')
    read_cmd = 'soc_inst|subsys_periph|fes_gdrom_port|fes_gdrom_port|host_read~0'
    need(road_value(net,net.cell(read_cmd)[2]['combout'],fixed)==1,'missing host read')
    boot = G+'console|hps_boot|'
    for n in (boot+'i170~0',boot+'i170~1'):
        wire = net.cell(n)[2]['combout']
        need(net.resolve(wire)==(False,wire,(n,'combout')), 'unknown loader cursor input')
        net.cutpoints[wire] = n
    if disc:
        net.replicas({c.history},CLOCK)
    if opb or disc:
        net.replicas({boot+'state.READ_DATA'},CLOCK)
        fixed[boot+'state.READ_DATA'] = 0
    fixed[boot+'state.READ_DATA~DUPLICATE'] = 0
    selected = ((26,0x88),) if disc else ((16,0x83),(26,0x88))
    control = c.launches[:4] if disc else c.launches[:3]
    for i,_ in selected:
        road_ram_inputs(net,c,G+'console|gdrom_readdata[0]~'+str(i+2),'combout')
    net.signal.cache_clear()
    for i,idx in selected:
        index(idx)
        for n in control:
            ctrl = net.clocked(n,CLOCK)
            need(all(road_value(net,ctrl[k],fixed)==v for k,v in (('sclr',0),('ena',1),('d',0))),
                 'ordinary read selected a different response '+n)
        register = c.host+f'[{i}]'+('~.comb' if i==16 and not opb else '')
        wire = net.cell(G+'console|gdrom_readdata[0]~'+str(i+2))[2]['combout']
        need(road_value(net,wire,dict.fromkeys(control,0))==var(register), 'wrong mailbox register')
    ram = inventory(k for k,v in net.cutpoints.items() if k==v)
    expected = (12, '828140d7cc96b6433b6fed573b7cf0131c6c0bad0912d685ace28b40b00afbf2') if disc else (24,'b6b793c8b2c875ebcc758b09b8334d581a60e26cfca93d4bc72466d430ac69f4')
    need(ram==expected,
         'changed trace RAM inventory')
    return list(ram)


def road_mailbox(net, c, drivers, *, disc=False):
    control = c.launches[:4] if disc else c.launches[:3]
    from boards.de25nano.dreamcast.wet_pvr_folded_physical import inventory
    writes, fifo = set(), {}
    for i in range(32):
        name = G+'console|gdrom_readdata[0]~'+str(i+2)
        wire = net.cell(name)[2]['combout']
        ram = c.reply+str(i)
        start = net.where[ram]
        end = net.raw.find(b'\n\n',start)
        need(ram not in net.duplicates and start<end<=start+65536, 'ambiguous FIFO RAM')
        block = net.raw[start:end]
        enable = re.findall(rb'\.portawe\(\\(\S+) \)',block)
        need(block.startswith(b'tennm_ram_block ') and len(enable)==1 and
             re.findall(rb'\.portadatain\(\{\\(\S+) \}\)',block)==[wire.encode()] and
             re.findall(rb'\.clk0\(\\(\S+) \)',block)==[CLOCK.encode()], 'incorrect FIFO data or clock')
        writes.add(enable[0].decode())
        selected = {n for n in road_ram_inputs(net,c,name,'combout') if n.startswith(c.host)}
        need(len(selected)==1 and selected<={c.host+f'[{i}]',c.host+f'[{i}]~.comb'}, 'wrong response bit')
        register = selected.pop()
        net.clocked(register,CLOCK,bypass=register.endswith('~.comb'))
        fifo[ram+'~reg0'] = (register,wire)
    need(len(writes)==1 and inventory(net.cutpoints)==
         (160,'5d8c4e4da4948fc8ffa953669c6f83e02dfa4536247f294f53a6979740ee7084'), 'wrong FIFO write or profile RAMs')
    enable = writes.pop()
    net.signal.cache_clear()
    for register,wire in fifo.values():
        need(road_value(net,wire,dict.fromkeys(control,0))==net.b.var(register),
             'ordinary mailbox read selected another bit '+register)
    for z,pin,driver in drivers:
        if z in fifo:
            wire = enable if pin=='portawe' else fifo[z][1]
        else:
            wire = net.cell(z)[2][pin]
        inverse,_,source = net.resolve(wire)
        need(not inverse and source==(driver,'combout'), 'response timing and fitted driver disagree '+z)
    return len(fifo)


def disc_grants(net, c):
    """Match the renderer bank, the two stages of bit 17 and the DMA address decode."""
    from boards.de25nano.dreamcast.wet_pvr_folded_physical import PLL
    b = net.b
    var,both,either,inv = b.var,b.both,b.either,b.invert

    def comb(n):
        return net.signal(net.cell(n)[2]['combout'])

    def receiver(n, value):
        pins = net.clocked(n,CLOCK)
        need(net.signal(pins['d'])==value and net.signal(pins['ena'])==1 and net.signal(pins['sclr'])==0,
             'wrong renderer receiver '+n)

    g = MACHINE+'renderer.'
    bank = [g+f'port_bank[{i}]~.comb' for i in range(1,5)]
    clients = [g+'select_'+n+'~DUPLICATE.comb' for n in ('direct','port','scene','texture','writer')]
    local_scene = g+'select_scene~.comb'
    for name in bank+clients+[local_scene]:
        net.clocked(name,CLOCK,bypass=True)
    direct,port,scene,texture,writer = map(var,clients)
    one,two,three,four = map(var,bank)
    prior = inv(both(port,either(one,three,four)))
    other = either(scene,writer,direct,texture,both(two,port))
    grant = either(inv(prior),inv(other))
    need(comb(MACHINE+'i2078~0')==prior and comb(MACHINE+'pvr_mem_address[26]~0')==other and
         comb(MACHINE+'i2078~1')==grant, 'wrong disc renderer grant')
    copies = {n for n in net.where if n.startswith(MACHINE+'i2078~1_') and n.endswith('_dff')}
    need(len(copies)==31 and {c.bank,c.snoop,c.direct}<=copies, 'wrong disc renderer grant distribution')
    receiver(c.table,prior)
    for n in copies:
        receiver(n,grant)

    # The first stage carries the inverted selected renderer address.
    # The port contributes a PIO or DMA address in the following LUT.
    data = [MACHINE+'c2dma|destination[17]~.comb', g+'frame|scene_address[17]~DUPLICATE.comb',
            c.sampler+'cache|active_address[17]~.comb',g+'framebuffer|write_address[17]~.comb']
    for n in data:
        net.clocked(n,CLOCK,bypass=True)
    masked = either(*(both(client,var(n)) for client,n in zip((direct,var(local_scene),texture,writer),data)))
    receiver(c.address,inv(masked))
    suffix = 'BLOCK_INPUT_MUX_PASSTHROUGH_X64_Y21_N0_I'
    pio,select,dma = (MACHINE+n+suffix+pin+'_dff' for n,pin in (
        ('pvr_bus|pio_address[17]~','53'),('renderer.select_port~','48'),('pvr_dma|pvr_current[12]~DUPLICATE_','55')))
    for n in (pio,select,dma):
        net.clocked(n,CLOCK)
    pins = net.clocked(c.texture,CLOCK,bypass=True)
    port_value = b.select(var(MACHINE+'pvr_bus|owner.PIO'),var(pio),var(dma))
    need(net.signal(pins['d'])==either(inv(var(c.address)),both(var(select),port_value)) and
         net.resolve(pins['ena'])[2]==(g+'texture_write_word[24]~0','combout'),
         'changed texture address data or enable')

    # The LUT-retimed address predicate must be sampled on the same SH-4
    # edge as the individual address bits. Check the decode before and
    # after the FF, including the direct address-27 launch.
    cpu_clock = PLL+'~O_OUT_CLK0'
    regs = [net.clocked(c.cpu+f'mem_addr[{i}]',cpu_clock) for i in (24,25,17,16,27)]
    retimed = net.clocked(c.high,cpu_clock)
    # Treat each of the four physical address D nets as a free input,
    # including the results of cache lookup. Match the exact LUT drivers.
    need(not net.cutpoints, 'unexpected CPU address cut points')
    try:
        for pins,number in zip(regs[:4],(57,117,72,62)):
            n = c.cpu+'i7973~'+str(number)+'xsyn'
            wire = pins['d']
            need(net.resolve(wire)==(False,wire,(n,'combout')), 'unexpected SH-4 address input')
            net.cutpoints[wire] = n
        net.signal.cache_clear()
        a24,a25,a17,a16 = [net.signal(p['d']) for p in regs[:4]]
        need(all(net.resolve(p['ena'])==net.resolve(retimed['ena']) and net.signal(p['sclr'])==0
                 for p in regs+[retimed]) and net.signal(retimed['d'])==both(a24,a25,inv(a17),inv(a16)),
             'wrong SH-4 retimed address')
    finally:
        net.cutpoints.clear()
        net.signal.cache_clear()
    decode = both(var(c.high),var(c.region),var(c.cpu+'mem_addr[26]~DUPLICATE'),
                  inv(var(c.cpu+'mem_addr[10]~DUPLICATEIRTM')),inv(var(c.cpu+'mem_addr[9]')),
                  var(c.cpu+'mem_addr[29]~LRTM'),var(c.cpu+'mem_addr[31]~LRTMDUPLICATE'))
    need(comb(MACHINE+'system_cpu|reduce_nor_0~4xsyn')==inv(decode),'wrong SH-4 DMA decoder')
    return sorted(copies)


def disc_link_logic(net, physical):
    from boards.de25nano.dreamcast.wet_pvr_folded_physical import DiscLinks as c
    need(not net.cutpoints, 'unexpected cut points before disc trace proof')
    copies = disc_grants(net,c)
    opb_capture(net,c,physical['roots'],disc=True)
    try:
        ram = road_read(net,c,disc=True)
        net.cutpoints.clear()
        net.signal.cache_clear()
        bits = road_mailbox(net,c,physical['reply']['drivers'],disc=True)
    finally:
        net.cutpoints.clear()
        net.signal.cache_clear()
    return {'registers':c.roles,'mux_copies':copies,'reply_bits':bits,'response_ram':ram,
            'no_loader_read_in_flight':True,'trace_index_bits':8,'selected':{c.snapshot:26}}


def road_link_logic(net, physical, *, opb=False):
    from boards.de25nano.dreamcast.wet_pvr_folded_physical import RoadLinks, OpbLinks
    c = OpbLinks if opb else RoadLinks
    need(not net.cutpoints, 'unexpected cut points before trace proof')
    copies = road_grants(net,c,opb=opb)
    if opb:
        opb_capture(net,c,physical['roots'])
    else:
        road_capture(net,c,physical['roots'])
    try:
        ram = road_read(net,c,opb=opb)
        net.cutpoints.clear()
        net.signal.cache_clear()
        bits = road_mailbox(net,c,physical['reply']['drivers'])
    finally:
        net.cutpoints.clear()
        net.signal.cache_clear()
    return {'registers':c.roles,'mux_copies':copies,'reply_bits':bits,'response_ram':ram,
            'no_loader_read_in_flight':True,'trace_index_bits':8,'selected':{c.sample:16,c.snapshot:26}}


def combined_link_logic(net):
    """Prove the two retimed grant cones and all three region bank captures."""
    from boards.de25nano.dreamcast.wet_pvr_folded_physical import CombinedLinks as c
    b = net.b
    var,both,inv,either = b.var,b.both,b.invert,b.either
    def comb(n):
        return net.signal(net.cell(MACHINE+n)[2]['combout'])

    def carrier(name,lut,value):
        n = MACHINE+name
        pins = net.clocked(n,CLOCK,bypass=True)
        need((pins['ena'],pins['sclr'])==('vcc','gnd') and net.resolve(pins['d'])[2]==(MACHINE+lut,'combout')
             and net.signal(pins['d'])==value, 'changed bank carrier '+name)
        return var(n)

    # Model independent grant requests and port inputs. Prove the hold,
    # reset, high-address OR and bank selection on their actual physical LUTs.
    saved = net.cutpoints.copy()
    try:
        ports = {1:6,2:9,3:7,4:8}
        inputs = ['i1580','i1627~0','i1629~0','i1629~2','i1629~3',
                  'renderer.frame|texture_valid~0','renderer.port_granted~1',
                  *(f'pvr_bus|port_address[24]~{i}' for i in ports.values())]
        net.cutpoints.update({net.cell(MACHINE+n)[2]['combout']:MACHINE+n for n in inputs})
        net.signal.cache_clear()
        enable,direct,retire,inhibit,scene,invalid,granted = [var(MACHINE+n) for n in inputs[:7]]
        live = inv(net.signal(net.cell(G+'console|i397~0_Duplicate')[2]['combout']))
        bank = {}
        for bit,idx in ports.items():
            n = f'renderer.port_bank[{bit}]'
            bank[bit] = b.select(enable,var(MACHINE+f'pvr_bus|port_address[24]~{idx}'),var(MACHINE+n))
            need(comb(n+'~RTMUX')==bank[bit], 'wrong held port bank bit')
        def keep(role,copy):
            return both(inv(retire),var(MACHINE+f'renderer.select_{role}~_Duplicate_{copy}'))
        valid = var(MACHINE+'renderer.framebuffer|write_valid~BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y21_N0_I5_dff')
        grant = {'writer':either(both(valid,inv(granted)),keep('writer',9)),
                 'texture':either(both(inv(inhibit),inv(invalid)),keep('texture',3)),
                 'port':either(enable,keep('port',18)), 'scene':scene,'direct':direct}
        for role,value in grant.items():
            name = 'renderer.select_'+role+'~RTMUX'+('' if role in ('scene','direct') else 'MERGE')
            grant[role] = both(live,value)
            need(comb(name)==grant[role], 'wrong retimed grant '+name)
        high = either(grant['writer'],grant['direct'],grant['texture'],grant['scene'],both(grant['port'],bank[2]))
        low = both(grant['port'],either(bank[1],bank[3],bank[4]))
        hi = carrier('renderer.select_direct~RTM_1.comb','pvr_mem_address[26]~0',high)
        carrier('renderer.select_direct~RTM_1DUPLICATE.comb','pvr_mem_address[26]~0',high)
        lo = carrier('renderer.select_port~RTM_1.comb','i2078~0',low)
        for name in c.banks:
            pins = net.clocked(name,CLOCK)
            need((pins['ena'],pins['sclr'])==('vcc','gnd') and
                 net.resolve(pins['d'])[2]==(MACHINE+'i2078~1','combout') and
                 net.signal(pins['d'])==either(inv(hi),lo),'wrong region capture '+name)
    finally:
        net.cutpoints = saved
        net.signal.cache_clear()
    return {'decodes':list(c.decodes),'banks':list(c.banks),'grants':sorted(grant)}
