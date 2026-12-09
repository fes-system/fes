"""Finite two-state proof for the exact c2cc fitted PVR soft-reset cone."""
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


def inspect(vo, vendor_model, vendor_primitives):
    """Read immutable fitted evidence only. Caller binds fit/EDA provenance and epoch."""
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
