"""One reviewed physical wave fabric-reset replica. No alias or timing waiver."""

from collections import defaultdict
from decimal import Decimal
import hashlib
from pathlib import Path
import re

from boards.de25nano.dreamcast import wet_reset

HERE = Path(__file__).resolve().parent
TCL = HERE / "wet-wave-reset-replica.tcl"
POLICY = "de25-wet-wave-reset-replica-native-v1"
G = "dreamcast_guest|"
W = G + "console|wave_service|"
STAGE = W + "fab_rst[0]"
BASE = W + "fab_rst[1]"
COPY = BASE + "~DUPLICATE"
MEMBERS = {STAGE, BASE, COPY}
FABRIC_RELEASE = G + "fabric_reset|sync_regs[1]"
WAVE_RELEASE = G + "wave_reset|sync_regs[1]"
HOLLY = G + "fabric_pll|machine_pll_outclk1"
REF = "fes_video_inst|video_clock|iopll_0_refclk"
PLL = G + "fabric_pll|machine_pll|tennm_ph2_iopll"
CLOCK_ROOT = PLL + "~c1cntr_reg"
HARD_RESET = W + "hard_reset"
RELATED = {W + "bulk_writes|wlive1", W + "look|requests|wlive1", W + "look|results|rlive1"}
SOURCE = "dreamcast/fes_dreamcast_aica_wave_service.sv"
SOURCE_SHA256 = "5746e76af05aa4e59cc3f9fdc6ce8af70f2b156194cd7fcbcf057f1ee6daf29d"

# Literal a620 topology. Counts are not DRC TMC endpoint counts, and
# TimeQuest terminal lists are not direct CMP Q pin fanout.
CMP_LOADS = {
    STAGE: (2, "99f16a1f9df83730cb673777be1f6d144e289f443b880e6cde7ecd2660e7dc34"),
    BASE: (7, "e886cd126d27f0e74d5d9b34787c1457de546c7012dc5190163ab6a4c44959ce"),
    COPY: (6, "07ee354dc04abec82af3a74d984f7c6580ce480cad58c8fa1e2d942f5d4ef73b"),
}
TQ_LOADS = {
    STAGE: (2, "07873db33fb89b01281e8c48cb88742ae57bf427c0105a7372f375d7f727cab5"),
    BASE: (2118, "ef4267edc223b159a5670841b54cd8c9eb87a716b53f3663d5b31cab260baa28"),
    COPY: (5940, "9afbee716a9511801342a344c3f0d265f07780f51082c4e8607b6abed4e9dc80"),
}
ARCS = {
    (kind, source, pin): (fc, tc)
    for kinds, source, pin, fc, tc in (
        (("setup", "hold"), STAGE, BASE + "|d", HOLLY, HOLLY),
        (("setup", "hold"), STAGE, COPY + "|d", HOLLY, HOLLY),
        (("recovery", "removal"), FABRIC_RELEASE, COPY + "|clrn", HOLLY, HOLLY),
        (("recovery", "removal"), WAVE_RELEASE, COPY + "|clrn", REF, HOLLY),
        *((("setup", "hold"), COPY, sink + "|d", HOLLY, REF) for sink in sorted(RELATED)),
    )
    for kind in kinds
}


def need(ok, what):
    if not ok:
        raise ValueError("wet wave reset replica: " + what)


def contents(path):
    need(path.is_file() and not path.is_symlink(), "missing or linked report " + str(path))
    return path.read_bytes()


def source_bindings(project):
    """Check the staged logical reset contract; caller binds the full fitted DB."""
    file = Path(project) / SOURCE
    digest = hashlib.sha256(contents(file)).hexdigest()
    need(digest == SOURCE_SHA256, "changed staged wave-reset source")
    return {SOURCE: digest}


def load_digest(rows):
    return hashlib.sha256("".join("\t".join(row) + "\n" for row in sorted(rows)).encode()).hexdigest()


def inspect_topology(report):
    """Validate physical pin identity and complete CMP/TQ topology independently."""
    groups = defaultdict(list)
    widths = {
        "CMP": 4, "CMPIN": 11, "QCNT": 4, "CMPQ": 7, "TQ": 2, "PIN": 3,
        "ROOT": 3, "CLOCK": 3, "IN": 2, "OUTCOUNT": 2, "OUT": 3, "ASYNC": 2,
    }
    for line in contents(Path(report)).decode().splitlines():
        category, *row = line.split("\t")
        need(len(row) == widths.get(category, -1) and row[0] in MEMBERS,
             "unknown, malformed, or foreign native topology row")
        groups[category, row[0]].append(tuple(row[1:]))

    def rows(category, register):
        values = groups[category, register]
        need(len(values) == len(set(values)), "duplicate native topology row")
        return set(values)

    def one(category, reg):
        values = rows(category, reg)
        need(len(values) == 1, "wrong native singleton inventory " + category)
        return next(iter(values))

    registers = {reg: one("CMP", reg) for reg in MEMBERS}
    sites = {}
    for reg, (atom, typ, loc) in registers.items():
        need(atom.isdecimal() and typ == "FF" and re.fullmatch(r"FF_X\d+_Y\d+_N\d+", loc),
             "wrong physical FF identity")
        sites[reg] = loc
    need(len({x[0] for x in registers.values()}) == 3 and len(set(sites.values())) == 3,
         "physical FFs alias")

    def pins(reg):
        rs = rows("CMPIN", reg)
        need(len(rs) == 3 and {x[1] for x in rs} == {"CLK", "D", "CLRN"}, "wrong physical FF pin inventory")
        return {x[1]: x for x in rs}

    physical = {reg: pins(reg) for reg in MEMBERS}
    for reg, ps in physical.items():
        clock, data, clear = [ps[x] for x in ("CLK", "D", "CLRN")]
        need(clock[:6] == ("0", "CLK", "", "0", "0", "0") and clock[8:] == (PLL, PLL + "~O_OUT_CLK1"),
             "wrong direct physical CLK driver or polarity")
        need(clear[:6] == ("3", "CLRN", "", "0", "0", "1") and clear[8:] == (HARD_RESET, HARD_RESET),
             "wrong direct physical CLRN driver or polarity")
        need(all(x.isdecimal() for pin in (clock, clear) for x in pin[6:8]),
             "invalid direct physical driver pin identity")
        if reg == STAGE:
            need(data == ("1", "D", "", "0", "1", "0", "", "", "", ""),
                 "changed physical stage-zero D constant")
        else:
            need(data == ("1", "D", "", "0", "0", "0", registers[STAGE][0], "0", STAGE, STAGE),
                 "physical D is not the literal first stage Q")
        for role in ("CLK", "CLRN"):
            need(ps[role] == physical[STAGE][role], "not one common physical " + role + " driver pin")
    need(physical[BASE]["D"] == physical[COPY]["D"], "not one common physical D driver pin")
    drivers = [physical[STAGE][role][6] for role in ("CLK", "CLRN")]
    need(len(set(drivers) | {r[0] for r in registers.values()}) == 5,
         "physical upstream atom identities alias")

    out_counts = {}
    for reg in sorted(MEMBERS):
        cmp = rows("CMPQ", reg)
        count = len(cmp)
        need(one("QCNT", reg) == ("0", "Q", str(count)) and
             all(x[0] == "0" and x[1].isdecimal() and x[2].isdecimal() for x in cmp) and
             len({(x[1], x[2]) for x in cmp}) == count,
             "invalid physical Q pin fanout")
        cmp_names = {x[3:] for x in cmp}
        need((count, load_digest(cmp_names)) == CMP_LOADS[reg] and len(cmp_names) == count,
             "changed complete physical Q pin fanout")
        if reg == STAGE:
            need(cmp == {("0", registers[n][0], "1", n, "FF", "D") for n in (BASE, COPY)},
                 "physical stage-zero Q does not drive both exact D pins")
        need(one("TQ", reg) == ("tennm_ff",) and one("CLOCK", reg) == (HOLLY, "10.000"),
             "changed TimeQuest FF or Holly clock")
        roots = {"clk": {CLOCK_ROOT}, "clrn": {FABRIC_RELEASE, WAVE_RELEASE}}
        if reg != STAGE:
            roots["d"] = {STAGE}
        need(rows("PIN", reg) == {(reg + "|" + pin, pin) for pin in roots},
             "wrong exact TimeQuest FF input pins")
        need(rows("ROOT", reg) == {(reg + "|" + pin, root) for pin, peers in roots.items() for root in peers},
             "changed TimeQuest roots")
        need(rows("IN", reg) == {(x,) for peers in roots.values() for x in peers},
             "changed TimeQuest aggregate fanin")
        outs = rows("OUT", reg)
        need(len({x[0] for x in outs}) == len(outs) and one("OUTCOUNT", reg) == (str(len(outs)),) and
             (len(outs), load_digest(outs)) == TQ_LOADS[reg], "changed complete TimeQuest terminal inventory")
        refs = {x[0] for x in outs if x[1] == REF}
        need(refs == (RELATED if reg == COPY else set()) and all(x[1] in (HOLLY, REF) for x in outs),
             "changed related SDRAM-clock Q terminals")
        need(one("ASYNC", reg) == ("0",), "wave reset stage has unexpected async Q fanout")
        out_counts[reg] = {"physical_q_pins": count, "holly": len(outs) - len(refs), "sdram": len(refs)}
    return {"sites": sites, "q_loads": out_counts}


def report_names():
    return {"native.tsv", "paths.tsv"} | {f"arc-{i:03d}.rpt" for i in range(len(ARCS) * len(wet_reset.CORNERS))}


def inspect(report_dir):
    """Inspect native evidence. The caller must authenticate source, tool, and QDB."""
    out = Path(report_dir)
    need(out.is_dir() and not out.is_symlink() and {x.name for x in out.iterdir()} == report_names(),
         "unexpected report inventory")
    topology = inspect_topology(out / "native.tsv")
    raw = contents(out / "paths.tsv").decode().splitlines()
    need(raw and raw[0] == "corner\tkind\tsource\tpin\tfrom_clock\tto_clock\tslack\tfull_report",
         "bad timing report header")
    rows_seen, files_seen = set(), set()
    minima = defaultdict(list)
    fabric_clear_slack_ns = {}
    sites = dict(topology["sites"])
    for line in raw[1:]:
        row = line.split("\t")
        need(len(row) == 8, "invalid timing row")
        corner, kind, source, pin, fc, tc, slack, file = row
        key = (kind, source, pin)
        need(corner in wet_reset.CORNERS and (corner, key) not in rows_seen and ARCS.get(key) == (fc, tc),
             "missing/duplicate or unrelated timing arc")
        need(file in report_names() - {"native.tsv", "paths.tsv"} and file not in files_seen,
             "unbound or repeated full timing report filename")
        need(re.fullmatch(r"[+]?[0-9]+(?:\.[0-9]+)?", slack), "negative or invalid slack")
        value = Decimal(slack)
        positions = wet_reset.detail(contents(out / file).decode(), kind, source, pin, fc, tc, corner, value)
        for reg, site in zip((source, pin.rsplit("|", 1)[0]), positions, strict=True):
            need(sites.setdefault(reg, site) == site, "full timing report changed exact physical FF site")
        rows_seen.add((corner, key))
        files_seen.add(file)
        minima[kind].append(value)
        if source == FABRIC_RELEASE and pin == COPY + "|clrn":
            fabric_clear_slack_ns[f"{corner}/{kind}"] = str(value)
    need(rows_seen == {(corner, key) for corner in wet_reset.CORNERS for key in ARCS} and
         files_seen | {"native.tsv", "paths.tsv"} == report_names(), "incomplete four-corner physical arc inventory")
    need(len(sites) == len(set(sites.values())) == len(MEMBERS | RELATED | {FABRIC_RELEASE, WAVE_RELEASE}),
         "physical source/sink sites alias or are absent")
    return {"policy": POLICY, **topology, "timed_arcs": len(rows_seen), "minimum_ns": {
        kind: str(min(values)) for kind, values in sorted(minima.items())
    }, "fabric_clear_slack_ns": fabric_clear_slack_ns,
        "clear_pins": [[FABRIC_RELEASE, COPY + "|clrn"], [WAVE_RELEASE, COPY + "|clrn"]]}
