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


# The road fit keeps a direct ISP FF alongside a bypassed duplicate.
ROAD_CARRIER = BASE+'~DUPLICATE.comb'
ROAD_ADVISORIES = (
    (CITY_TA, '(68, 26)', '13056', '(44, 22)', '23', '306533', ''),
    (BASE, '(64, 21)', '7912', '(50, 22)', '18', '149940', ''),
)
ROAD_CMP = (151, '07763160133ec872b6a41c2e022be2fe9a8e5ac514b0f927c65f79ac0110bda3')
ROAD_TOPOLOGY = (64984, '22e4134838b59de8b597fb0c9f40d9aa88f5e17928ca88a8c4c9c9084903536e')


# This fit reports three distinct tension groups. Both the direct ISP
# register and one routed copy exceed the threshold independently.
OPB_ADVISORIES = (
    (CITY_TA, '(63, 28)', '12690', '(42, 23)', '23', '298614', ''),
    (BASE, '(63, 28)', '5636', '(44, 23)', '20', '113983', ''),
    (BASE+'~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y28_N0_I73_dff',
     '(63, 28)', '7408', '(41, 23)', '15', '112892', ''),
)
OPB_TOPOLOGY = (66809, '16b0a146597924d0471e687fbbf654361dbd4ce8daf3f42fded82383a10b7ea9')
OPB_CMP = (99, 'cd7469ad4df4364c88462e91dc80a223abb9af22c50d5f53604f67176fbd2a95')


DISC_ISP = BASE+'~BLOCK_INPUT_MUX_PASSTHROUGH_X60_Y26_N0_I67_dff'
DISC_ADVISORIES = (
    (CITY_TA, '(62, 26)', '12912', '(44, 22)', '24', '312491', ''),
    (DISC_ISP, '(60, 26)', '7855', '(45, 23)', '16', '128062', ''),
)
DISC_CMP = (218, '9166f547c5dbeac29d3cfd25776eb34ac4515ba5a94084593d286d76775083d6')
DISC_TOPOLOGY = (70952, 'fe8579e481938d30e593a164e88864227efd9dda1047f79a31547dcd7564b485')


COMBINED_ADVISORIES = (
    (CITY_TA, '(69, 17)', '11238', '(39, 19)', '24', '277130', ''),
    (BASE+'~RTM_Duplicate_3', '(69, 17)', '9517', '(33, 20)', '20', '191481', ''),
    (BASE+'~RTM_Duplicate', '(67, 21)', '8536', '(49, 17)', '21', '183185', ''),
    (BASE+'~RTMDUPLICATE_Duplicate_5', '(45, 25)', '6786', '(28, 22)', '19', '130188', ''),
    (BASE, '(76, 18)', '6506', '(40, 19)', '17', '114223', ''),
)
COMBINED_FANOUT = {BASE+root+'_Duplicate'+tail: BASE+root+'.comb'
                   for root,tails in (('~RTM', ('','_1','_2','_3')),
                                      ('~RTMDUPLICATE', ('','_4','_5','_6'))) for tail in tails}


def city_paths(rows, nodes, sources, sinks, *, road=False, opb=False, disc=False, combined=False):
    expected = {(corner, role, n, kind) for corner in CORNERS for role in ('from','to','data')
                for n in nodes for kind in ('setup','hold')}
    minima = {}
    groups = COMBINED_ADVISORIES if combined else DISC_ADVISORIES if disc else OPB_ADVISORIES if opb else ROAD_ADVISORIES if road else CITY_ADVISORIES
    endpoints = {r[0]: set() for r in groups}
    if combined:
        carriers = set(COMBINED_FANOUT.values())
        expected = {(corner,role,n,kind) for corner in CORNERS for n in nodes
                    for role in (('from','to') if n in carriers else
                                 ('from','to','data','through') if n in COMBINED_FANOUT else ('from','to','data'))
                    for kind in ('setup','hold')}
        direct_paths = {}
    bypass = ROAD_CARRIER if road or opb else CITY_CARRIER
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
        if combined and n in carriers:
            need(tag=='no_path' and len(row)==4, 'bypass became a timing boundary')
            continue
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
        if role in ('data','through'):
            bit = 0 if n==CITY_TA else 2 if n==P+'soft_reset[2]' else 1
            points = detail.split(';')
            source = MACHINE+f'g2|write_data[{bit}]'+('~DUPLICATE' if combined and bit==0 else '')
            pins = [source+'|q']
            if opb:
                need(points[0]==source and points[-1]==n and
                     (n!=BASE or not {bypass+'|d',bypass+'|q'}.intersection(points)),
                     'wrong OPB reset data terminals or direct register route')
            if combined:
                need(points[0]==source and points[-1]==n,'wrong retimed reset data terminals')
                if n in COMBINED_FANOUT:
                    via = COMBINED_FANOUT[n]
                    pins += [BASE+'~RTMUX|combout',CITY_ABORT+'|datad',CITY_ABORT+'|combout',via+'|d',via+'|q']
                    pair = (corner,n,kind)
                    need(direct_paths.setdefault(pair,row[4:])==row[4:], 'constrained data route differs')
            elif bit==1 and n!=bypass and not ((road or opb) and n==BASE):
                pins += [bypass+'|d',bypass+'|q']
            if n.startswith(CITY_ABORT+'~'):
                pins.append(CITY_ABORT+('|datae' if combined else '|datad' if road or opb or disc else '|datae'))
            pins.append(n+'|d')
            need(a==source and [p for p in points if p in pins]==pins, 'wrong City SOFTRESET data path')
        label = role+'/'+kind
        minima[label] = min(slack, minima.get(label,slack))
    need(not expected and all(endpoints[n]==sinks[n] for n in endpoints),
         'incomplete City reset timing or endpoint census')
    return {k:str(v) for k,v in minima.items()}


def inspect_city(cmp_path, timing_path, advisory_rows, *, road=False, opb=False, disc=False, combined=False):
    need(sum((road,opb,disc))<=1, 'ambiguous City reset placement')
    carrier = ROAD_CARRIER if road or opb else CITY_CARRIER
    if combined:
        need(not (road or opb or disc), 'ambiguous combined reset selector')
        groups = COMBINED_ADVISORIES
        wiring = (178, '67e166a2523d6458fb73bb97b7bec245f6886636edd00e51622b6eea15cd53c9')
        topology = (53901, '017091c86d5b2db4f8a7014853e848bc4fc95f214e4752e998f46e107b91b6a7')
        count, aborts_expected, async_pins = 13, 0, '2340'
    elif disc:
        groups, wiring, topology = DISC_ADVISORIES, DISC_CMP, DISC_TOPOLOGY
        count, aborts_expected, async_pins = 28, 10, '2688'
    elif opb:
        groups, wiring, topology = OPB_ADVISORIES, OPB_CMP, OPB_TOPOLOGY
        count, aborts_expected, async_pins = 16, 10, '2706'
    elif road:
        groups, wiring, topology = ROAD_ADVISORIES, ROAD_CMP, ROAD_TOPOLOGY
        count, aborts_expected, async_pins = 21, 10, '2707'
    else:
        groups, wiring, topology = CITY_ADVISORIES, CITY_CMP, CITY_TOPOLOGY
        count, aborts_expected, async_pins = 25, 9, '2673'
    need(tuple(map(tuple,advisory_rows)) == groups, 'wrong City reset advisories')
    cmp_rows = table(cmp_path)
    need(inventory('\t'.join(r) for r in cmp_rows)==wiring, 'changed City reset physical connections')
    cells = {r[1]:r[2] for r in cmp_rows if r[0]=='ATOM'}
    modes = defaultdict(dict)
    for tag, atom, *row in cmp_rows:
        if tag=='FFKEY':
            modes[cells[atom]][row[0]] = row[1]
    direct = {CITY_TA,carrier,P+'soft_reset[2]'}
    carriers = {carrier}
    if combined:
        need(cells.pop(next(a for a,n in cells.items() if n==BASE+'~RTMUX'))==BASE+'~RTMUX',
             'missing direct reset LUT')
        carriers = set(COMBINED_FANOUT.values())
        direct = carriers|{CITY_TA,BASE,P+'soft_reset[2]'}
    if road or opb:
        direct.add(BASE)
    receivers = set(cells.values())-direct
    if combined:
        need(set(cells.values())==direct|set(COMBINED_FANOUT) and len(cells)==count,
             'wrong retimed reset inventory')
        links = {(cells[r[1]],r[5]) for r in cmp_rows if r[0]=='SINK' and cells.get(r[1]) in carriers
                 and r[6:]==['FF','D']}
        need(links=={(src,dst) for dst,src in COMBINED_FANOUT.items()}, 'wrong bypass D connections')
    elif road or opb:
        need(len(cells)==count-aborts_expected and len(receivers)==count-aborts_expected-len(direct) and
             all(n.startswith(BASE+'~DUPLICATE') and n.endswith('_dff') for n in receivers),
             'wrong road ISP receiver set')
    else:
        need(len(cells)==count-aborts_expected and len(receivers)==count-aborts_expected-len(direct) and
             (DISC_ISP if disc else CITY_ISP) in receivers and
             all(n.startswith(BASE+'~') for n in receivers), 'wrong City ISP receiver set')
    for n in cells.values():
        need(modes[n]=={'BOOL_FF_IS_BYPASSED':str(int(n in carriers)), 'BOOL_IS_LATCH':'0',
                        'BOOL_IS_TRANSPARENT':'0','BOOL_IS_TBFF':'0',
                        'ENUM_PHYS_MODE':'HIPI' if n in receivers else 'LAB'}, 'wrong City reset primitive')
    # The report includes all endpoint names for each high-fanout warning.
    need(timing_path.is_file() and not timing_path.is_symlink() and timing_path.stat().st_size<=24*1024*1024,
         'missing, linked or oversized City reset report')
    rows = [r.split('\t') for r in timing_path.read_text().splitlines()]
    meta = [r for r in rows if r[0] not in ('path','no_path','endpoint')]
    need(inventory('\t'.join(r) for r in meta)==topology, 'changed City reset register cones')
    nodes = set(meta[0][1:])
    aborts = nodes - set(cells.values())
    need(meta[0]==['inventory',*sorted(nodes)] and meta[1]==['clock',BUS,'10.000','0.000 5.000'] and
         (len(nodes),len(aborts))==(count,aborts_expected) and all(n.startswith(CITY_ABORT+'~') for n in aborts),
         'wrong City abort inventory')
    exact = set(map(tuple,meta))
    sources, sinks = defaultdict(set), defaultdict(set)
    for row in meta:
        if row[0] in ('from','to'):
            (sources if row[0]=='from' else sinks)[row[1]].add(row[2])
    for n in nodes:
        need({('cell',n,'tennm_ff' if n in direct else 'tennm_ff_hipi'), ('capture',n,n+'|d'),
              ('clocks',n,BUS), ('async',n,async_pins,'0')} <= exact, 'wrong City clock, D or async fanout')
    minima = city_paths((r for r in rows if r[0] in ('path','no_path','endpoint')),nodes,sources,sinks,road=road,opb=opb,disc=disc,combined=combined)
    if combined:
        need({n for n in nodes if n in sinks[n]} & {r[0] for r in groups} ==
             {BASE,BASE+'~RTM_Duplicate'}, 'changed reset feedback')
        return {'isp_receivers':[BASE],'abort_receivers':sorted(receivers),'physical_cells':len(cells),
                'timed_paths':(3*(count-len(carriers))+len(receivers))*len(CORNERS)*2,
                'minimum_ns':minima,'async_loads':0}, {r[0]:sinks[r[0]] for r in advisory_rows}
    return {'isp_receivers':sorted(receivers),'abort_receivers':sorted(aborts),'physical_cells':len(cells),
            'timed_paths':(3*count-len(carriers))*len(CORNERS)*2,'minimum_ns':minima,'async_loads':0}, {r[0]:sinks[r[0]] for r in advisory_rows}


def city_geometry(net, sinks, *, road=False):
    return mapped_geometry(net,sinks,ROAD_ADVISORIES if road else CITY_ADVISORIES)


def disc_packed_inputs(net, report, *, combined=False):
    """Match TimeQuest's DSP input register names to the multiplier that owns them."""
    from boards.de25nano.dreamcast.signoff import CITY_RAM_REPORTS, fitter_ram_table
    from boards.de25nano.dreamcast.wet_routes_signoff import DISC_RECORD, COMBINED_RECORD

    need(report.is_file() and not report.is_symlink(), 'missing or linked DSP packing report')
    raw = report.read_bytes()
    need(hashlib.sha256(raw).hexdigest()==CITY_RAM_REPORTS[COMBINED_RECORD if combined else DISC_RECORD][0], 'changed DSP packing report')
    header, rows = fitter_ram_table(raw.decode(),'Fixed Point DSP Register Packing Details')
    need(len(rows)==(118 if combined else 109) and header[5:7]==['AX/CoefSelA','AY/ScanIn'], 'unexpected DSP packing columns')
    by_name = {r[0]:r for r in rows}
    need(len(by_name)==len(rows),'repeated DSP packing row')
    result = {}
    def packed(root, index, mode, operands):
        name = root+f'mult_{index}~DATAOUTA0'
        need(name in by_name and by_name[name][1:3]==[mode,'partially registered'] and
             name in net.where and net.raw[net.where[name]:net.where[name]+10]==b'tennm_mac ',
             'unknown packed multiplier '+name)
        for column,(role,lo,hi,suffix) in enumerate(operands,5):
            pins = [root+role+f'[{i}]'+suffix for i in range(hi,lo-1,-1)]
            # The report can split a bus into ascending and descending ranges.
            # Compare the exact membership including duplicate names.
            expected = pins if suffix else [root+role+f'[{lo}..{hi}]']
            need(sorted(by_name[name][column].split(', '))==sorted(expected),'wrong packed DSP input '+name)
            for pin in pins:
                keys(result,pin,name,'packed DSP register')
    decoder = MACHINE+'renderer.frame|decoder|'
    intensity = ('~_Duplicate','','~_Duplicate0') if combined else ('~_Duplicate0','~_Duplicate','')
    for lane,suffix in enumerate(intensity):
        for index,(color,level) in enumerate((('face_color','vertex_intensity'),('face_offset','offset_intensity'))):
            packed(decoder,2*lane+index,'Independent 18x18',
                   ((color,8*lane,8*lane+7,''),(level,0,8,suffix)))
    gouraud = MACHINE+'renderer.frame|raster|texture_raster.shared_gouraud|'
    for index,suffix in ((4,'~_Duplicate'),(9,'')):
        packed(gouraud,index,'Independent 27x27',(('denominator',0,25,suffix),))
    if combined:
        sampler = MACHINE+'renderer.frame|raster|texture_raster.sampler|'
        def duplicates(name, high, suffix=""):
            return (', '+sampler).join(f'{name}[{i}]~_Duplicate{suffix}' for i in range(high,-1,-1))
        for index, lane, pins in (
                (94,1,('vertical_inverse[0..5]','vertical_row0[8..15]','--',
                       'vertical_row1[8..15]','vertical_fraction[0..4]')),
                (98,2,(duplicates('vertical_fraction',4),'vertical_row1[16..23]','--',
                       duplicates('vertical_inverse',5),'vertical_row0[16..23]')),
                (101,3,(duplicates('vertical_fraction',4,'0'),'vertical_row1[24..31]','--',
                        duplicates('vertical_inverse',5,'0'),'vertical_row0[24..31]'))):
            name = sampler+f'add_{index}~DATAOUTA0'
            need(name in by_name and by_name[name][1:3]==['Sum of two 18x18','partially registered'] and
                 by_name[name][5:10]==[sampler+pin if pin!='--' else pin for pin in pins] and
                 by_name[name][-6]==sampler+f'vertical_sum[{lane}][5..12]' and name in net.where and
                 net.raw[net.where[name]:net.where[name]+10]==b'tennm_mac ', 'changed vertical sampler DSP')
            keys(result,name+'~OUTPUT_REG',name,'packed sampler result')
    return result


def mapped_geometry(net, sinks, advisories, *, packed=None):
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
        if packed and label in packed and label not in net.where:
            return packed[label]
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


class RoadLinks(CityLinks):
    """Fixed pair order shared by TimeQuest and the independent report reader."""
    cpu, gdrom, fifo = CityLinks.cpu, CityLinks.gdrom, CityLinks.fifo
    send = cpu+'bus_state.BUS_SEND~DUPLICATE'
    idle = cpu+'bus_state.BUS_IDLE'
    ready = G+'controller_sync[1]~BLOCK_INPUT_MUX_PASSTHROUGH_X70_Y25_N0_I30_dff'
    owner = MACHINE+'channel0_owner.PVR_DEVICE'
    copy = owner+'~DUPLICATE'
    transfer = MACHINE+'pvr_dma|state.TRANSFER'
    bank = MACHINE+'i2072~1_BLOCK_INPUT_MUX_PASSTHROUGH_X69_Y21_N0_I19_dff'
    snoop = MACHINE+'i2072~1_C4_X67_Y21_N0_I28_dff'
    table = G+'console|pvr_tables|reduce_nor_0~1_BLOCK_INPUT_MUX_PASSTHROUGH_X68_Y21_N0_I51_dff'
    writer = MACHINE+'renderer.framebuffer|write_valid~BLOCK_INPUT_MUX_PASSTHROUGH_X67_Y21_N0_I35_dff'
    local = MACHINE+'renderer.frame|local_x[1][18]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X45_Y23_N0_I13_dff'
    port = MACHINE+'renderer.select_port~DUPLICATE_C4_X67_Y21_N0_I20_dff'
    texture = MACHINE+'renderer.select_texture~C4_X68_Y21_N0_I30_dff'
    sample = gdrom+'aica_trace|live_sample[112]'
    snapshot = gdrom+'c2_snapshot[26]'
    readmux = gdrom+'Select_15~6_BLOCK_INPUT_MUX_PASSTHROUGH_X93_Y38_N0_I77_dff'
    host = gdrom+'host_other_readdata'
    history = gdrom+'boot_history_response'
    profile = gdrom+'profile_response'
    loader = G+'console|hps_boot|rvalid'
    cmd = fifo+'out_payload[38]'
    roles = dict(send=send, owner=owner, copy=copy, bank=bank, snoop=snoop, sample=sample, snapshot=snapshot,
                 readmux=readmux, host=host+'[26]', ready=ready)
    issue = ((send,MACHINE+'c2dma|state.IDLE~DUPLICATE'),(send,MACHINE+'c2dma|state.TRANSFER'),
             (send,owner),(send,copy),(send,transfer))
    # Each entry selects only the named direction and analysis. Some enter
    # the worst-path report at a subset of corners.
    bus = ((bank,snapshot),(bank,local),(snoop,sample),(snoop,local),
           (writer,bank),(writer,snoop),(writer,table),(port,sample),(texture,sample),
           *issue,(ready,CityLinks.vram+'state.DONE~DUPLICATE'))
    analyses = (('from','hold'),('from','setup'))*2 + (('to','hold'),)*3 + (('from','hold'),)*2 + (
        ('to','setup'),)*5 + (('to','hold'),)
    routing = ((idle,MACHINE+'external_memory.sq_request'),(send,MACHINE+'channel0_owner.SORT_DEVICE~DUPLICATE'),
               (send,MACHINE+'sort_dma|state[0]~DUPLICATE'),(send,MACHINE+'sort_dma|state[1]~DUPLICATE'),
               (send,MACHINE+'sort_dma|state[2]~DUPLICATE'))
    pairs = (*bus,*routing,(owner,owner),(owner,copy),(owner,transfer))
    launches = (history,profile,loader,readmux,host+'[26]')
    reads = ((sample,readmux),(snapshot,host+'[26]'),(cmd,history),(cmd,host+'[26]'))


class OpbLinks(RoadLinks):
    # The new placement routes both trace bits straight to host registers.
    # The captured C2 destinations carry the loader's synchronous clear.
    cpu, gdrom, fifo = CityLinks.cpu, CityLinks.gdrom, CityLinks.fifo
    owner, copy, transfer = RoadLinks.owner, RoadLinks.copy, RoadLinks.transfer
    send, host, cmd = RoadLinks.send, RoadLinks.host, RoadLinks.cmd
    sample, snapshot = RoadLinks.sample, RoadLinks.snapshot
    ready = G+'controller_sync[1]'
    table = MACHINE+'i2072~0_BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y21_N0_I23_dff'
    bank = MACHINE+'i2072~1_BLOCK_INPUT_MUX_PASSTHROUGH_X62_Y20_N0_I13_dff'
    snoop = MACHINE+'i2072~1_BLOCK_INPUT_MUX_PASSTHROUGH_X62_Y22_N0_I51_dff'
    third = MACHINE+'i2072~1_BLOCK_INPUT_MUX_PASSTHROUGH_X62_Y22_N0_I76_dff'
    local = MACHINE+'renderer.frame|local_x[1][19]'
    running = G+'console|boot_loader|running'
    row = CityLinks.vram+'row_group[18]'
    pending = G+'console|pvr_tables|pending'
    writer = MACHINE+'renderer.framebuffer|write_address[18]~BLOCK_INPUT_MUX_PASSTHROUGH_X64_Y21_N0_I54_dff'
    destinations = tuple(MACHINE+f'c2dma|destination[{i}]~BLOCK_INPUT_MUX_PASSTHROUGH_X{x}_Y21_N0_I{pin}_dff'
                         for i,(x,pin) in enumerate(((61,12),(61,66),(64,49),(61,70),(63,59),(63,63),
                                                    (64,78),(64,71)),16))
    readmux = host+'[16]'
    roles = dict(send=send, owner=owner, copy=copy, bank=bank, snoop=snoop, table=table, third=third,
                 sample=sample, snapshot=snapshot, readmux=readmux, host=host+'[26]', ready=ready)
    bus = (*zip((running,)*8,destinations),(destinations[2],row),(destinations[7],pending),(table,pending),
           (bank,snapshot),(bank,local),(snoop,sample),(snoop,local),(third,snapshot),(third,local),
           (writer,row),*RoadLinks.issue)
    analyses = (('to','setup'),)*8 + (('from','hold'),)*3 + (('from','hold'),('from','setup'))*3 + (
        ('from','hold'),) + (('to','setup'),)*5
    routing = ((send,MACHINE+'channel0_owner.SORT_DEVICE~DUPLICATE'),
               *zip((send,)*4,(MACHINE+f'sort_dma|state[{i}]' for i in range(4))))
    pairs = (*bus,(owner,owner),(owner,copy),(copy,transfer),*routing)
    launches = (*RoadLinks.launches[:3],readmux,host+'[26]')
    reads = ((sample,readmux),(snapshot,host+'[26]'),(cmd,RoadLinks.history),(cmd,host+'[26]'))


class DiscLinks(RoadLinks):
    """Fixed TimeQuest argument order for the retimed DMA and sampler placement."""
    cpu, snapshot, host = CityLinks.cpu, RoadLinks.snapshot, RoadLinks.host
    ready = G+'controller_sync[1]~DUPLICATE'
    table = MACHINE+'i2078~0_BLOCK_INPUT_MUX_PASSTHROUGH_X64_Y25_N0_I54_dff'
    bank = MACHINE+'i2078~1_BLOCK_INPUT_MUX_PASSTHROUGH_X62_Y25_N0_I46_dff'
    direct = MACHINE+'i2078~1_BLOCK_INPUT_MUX_PASSTHROUGH_X62_Y25_N0_I58_dff'
    snoop = MACHINE+'i2078~1_C4_X64_Y20_N0_I37_dff'
    address = MACHINE+'pvr_mem_address[5]~50_C4_X66_Y21_N0_I3_dff'
    muxes = (table,bank,direct,snoop,address)
    local = MACHINE+'renderer.frame|local_x[1][22]~RTM'
    flush = MACHINE+'renderer.direct_flush'
    lookup = CityLinks.vram+'lookup_issued'
    texture = MACHINE+'renderer.texture_write_word[17]~.comb'
    sampler = MACHINE+'renderer.frame|raster|texture_raster.sampler|'
    active = sampler+'cache|active_address[5]~R6_X55_Y15_N0_I0_dff'
    add = sampler+'add_81~51_BLOCK_INPUT_MUX_PASSTHROUGH_X41_Y19_N0_I29_dff'
    destination = MACHINE+'c2dma|destination[24]~DUPLICATE'
    tables = G+'console|pvr_tables|'
    ram = tables+'entries_rtl_0|auto_generated|altera_syncram_impl1|ram_block2a7~reg0'
    sq = cpu+'mem_addr[24]'
    high, region = sq+'~LRTM', cpu+'mem_addr[27]'
    beat, idle_capture = MACHINE+'c2dma|beat[1]~RTM_8DUPLICATE', MACHINE+'c2dma|state.IDLE~DUPLICATE'
    issue = ((high,beat),(region,beat),(high,idle_capture),(region,idle_capture))
    bus = ((table,local),(bank,local),(bank,snapshot),(direct,local),(direct,flush),(snoop,local),
           (snoop,lookup),(address,local),(address,texture),(active,address),(destination,address),
           (bank,flush),(add,address),(tables+'pending',ram),*issue)
    analyses = (('from','setup'),) + (('from','setup'),('from','hold'))*4 + (
        ('to','setup'),('to','hold'),('from','hold'),('to','setup'),('from','hold')) + (('to','setup'),)*4
    dma = (MACHINE+'channel0_owner.PVR_DEVICE~RTM_2',MACHINE+'channel0_owner.PVR_DEVICE~RTM_3',
           MACHINE+'channel0_owner.SORT_DEVICE',MACHINE+'pvr_dma|beat[2]~RTM_7',
           *(MACHINE+f'sort_dma|state[{i}]'+('~DUPLICATE' if i in (0,3) else '') for i in range(4)))
    routing = ((sq,MACHINE+'external_memory.sq_request'),*zip((high,)*8,dma),*zip((region,)*8,dma))
    pairs = (*bus,*routing)
    history, profile, loader, cmd = RoadLinks.history, RoadLinks.profile, RoadLinks.loader, RoadLinks.cmd
    launches = (history,history+'~DUPLICATE',profile,loader,host+'[26]')
    reads = ((snapshot,host+'[26]'),(cmd,history),(cmd,host+'[26]'))
    roles = dict(table=table,bank=bank,direct=direct,snoop=snoop,address=address,snapshot=snapshot,
                 host=host+'[26]',ready=ready,high=high,region=region,sq=sq)

    @classmethod
    def check_pair(cls, source, sink, kind, points):
        pin = sink+'|d'
        if sink==cls.texture:
            pin = sink+('|ena' if kind=='setup' else '|d')
        if sink==cls.ram:
            pin = sink.removesuffix('~reg0')+('|portbre' if kind=='setup' else '|portawe')
        need(points[-2]==pin, 'wrong disc bus capture pin')
        inputs = {cls.high:'reduce_nor_0~4xsyn|dataa', cls.region:'reduce_nor_0~4|datac',
                  cls.sq:'bus_mux|mem_addr[2]~39xsyn|datab'}
        if source in inputs:
            name = MACHINE+'system_cpu|'+inputs[source]
            need(points[2:4]==[name,name.rsplit('|',1)[0]+'|combout'], 'changed SH-4 address decode')


# Complete sorted inventories, including intermediate pins. Preserve the
# independent direction, clock, cone, corner and slack checks below.
ROAD_REPORTS = {
    'pairs.tsv': (174012, '62388466928e186c2f53a4487c1eb34aee66e6a04df3cdd1e8acaeb4335ef9e1'),
    'readback.tsv': (2757, 'cbb881f14e17ca20b6b135f7d491d00fbe28cdd50384adcd89bd58013c45a716'),
    'reply.tsv': (1144, '3882eec8d55d8e4592b65ceca1ceef78800a53b4d435ccbed1cce6896d4bf47f'),
    'pins.tsv': (576, '09f969e972f64c82043a05e63768e01edd0bd60ba861c5cb4e1748650ea01b2e'),
}


OPB_REPORTS = {
    'pairs.tsv': (272874, 'ad213f283e18a773fb14162c99e8f349f3179821cc35ac91cdf353ef7ffe7956'),
    'pins.tsv': (576, 'd05a4e6b061ddb56e34550daf39b4884ea47edff3840890a7f90419b1c1be1a8'),
    'readback.tsv': (2769, 'f6b87db98dd6a4ac08adacf3a23ac11f57c88deaa57de93d7196e96327ed171d'),
    'reply.tsv': (1136, '16c9c0b3213462ec4801cbd52583301655eabce71af36a3d528af3d1a0ef69ee'),
}


DISC_REPORTS = {
    'pairs.tsv': (183095, '86529f1d6ab286d5aabc8e0f819fe29c91f7c320b7c61af38ca188d07aada406'),
    'pins.tsv': (576, '62c8ec155fcd310243d42f526706bf122e0cc6f273969b725c786625e4447fa2'),
    'readback.tsv': (2498, 'efeb7eb466d26d47d56494a244e5529d26c5d301092ea571686b6f716c80a75b'),
    'reply.tsv': (1416, 'ae8dbaf86afc142f634521c6c1f0cad3a369aa41e7ddad65537866dd1d724ad7'),
}


def road_rows(directory, report, *, opb=False, disc=False):
    path = directory/report
    need(path.is_file() and not path.is_symlink() and path.stat().st_size<=(50 if opb and report=='pairs.tsv' else 40)*1024*1024,
         'missing, linked or unbounded road '+report)
    lines = path.read_text().splitlines()
    need(inventory(lines)==(DISC_REPORTS if disc else OPB_REPORTS if opb else ROAD_REPORTS)[report], 'changed road '+report)
    for line in lines:
        yield line.split('\t')


def road_path(a,z,margin,detail, *, disc=False, combined=False):
    value = Decimal(margin)
    points = detail.split(';')
    q = a.removesuffix('~reg0')+'|portbdataout[0]' if disc and a==DiscLinks.ram else a+'|q'
    need(value.is_finite() and value>=0 and all(points) and points[:2]==[a,q] and points[-1]==z,
         'invalid road margin or path endpoints')
    return points


def road_pairs(rows, pairs, *, opb=False, disc=False, combined=False):
    from itertools import product
    c = DiscLinks if disc else OpbLinks if opb else RoadLinks
    if combined:
        need(not (opb or disc) and pairs==CombinedLinks.pairs_for_fit(), 'unknown combined bus pairs')
        c = CombinedLinks
    nodes = {n for pair in pairs for n in pair}
    if not combined and pairs==c.reads:
        nodes.update(c.launches)
    cpu = {c.send,c.cpu+'peripheral_restart_pending',c.cpu+'bus_state.BUS_IDLE~DUPLICATE'} if combined else {c.sq,c.region,c.high} if disc else {c.send,c.idle}
    clocks = {n:c.cpu_clock if n in cpu else BUS for n in nodes}
    analyses = ('setup','hold')
    expected = set(product(CORNERS,('from','to'),nodes,analyses))
    expected.update(product(CORNERS,('paired',),map(str,range(len(pairs))),analyses))
    cones = {n:{k:set() for k in ('from','to','root')} for n in nodes}
    controls, paths, clock_rows = {}, {}, []
    for tag,*row in rows:
        if tag=='clock':
            clock_rows.append(row)
        elif tag=='no_path' and disc:
            corner,role,index,kind = row
            key = corner,role,index,kind
            need(key in expected and role=='from' and index==c.texture, 'unknown bypass launch')
            expected.remove(key)
        elif tag=='path':
            corner,role,index,kind,a,z,fc,tc,value,detail = row
            key = corner,role,index,kind
            need(key in expected and {fc,tc}<={BUS,c.cpu_clock}, 'unexpected road path or clock')
            expected.remove(key)
            points = road_path(a,z,value,detail,disc=disc,combined=combined)
            if disc:
                need(a!=c.texture, 'bypassed texture carrier launched timing')
            if role=='paired':
                need(pairs[int(index)]==(a,z) and (fc,tc)==(clocks[a],clocks[z]) and
                     z in cones[a]['to'] and a in cones[z]['from'], 'wrong paired road capture')
                if disc:
                    c.check_pair(a,z,kind,points)
                elif combined:
                    need(points[-2]==z+('|ena' if index=='14' and kind=='setup' else '|d'),'wrong combined capture pin')
                    if index in ('23','24'):
                        need(points==[a,a+'|q',z+'|d',z],'controller stage is not a direct D')
                elif not combined and pairs==c.pairs:
                    need(points[-2]==z+'|d','road pair missed D')
                if not combined and a==c.send:
                    need(points[2:4]==[c.cpu+'mem_valid|datad',c.cpu+'mem_valid|combout'],
                         'SH-4 SEND bypassed valid')
            elif role=='from':
                need(a==index and z in cones[a]['to'] and fc==clocks[a], 'road launch escaped its cone')
            else:
                need(z==index and a in cones[z]['from'] and tc==clocks[z], 'road capture escaped its cone')
            paths[key] = (a,z,value,fc,tc)
        else:
            n = row[0]
            need(n in nodes, 'foreign road register')
            if tag in ('cell','clocks','async'):
                keys(controls,(n,tag),row[1:],'road register mode')
            else:
                need(tag in cones[n] and len(row)==(3 if tag=='root' else 2), 'invalid road cone')
                item = '\t'.join(row[1:])
                need(item not in cones[n][tag], 'repeated road neighbor')
                cones[n][tag].add(item)
    need(not expected and clock_rows==[[c.cpu_clock,'5.000','0.000 2.500'],[BUS,'10.000','0.000 5.000']],
         'incomplete road timing or wrong clock waveform')
    for n,cone in cones.items():
        clock = CLOCK_ROOT.replace('~c1cntr_reg','~c0cntr_reg') if clocks[n]==c.cpu_clock else CLOCK_ROOT
        ram = disc and n==c.ram
        types = ('tennm_ram_block',) if ram else ('tennm_ff','tennm_ff_hipi')
        clock_pin = 'clk0' if ram else 'clk'
        need(controls[n,'cell'][0] in types and controls[n,'clocks']==[clocks[n]]
             and controls[n,'async']==['2340' if combined else '2688' if disc else '2706' if opb else '2707','0'] and clock_pin+'\t'+clock in cone['root'] and
             {item.partition('\t')[2] for item in cone['root']}==cone['from'], 'wrong road pins or async loads')
    return paths, cones


def road_bus_paths(paths, crossings, *, opb=False, disc=False):
    c = DiscLinks if disc else OpbLinks if opb else RoadLinks
    matched, routing = [], []
    for a,z in c.bus+c.routing:
        i = c.pairs.index((a,z))
        direction,kind = c.analyses[i] if i<len(c.bus) else ('to','setup')
        target = a if direction=='from' else z
        for corner in CORNERS:
            entry = paths[corner,direction,target,kind]
            if entry[:2]!=(a,z):
                continue
            need(entry==paths[corner,'paired',str(i),kind], 'road directional and paired timing disagree')
            if i<len(c.bus):
                matched.append([corner,target,'-'+direction,kind,*entry])
            else:
                routing.append([corner,a,z,entry[2]])
    need(len(routing)==(36 if disc else 20 if opb else 14) and sorted(routing)==crossings and len(matched)==(51 if disc else 68 if opb else 50) and
         {tuple(row[4:6]) for row in matched}==set(c.bus), 'incomplete road bus or routing timing join')
    return sorted(matched)


def road_reply(rows, pins, cones, *, opb=False, disc=False):
    """Join all five reply launch cones to their FF and RAM capture pins."""
    from itertools import product
    from collections import Counter
    c = DiscLinks if disc else OpbLinks if opb else RoadLinks
    ports = ('portadatain[0]','portawe')
    kinds = ('setup','hold')
    rams = {c.reply+str(i)+'~reg0' for i in range(32)}
    expected = {(corner,str(i),kind,n,z) for i,n in enumerate(c.launches)
                for corner,kind,z in product(CORNERS,kinds,cones[n]['to'])}
    total = 1416 if disc else 1136 if opb else 1144
    if disc:
        need(len(expected)==total and all(rams<=cones[n]['to'] for n in c.launches[:4]) and
             cones[c.host+'[26]']['to']=={c.reply+'26~reg0'}, 'wrong disc reply load inventory')
    else:
        live = {c.reply+'16~reg0'} if opb else {c.host+'[16]~.comb',c.reply+'16~reg0'}
        need(len(expected)==total and all(rams<=cones[n]['to'] for n in c.launches[:3]) and
             cones[c.readmux]['to']==live and
             cones[c.host+'[26]']['to']=={c.reply+'26~reg0'}, 'wrong road reply load inventory')
    worst, links = {}, set()
    for tag,corner,index,kind,a,z,fc,tc,value,detail in rows:
        key = corner,index,kind,a,z
        need(tag=='path' and fc==tc==BUS and key in expected, 'wrong road reply fanout or clock')
        expected.remove(key)
        points = road_path(a,z,value,detail)
        ref,pin = points[-2].rsplit('|',1)
        need(ref==z.removesuffix('~reg0'), 'reply pin belongs to another endpoint')
        if z in rams:
            need(pin==ports[0] or (pin==ports[1] and a==c.loader), 'wrong response RAM input')
            if a==c.loader:
                worst[corner,kind,z] = (pin,Decimal(value),detail)
            if not (disc or opb) and a==c.readmux:
                need(c.host+'[16]~.comb|d' in points, 'sample missed host bypass')
        else:
            need(pin in ('d','ena'), 'unexpected response FF pin')
        driver = points[-3]
        if disc and driver.endswith('~cw_la_lab/lab_lut5outb[2]'):
            need(driver==c.reply.partition('altera_syncram_component')[0]+'i208~0~cw_la_lab/lab_lut5outb[2]' and
                 points[-4]==driver.partition('~cw_la_lab/')[0]+'|combout', 'unexpected disc response LAB route')
            driver = points[-4]
        if opb and driver.endswith('~cw_la_lab/laboutt[2]'):
            need(driver==c.reply.partition('altera_syncram_component')[0]+'i208~0~cw_la_lab/laboutt[2]' and
                 points[-4]==driver.partition('~cw_la_lab/')[0]+'|combout', 'unexpected response LAB route')
            driver = points[-4]
        if '~cw_ml_mlab/' in driver:
            driver = driver.partition('~cw_ml_mlab/')[0]+'|combout'
            need(driver in points, 'missing MLAB driver')
        need(driver.endswith('|combout'), 'non-LUT response driver')
        links.add((z,pin,driver.removesuffix('|combout')))
    need(not expected and set(worst)==set(product(CORNERS,kinds,rams)) and
         Counter(item[0] for item in worst.values())=={ports[0]:211 if disc else 130 if opb else 158,
                                                      ports[1]:45 if disc else 126 if opb else 98},
         'incomplete road reply or changed worst pin')
    selected, timing, minima = set(), {}, {}
    for tag,*row in pins:
        if tag=='pin':
            i,pin,name = row
            need(c.reply+i+'~reg0' in rams and pin in ports and name==c.reply+i+'|'+pin and
                 (i,pin) not in selected, 'unexpected road RAM pin')
            selected.add((i,pin))
            continue
        corner,pin,i,kind,a,z,fc,tc,value,detail = row
        key = corner,kind,z
        need(tag=='path' and (i,pin) in selected and key in worst and a==c.loader and
             z==c.reply+i+'~reg0' and fc==tc==BUS, 'unexpected road pin path')
        points = road_path(a,z,value,detail)
        need(points[-2]==c.reply+i+'|'+pin and points[-3].endswith('|combout'), 'wrong road capture pin')
        links.add((z,pin,points[-3].removesuffix('|combout')))
        keys(timing,(key,pin),(Decimal(value),detail),'FIFO pin timing')
        label = pin+'/'+kind
        minima[label] = min(Decimal(value),minima.get(label,Decimal(value)))
    need(len(selected)==64 and len(timing)==512, 'missing FIFO pin measurements')
    for key,(pin,margin,detail) in worst.items():
        need(timing[key,pin]==(margin,detail) and margin==min(timing[key,p][0] for p in ports),
             'response path and targeted FIFO timing disagree')
    return {'pins':len(timing),'reply_paths':total,'drivers':sorted(map(list,links)),
            'minimum_ns':{k:str(v) for k,v in minima.items()}}


def road_links(directory, routing, *, opb=False):
    c = OpbLinks if opb else RoadLinks

    def rows(name):
        return road_rows(directory,name,opb=opb)

    paths, cones = road_pairs(rows('pairs.tsv'),c.pairs,opb=opb)
    reads, response = road_pairs(rows('readback.tsv'),c.reads,opb=opb)
    sender = c.copy if opb else c.owner
    need(cones[c.owner]['from']==cones[c.copy]['from'] and cones[c.owner]['root']==cones[c.copy]['root']
         and {c.owner,c.copy}<=cones[c.owner]['to'] and c.transfer in cones[sender]['to'],
         'channel owner feedback or input mismatch')
    for n,z in ((c.sample,c.readmux),(c.snapshot,c.host+'[26]')):
        need(cones[n]==response[n] and cones[n]['to']=={z}, 'road trace capture has a foreign user')
    reply = road_reply(rows('reply.tsv'),rows('pins.tsv'),response,opb=opb)
    return {'registers':c.roles,'controller':c.ready,'paths':len(paths),'readback_paths':len(reads),
            'bus':road_bus_paths(paths,routing,opb=opb),'async_loads':0,'reply':reply,
            'roots':{n:sorted(cones[n]['root']) for n in (c.sample,c.snapshot)},
            'owners':{n:{k:list(inventory(cones[n][k])) for k in ('from','to')} for n in (c.owner,c.copy)}}


def disc_links(directory, routing):
    """Join the retimed address decodes, the C2 diagnostic and the reply FIFO."""
    c = DiscLinks
    def rows(name):
        return road_rows(directory,name,disc=True)

    paths, cones = road_pairs(rows('pairs.tsv'),c.pairs,disc=True)
    reads, response = road_pairs(rows('readback.tsv'),c.reads,disc=True)
    need(cones[c.snapshot]==response[c.snapshot] and cones[c.snapshot]['to']=={c.host+'[26]'} and
         not cones[c.texture]['to'], 'disc diagnostic or bypass has a foreign consumer')
    history, copy = c.launches[:2]
    need(response[history]['root']==response[copy]['root'] and
         c.ready in cones[c.lookup]['from'], 'disc response feedback or lookup controller changed')
    reply = road_reply(rows('reply.tsv'),rows('pins.tsv'),response,disc=True)
    controllers = sorted({n for d in cones.values() for n in d['from'] if n.startswith(G+'controller_sync[')})
    return {'registers':c.roles,'controller':c.ready,'controllers':controllers,'paths':len(paths),
            'readback_paths':len(reads),'bus':road_bus_paths(paths,routing,disc=True),
            'async_loads':0,'reply':reply,'roots':{c.snapshot:sorted(cones[c.snapshot]['root'])}}


class CombinedLinks(CityLinks):
    send = CityLinks.cpu+'bus_state.BUS_SEND'
    ready = G+'controller_sync[1]'
    decodes = ()
    banks = tuple(MACHINE+'i2078~1_BLOCK_INPUT_MUX_PASSTHROUGH_X'+n+'_dff' for n in (
        '66_Y22_N0_I25','66_Y22_N0_I45','67_Y21_N0_I57'))

    @classmethod
    def pairs_for_fit(cls):
        from boards.de25nano.dreamcast.wet_area_routes import combined_crossings
        frame = MACHINE+'renderer.frame|'
        holds = (frame+'texture_held~BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y21_N0_I60_dff',
                 frame+'scene_valid~BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y22_N0_I71_dff',
                 MACHINE+'pvr_dma|beat[1]~RTM_8')
        pairs = []
        for bank,hold in zip(cls.banks,holds,strict=True):
            pairs.extend([(bank,frame+'add_5~61_BLOCK_INPUT_MUX_PASSTHROUGH_X27_Y24_N0_I60_dff'),
                          (bank,hold),(MACHINE+'renderer.select_scene~_Duplicate',bank),
                          (MACHINE+'renderer.select_port~_Duplicate_18',bank)])
        pairs.extend([(G+'console|wave_service|audio_muted~0_BLOCK_INPUT_MUX_PASSTHROUGH_X113_Y34_N0_I20_dff',
                       MACHINE+'c2dma|destination[23]~RTM'),
                      (cls.send,MACHINE+'c2dma|state.TRANSFER'),(cls.ready,G+'console|vram|vram_owner')])
        pairs.extend((MACHINE+'system_cpu|dmac|state[3]',bank) for bank in cls.banks)
        pairs.extend(sorted(combined_crossings(cls)))
        pairs.extend((G+'controller_sync[0]',cls.ready+suffix) for suffix in ('','~DUPLICATE'))
        return pairs


def combined_links(directory, crossings):
    path = directory/'pairs.tsv'
    need(path.is_file() and not path.is_symlink() and path.stat().st_size<64*1024*1024, 'invalid combined bus proof')
    lines = path.read_text().splitlines()
    need(inventory(lines)==(180425, 'f60c2990deafa8934f1ecdfdb2e294febe67df4506d1b8310582285272401444'),
         'changed combined pair cones or timing')
    c = CombinedLinks
    pairs = c.pairs_for_fit()
    paths,cones = road_pairs((r.split('\t') for r in lines),pairs,combined=True)
    bus,extra = [],[]
    for i,(a,z) in enumerate(pairs[:23]):
        direction = 'from' if i<12 and i%4<2 else 'to'
        kind = 'hold' if (i<12 and i%2) or i==14 else 'setup'
        target = a if direction=='from' else z
        for corner in CORNERS:
            data = paths[corner,direction,target,kind]
            if data[:2]!=(a,z):
                continue
            need(paths[corner,'paired',str(i),kind]==data,'pair slack differs from worst directional path')
            if i>=18:
                extra.append([corner,a,z,data[2]])
            else:
                bus.append([corner,target,'-'+direction,kind,*data])
    need(len(bus)==60 and {tuple(r[4:6]) for r in bus}==set(pairs[:18]) and
         sorted(extra)==sorted(crossings) and len(extra)==20, 'changed bus or SH-4 path coverage')
    need(cones[G+'controller_sync[0]']['to']=={c.ready,c.ready+'~DUPLICATE'}, 'wrong controller receivers')
    return {'bus':sorted(bus),'paths':len(paths),'async_loads':0,'controller':c.ready,
            'registers':sorted(cones),'pairs':len(pairs)}
