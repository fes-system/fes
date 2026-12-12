"""Exact c2cc and City fitted PVR SOFTRESET physical evidence."""
from collections import defaultdict
from decimal import Decimal
import hashlib
from pathlib import Path
import re

G = "dreamcast_guest|"
P = G + "console|machine|pvr_display|"
BASE = P + "soft_reset[1]"
CARRIER = BASE + "~DUPLICATE.comb"
DATA = P + "write_data[1]"
BUS = G + "fabric_pll|machine_pll_outclk1"
PLL = G + "fabric_pll|machine_pll|tennm_ph2_iopll"
CLOCK_ROOT = PLL + "~c1cntr_reg"
D_LUT, E_LUT = P + "i1084~0", P + "i1084~1"
CORNERS = {"Slow fix4 100C Model", "Slow fix4 0C Model", "Slow fix4a 0C Model", "Fast fix4 0C Model"}
ALIAS = BASE + "~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I21_dff"
ADVISORY = (ALIAS, "(63, 29)", "8703", "(57, 22)", "22", "198784", "")

# Literal sites and load receipts from the independently collected exact c2cc fit.
SITE = {
    'soft_reset[1]': 'FF_X66_Y35_N17',
    'soft_reset[1]~DUPLICATE.comb': 'FF_X66_Y35_N16',
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I0_dff': 'BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I0',
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I12_dff': 'BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I12',
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I21_dff': 'BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I21',
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I29_dff': 'BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I29',
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y32_N0_I38_dff': 'BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y32_N0_I38',
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y31_N0_I10_dff': 'BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y31_N0_I10',
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y31_N0_I24_dff': 'BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y31_N0_I24',
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y35_N0_I72_dff': 'BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y35_N0_I72',
    'soft_reset[1]~DUPLICATE_C4_X63_Y25_N0_I11_dff': 'C4_X63_Y25_N0_I11',
    'soft_reset[1]~DUPLICATE_C4_X63_Y27_N0_I11_dff': 'C4_X63_Y27_N0_I11',
    'soft_reset[1]~DUPLICATE_C4_X65_Y31_N0_I31_dff': 'C4_X65_Y31_N0_I31',
}
CMP_LOADS = {
    'soft_reset[1]': (5, '22d17f9c14fe18c1a897defaf2d0a4c94709e3367ae9ef6fd679f6104d243a4b'),
    'soft_reset[1]~DUPLICATE.comb': (11, '44f1f34986c28308d8f7e85c6196b7c5f04538010909b2bb78df2682a5bc5dd3'),
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I0_dff': (1, '19ede4506f61904ac79d0ef08debbb480357d138d469f3eed0418bf751c90a60'),
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I12_dff': (1, '2d3ce21e781c06bc628839bf94a30c7a34aa78c843164da577da490f3036a5c8'),
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I21_dff': (1, '77bc12ac27e447f6e743c6905035749896457de2905460387096e9e1532d9a26'),
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I29_dff': (2, 'cbd6e6b3a8bf08c5e98877b557c7be2fd3aa88f029f10c8feab94f2cff139762'),
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y32_N0_I38_dff': (1, '4b6378f08b8e521bd86d503636e2467bc6e3623d6556674082556cb731eb9062'),
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y31_N0_I10_dff': (1, '257db59ca55ce6f13db4879635707fa9dccb9dfd6eb0625bff11ddb35b70a690'),
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y31_N0_I24_dff': (1, '367fe0a16a0ea899fe7ea9f560eb23ef5494d469cccc2bb071b1ed30a8d73874'),
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y35_N0_I72_dff': (1, 'ad942208268fe4a57f153cccf6d56ff0e81e44c5acf065197aedca1612cd58d5'),
    'soft_reset[1]~DUPLICATE_C4_X63_Y25_N0_I11_dff': (1, '4de48a5ba7e0d57c7274283a4f9962d392ac7d5991dd4d35e809c42b8957e6ca'),
    'soft_reset[1]~DUPLICATE_C4_X63_Y27_N0_I11_dff': (2, '3e0f1b724d6eca61843b9f69c0d7fa4db4a29918d4733d77c0a532895ddec870'),
    'soft_reset[1]~DUPLICATE_C4_X65_Y31_N0_I31_dff': (7, 'b09d6f3a9c2e5caf4e1b804572ff6f02c063a119a88725e3583bf8da2399d5e9'),
}
TQ_LOADS = {
    'soft_reset[1]': (471, 'bc46b1ce4b59ab93cf2afd11b871bec92039a0a53f7254e4e555762d45761e1e'),
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I0_dff': (2, '1e69c11d9f9a589c62ed0573835d2376b01dfe88407a6059b7f931c8ceb82605'),
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I12_dff': (2, '9cf2a7b1199229600615f0a232309c09853a3a6e74b9cb7228aeb63d3f34f5a3'),
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I21_dff': (8703, '90da81478677aa7491dd6319480a77d8c79c324b540fffabc6191ee2a6e1fda5'),
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I29_dff': (5, 'a066dedcd90eadf883aa6367630613913c82ea706c90263caed4761b444d8103'),
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y32_N0_I38_dff': (2, 'f8d1d8771100f577ab953e4c4e2f585e8078f7b15cc62d30ec999c745962eed4'),
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y31_N0_I10_dff': (1, 'c69d48492a4249fb8e5c05e5b885269d7654d68cc08916890c34bb6295960ff7'),
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y31_N0_I24_dff': (1, 'd99c582dd2e9c52be841af6eae7a6ad85444f6b7db6b4e47c59960932d55227a'),
    'soft_reset[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y35_N0_I72_dff': (17, '4f8672bf91d9c80b4d71b5d741466d03d36234d1c91bf8bc6f2042b8e3b5aa1a'),
    'soft_reset[1]~DUPLICATE_C4_X63_Y25_N0_I11_dff': (1433, '6f3b33f3e108a85a29d40c32f90c546cc66e9f376367fcc51908b9dff44f25c5'),
    'soft_reset[1]~DUPLICATE_C4_X63_Y27_N0_I11_dff': (3749, '1d1c5ce53a7b3e9401df4436ef12f194235c435abc9f89d04c0dd35eefafb491'),
    'soft_reset[1]~DUPLICATE_C4_X65_Y31_N0_I31_dff': (11, '38b7953c13543c84c68df3d93fe97f677075a9e5286fdd72a55cca6067d0be2d'),
}
NODES = {P + n for n in SITE}
ACTIVE = NODES - {CARRIER}
REPLICAS = ACTIVE - {BASE}
CONTROLS = {G + n for n in (
    "calibration_sync[1]", "controller_sync[1]", "console|boot_loader|running",
    "fabric_reset|sync_regs[1]",
)}
DATA_ROOTS = CONTROLS | {DATA}
ENABLE_ROOTS = CONTROLS | {P + "write_pending~DUPLICATE"} | {P + f"write_slot[{i}]" for i in range(8)}
LOCAL = tuple(G + f"console|{name}|" for name in ("machine", "gdrom", "vram", "pvr_tables"))


def need(ok, what):
    if not ok:
        raise ValueError("wet PVR folded: " + what)


def table(path):
    path = Path(path)
    need(path.is_file() and not path.is_symlink() and path.stat().st_size <= 8 * 1024 * 1024,
         "missing, linked or unbounded report")
    return [l.split("\t") for l in path.read_text().splitlines()]


def leaf(name):
    need(name.startswith(P), "foreign PVR scope")
    return name[len(P):]


def keys(roles, role, value, what):
    need(role not in roles, "duplicate " + what)
    roles[role] = value


def inventory(values):
    values = sorted(values)
    return len(values), hashlib.sha256(("\n".join(values) + "\n").encode()).hexdigest()


def inspect_cmp(path):
    atoms, flags, ins, outs, loads = {}, defaultdict(dict), defaultdict(dict), {}, defaultdict(dict)
    for row in table(path):
        category, atom, *rest = row
        need(atom.isdecimal(), "invalid CMP atom identity")
        if category == "ATOM":
            name, kind, site = rest
            need(name in NODES and kind == "FF" and site == SITE[leaf(name)], "unexpected fitted atom or physical site")
            keys(atoms, atom, name, "physical atom")
        elif category == "FFKEY":
            key, value = rest
            keys(flags[atom], key, value, "FF attribute")
        elif category == "INPUT":
            port, function, literal, gnd, vcc, invert, driver, driver_port, source, signal = rest
            need(port.isdecimal() and not literal and (gnd, vcc, invert) == ("0", "0", "0") and
                 driver.isdecimal() and driver_port.isdecimal(), "changed physical FF input/polarity")
            keys(ins[atom], function, (port, driver, driver_port, source, signal), "physical input function")
        elif category == "OUTPUT":
            port, function, name, count = rest
            need(port == "0" and function == "Q" and count.isdecimal(), "unknown physical output")
            keys(outs, atom, (name, int(count)), "physical Q")
        elif category == "SINK":
            port, target, ip, name, kind, function = rest
            need(port == "0" and target.isdecimal() and ip.isdecimal(), "invalid CMP output edge")
            keys(loads[atom], (target, ip), (name, kind, function), "physical Q edge")
        else:
            raise ValueError("wet PVR folded: unexpected CMP row")
    ids = {name: atom for atom, name in atoms.items()}
    need(len(atoms) == len(ids) and set(ids) == NODES and
         set(atoms) == set(flags) == set(ins) == set(outs) == set(loads), "incomplete physical group")
    for n, atom in ids.items():
        enabled = n in (CARRIER, BASE)
        need(flags[atom] == {"BOOL_FF_IS_BYPASSED": str(int(n == CARRIER)), "BOOL_IS_LATCH": "0",
                             "BOOL_IS_TRANSPARENT": "0", "BOOL_IS_TBFF": "0",
                             "ENUM_PHYS_MODE": "LAB" if enabled else "HIPI"}, "wrong folded FF mode")
        need(set(ins[atom]) == ({"CLK", "D", "ENA"} if enabled else {"CLK", "D"}), "unexpected direct FF pins")
        clk = ins[atom]["CLK"]
        need(clk[0] == "0" and clk[-2:] == (PLL, PLL + "~O_OUT_CLK1"), "wrong physical Holly clock")
        need(ins[atom]["D"][0] == "1", "wrong physical D port")
        if enabled:
            need(ins[atom]["ENA"][0] == "7" and ins[atom]["D"][-2:] == (D_LUT, D_LUT) and
                 ins[atom]["ENA"][-2:] == (E_LUT, E_LUT), "changed SOFTRESET D or ENA driver")
        else:
            need(ins[atom]["D"][1:] == (ids[CARRIER], "0", CARRIER, CARRIER), "replica misses physical carrier Q")
        need(outs[atom] == (n, len(loads[atom])) and
             inventory("\t".join(e) for e in loads[atom].values()) == CMP_LOADS[leaf(n)], "changed physical Q load census")
    need(ins[ids[BASE]] == ins[ids[CARRIER]] and
         all(ins[a]["CLK"] == ins[ids[BASE]]["CLK"] for a in atoms), "split clock or nonidentical base/carrier inputs")
    want = {(ids[n], "1"): (n, "FF", "D") for n in REPLICAS}
    need(loads[ids[CARRIER]] == want, "carrier does not feed exactly 11 active replica D pins")
    return {"physical_sites": {n: SITE[leaf(n)] for n in sorted(ids)},
            "direct_q_loads": {n: {"count": CMP_LOADS[leaf(n)][0], "sha256": CMP_LOADS[leaf(n)][1],
                                   "pins": sorted([list(v) for v in loads[ids[n]].values()])} for n in sorted(ids)}}


def inspect_timing(path):
    lines = table(path)
    need(lines and lines.pop(0) == ["inventory", *sorted(NODES)], "changed exact TimeQuest FF inventory")
    need(lines and lines.pop(0) == ["clock", BUS, "10.000", "0.000 5.000"], "wrong Holly period or phase")
    cells, roots, srcs, sinks, asyncs, timing = {}, defaultdict(dict), defaultdict(dict), defaultdict(dict), {}, {}
    for category, *row in lines:
        if category == "path":
            corner, role, n, kind, source, sink, fc, tc, slack, detail = row
            need(corner in CORNERS and role in ("from", "to", "data") and n in ACTIVE and
                 kind in ("setup", "hold") and fc == tc == BUS, "wrong timing role, corner or clock")
            need(re.fullmatch(r"[+]?[0-9]+\.[0-9]+", slack) and Decimal(slack) > 0, "nonpositive or malformed timing")
            keys(timing, (corner, role, n, kind), (source, sink, detail.split(";"), Decimal(slack)), "timing association")
        else:
            n, *v = row
            need(n in NODES, "foreign topology node")
            if category == "cell":
                kind, = v
                need(kind == ("tennm_ff_hipi" if n in REPLICAS else "tennm_ff"), "wrong TimeQuest primitive")
                keys(cells, n, kind, "TimeQuest primitive")
            elif category == "root":
                pin, term = v
                keys(roots[n], (pin, term), True, "pin root")
            elif category in ("from", "to"):
                term, = v
                keys((srcs if category == "from" else sinks)[n], term, True, "synchronous terminal")
            elif category == "async":
                count, hits = v
                need(count == "2662" and hits == "0", "changed async census or asynchronous consumer")
                keys(asyncs, n, int(count), "async census")
            else:
                raise ValueError("wet PVR folded: unexpected TimeQuest row")
    need(set(cells) == set(roots) == set(srcs) == set(asyncs) == NODES and
         set(sinks) == ACTIVE, "missing or extra TimeQuest node/fanout")
    for n in NODES:
        root_map = {"clk": {CLOCK_ROOT}, "d": DATA_ROOTS | ENABLE_ROOTS} if n in REPLICAS else {
            "clk": {CLOCK_ROOT}, "d": DATA_ROOTS, "ena": ENABLE_ROOTS,
        }
        need(set(roots[n]) == {(pin, term) for pin, terms in root_map.items() for term in terms} and
             set(srcs[n]) == set().union(*root_map.values()), "changed exact D/ENA/clock root census")
    for n in ACTIVE:
        need(all(t.startswith(LOCAL) for t in sinks[n]) and inventory(sinks[n]) == TQ_LOADS[leaf(n)],
             "changed complete synchronous consumer inventory")
    expected = {(c, r, n, k) for c in CORNERS for r in ("from", "to", "data")
                for n in ACTIVE for k in ("setup", "hold")}
    need(set(timing) == expected, "missing or additional timing path")
    minima = {}
    controls = DATA_ROOTS | ENABLE_ROOTS
    for (c, r, n, k), (source, sink, points, slack) in timing.items():
        need(len(points) >= 4 and len(set(points)) == len(points) and
             points[:2] == [source, source + "|q"] and points[-1] == sink,
             "missing direct physical Q or actual destination")
        if r == "from":
            need(source == n and sink in sinks[n] and
                 points[-2] in {f"{sink}|{p}" for p in ("d", "ena", "sclr", "sload")},
                 "wrong outgoing active Q/synchronous sink")
        else:
            need(sink == n and source in controls, "wrong incoming registered source")
            if r == "data":
                need(source == DATA and points[-2] == n + "|d" and
                     D_LUT + "|combout" in points, "bit-one write does not reach physical D")
            if n in REPLICAS:
                pin = [CARRIER + "|d"] if r == "data" else [CARRIER + "|d", CARRIER + "|ena"]
                need(points[-2] == n + "|d" and any(p in points for p in pin) and
                     points[-3] == CARRIER + "|q" and points[-4] in pin,
                     "missing exact carrier to active replica D timing")
            else:
                need(points[-2] in (n + "|d", n + "|ena") and
                     not any(p.startswith(CARRIER + "|") for p in points), "base path detours through carrier")
        rk = r + "/" + k
        minima[rk] = min(minima.get(rk, slack), slack)
    need(all(timing[c, "to", n, k][-1] <= timing[c, "data", n, k][-1]
             for c in CORNERS for n in ACTIVE for k in ("setup", "hold")), "worst incoming slack exceeds directed D slack")
    return {"clock": BUS, "period_ns": "10.000", "clock_phase_ns": ["0.000", "5.000"],
            "timing_rows": len(timing), "path_minima_ns": {k: str(v) for k, v in sorted(minima.items())},
            "async_candidate_pins_per_atom": 2662, "async_consumers": 0,
            "synchronous_consumers": {n: {"count": TQ_LOADS[leaf(n)][0], "sha256": TQ_LOADS[leaf(n)][1]}
                                      for n in sorted(ACTIVE)}}


def inspect(cmp_path, timing_path, advisory_row):
    """Check exact physical associations and timing only; caller binds fit and function."""
    need(tuple(advisory_row) == ADVISORY, "wrong exact unwaived TMC advisory")
    cmp = inspect_cmp(cmp_path)
    tq = inspect_timing(timing_path)
    need(tq["synchronous_consumers"][ALIAS]["count"] == int(ADVISORY[2]), "TMC census differs from fitted load")
    return {"advisory": list(ADVISORY), "active_atoms": sorted(ACTIVE), "bypassed_carrier": CARRIER,
            "physical": cmp, "timing": tq}

# City uses two independently routed reset groups. The LAB on bit one is
# bypassed. Its D/ENA feed thirteen active routing FFs and the abort LUT.
MACHINE = G + 'console|machine|'
CITY_TA = P + 'soft_reset[0]'
CITY_ISP = BASE + '~BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y27_N0_I9_dff'
CITY_CARRIER = BASE + '~.comb'
CITY_ABORT = MACHINE + 'renderer.frame|aborting'
CITY_ADVISORIES = (
    (CITY_TA, '(67, 27)', '12831', '(45, 22)', '24', '315833', ''),
    (CITY_ISP, '(66, 27)', '7287', '(44, 21)', '16', '123370', ''),
)
# Complete physical pin and TimeQuest root/fanout sets. Timing values and
# the per-destination setup census are checked separately below.
CITY_CMP = (202, '765e049046018424a6af618c442d1bb5b6229f797295b44b3d1f17ec75e982f3')
CITY_TOPOLOGY = (70827, '1d8b3a2e53eea88060d6595c2080a99fe7e90ba8c52fff0b5fa61232acef86a8')


def city_paths(rows, nodes, sources, sinks):
    expected = {(corner, role, n, kind) for corner in CORNERS for role in ('from','to','data')
                for n in nodes for kind in ('setup','hold')}
    minima = {}
    endpoints = {r[0]: set() for r in CITY_ADVISORIES}
    bypass = CITY_CARRIER
    for tag, *row in rows:
        if tag == 'endpoint':
            source, sink, value = row
            slack = Decimal(value)
            need(source in endpoints and sink in sinks[source] and sink not in endpoints[source]
                 and slack.is_finite() and slack >= 0, 'wrong or failing City reset endpoint')
            endpoints[source].add(sink)
            continue
        corner, role, n, kind = key = tuple(row[:4])
        need(key in expected, 'unknown or repeated City reset timing arc')
        expected.remove(key)
        if n == bypass and role == 'from':
            need(tag == 'no_path' and len(row)==4, 'bypassed carrier became a timing launch')
            continue
        need(tag == 'path' and len(row)==10, 'missing City reset timing path')
        a, z, fc, tc, value, detail = row[4:]
        slack = Decimal(value)
        need(fc == tc == BUS and slack.is_finite() and slack >= 0, 'wrong clock or slack on City reset')
        if role == 'from':
            need(a==n and z in sinks[n], 'City reset launch escaped its cone')
        else:
            need(z==n and a in sources[n], 'City reset capture escaped its cone')
        if role == 'data':
            bit = 0 if n==CITY_TA else 2 if n==P+'soft_reset[2]' else 1
            points = detail.split(';')
            source = MACHINE+f'g2|write_data[{bit}]'
            pins = [source+'|q']
            if bit==1 and n!=bypass:
                pins += [bypass+'|d',bypass+'|q']
            if n.startswith(CITY_ABORT+'~'):
                pins.append(CITY_ABORT+'|datae')
            pins.append(n+'|d')
            need(a==source and [p for p in points if p in pins]==pins, 'wrong City SOFTRESET data path')
        label = role+'/'+kind
        minima[label] = min(slack, minima.get(label,slack))
    need(not expected and all(endpoints[n]==sinks[n] for n in endpoints),
         'incomplete City reset timing or endpoint census')
    return {k:str(v) for k,v in minima.items()}


def inspect_city(cmp_path, timing_path, advisory_rows):
    need(tuple(map(tuple,advisory_rows)) == CITY_ADVISORIES, 'wrong City reset advisories')
    cmp_rows = table(cmp_path)
    need(inventory('\t'.join(r) for r in cmp_rows)==CITY_CMP, 'changed City reset physical connections')
    cells = {r[1]:r[2] for r in cmp_rows if r[0]=='ATOM'}
    modes = defaultdict(dict)
    for tag, atom, *row in cmp_rows:
        if tag=='FFKEY':
            modes[cells[atom]][row[0]] = row[1]
    direct = {CITY_TA,CITY_CARRIER,P+'soft_reset[2]'}
    receivers = set(cells.values())-direct
    need(len(cells)==16 and len(receivers)==13 and CITY_ISP in receivers and
         all(n.startswith(BASE+'~') for n in receivers), 'wrong City ISP receiver set')
    for n in cells.values():
        need(modes[n]=={'BOOL_FF_IS_BYPASSED':str(int(n==CITY_CARRIER)), 'BOOL_IS_LATCH':'0',
                        'BOOL_IS_TRANSPARENT':'0','BOOL_IS_TBFF':'0',
                        'ENUM_PHYS_MODE':'HIPI' if n in receivers else 'LAB'}, 'wrong City reset primitive')
    # This file includes all endpoint names for the two high-fanout warnings.
    need(timing_path.is_file() and not timing_path.is_symlink() and timing_path.stat().st_size<=24*1024*1024,
         'missing, linked or oversized City reset report')
    rows = [r.split('\t') for r in timing_path.read_text().splitlines()]
    meta = [r for r in rows if r[0] not in ('path','no_path','endpoint')]
    need(inventory('\t'.join(r) for r in meta)==CITY_TOPOLOGY, 'changed City reset register cones')
    nodes = set(meta[0][1:])
    aborts = nodes - set(cells.values())
    need(meta[0]==['inventory',*sorted(nodes)] and meta[1]==['clock',BUS,'10.000','0.000 5.000'] and
         len(nodes)==25 and len(aborts)==9 and all(n.startswith(CITY_ABORT+'~') for n in aborts),
         'wrong City abort inventory')
    exact = set(map(tuple,meta))
    sources, sinks = defaultdict(set), defaultdict(set)
    for row in meta:
        if row[0] in ('from','to'):
            (sources if row[0]=='from' else sinks)[row[1]].add(row[2])
    for n in nodes:
        need({('cell',n,'tennm_ff' if n in direct else 'tennm_ff_hipi'), ('capture',n,n+'|d'),
              ('clocks',n,BUS), ('async',n,'2673','0')} <= exact, 'wrong City clock, D or async fanout')
    minima = city_paths((r for r in rows if r[0] in ('path','no_path','endpoint')),nodes,sources,sinks)
    return {'isp_receivers':sorted(receivers),'abort_receivers':sorted(aborts),'physical_cells':len(cells),
            'timed_paths':592,'minimum_ns':minima,'async_loads':0}, {r[0]:sinks[r[0]] for r in advisory_rows}


def city_geometry(net, sinks):
    return mapped_geometry(net,sinks,CITY_ADVISORIES)


def mapped_geometry(net, sinks, advisories):
    """Collapse named TimeQuest endpoints onto the physical atoms of each TMC group."""
    from fractions import Fraction
    buses = {}
    for owner, start in net.where.items():
        if not net.raw[start:start+24].startswith((b'tennm_mac ', b'tennm_mlab_cell ', b'tennm_fp_mac ')):
            continue
        stop = net.raw.find(b'\n\n',start)
        need(start<stop<=start+65536, 'bad fitted bus primitive')
        for pins in re.findall(rb'\.(?:resulta|resultb|chainout|portbdataout|fp32_result)\(([^()]*)\)',net.raw[start:stop]):
            for part in pins.strip(b' {}\t\n').split(b','):
                if part.strip().startswith(b'\\'):
                    keys(buses,part.strip()[1:].decode(),owner,'fitted bus output')

    def owner_of(label):
        if label in net.where:
            need(net.raw[net.where[label]:net.where[label]+9].startswith(b'tennm_ff '),'unexpected direct reset sink')
            return label
        if m := re.fullmatch(r'(.+)~reg[01]',label):
            name = m[1]
            need(name in net.where and net.raw[net.where[name]:net.where[name]+24].startswith(
                 (b'tennm_mlab_cell ',b'tennm_ram_block ')), 'wrong RAM timing register')
            return name
        if label.endswith('~OUTPUT_REG'):
            name = label.removesuffix('~OUTPUT_REG')
            need(name in net.where and net.raw[net.where[name]:net.where[name]+13]==b'tennm_fp_mac ',
                 'wrong FP32 timing register')
            return name
        pin = net.aliases.get(label,label)
        if pin not in buses:
            pin = re.sub(r'\[\d+\]$','',pin)
        need(pin in buses, 'unmapped City SOFTRESET endpoint '+label)
        return buses[pin]

    def position(name):
        need(name not in net.duplicates, 'ambiguous fitted endpoint')
        start = net.where[name]
        loc = re.search(rb'// Location: \w+_X(\d+)_Y(\d+)_N\d+(?:_I\d+)?\n$',net.raw[max(0,start-144):start])
        need(loc, 'missing City endpoint location '+name)
        return tuple(map(int,loc.groups()))

    result = {}
    for source,site,count,centroid,average,tension,_ in advisories:
        atoms = {owner_of(n) for n in sinks[source]}
        points = [position(n) for n in atoms]
        total = len(points)
        centre = tuple(Fraction(sum(axis),total) for axis in zip(*points))
        distance = sum(abs(v-c) for xy in points for v,c in zip(xy,centre))
        need((str(position(source)),total,str(tuple(map(round,centre))),int(distance/total),round(distance))==
             (site,int(count),centroid,int(average),int(tension)), 'City reset placement or TMC distances disagree')
        result[source] = {'endpoints':len(sinks[source]),'atoms':total,'tension':int(tension),
                          'mapped_sha256':inventory(atoms)[1]}
    return result


class CityLinks:
    """The host diagnostic and the four changed bus connections on the City fit."""
    machine, gdrom, vram, _ = LOCAL
    rel = G+'fabric_reset|sync_regs[1]'
    ready = G+'controller_sync[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X64_Y27_N0_I6_dff'
    cmd = 'soc_inst|subsys_periph|fes_gdrom_port|fes_gdrom_port|host_read~0_BLOCK_INPUT_MUX_PASSTHROUGH_X89_Y34_N0_I24_dff'
    cdc = 'soc_inst|subsys_periph|fes_gdrom_cdc|fes_gdrom_cdc|'
    fifo = cdc+'cmd_fifo|my_altera_avalon_dc_fifo_cmd_fifo|'
    reply = (cdc+'rsp_fifo|my_altera_avalon_dc_fifo_rsp_fifo|altera_syncram_component|'
             'auto_generated|altera_syncram_impl1|ram_block2a')
    valid, stop = fifo+'out_valid', cdc+'stop_cmd_r'
    history = gdrom+'boot_history_response~BLOCK_INPUT_MUX_PASSTHROUGH_X89_Y34_N0_I31_dff'
    sample = gdrom+'aica_trace|live_sample[107]'
    readmux = gdrom+'i14327~43_BLOCK_INPUT_MUX_PASSTHROUGH_X89_Y34_N0_I38_dff'
    host = gdrom+'host_other_readdata[11]~.comb'
    chan = machine+'system_cpu|dmac|channel[1]'
    bank = machine+'i2072~0_BLOCK_INPUT_MUX_PASSTHROUGH_X64_Y24_N0_I26_dff'
    snoop = machine+'i2072~0_BLOCK_INPUT_MUX_PASSTHROUGH_X64_Y24_N0_I54_dff'
    arm = machine+'renderer.snoop_armed'
    owner = vram+'vram_owner'
    stream = vram+'stream_taken~DUPLICATE_Duplicate_4'
    data = {rel, G+'controller_sync[1]', stream, vram+'state.DONE', vram+'single_rvalid'}
    cpu = machine+'system_cpu|cpu|'
    cpu_clock = G+'fabric_pll|machine_pll_outclk0'
    send = cpu+'bus_state.BUS_SEND~RTM_2'
    issue = {'idle':(send,machine+'c2dma|state.IDLE'), 'transfer':(send,machine+'c2dma|state.TRANSFER'),
             'channel':(send,machine+'channel0_owner.PVR_DEVICE'), 'dma':(send,machine+'pvr_dma|state.TRANSFER')}
    mux_pairs = {**issue, 'bank':(chan,bank), 'snoop':(chan,snoop), 'arm':(snoop,arm), 'owner':(ready,owner)}
    paths = {'release':(rel,cmd), 'live':(sample,readmux), **mux_pairs}
    roles = {'send':send, 'cmd':cmd, 'sample':sample, 'readmux':readmux, 'bank':bank, 'snoop':snoop, 'arm':arm, 'owner':owner}

    @classmethod
    def payload(cls, bit):
        suffix = '~DUPLICATE' if bit in (7,10,43) else ''
        return cls.fifo+f'out_payload[{bit}]'+suffix

    @classmethod
    def guards(cls):
        # The physical cone also has two selector inputs that cancel out
        # of the active enable equation in the final vendor LUTs.
        bits = {*range(1,13), 37, 38, 42, 43, 44, 45}
        return {cls.rel, cls.valid, cls.stop, cls.fifo+'out_payload[43]'} | {cls.payload(i) for i in bits}


def city_links(path):
    c = CityLinks
    clocks, asyncs, timing = {}, {}, {}
    roots, outputs = defaultdict(set), defaultdict(set)
    reply = {c.reply+str(i)+'~reg0' for i in range(32)}
    pairs = {(role,src,dst) for role,(src,dst) in c.paths.items()}
    pairs.update(('read',c.cmd,dst) for dst in reply|{c.history})
    pairs.update(('response',c.readmux,dst) for dst in (c.host,c.reply+'11~reg0'))
    expected = {(corner,link,kind,src,dst) for link,src,dst in pairs for corner in CORNERS for kind in ('setup','hold')}
    minimum = {}
    for row in table(path):
        tag = row[0]
        if tag=='path':
            need(len(row)==10, 'malformed City connection timing row')
            _,corner,link,kind,src,dst,fc,tc,slack,route = row
            key = corner,link,kind,src,dst
            need(key in expected and tc==BUS and fc==(c.cpu_clock if link in c.issue else BUS)
                 and re.fullmatch(r'[0-9]+\.[0-9]{3}',slack),
                 'unexpected City connection, clock or slack')
            expected.remove(key)
            pts = route.split(';')
            pin = dst.removesuffix('~reg0')+'|portadatain[0]' if dst in reply else dst+'|d'
            if link=='owner' and kind=='setup':
                pin = dst+'|ena'
            need(pts[:2]==[src,src+'|q'] and pts[-2:]==[pin,dst] and all(pts),
                 'wrong launch or capture pin on City connection')
            via = {'release':c.cmd.partition('_BLOCK')[0]+'|datae', 'live':c.gdrom+'i14327~175xsyn|datac',
                   'bank':c.machine+'pvr_device|datac', 'snoop':c.machine+'pvr_device|datac',
                   'arm':c.machine+'i2072~1|datad', 'owner':G+'video_memory_reset~0|datad',
                   'read':c.gdrom+'i14259~0|datac', 'response':c.gdrom+'i14327~46|datad'}
            if link in c.issue:
                need(pts[2]==c.cpu+'bus_state~6|datab' and c.cpu+'mem_valid|combout' in pts,
                     'retimed SEND did not issue through the CPU memory request')
            else:
                need(pts[2]==via[link], 'changed City connection input')
            if link=='response':
                need(pts[4]==c.host+'|d', 'trace path bypassed host bit 11')
            if link=='read':
                need(pts[4] in {c.gdrom+'boot_history_response~'+s+'.comb|d' for s in ('','DUPLICATE')},
                     'host read misses the boot history selector')
            if link in c.mux_pairs:
                timing[corner+'/'+link+'/'+kind] = slack
            minimum[kind] = min(minimum.get(kind,Decimal(slack)),Decimal(slack))
            continue
        need(len(row)>=3 and row[1] in c.roles, 'foreign City connection register')
        role = row[1]
        if tag=='clock':
            typ = 'tennm_ff_hipi' if role in ('cmd','readmux','bank','snoop') else 'tennm_ff'
            need(row[2:]==[c.roles[role],typ,c.cpu_clock if role=='send' else BUS], 'wrong City register, primitive or clock')
            keys(clocks,role,row[2],'City clock')
        elif tag=='async':
            need(row[2:]==['2673','0'], 'changed physical asynchronous pin or load count')
            keys(asyncs,role,0,'City async census')
        else:
            need((tag=='root' and len(row)==4) or (tag=='out' and len(row)==3), 'malformed City connection cone')
            found = roots[role] if tag=='root' else outputs[role]
            edge = '\t'.join(row[2:])
            need(edge not in found, 'duplicate City connection edge')
            found.add(edge)
    need(not expected and clocks==c.roles and set(asyncs)==set(c.roles), 'incomplete City connection proof')
    for role,terminals in [('cmd',{c.rel,c.valid,c.stop,c.payload(38)}), ('sample',c.data)]:
        expected_roots = {'clk\t'+CLOCK_ROOT} | {'d\t'+n for n in terminals}
        if role=='sample':
            expected_roots.update('ena\t'+n for n in c.guards())
        need(roots[role]==expected_roots, 'changed City command or sample inputs')
    need(outputs['cmd']==reply|{c.history} and outputs['sample']=={c.readmux} and
         outputs['readmux']=={c.host,c.reply+'11~reg0'} and 'd\t'+c.sample in roots['readmux'],
         'changed GD-ROM reply or live trace fanout')
    # Bind the complete pin-tagged input and output censuses as well as
    # the particular paths. The two bank copies share their data inputs.
    need(roots['bank']==roots['snoop'] and 'd\t'+c.chan in roots['bank'] and c.arm in outputs['snoop'] and
         {'d\t'+c.ready,'ena\t'+c.ready}<=roots['owner'], 'unrelated City bus path')
    pinned = {
        ('in','send'):(59,'eaf3eda2c196d430ae745bfaba904668c842aa4da41303e5207c11d8d9970fd2'),
        ('out','send'):(2414,'62c63577913a11b7d82160e27ee94dff63a0a67ed207a31765bc17f427ba95a8'),
        ('in','readmux'):(55,'fa27083a972e1ec06b862b1244922e97777ee05c461c85b034bca603fe6e7b5e'),
        ('in','bank'):(137,'99302c455b33e555cfd669d1d0f02fc56dc397d9275a9799e9dac9c33487f92e'),
        ('in','arm'):(124,'177a7e4a22e900a1baff67ef044202057ffe1401f6091c5dd181fc567667242a'),
        ('in','owner'):(431,'646214730e048323fb0ecdac0a12a60f79992058035f46d54d971c050bc546ec'),
        ('out','bank'):(9544,'760865982fdbe307f8d5969887090a30f7c8cc93b3979542442ee72ed195fe40'),
        ('out','snoop'):(10613,'d26cb76857e0ffd776a92f8b662b6aee68070bb43e43423cb631c206ba17dd47'),
        ('out','arm'):(10077,'fafc765812df4d3f298b5eb1f8a63b2a2e89f8900c5aad5dcf13e1d5914f0361'),
        ('out','owner'):(9291,'3701a926ff9c262cc06e9eb9c5c0fb730c0a2aeb87619d7732bd26bce21fb4e5'),
    }
    for (direction,role),digest in pinned.items():
        need(inventory((roots if direction=='in' else outputs)[role])==digest, 'changed City '+role+' cone')
    return {'registers':clocks, 'async_loads':sum(asyncs.values()), 'controller':c.ready, 'mux_slack_ns':timing,
            'reply_bits':len(reply), 'paths':len(pairs)*2*len(CORNERS),
            'minimum_ns':{k:str(v) for k,v in minimum.items()}}
