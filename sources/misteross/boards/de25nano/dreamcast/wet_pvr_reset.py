"""One exact wet-fit ISP SOFTRESET advisory, separate from the stock alias."""
from collections import defaultdict
from decimal import Decimal
import hashlib
import json
from pathlib import Path
import re
import subprocess

from boards.de25nano.scanout import machine_findings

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
DRC = "output_files/golden_top.tq.drc.signoff.rpt"


def need(ok, what):
    if not ok:
        raise ValueError("wet PVR reset: " + what)


def sha(path):
    need(path.is_file() and not path.is_symlink(), "missing/linked " + str(path))
    return hashlib.sha256(path.read_bytes()).hexdigest()


def advisory(drc):
    """Return one reviewed advisory, or None after checking the whole rule."""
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
    if not related:
        return None
    need(len(related) == 1 and
         (tuple(related[0][:3]) == A620_BASE_DRC or (related[0][0], related[0][2]) in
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


def _inputs(directory, tool):
    project = directory / "combined/hps/project"
    native = project / DRC
    source_hashes = {leaf: sha(project / "dreamcast" / (leaf+".sv")) for leaf in SOURCES}
    need(source_hashes == SOURCES, "changed staged SOFTRESET source contract")
    need(native.is_file() and not native.is_symlink(), "missing/linked " + str(native))
    data = native.read_bytes()
    return {"tool": sha(tool), "collector": sha(HERE/"wet-pvr-reset.tcl"), "verifier": sha(Path(__file__)),
            "drc": hashlib.sha256(data).hexdigest(), "sources": source_hashes}, advisory(data.decode())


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
    inputs, raw = _inputs(directory,tool)
    need(_inputs(project_copy,tool)==(inputs,raw), "fitted copy disagrees with source/DRC inputs")
    return fit, inputs, raw


def collect(directory, project_copy, output, tool, bindings):
    """The callback authenticates the canonical fitted DB and staged inputs."""
    directory, project_copy, output, tool = map(Path,(directory,project_copy,output,tool))
    selected = _bound_inputs(directory,project_copy,tool,bindings)
    fit, inputs, raw = selected
    output.mkdir()
    if raw is None:
        receipt = _absence_receipt(fit, inputs)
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
