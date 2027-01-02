"""Exact wet-fit ISP SOFTRESET evidence, separate from the stock aliases."""
from collections import defaultdict
from decimal import Decimal
import hashlib
import json
from pathlib import Path
import re
import shutil
import subprocess

from boards.de25nano.scanout import machine_findings
from boards.de25nano.dreamcast.wet_routes_signoff import opb_fit
from scripts import quartus_tools  # noqa: F401 - install the launch guard for the caller's Quartus lease
from scripts.run_share import share_query_tree

HERE = Path(__file__).resolve().parent
POLICY = "de25-wet-pvr-reset-native-v3"
G = "dreamcast_guest|"
P = G + "console|machine|pvr_display|"
BASE = P + "soft_reset[1]"
REPLICA = BASE + "~DUPLICATE"
NODES = {BASE, REPLICA}
BUS = G + "fabric_pll|machine_pll_outclk1"
CLOCK = G + "fabric_pll|machine_pll|tennm_ph2_iopll~c1cntr_reg"
DATA = P + "write_data[1]"
CORNERS = {"Slow fix4 100C Model", "Slow fix4 0C Model", "Slow fix4a 0C Model", "Fast fix4 0C Model"}
ROOTS = {G + "calibration_sync[1]", G + "controller_sync[1]", G + "console|boot_loader|running",
         G + "fabric_reset|sync_regs[1]", DATA, P + "write_pending"} | {
    P + f"write_slot[{bit}]" + ("~DUPLICATE" if bit == 3 else "") for bit in range(8)
}
# Exact per-fit profiles, never choose by a generic atom/alias suffix.
CONTROLS = {G + "calibration_sync[1]", G + "controller_sync[1]", G + "console|boot_loader|running",
            G + "fabric_reset|sync_regs[1]"}
ORIGINAL_D = CONTROLS | {DATA}
ORIGINAL_ENA = CONTROLS | {P + "write_pending~DUPLICATE"} | {
    P + f"write_slot[{bit}]" + ("~DUPLICATE" if bit == 4 else "") for bit in range(8)
}
ORIGINAL_LOADS = {
    BASE: (10183, "0e7b795290d1ebd5acdd3cba4d3de4f21fb6a435e5423a065cb3c64f0881e48c"),
}
REPLICA_LOADS = {
    BASE: (19, "fb61f67842ffca59fb0a7090178dbf1e18fb9195cb31ffa02e7d6664ed6eb115"),
    REPLICA: (9955, "9c24ce67835304ee1e063e404aa684f167849e350de13720a374d11be2d8f18b"),
}
# a620's literal base FF has the original D roots but no ENA-input copies.
# Keep its independently observed site and complete terminal census separate.
A620_BASE_DRC = (BASE, "(68, 22)", "10033")
A620_BASE_ENA = CONTROLS | {P + "write_pending"} | {P + f"write_slot[{bit}]" for bit in range(8)}
A620_BASE_LOADS = {
    BASE: (10033, "f08f9809c3419f4927c260c0f9866fbc7bea3948a9430ef557e09a3aabdd53a4"),
}
LOCAL = tuple(G + "console|" + group + "|" for group in ("machine", "gdrom", "vram", "pvr_tables"))
TMC_COLUMNS = ["Register Name", "Register Location", "Number of Endpoints", "Endpoint Centroid",
               "Average Distance of Endpoints to Centroid", "Total Distance of Endpoints to Centroid (Tension)", "Waived"]
# Staged sources from 7e80's actual wet project. Never substituted for stock pins.
SOURCES = {
    "fes_dreamcast_pvr_display": "81e8315b375fa8212b91fc8c2c0452aad628ecb9f1dbcbb2ff9df5b585b9ab26",
    "fes_sh4_bram_system": "05eaaf0ef7b69d0249b60d96573b75779745526c9e0e90fb95f6120069e0a306",
    "fes_holly_frame": "a86313c2b741b6e34403e128d1b4521fc83a39c51c403baf93e6abfb5a09db85",
    "fes_holly_region": "c07b17093077c0db8d7e04c698ad933c25ba4ff3d81713b9fa5d9f49917592a3",
    "fes_holly_framebuffer": "fa5e1f42ef70e21cc917643310c1d74badb48e46fecded75acfa430a5da866f2",
    "fes_dreamcast_root_bus": "e51a98e348497be4ea75fa2fff1eb5cfd2455e2b2a590c662cc802b8a4d1330f",
    "fes_de25_dreamcast_system": "e010f63d828421da2d154b39923634ae83af6634cad5c5920a064fdfe3cd03f2",
}
# The 6d renderer changes the frame and region sequencers together. These
# sources have a reviewed no-advisory fit, never an affirmative alias proof.
CLEAN_RENDERER = {
    "fes_holly_frame": "56654538a0c69f73de49c2a5d62dc0015643bcbd2940151ff5f48fca5de95a6d",
    "fes_holly_region": "7405b11ac805ff6f8cbb91000125ce32e6c43fb3ae5a097c50416f3db216b4d6",
}
CITY_SOURCES = SOURCES | {
    "fes_dreamcast_pvr_display": "de8dfe21f5f99c908127c628ecdf4946240c43eddae78bae2ae1c68b0a1b762f",
    "fes_sh4_bram_system": "a98ca8a731107d5ab9bac16917aeaeee72c5ced52058cdb9ac31917cc826c719",
    "fes_holly_frame": "9e20965fe50bb34d7e068792ef7bf788ff892ba631ca9107a3235ccce02b73b7",
    "fes_holly_region": "d7a652d40787991bc2fb43955608f79eef32072770bb16306f2bdfcd9afa0bba",
    "fes_holly_framebuffer": "42dd6216733d531d76fed2bb2c62b40ed02d9fd7ce64daf5fc51d3d5db4d0002",
    "fes_de25_dreamcast_system": "bb9df0eb7b71efaefe6cb52086ce5574a1795908fc15f78c09fa0b01002d6487",
}
ROAD_TRACE_SOURCES = {
    'fes_dreamcast_aica_trace.sv': '71edb7ef12265c19a1e17c0ac7980c737c0f829fe7842d1d5214c2732981fe2f',
    'fes_dreamcast_c2dma.sv': 'dfb1dfc8dab93850d2901b2b92bf7d4c7d2d55324d903d425dbbfb616ce4ef55',
    'fes_dreamcast_g2.sv': 'fcc7a2e41d894138e8cc5127cba35f188be04ab086e93bda386e61ba008f494e',
    'fes_dreamcast_gdrom.sv': 'e66bbd426e4b47b2a1d9f340c26531f299cdad2ccdcd408fcd62f2578e0910cf',
    'fes_dreamcast_hps_boot.sv': 'c32b8b250c6708311048e3cd76784d6b7045ad5917cb47cd46992b910f984dda',
    'fes_dreamcast_pvr_dma.sv': 'ac304f605127c7bb117b4c41b868df9226c5e25899dcff257c1219288ae2ab7f',
    'fes_sh4.sv': '1d3b9038f43d85f2e593e682648287be18d177cbda617e3db99c82efd32b2e49',
    'fes_sh7091_dmac.sv': 'b382babc66e7a13c0a5ff83e2292dfc22e6e8655f3615745ddc05110d0a1e3ed',
}
# The packed framebuffer and palette bus change the reset fanout again.
# Only an exact source set with a fresh, clean native SOFTRESET result can
# use this path. No fitted load inventory is transferable to these sources.
DISC_RENDERER = {
    "fes_holly_frame": "9e20965fe50bb34d7e068792ef7bf788ff892ba631ca9107a3235ccce02b73b7",
    "fes_holly_region": "d7a652d40787991bc2fb43955608f79eef32072770bb16306f2bdfcd9afa0bba",
    "fes_holly_framebuffer": "42dd6216733d531d76fed2bb2c62b40ed02d9fd7ce64daf5fc51d3d5db4d0002",
    "fes_sh4_bram_system": "a98ca8a731107d5ab9bac16917aeaeee72c5ced52058cdb9ac31917cc826c719",
}
DRC = "output_files/golden_top.tq.drc.signoff.rpt"
PROJECT = Path("combined/hps/project")
FOLDED_EDA_VO = Path("simulation/questa/golden_top.vo")
FOLDED_REPORT_NAMES = ("physical.tsv", "proof.tsv")


def folded(row):
    # There is no suffix-only fallback into the folded proof.
    if row is None:
        return False
    from boards.de25nano.dreamcast.wet_pvr_folded_physical import ADVISORY

    return tuple(row) == ADVISORY


def need(ok, what):
    if not ok:
        raise ValueError("wet PVR reset: " + what)


def sha(path):
    need(path.is_file() and not path.is_symlink(), "missing/linked " + str(path))
    return hashlib.sha256(path.read_bytes()).hexdigest()


# The two large TimeQuest censuses may exceed ten minutes on the
# second Pro builder. Keep the report sets and the enclosing job cap.
ROAD_QUERY_SECONDS = 1500


def road_fit(fit):
    from boards.de25nano.dreamcast.wet_routes_signoff import city_record, ROAD_RECORD
    return city_record(fit)==ROAD_RECORD


def disc_fit(fit):
    from boards.de25nano.dreamcast.wet_routes_signoff import city_record, DISC_RECORD
    return city_record(fit)==DISC_RECORD


def combined_fit(fit):
    from boards.de25nano.dreamcast.wet_routes_signoff import combined_fit as selected
    return selected(fit)


def city_pair(rows, *, road=False, disc=False, combined=False):
    if combined:
        from boards.de25nano.dreamcast.wet_pvr_folded_physical import COMBINED_ADVISORIES
        return not (road or disc) and rows==[list(r) for r in COMBINED_ADVISORIES]
    from boards.de25nano.dreamcast.wet_pvr_folded_physical import CITY_ADVISORIES, ROAD_ADVISORIES
    if disc:
        from boards.de25nano.dreamcast.wet_pvr_folded_physical import DISC_ADVISORIES
        return not road and rows==[list(r) for r in DISC_ADVISORIES]
    return rows == [list(r) for r in (ROAD_ADVISORIES if road else CITY_ADVISORIES)]


def opb_groups(rows):
    from boards.de25nano.dreamcast.wet_pvr_folded_physical import OPB_ADVISORIES
    return rows == [list(r) for r in OPB_ADVISORIES]


def advisory(drc, *, city=False, road=False, opb=False, disc=False, combined=False):
    """Require the full reviewed advisory set for the selected layout."""
    need(not combined or (city and not (road or opb or disc)), "ambiguous combined profile")
    need(not road or city, "road profile requires City bindings")
    need(not disc or (city and not (road or opb)), "disc profile requires its own City bindings")
    rule = "TMC-20602"
    counts = re.findall(r"^; TMC-20602 - [^;]+; Low\s*;\s*(\d+)\s*;\s*(\d+)\s*;", drc, re.M)
    need(len(counts) == 1 and counts[0][1] == "0", "ambiguous or waived TMC summary")
    cols, rows = machine_findings.table(drc, rule)
    need(cols == TMC_COLUMNS and len(rows) == int(counts[0][0]) and
         all(len(r) == len(cols) and r[0] and not r[-1] and
             all(re.fullmatch(r"\(\d+, \d+\)", r[i]) for i in (1, 3)) and
             all(re.fullmatch(r"[0-9]+", r[i]) for i in (2, 4, 5)) and int(r[2]) > 0
             for r in rows) and len({r[0] for r in rows}) == len(rows),
         "changed TMC detail inventory")
    # A renamed, case-changed, other-bit or decorated PVR soft reset is
    # not proof of absence. Only the exact affirmative profiles may pass.
    related = [r for r in rows if re.search(r"pvr[_ -]?display.*soft[_ -]?reset", r[0], re.I)]
    if opb:
        need(not city and opb_groups(related), "missing or changed OPB reset groups")
        return related
    if city:
        need(city_pair(related,road=road,disc=disc,combined=combined), "missing or changed City advisory pair")
        return related
    if not related:
        return None
    need(len(related) == 1 and
         (folded(related[0]) or tuple(related[0][:3]) == A620_BASE_DRC or (related[0][0], related[0][2]) in
          {(BASE, str(ORIGINAL_LOADS[BASE][0])), (REPLICA, str(REPLICA_LOADS[REPLICA][0]))}),
         "unexpected exact fitted PVR advisory name or endpoint count")
    return related[0]


def profile(advisory_row):
    if tuple(advisory_row[:3]) == A620_BASE_DRC:
        return A620_BASE_LOADS, "tennm_ff", {"clk": {CLOCK}, "d": ORIGINAL_D, "ena": A620_BASE_ENA}
    if advisory_row[0] == BASE:
        return ORIGINAL_LOADS, "tennm_ff", {"clk": {CLOCK}, "d": ORIGINAL_D, "ena": ORIGINAL_ENA}
    need(advisory_row[0] == REPLICA, "unrecognized fitted SOFTRESET advisory")
    return REPLICA_LOADS, "tennm_ff_hipi", {"clk": {CLOCK}, "d": ROOTS}


def check_cones(edges, nodes, advisory_row, loads, pin_roots):
    need(nodes == set(loads) and advisory_row[0] in nodes, "advisory does not name expected fitted reset inventory")
    need(set(edges) == {(n, d) for n in nodes for d in ("from", "to")}, "missing fitted root or load inventory")
    aggregate = set().union(*pin_roots.values())
    counts, digests = {}, {}
    for n in nodes:
        need(edges[n, "from"] == aggregate, "changed aggregate word-decode or reset roots")
        fanout = edges[n, "to"]
        need(fanout and all(p.startswith(LOCAL) for p in fanout), "unexpected fitted reset consumer hierarchy")
        counts[n] = len(fanout)
        digests[n] = hashlib.sha256(("\n".join(sorted(fanout)) + "\n").encode()).hexdigest()
    need(counts[advisory_row[0]] == int(advisory_row[2]), "full fitted load census disagrees with native advisory")
    need(all((counts[n], digests[n]) == loads[n] for n in nodes), "changed complete fitted load inventory")
    return counts, digests


def number(text):
    need(re.fullmatch(r"[+]?[0-9]+\.[0-9]+", text) is not None, "negative or invalid slack")
    return Decimal(text)


def inspect(report, advisory_row):
    sha(report)
    clocks, cells, roots, edges, asyncs, timing = [], {}, defaultdict(set), defaultdict(set), {}, {}
    raw = report.read_text().splitlines()
    need(bool(raw),"empty fitted reset report")
    header = raw.pop(0).split("\t")
    need(header in (["inventory", BASE], ["inventory", BASE, REPLICA]),
         "missing base, or unexpected literal fitted replica inventory")
    nodes = set(header[1:])
    loads, atom_type, pin_roots = profile(advisory_row)
    need(nodes == set(loads), "advisory does not name expected fitted reset inventory")
    data_roots = set().union(*(peers for pin, peers in pin_roots.items() if pin != "clk"))
    for line in raw:
        category, *row = line.split("\t")
        if category == "clock":
            clocks.append(row)
        elif category == "cell" and len(row) == 2:
            n, atom = row
            need(n in nodes and n not in cells and atom == atom_type, "unexpected fitted reset atom")
            cells[n] = atom
        elif category == "root" and len(row) == 3:
            n, port, p = row
            need(n in nodes and port in pin_roots and p and p not in roots[n, port], "unexpected fitted input pin root")
            roots[n, port].add(p)
        elif category in ("from", "to") and len(row) == 2:
            n, p = row
            need(n in nodes and p and p not in edges[n, category], "unexpected fitted root/load")
            edges[n, category].add(p)
        elif category == "async" and len(row) == 3:
            n, count, hits = row
            need(n in nodes and n not in asyncs and count.isdecimal() and int(count) > 0 and hits == "0",
                 "unproved or nonempty async consumer inventory")
            asyncs[n] = int(count)
        elif category == "path" and len(row) == 10:
            c, role, n, k, s, t, fc, tc, slack, path = row
            key = c, role, n, k
            need(c in CORNERS and role in ("from", "to", "data") and n in nodes and k in ("setup", "hold")
                 and fc == tc == BUS and key not in timing, "unexpected physical timing key or launch/latch clock")
            points = path.split(";")
            need(len(points) >= 3 and points[:2] == [s, s + "|q"], "path lacks physical source Q")
            if role == "data":
                need(s == DATA and t in (n,n+"|d") and
                     (points[-2:]==[n+"|d",n] or (t==n+"|d" and points[-1]==t)),
                     "SOFTRESET bit-one write path not to physical D")
            else:
                need(len(points) >= 4 and points[-1] == t and
                     points[-2] in {f"{t}|{pin}" for pin in ("d", "sclr", "ena", "sload")},
                     "path lacks physical synchronous sink")
                if role == "from":
                    need(s == n and t in edges[n, "to"], "outgoing timing leaves the reviewed fanout")
                else:
                    need(t == n and s in data_roots, "incoming timing leaves the reviewed reset/write roots")
            timing[key] = number(slack)
        else:
            raise ValueError("wet PVR reset: unexpected report line (including async load): " + category)
    need(clocks == [[BUS, "10.000", "0.000 5.000"]], "wrong exact fitted clock/waveform")
    need(set(cells) == set(asyncs) == nodes and len(set(asyncs.values())) == 1, "missing fitted atoms or async census")
    need(roots == {(n, p): expect for n in nodes for p, expect in pin_roots.items()},
         "different physical clock/data roots on original and replica")
    counts,digests=check_cones(edges, nodes, advisory_row, loads, pin_roots)
    expected = {(c, r, n, k) for c in CORNERS for r in ("from", "to", "data") for n in nodes for k in ("setup", "hold")}
    need(set(timing) == expected, "missing corner, direction or bit-one D timing")
    if tuple(advisory_row[:3]) == A620_BASE_DRC:
        need(all(value > 0 for value in timing.values()), "nonpositive timing in a620 fitted SOFTRESET layout")
    need(all(timing[c,"to",n,k] <= timing[c,"data",n,k]
             for c in CORNERS for n in nodes for k in ("setup", "hold")), "D timing contradicts worst incoming timing")
    return {"role": advisory_row[0], "loads": counts, "load_inventory_sha256": digests, "timing_rows": len(timing), "async_candidate_pins": asyncs[BASE],
            "minima_ns": {k: str(min(v for key, v in timing.items() if key[-1] == k)) for k in ("setup","hold")}}


def _inputs(directory, tool, *, city=False, road=False, opb=False, disc=False, combined=False):
    project = directory / PROJECT
    native = project / DRC
    source_hashes = {leaf: sha(project / "dreamcast" / (leaf+".sv")) for leaf in SOURCES}
    need(native.is_file() and not native.is_symlink(), "missing/linked " + str(native))
    data = native.read_bytes()
    raw = advisory(data.decode(), city=city, road=road, opb=opb, disc=disc,combined=combined)
    if city or opb:
        sources = CITY_SOURCES
        if combined:
            from boards.de25nano.dreamcast.holly_city import HPS_ONLY_SYSTEM_SHA256
            sources = sources | {'fes_de25_dreamcast_system':HPS_ONLY_SYSTEM_SHA256}
        need(source_hashes == sources, "changed City staged SOFTRESET source contract")
    else:
        need(source_hashes == SOURCES or (raw is None and source_hashes in (SOURCES | CLEAN_RENDERER, SOURCES | DISC_RENDERER)),
             "changed staged SOFTRESET source contract")
    inputs = {"tool": sha(tool), "collector": sha(HERE/"wet-pvr-reset.tcl"), "verifier": sha(Path(__file__)),
              "drc": hashlib.sha256(data).hexdigest(), "sources": source_hashes}
    if city or opb or folded(raw):
        eda, atoms, primitives = _folded_tools(tool)
        inputs["folded"] = {key: sha(path) for key, path in {
            "collector": HERE/"wet-pvr-folded.tcl", "physical": HERE/"wet_pvr_folded_physical.py",
            "function": HERE/"wet_pvr_folded_function.py", "startup": HERE/"wet_pvr_folded_startup.py",
            "eda": eda, "vendor_atoms": atoms, "vendor_primitives": primitives,
        }.items()}
        if city or opb:
            from boards.de25nano.dreamcast.wet_area_routes import CITY_TENSION_SOURCES
            expected = CITY_TENSION_SOURCES | (ROAD_TRACE_SOURCES if road or opb or disc else {})
            compiled = {name:sha(project/'dreamcast'/name) for name in expected}
            need(compiled==expected, "changed City bus register sources")
            inputs["route_sources"] = compiled
            inputs["folded"]["routes"] = sha(HERE/"wet_area_routes.py")
            inputs["folded"]["netlist"] = sha(HERE/"wet_area_netlist.py")
            inputs["folded"]["signoff"] = sha(HERE/"signoff.py")
    return inputs, raw


def _command(tool, copy, out):
    return [str(tool), "-t", str(HERE/"wet-pvr-reset.tcl"), str(copy/"combined/hps/project"), str(out)]


def _report(output):
    reports = output/"reports"
    need(reports.is_dir() and not reports.is_symlink() and {x.name for x in reports.iterdir()} == {"proof.tsv"},
         "unexpected physical report inventory")
    return reports/"proof.tsv"


def _absence_receipt(fit, inputs):
    # The fitted rule grants no SOFTRESET advisory. This is not a physical
    # claim about the topology of an unqueried register.
    return {"policy": POLICY, "inputs": inputs, "bindings": fit,
            "advisory": None, "command": None, "report_sha256": None}


def _bound_inputs(directory, project_copy, tool, bindings):
    fit = bindings(directory)
    need(isinstance(fit,dict) and bool(fit) and directory.resolve()!=project_copy.resolve() and
         bindings(project_copy)==fit, "exact fitted copy authentication failed")
    from boards.de25nano.dreamcast.wet_routes_signoff import city_fit
    city, road, opb, disc = city_fit(fit), road_fit(fit), opb_fit(fit), disc_fit(fit)
    combined = combined_fit(fit)
    city = city or combined
    inputs, raw = _inputs(directory,tool,city=city,road=road,opb=opb,disc=disc,combined=combined)
    need(_inputs(project_copy,tool,city=city,road=road,opb=opb,disc=disc,combined=combined)==(inputs,raw), "fitted copy disagrees with source/DRC inputs")
    return fit, inputs, raw


def _folded_tools(tool):
    from boards.de25nano.dreamcast.signoff import ControllerFunctionalProof as model

    install = tool.parent.parent.parent
    return (tool.with_name('quartus_eda').resolve(strict=True),
            install/model.ATOMS_REL, install/model.PRIMS_REL)


def _folded_commands(tool, project_copy, output, *, city=False, road=False, opb=False, disc=False, combined=False):
    from boards.de25nano.dreamcast.signoff import fitted_eda_command

    sta = [str(tool), '-t', str(HERE/'wet-pvr-folded.tcl'), str(project_copy/PROJECT), str(output/'reports')]
    if city or opb:
        from boards.de25nano.dreamcast.wet_area_routes import city_advisories
        selected = city_advisories((project_copy/PROJECT/DRC).read_text(),road=road,opb=opb,disc=disc,combined=combined)
        sta.extend(["combined" if combined else "disc" if disc else "opb" if opb else "road" if road else "city", *sorted(row[0] for row in selected)])
        if combined:
            from boards.de25nano.dreamcast.wet_pvr_folded_physical import CombinedLinks
            sta.extend(n for pair in CombinedLinks.pairs_for_fit() for n in pair)
        elif road or opb or disc:
            from boards.de25nano.dreamcast.wet_pvr_folded_physical import OpbLinks, RoadLinks, DiscLinks
            c = DiscLinks if disc else OpbLinks if opb else RoadLinks
            sta.extend(n for pair in c.pairs+c.reads for n in pair)
            sta.extend(c.launches)
    return sta, fitted_eda_command(tool)


def _folded_receipt(directory, project_copy, output, tool, selected, *, has_receipt):
    from boards.de25nano.dreamcast import signoff, wet_pvr_folded_function, wet_pvr_folded_physical, wet_pvr_folded_startup

    fit, inputs, raw = selected
    combined = combined_fit(fit)
    city = signoff.wet_routes_signoff.city_fit(fit) or combined
    road = road_fit(fit)
    opb = opb_fit(fit)
    disc = disc_fit(fit)
    need(opb_groups(raw) if opb else city_pair(raw,road=road,disc=disc,combined=combined) if city else folded(raw), "not the exact folded SOFTRESET advisory")
    expected = {'reports', 'native.log', 'eda-inputs', 'eda.log', 'build-inputs.json'}
    if has_receipt:
        expected.add('receipt.json')
    need(output.is_dir() and not output.is_symlink() and {p.name for p in output.iterdir()} == expected,
         "unexpected folded SOFTRESET evidence inventory")
    names = set(FOLDED_REPORT_NAMES)
    if city or opb:
        names.add('routes.tsv')
        names.update({'pairs.tsv'} if combined else wet_pvr_folded_physical.DISC_REPORTS if disc else
                     wet_pvr_folded_physical.OPB_REPORTS if opb else
                     wet_pvr_folded_physical.ROAD_REPORTS if road else {'links.tsv'})
    reports = output/'reports'
    need(reports.is_dir() and not reports.is_symlink() and
         {p.name for p in reports.iterdir()} == names, "unexpected folded physical report inventory")
    eda = output/'eda-inputs'
    need(eda.is_dir() and not eda.is_symlink(), "missing or linked folded EDA copy")
    original_record = sha(directory.parent/'build-inputs.json')
    need(sha(output/'build-inputs.json') == original_record, "folded EDA build record differs from selected fit")
    diagnostics = signoff.controller_eda_binding(directory, eda)
    vo = eda/PROJECT/FOLDED_EDA_VO
    need(vo.is_file() and not vo.is_symlink() and vo.resolve() == vo.absolute(), "missing or linked fitted SOFTRESET export")
    _, atoms, primitives = _folded_tools(tool)

    def report_hashes():
        return {name: sha(reports/name) for name in names}

    def export_hash():
        with vo.open('rb') as stream:
            return hashlib.file_digest(stream, 'sha256').hexdigest()

    evidence = report_hashes()
    export = export_hash()
    logs = {name: sha(output/name) for name in ('native.log', 'eda.log')}
    if city or opb:
        from boards.de25nano.dreamcast.wet_area_routes import city_advisories, city_route_report
        physical, sinks = wet_pvr_folded_physical.inspect_city(reports/'physical.tsv',reports/'proof.tsv',raw,
                                                               road=road,opb=opb,disc=disc,combined=combined)
        groups = city_advisories((directory/PROJECT/DRC).read_text(),road=road,opb=opb,disc=disc,combined=combined)
        physical['routes'],edges = city_route_report(reports/'routes.tsv',groups,road=road,opb=opb,disc=disc,combined=combined)
        if combined:
            physical['connections'] = wet_pvr_folded_physical.combined_links(reports,physical['routes']['crossings'])
        elif disc:
            physical['connections'] = wet_pvr_folded_physical.disc_links(reports,physical['routes']['crossings'])
        elif road or opb:
            physical['connections'] = wet_pvr_folded_physical.road_links(reports,physical['routes']['crossings'],opb=opb)
        else:
            physical['connections'] = wet_pvr_folded_physical.city_links(reports/'links.tsv')
        function = wet_pvr_folded_function.inspect_city(
            vo,atoms,primitives,physical,sinks,groups,edges,road=road,opb=opb,disc=disc,combined=combined,
            fitter=directory/PROJECT/'output_files/golden_top.fit.rpt' if disc or combined else None)
        expected = ((72,8,0,8) if combined else (55,7,8,3) if disc else (48,15,8,2) if opb else (47,11,9,8) if road else (60,17,7,8))
        need(set(function['placement'])==set(physical['routes']['endpoints']) and
             function['routes']==dict(zip(('registers','g2_receivers','snoop_replicas','sq_inputs'),expected)),
             'City placement, clock and physical route reviews disagree')
        logic = function['connections']
        roles = physical['connections']['registers']
        if combined:
            c = wet_pvr_folded_physical.CombinedLinks
            paired = {reg for pair in c.pairs_for_fit() for reg in pair}
            # Every bank participates in both paired and common timing.
            need(logic['decodes']==list(c.decodes) and logic['banks']==list(c.banks) and
                 set(roles)==paired and len(roles)==23 and
                 set(c.decodes+c.banks)<=paired,
                 'combined mux logic and physical paths disagree')
        elif road or opb or disc:
            need(roles==logic['registers'] and logic['reply_bits']==32 and logic['trace_index_bits']==8,
                 'road trace logic and timing disagree')
        else:
            need(roles['send']==logic['send'] and roles['cmd']==logic['command'] and roles['sample']==logic['sample'] and
                 roles['readmux']==logic['readmux'] and [roles['bank'],roles['snoop']]==logic['bank_copies'] and
                 logic['reply_bit']==11, 'City connection equations differ from the physical links')
        startup = wet_pvr_folded_startup.inspect(directory/PROJECT,vo,city=True,road=road,opb=opb,disc=disc,combined=combined)
    else:
        physical = wet_pvr_folded_physical.inspect(reports/'physical.tsv', reports/'proof.tsv', raw)
        function = wet_pvr_folded_function.inspect(vo, atoms, primitives)
        startup = wet_pvr_folded_startup.inspect(directory/PROJECT, vo)
        need(function.get('vo_sha256') == startup.get('export_vo_sha256') == export and
             physical.get('active_atoms') == sorted([BASE, *function['alias_instances']]),
             "folded SOFTRESET physical, Boolean and startup inventories disagree")
    if city or opb:
        need(function['vo_sha256']==startup['export_vo_sha256']==export and
             all(physical[k]==function[k] for k in ('isp_receivers','abort_receivers')) and
             set(function['geometry'])==set(sinks), 'City reset proof families disagree')
    need(function.get('requires_startup_reset_edge') is True and startup.get('reset_edge_before_observation') is True,
         "folded SOFTRESET function was not joined to an exact reset-before-release proof")
    need(report_hashes() == evidence and export_hash() == export and
         logs == {name: sha(output/name) for name in logs} and
         sha(output/'build-inputs.json') == original_record and
         signoff.controller_eda_binding(directory, eda) == diagnostics,
         "folded SOFTRESET fitted evidence changed during verification")
    sta_argv, eda_argv = _folded_commands(tool, project_copy, output, city=city, road=road, opb=opb, disc=disc,combined=combined)
    return {"policy": POLICY, "inputs": inputs, "bindings": fit, "advisory": raw,
            "command": sta_argv, "eda_command": eda_argv, "eda_diagnostics": diagnostics,
            "logs_sha256": logs, "reports_sha256": evidence, "vo_sha256": export,
            "proof": {"physical": physical, "function": function, "startup": startup}}


def _collect_folded(directory, project_copy, output, tool, bindings, selected):
    fit, _, _ = selected
    eda = output/'eda-inputs'
    share_query_tree(directory, eda)
    shutil.copyfile(directory.parent/'build-inputs.json', output/'build-inputs.json')
    need(bindings(eda) == fit, "folded SOFTRESET EDA copy differs from selected fit")
    from boards.de25nano.dreamcast.wet_routes_signoff import city_fit
    road = road_fit(fit)
    sta_argv, eda_argv = _folded_commands(tool, project_copy, output, city=city_fit(fit) or combined_fit(fit), road=road,
                                         opb=opb_fit(fit), disc=disc_fit(fit),combined=combined_fit(fit))
    for command, logname, workdir in ((sta_argv, 'native.log', None), (eda_argv, 'eda.log', eda/PROJECT)):
        with (output/logname).open('xb') as log:
            subprocess.run(command, cwd=workdir, stdout=log, stderr=subprocess.STDOUT, check=True,
                           timeout=ROAD_QUERY_SECONDS if (road or opb_fit(fit) or disc_fit(fit) or combined_fit(fit)) and logname=='native.log' else 600)
    return _folded_receipt(directory, project_copy, output, tool, selected, has_receipt=False)


def collect(directory, project_copy, output, tool, bindings):
    """The callback authenticates the canonical fitted DB and staged inputs."""
    directory, project_copy, output, tool = map(Path,(directory,project_copy,output,tool))
    selected = _bound_inputs(directory,project_copy,tool,bindings)
    fit, inputs, raw = selected
    output.mkdir()
    if raw is None:
        receipt = _absence_receipt(fit, inputs)
    elif opb_fit(fit) or folded(raw) or city_pair(raw,road=road_fit(fit),disc=disc_fit(fit),combined=combined_fit(fit)):
        receipt = _collect_folded(directory, project_copy, output, tool, bindings, selected)
    else:
        cmd = _command(tool, project_copy, output/"reports")
        with (output/"native.log").open("xb") as log:
            subprocess.run(cmd,stdout=log,stderr=subprocess.STDOUT,check=True,timeout=600)
        report = _report(output)
        digest = sha(report)
        inspect(report, raw)
        need(sha(report)==digest, "fitted SOFTRESET report changed")
        receipt = {"policy": POLICY, "inputs": inputs, "bindings": fit, "command":cmd, "report_sha256":digest}
    need(_bound_inputs(directory,project_copy,tool,bindings)==selected,
         "fitted SOFTRESET evidence changed while collecting")
    with (output/"receipt.json").open("x") as stream:
        stream.write(json.dumps(receipt,sort_keys=True,indent=2)+"\n")


def verify(directory, project_copy, output, tool, bindings):
    directory, project_copy, output, tool = map(Path,(directory,project_copy,output,tool))
    selected = _bound_inputs(directory,project_copy,tool,bindings)
    fit, inputs, raw = selected
    receipt = output/"receipt.json"
    rec_digest = sha(receipt)
    if raw is None:
        need(output.is_dir() and not output.is_symlink() and
             {p.name for p in output.iterdir()} == {"receipt.json"}, "unexpected no-advisory evidence inventory")
        need(json.loads(receipt.read_bytes())==_absence_receipt(fit,inputs), "SOFTRESET receipt changed")
        need(sha(receipt)==rec_digest and _bound_inputs(directory,project_copy,tool,bindings)==selected,
             "fitted SOFTRESET absence changed while verifying")
        return {"policy": POLICY, "receipt_sha256": rec_digest, "advisory": None, "role": None}
    if opb_fit(fit) or folded(raw) or city_pair(raw,road=road_fit(fit),disc=disc_fit(fit),combined=combined_fit(fit)):
        actual = _folded_receipt(directory, project_copy, output, tool, selected, has_receipt=True)
        need(json.loads(receipt.read_bytes()) == actual and sha(receipt) == rec_digest and
             _bound_inputs(directory, project_copy, tool, bindings) == selected, "folded SOFTRESET receipt changed")
        if opb_fit(fit) or city_pair(raw,road=road_fit(fit),disc=disc_fit(fit),combined=combined_fit(fit)):
            return {"policy": POLICY, "receipt_sha256": rec_digest, "advisory": raw,
                    "roles": [row[0] for row in raw], "folded_layout": actual['proof']}
        return {"policy": POLICY, "receipt_sha256": rec_digest, "advisory": raw, "role": raw[0],
                "folded_layout": actual['proof']}
    report = _report(output)
    digest = sha(report)
    actual = {"policy":POLICY, "inputs":inputs, "bindings":fit,
              "command":_command(tool, project_copy, output/"reports"), "report_sha256":digest}
    need(json.loads(receipt.read_bytes())==actual, "SOFTRESET receipt changed")
    result = inspect(report, raw)
    need(sha(report)==digest and sha(receipt)==rec_digest and
         _bound_inputs(directory,project_copy,tool,bindings)==selected,
         "fitted SOFTRESET evidence changed while verifying")
    return {"policy":POLICY, "receipt_sha256":rec_digest, "advisory":raw, **result}

# One pictured synchronous capture gate on the wet framebuffer writer. The
# exact CMP cut below was checked against the final fitted Verilog, including
# the writer-enable and port-done LUTs over all 4,096 cut input combinations.
# Write validity is reset separately, so a held address need not initialize.
WRITER_POLICY = "de25-wet-pvr-writer-reset-native-v1"
WRITER_STEM = G + "console|machine|renderer.framebuffer|write_address"
WRITER_SOURCE = G + "fabric_reset|sync_regs[1]"
WRITER_ALIASES = {11: "~DUPLICATE", 13: "~BLOCK_INPUT_MUX_PASSTHROUGH_X69_Y17_N0_I18_dff",
                  22: "~BLOCK_INPUT_MUX_PASSTHROUGH_X69_Y17_N0_I40_dff"}
WRITER_TARGETS = {str(i): f"{WRITER_STEM}[{i}]" + WRITER_ALIASES.get(i, "") for i in range(9, 23)}
WRITER_VIA = {WRITER_TARGETS[str(i)]: f"{WRITER_STEM}[{i}]~.comb" for i in (13, 22)}
WRITER_REPORTS = {"physical.tsv", "endpoints.tsv", "directed.tsv"} | {
    f"writer-reset-arc-{i:03d}.rpt" for i in range(112)
}
WRITER_PHYSICAL = "0c5b628184e12dcbcbe4051329f9e30bf9ddc3c63d26f5814188d5b2803603b3"
WRITER_TERMINALS = "3d40feacb43694799f321d0ca5564ee86c3a67cff5ef5d16689332726256fce5"
WRITER_HOST_SOURCES = {
    "boards/de25nano/dreamcast/build.py": "ebe2f305ce1c5edb14b5feb85521ddeb2dbb823df7edf019a7150c3f12df9577",
    "cores/fes-common/rtl/holly/fes_holly_framebuffer.sv": SOURCES["fes_holly_framebuffer"],
    "cores/fes-common/rtl/sh4/fes_sh4_bram_system.sv": SOURCES["fes_sh4_bram_system"],
    "cores/fes-common/rtl/sh4/fes_dreamcast_peripheral_bus.sv": "8862071f4d4d0065f6ce3ed63d62a14c1cfe3295b0d3046bf943b1b01507e130",
}


def writer_selection(pvr_rows, *, wet):
    """Select precisely the newly observed directed setup peers, or none."""
    if not wet:
        return set()
    result = set()
    raw = set()
    for row in pvr_rows:
        need(len(row) == 9, "malformed writer-selection timing row")
        c, dst, direction, k, src, sink, _, _, _ = row
        if not (dst.startswith(WRITER_STEM + "[") and direction == "-to" and src == WRITER_SOURCE):
            continue
        key = c, dst, direction, k
        need(key not in raw and dst == sink, "duplicate/detached writer selection")
        raw.add(key)
    if raw:
        result = {(c, n, "-to", "setup") for c in CORNERS for n in WRITER_TARGETS.values()}
        need(raw == result, "unreviewed framebuffer writer reset shape")
    return result


def writer_input_bindings(directory, tool):
    project = directory / "combined/hps/project"
    selected = json.loads((directory.parent / "build-inputs.json").read_bytes())["source_inputs"]
    need(all(selected.get(n) == h for n, h in WRITER_HOST_SOURCES.items()), "changed writer source contract")
    sources = {"dreamcast/" + key.rsplit("/", 1)[1]: h for key, h in WRITER_HOST_SOURCES.items() if key.endswith(".sv")}
    sources["dreamcast/fes_de25_dreamcast_system.sv"] = SOURCES["fes_de25_dreamcast_system"]
    need(all(sha(project / key) == value for key, value in sources.items()), "changed compiled writer capture or reset wiring")
    return {"build_record": sha(directory.parent / "build-inputs.json"), "tool": sha(tool),
            "verifier": sha(Path(__file__)), "collector": sha(HERE / "wet-pvr-reset.tcl"),
            "staged_sources": sources, "drc": sha(project / DRC)}


def fitted_digest(rows):
    return hashlib.sha256("".join("\t".join(row) + "\n" for row in sorted(rows)).encode()).hexdigest()


def writer_physical_digest(path):
    widths = {"ATOM": 6, "FFKEY": 4, "INPUT": 12, "OUTPUT": 7, "SINK": 8}
    rows = [line.split("\t") for line in path.read_text().splitlines()]
    need(all(len(r) == widths.get(r[0], -1) for r in rows), "malformed writer CMP row")
    atoms = {r[1]: r[2] for r in rows if r[0] == "ATOM"}
    need(len(atoms) == len(set(atoms.values())) == sum(r[0] == "ATOM" for r in rows) == 37 and
         all(a.isdecimal() for a in atoms), "unknown or duplicate writer physical atom")
    hits = dict(atoms)
    normalized = []
    for r in rows:
        kind, atom = r[:2]
        need(atom in atoms, "unknown writer physical atom ID")
        body = r[2:]
        if kind == "ATOM":
            need(body[0] == atoms[atom], "changed writer physical role")
        elif kind == "INPUT":
            peer, peer_name = r[5], r[7]
            if peer.isdecimal():
                need(hits.setdefault(peer, peer_name) == peer_name and bool(peer_name),
                     "inconsistent writer input driver")
            body = r[2:5] + r[6:]
        elif kind == "SINK":
            peer, peer_name = r[3], r[5]
            need(peer.isdecimal() and hits.setdefault(peer, peer_name) == peer_name and bool(peer_name),
                 "inconsistent writer output load")
            body = r[2:3] + r[4:]
        normalized.append((kind, atoms[atom], *body))
    need(len(set(normalized)) == len(normalized), "duplicate writer CMP evidence")
    return fitted_digest(normalized)


def inspect_writer(directory):
    directory = Path(directory)
    need(directory.is_dir() and not directory.is_symlink() and {p.name for p in directory.iterdir()} == WRITER_REPORTS,
         "unexpected writer proof inventory")
    for name in WRITER_REPORTS:
        path = directory / name
        need(path.is_file() and not path.is_symlink(), "missing/linked writer evidence")
    need(writer_physical_digest(directory / "physical.tsv") == WRITER_PHYSICAL,
         "changed physical writer capture-enable/data cone")
    endpoints = [tuple(row.split("\t")) for row in (directory / "endpoints.tsv").read_text().splitlines()]
    need(len(endpoints) == len(set(endpoints)) == 3132 and fitted_digest(endpoints) == WRITER_TERMINALS,
         "changed writer TimeQuest clock, roots or input terminals")
    rows = defaultdict(list)
    widths = {"COUNT": 7, "PATH": 16, "POINT": 4}
    for line in (directory / "directed.tsv").read_text().splitlines():
        category, *row = line.split("\t")
        need(len(row) == widths.get(category, -1), "changed writer timing evidence")
        rows[category].append(tuple(row))
    need(rows.keys() == widths.keys() and all(len(r) == len(set(r)) for r in rows.values()),
         "missing/duplicate writer evidence")
    points = defaultdict(dict)
    for f, i, node, kind in rows["POINT"]:
        need(i.isdecimal() and int(i) not in points[f], "duplicate writer arrival point")
        points[f][int(i)] = (node, kind)
    seen, counts, files, minima = set(), set(), set(), {}
    for c, bit, k, src, dst, pin, fc, tc, slack, launch, latch, arrival, required, mc, exception, file in rows["PATH"]:
        key = c, bit, k
        need(key not in seen and c in CORNERS and bit in WRITER_TARGETS and k in {"setup", "hold"} and
             dst == WRITER_TARGETS[bit] and src == WRITER_SOURCE and fc == tc == BUS, "wrong directed writer timing identity")
        carrier = WRITER_VIA.get(dst)
        need(pin == dst + ("|d" if carrier else "|ena") and mc == "1 1 0 0" and
             exception == "No SDC Exception on Path" and Decimal(latch) - Decimal(launch) == (10 if k == "setup" else 0)
             and re.fullmatch(r"[+]?[0-9]+(?:\.[0-9]+)?", slack or ""), "changed writer capture pin or timing relationship")
        need(file in WRITER_REPORTS and file.endswith(".rpt") and file not in files, "unbound writer timing report")
        value = Decimal(slack)
        seq = [x for _, x in sorted(points[file].items())]
        chain = [(src + "|q", "utco"), (WRITER_STEM + "[28]~0|combout", "cell")]
        if carrier:
            chain += [(carrier + "|ena", "ic"), (carrier + "|q", "cell")]
        chain += [(pin, "ic")]
        need(all(p in seq for p in chain) and [seq.index(p) for p in chain] == sorted(seq.index(p) for p in chain) and
             sum(t == "utco" for _, t in seq) == 1, "writer timing did not traverse its actual capture enable")
        text = (directory / file).read_text()
        matches = list(re.finditer(r"^Path #1: " + k.capitalize() +
                                   r" slack is ([+-]?[0-9]+(?:\.[0-9]+)?)[ \t]*$", text, re.M))
        need(len(matches) == 1 and Decimal(matches[0][1]) == value and
             len(re.findall(r"^Report Timing: Found 1 " + k + r" paths? \(0 violated\)\.", text, re.M)) == 1,
             "wrong writer detailed path count or slack")
        header = text[matches[0].end():].split("\n; Statistics", 1)[0]
        for field, expected in (("From Node", src), ("To Node", dst), ("Launch Clock", fc), ("Latch Clock", tc),
                                ("Worst-Case Operating Conditions", c), ("SDC Exception", exception),
                                ("Data Arrival Time", arrival), ("Data Required Time", required), ("Slack", slack)):
            values = re.findall(r"^;\s*" + re.escape(field) + r"\s*;\s*([^;\n]+?)\s*;", header, re.M)
            need(values == [expected], "writer detailed timing disagreement: " + field)
        seen.add(key)
        files.add(file)
        minima[k] = min(minima.get(k, value), value)
        counts.add((c, bit, dst, pin, k, "1", file))
    need(seen == {(c, i, k) for c in CORNERS for i in WRITER_TARGETS for k in ("setup", "hold")} and
         counts == set(rows["COUNT"]) and set(points) == files and len(files) == 112, "incomplete writer four-corner grid")
    return {"policy": WRITER_POLICY, "targets": sorted(WRITER_TARGETS.values()), "paths": len(seen),
            "minimum_ns": {key: str(value) for key, value in minima.items()}}
