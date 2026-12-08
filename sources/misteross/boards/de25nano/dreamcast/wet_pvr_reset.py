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
POLICY = "de25-wet-pvr-reset-replica-v1"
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
LOADS = {
    BASE: (19, "fb61f67842ffca59fb0a7090178dbf1e18fb9195cb31ffa02e7d6664ed6eb115"),
    REPLICA: (9955, "9c24ce67835304ee1e063e404aa684f167849e350de13720a374d11be2d8f18b"),
}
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
    rule = "TMC-20602"
    counts = re.findall(r"^; TMC-20602 - [^;]+; Low\s*;\s*(\d+)\s*;\s*(\d+)\s*;", drc, re.M)
    need(len(counts) == 1 and counts[0][1] == "0", "ambiguous or waived TMC summary")
    cols, rows = machine_findings.table(drc, rule)
    need(cols and cols[0] == "Register Name" and len(rows) == int(counts[0][0]) and
         len({r[0] for r in rows}) == len(rows) and all(len(r) == len(cols) and not r[-1] for r in rows),
         "changed TMC detail inventory")
    related = [r for r in rows if r[0].startswith(BASE)]
    need(len(related) == 1 and related[0][0] == REPLICA and related[0][2] == str(LOADS[REPLICA][0]), "wanted one exact replica advisory")
    return related[0]


def check_cones(edges, loads=LOADS):
    need(set(edges) == {(n, d) for n in NODES for d in ("from", "to")}, "missing fitted root or load inventory")
    for n in NODES:
        need(edges[n, "from"] == ROOTS | {CLOCK}, "changed aggregate word-decode or reset roots")
        fanout = edges[n, "to"]
        digest = hashlib.sha256(("\n".join(sorted(fanout)) + "\n").encode()).hexdigest()
        need((len(fanout), digest) == loads[n], "changed complete fitted load inventory")
        need(all(p.startswith(G + "console|") for p in fanout), "non-console reset consumer")


def number(text):
    need(re.fullmatch(r"[+]?[0-9]+\.[0-9]+", text) is not None, "negative or invalid slack")
    return Decimal(text)


def inspect(report, loads=LOADS):
    sha(report)
    clocks, cells, roots, edges, asyncs, timing = [], {}, defaultdict(set), defaultdict(set), {}, {}
    for line in report.read_text().splitlines():
        category, *row = line.split("\t")
        if category == "clock":
            clocks.append(row)
        elif category == "cell" and len(row) == 2:
            n, atom = row
            need(n in NODES and n not in cells and atom == "tennm_ff_hipi", "unexpected fitted reset atom")
            cells[n] = atom
        elif category == "root" and len(row) == 3:
            n, port, p = row
            need(n in NODES and port in ("clk", "d") and p and p not in roots[n, port], "unexpected fitted input pin root")
            roots[n, port].add(p)
        elif category in ("from", "to") and len(row) == 2:
            n, p = row
            need(n in NODES and p and p not in edges[n, category], "unexpected fitted root/load")
            edges[n, category].add(p)
        elif category == "async" and len(row) == 3:
            n, count, hits = row
            need(n in NODES and n not in asyncs and count.isdecimal() and int(count) > 0 and hits == "0",
                 "unproved or nonempty async consumer inventory")
            asyncs[n] = int(count)
        elif category == "path" and len(row) == 10:
            c, role, n, k, s, t, fc, tc, slack, path = row
            key = c, role, n, k
            need(c in CORNERS and role in ("from", "to", "data") and n in NODES and k in ("setup", "hold")
                 and fc == tc == BUS and key not in timing, "unexpected physical timing key or launch/latch clock")
            points = path.split(";")
            need(len(points) >= 4 and points[:2] == [s, s + "|q"] and points[-1] == t and
                 points[-2] in {f"{t}|{pin}" for pin in ("d", "sclr", "ena", "sload")}, "path lacks physical Q/synchronous sink")
            if role == "data":
                need(s == DATA and t == n and points[-2] == n+"|d", "SOFTRESET bit-one write path not to physical D")
            elif role == "from":
                need(s == n and t in edges[n, "to"], "outgoing timing leaves the reviewed fanout")
            else:
                need(t == n and s in ROOTS, "incoming timing leaves the reviewed reset/write roots")
            timing[key] = number(slack)
        else:
            raise ValueError("wet PVR reset: unexpected report line (including async load): " + category)
    need(clocks == [[BUS, "10.000", "0.000 5.000"]], "wrong exact fitted clock/waveform")
    need(set(cells) == set(asyncs) == NODES and len(set(asyncs.values())) == 1, "missing fitted atoms or async census")
    need(roots == {(n, p): expect for n in NODES for p, expect in (("clk", {CLOCK}), ("d", ROOTS))},
         "different physical clock/data roots on original and replica")
    check_cones(edges, loads)
    expected = {(c, r, n, k) for c in CORNERS for r in ("from", "to", "data") for n in NODES for k in ("setup", "hold")}
    need(set(timing) == expected, "missing corner, direction or bit-one D timing")
    need(all(timing[c,"to",n,k] <= timing[c,"data",n,k]
             for c in CORNERS for n in NODES for k in ("setup", "hold")), "D timing contradicts worst incoming timing")
    return {"role": REPLICA, "timing_rows": len(timing), "async_candidate_pins": asyncs[BASE],
            "minima_ns": {k: str(min(v for key, v in timing.items() if key[-1] == k)) for k in ("setup","hold")}}


def _inputs(directory, tool):
    project = directory / "combined/hps/project"
    native = project / DRC
    source_hashes = {leaf: sha(project / "dreamcast" / (leaf+".sv")) for leaf in SOURCES}
    need(source_hashes == SOURCES, "changed staged SOFTRESET source contract")
    return {"tool": sha(tool), "collector": sha(HERE/"wet-pvr-reset.tcl"), "verifier": sha(Path(__file__)),
            "drc": sha(native), "sources": source_hashes}, advisory(native.read_text())


def _command(tool, copy, out):
    return [str(tool), "-t", str(HERE/"wet-pvr-reset.tcl"), str(copy/"combined/hps/project"), str(out), REPLICA]


def _report(output):
    reports = output/"reports"
    need(reports.is_dir() and not reports.is_symlink() and {x.name for x in reports.iterdir()} == {"proof.tsv"},
         "unexpected physical report inventory")
    return reports/"proof.tsv"


def collect(directory, project_copy, output, tool, bindings):
    """The callback authenticates the canonical fitted DB and staged inputs."""
    directory, project_copy, output, tool = map(Path,(directory,project_copy,output,tool))
    fit = bindings(directory)
    need(isinstance(fit,dict) and bool(fit) and directory.resolve()!=project_copy.resolve() and
         bindings(project_copy)==fit, "exact fitted copy authentication failed")
    inputs, raw = _inputs(directory,tool)
    need(_inputs(project_copy,tool)==(inputs,raw), "fitted copy disagrees with source/DRC inputs")
    output.mkdir()
    cmd = _command(tool, project_copy, output/"reports")
    with (output/"native.log").open("xb") as log:
        subprocess.run(cmd,stdout=log,stderr=subprocess.STDOUT,check=True,timeout=600)
    report = _report(output)
    digest = sha(report)
    inspect(report)
    need(sha(report)==digest and _inputs(directory,tool)==(inputs,raw) and bindings(directory)==fit,
         "fitted SOFTRESET evidence changed while collecting")
    receipt = {"policy": POLICY, "inputs": inputs, "bindings": fit, "command":cmd, "report_sha256":digest}
    (output/"receipt.json").write_text(json.dumps(receipt,sort_keys=True,indent=2)+"\n")


def verify(directory, project_copy, output, tool, bindings):
    directory, project_copy, output, tool = map(Path,(directory,project_copy,output,tool))
    fit = bindings(directory)
    need(isinstance(fit,dict) and bool(fit), "missing authenticated fitted binding")
    inputs, raw = _inputs(directory,tool)
    report = _report(output)
    receipt = output/"receipt.json"
    rec_digest = sha(receipt)
    digest = sha(report)
    actual = {"policy":POLICY, "inputs":inputs, "bindings":fit,
              "command":_command(tool, project_copy, output/"reports"), "report_sha256":digest}
    need(json.loads(receipt.read_bytes())==actual, "SOFTRESET receipt changed")
    result = inspect(report)
    need(sha(report)==digest and sha(receipt)==rec_digest and _inputs(directory,tool)==(inputs,raw)
         and bindings(directory)==fit, "fitted SOFTRESET evidence changed while verifying")
    return {"policy":POLICY, "receipt_sha256":rec_digest, "advisory":raw, **result}
