"""Exact c2cc folded PVR SOFTRESET physical evidence, not a functional proof."""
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
