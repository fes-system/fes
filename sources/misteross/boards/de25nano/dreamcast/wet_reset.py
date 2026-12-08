"""Fitted wet Dreamcast audio/wave reset topology and timing sidecar."""

import csv
import hashlib
import json
import re
import subprocess
from collections import defaultdict
from decimal import Decimal
from pathlib import Path
CORNERS={"Slow fix4 100C Model","Slow fix4 0C Model","Slow fix4a 0C Model","Fast fix4 0C Model"}
H="dreamcast_guest|fabric_pll|machine_pll_outclk1"
R="fes_video_inst|video_clock|iopll_0_refclk"
A="dreamcast_guest|guest_audio"
M=A+"|audio_clock|iopll_0_outclk0"
V="dreamcast_guest|wave_reset|sync_regs"
W="dreamcast_guest|console|wave_service"
def must(flag,reason):
    if not flag: raise ValueError(reason)
def num(s):
    must(bool(re.fullmatch(r"[+-]?[0-9]+(?:\.[0-9]+)?",s)),f"bad numeric value {s!r}")
    n=Decimal(s)
    must(n>=0,f"negative slack {n}")
    return n
def detail(t,kind,source,pin,fclk,tclk,corner,slack):
    must(len(re.findall(r"^Report Timing: Found 1 "+kind+r" paths? \(0 violated\)\.",t,re.M))==1,"wrong detailed path/violation count")
    one=re.search(r"^Path #1: "+kind.capitalize()+r" slack is ([+\-\d.]+)\s*$",t,re.M)
    must(one is not None and num(one[1])==slack,"wrong detailed path headline slack")
    head=t[one.end():].split("; Statistics",1)[0]
    def field(name):
        x=re.findall(r"^;\s*"+re.escape(name)+r"\s*;\s*([^;\n]+?)\s*;",head,re.M)
        must(len(x)==1,f"missing or duplicate summary field {name}")
        return x[0]
    must(field("From Node")==source and field("To Node") in (pin,pin.rsplit("|",1)[0]),"wrong exact source/sink")
    falling=(kind in ("recovery","removal") and source==A+"|lock_sync" and
             pin in {A+"|pin_i2s|clrn",A+"|pin_lrclk|clrn"})
    must(field("Launch Clock")==fclk and field("Latch Clock")==tclk+(" (INVERTED)" if falling else ""),
         "wrong exact clock names/edge polarity")
    if falling:
        must(fclk==tclk==M,"unexpected serializer clock")
        # From native clocks.tsv, separately pinned below. Match the exact
        # edge modulo MCLK period rather than discarding the inversion flag.
        period=Decimal("81.379")
        for label,target in (("launch edge time",Decimal("0")),("latch edge time",Decimal("40.689"))):
            values=re.findall(r"^;\s*([+\-]?[\d.]+)\s*;[^\n]*?;\s*"+label+r"\s*;",t,re.M)
            must(len(values)==1,f"missing/ambiguous native {label}")
            delta=(Decimal(values[0])-target)%period
            must(min(abs(delta),abs(abs(delta)-period))<Decimal("0.02"),f"wrong physical {label} phase")
    must(field("Worst-Case Operating Conditions")==corner and num(field("Slack"))==slack,"wrong detailed corner/slack")
    must(field("SDC Exception")=="No SDC Exception on Path","unexpected exception on required reset path")
    start=t.find("; Data Arrival Path",one.end())
    stop=t.find("; Data Required Path",start)
    must(one.end()<=start<stop,"missing full path arrival and required sections")
    arrival=[]
    for line in t[start:stop].splitlines():
        if line.startswith(";"):
            cols=[v.strip() for v in line.strip().strip(";").split(";")]
            if len(cols)==8: arrival.append(cols)
    def loc(node):
        matches=[row[5] for row in arrival if row[6:]==["ALM Register",node]]
        must(len(matches)==1 and bool(re.fullmatch(r"FF_X\d+_Y\d+_N\d+",matches[0])),f"missing/ambiguous physical ALM pin: {node}")
        return matches[0]
    return (loc(source+"|q"),loc(pin))
def rows(path):
    must(path.is_file() and not path.is_symlink(),f"missing or linked artifact {path}")
    return list(csv.reader(path.read_text().splitlines(),delimiter="\t"))
def inspect(out):
    """Check report semantics only. This does not admit a fitted artifact."""
    out = Path(out)
    must(out.is_dir() and not out.is_symlink() and {p.name for p in out.iterdir()} == REPORTS,
         "unexpected wet reset evidence inventory")
    expected={}
    data=((A+"|lock_source[0]",A+"|lock_source[1]",H),
          (A+"|lock_meta",A+"|lock_sync",M),(V+"[0]",V+"[1]",R))
    for src,dst,c in data:
        for k in ("setup","hold"):expected[k,src,dst,"d"]=(c,c)
    clear=[(V+"[1]",W+"|"+f"{leaf}_rst[{index}]",R,c) for leaf,c in (("fab",H),("sd",R)) for index in (0,1)]
    clear += [(A+"|lock_sync",A+"|"+leaf,M,M) for leaf in ("pin_i2s","pin_lrclk")]
    for src,dst,fc,tc in clear:
        for k in ("recovery","removal"):expected[k,src,dst,"clear"]=(fc,tc)
    got=set()
    minima=defaultdict(list)
    files=set()
    locations={}
    table=rows(out/"paths.tsv")
    must(table.pop(0)==["corner","kind","source","pin","from_clock","to_clock","slack","full_report"],"bad timing rows header")
    for corner,kind,s,p,fc,tc,slack,report in table:
        dst,suffix=p.rsplit("|",1)
        must(suffix in ("d","clrn","aclr"),"bad endpoint pin")
        key=(kind,s,dst,"d" if suffix=="d" else "clear")
        must(corner in CORNERS and (corner,key) not in got and expected.get(key)==(fc,tc),"unexpected timing row")
        must(re.fullmatch(r"arc-\d{3}\.rpt",report) and report not in files,"unexpected full report filename")
        full=out/report
        must(full.is_file() and not full.is_symlink(),"missing/linked full timing report")
        pair=detail(full.read_text(),kind,s,p,fc,tc,corner,num(slack))
        must(locations.setdefault((s,p),pair)==pair,"fitted Q/D/clear location differs by corner or check")
        files.add(report)
        got.add((corner,key))
        minima[kind].append(num(slack))
    must(got=={(c,k) for c in CORNERS for k in expected} and len(files)==72,"missing required timing detail")
    positions = {}
    for (source, pin), (q, sink) in locations.items():
        for register, physical in ((source, q), (pin.rsplit("|", 1)[0], sink)):
            must(positions.setdefault(register, physical) == physical, "inconsistent fitted register location")
    must(len(locations) == 9 and len(set(positions.values())) == len(positions),
         "physical reset register locations alias")
    clear_pins = {(source, pin) for source, pin in locations if not pin.endswith("|d")}
    return {"timed_arcs": len(got), "physical_pairs": len(locations),
            "arc_minimum_ns": minima_as_strings(minima), **supplemental(out, clear_pins)}
P=W+"|reset_pending"
PD=P+"~DUPLICATE"
F=W+"|fab_rst[1]"
WR=V+"[1]"
LOCK=A+"|audio_clock|iopll_0|tennm_ph2_iopll|lock"
AST="aica-audio-cdc.sdc:"
WST="aica-sdram.sdc:"
AUDIO_CUTS={A+"|"+v+"|clrn" for v in ("lock_source[0]","lock_source[1]","lock_meta","lock_sync")}
WAVE_CUTS={V+f"[{i}]|clrn" for i in range(2)}
def contents(p):
    must(p.is_file() and not p.is_symlink(),f"missing/linked {p}")
    return p.read_bytes()
def supplemental(out, clear_pins):
    wave_fanout = verify_topology(out, clear_pins)
    cut=rows(out/"assertion-cuts.tsv")
    expected={(c,k,source,pin,"0") for c in CORNERS for k in ("recovery","removal")
              for source,pins in ((LOCK,AUDIO_CUTS),("",WAVE_CUTS)) for pin in pins}
    must(cut.pop(0)==["corner","kind","through","pin","timed_count"] and
         len(cut)==48 and set(map(tuple,cut))==expected,"raw assertions were not cut exactly")
    exc=contents(out/"exceptions.rpt").decode()
    expected_cuts={(AST+"75",(LOCK,dst)) for dst in AUDIO_CUTS}
    expected_cuts.add((WST+"32",(V+"*|clrn",)))
    seen=set()
    for line in exc.splitlines():
        if "set_false_path" not in line or not (AST in line or WST in line):continue
        row=[x.strip() for x in line.split(";")[1:-1]]
        must(len(row)==14 and row[:5]==["Complete","set_false_path","","",""] and row[6]=="-to" and row[8]=="",
             "unexpected raw cut selector/state")
        names=tuple(re.findall(r"\{([^{}]+)\}",line))
        f=row[-1].removeprefix("dreamcast/")
        must((f,names) in expected_cuts and (f,names) not in seen,"unexpected or duplicate raw assertion SDC cut")
        def selector(node):
            return "[get_pins -nocase -compatibility_mode {" + node + "}]"
        must(row[7]==selector(names[-1]),"wrong exact assertion destination selector")
        must((f.startswith(AST) and row[5]==selector(LOCK)) or
             (f.startswith(WST) and row[5]==""),"wrong raw assertion through-selector")
        seen.add((f,names))
    must(seen==expected_cuts,"missing raw assertion exception rows")
    ignored=contents(out/"ignored.rpt").decode()
    must(AST not in ignored and WST not in ignored,"an audio/wave SDC command was ignored")
    alias=rows(out/"endpoint-aliases.tsv")
    must(alias.pop(0)==["role","register","direction","terminal"],"wrong topology schema")
    edges=defaultdict(set)
    for role,reg,direction,term in alias:
        must(role=={P:P,PD:P,WR:WR,F:F}.get(reg) and direction in ("in","out") and term and term not in edges[reg,direction],
             "unexpected/duplicate exact TMC cone edge")
        edges[reg,direction].add(term)
    verify_reset_cones(edges)
    must(edges[WR, "out"] == wave_fanout, "wave release fanout disagrees with tension cone")
    table=rows(out/"endpoint-tension.tsv")
    must(table.pop(0)==["corner","role","direction","kind","source","sink","from_clock","to_clock","slack"],
         "wrong TMC schema")
    exp={(c,r,d,k) for c in CORNERS for r in (P,PD,WR,F) for d in ("-from","-to") for k in ("setup","hold")}
    seen=set(); minima=defaultdict(list)
    for c,r,d,k,s,t,fc,tc,n in table:
        key=(c,r,d,k)
        dst=t.removesuffix("|d")
        must(key in exp and key not in seen and fc in (H,R) and tc in (H,R) and
             ((d=="-from" and s==r) or (d=="-to" and dst==r)),"unexpected/duplicate TMC direction")
        must((fc if d=="-from" else tc)==(R if r==WR else H),"wrong exact TMC anchor clock")
        peer, cone = (dst, "out") if d=="-from" else (s, "in")
        must(peer in edges[r,cone], "worst tension path leaves its observed cone")
        minima[k].append(num(n))
        seen.add(key)
    must(seen==exp,"missing TMC directional timing")
    return {"raw_assertion_paths_cut": len(cut), "effective_assertion_exceptions": len(expected_cuts),
            "endpoint_tension_paths": len(seen), "endpoint_minimum_ns": minima_as_strings(minima)}

G = 'dreamcast_guest|'
SDM = ('auto_fab_0|alt_sld_fab_0|alt_sld_fab_0|configresetfabric|conf_reset_src|'
       'ag.sdm_gpo_out_user_reset~internal_ctrl_clock.reg')
MPLL = G + 'fabric_pll|machine_pll|tennm_ph2_iopll'
AUDIO_PLL = M.rsplit('_outclk', 1)[0] + '|tennm_ph2_iopll'
AUDIO_REG = A + '|'
WAVE_REG = W + '|'
LOGICAL_PEND_INPUTS = {P, F, WR, MPLL + '~c1cntr_reg'} | {G + name for name in (
    'calibration_sync[1]', 'controller_sync[1]', 'fabric_reset|sync_regs[1]', 'console|boot_loader|running')} | {
    WAVE_REG + name for name in ('bridge|host_state.IDLE', 'bridge|reply_sync[1]', 'group|active',
                                'loader_owner', 'storeq|owner.NONE')} | {
    WAVE_REG + f'{name}[{bit}]' for name in ('look|outstanding', 'storeq|occupancy') for bit in range(4)}
PEND_INPUT_COPIES = {P} | {WAVE_REG + name for name in (
    "bridge|reply_sync[1]", "group|active", "loader_owner", "look|outstanding[2]", "storeq|owner.NONE")}
PEND_INPUTS = (LOGICAL_PEND_INPUTS - PEND_INPUT_COPIES) | {name + "~DUPLICATE" for name in PEND_INPUT_COPIES}
WAVE_SECTIONS = tuple(G + p for p in (
    'console|aica|', 'console|boot_loader|', 'console|gdrom|aica_trace|', 'console|hps_boot|',
    'console|machine|', 'console|vram|', 'console|wave_service|', 'memory|loader_jtag|', 'wave_phy|controller|'))


def minima_as_strings(minima):
    return {kind: str(min(values)) for kind, values in sorted(minima.items())}


def verify_topology(out, clear_pins):
    clocks = rows(out / 'clocks.tsv')
    must([tuple((n, p, w.strip(), m)) for n, p, w, m in clocks] == [
        (H, '10.000', '0.000 5.000', MPLL + '|ref_clk0'),
        (R, '20.000', '0.000 10.000', ''),
        (M, '81.379', '0.000 40.689', AUDIO_PLL + '|ref_clk0'),
    ], 'wrong exact clock lineage, period or duty cycle')
    topo = rows(out / 'topology.tsv')
    must(topo.pop(0) == ['role', 'from', 'to', 'detail'] and len(topo) == len(set(map(tuple, topo))),
         'wrong or duplicate reset topology rows')
    by_role = defaultdict(set)
    for role, src, dst, extra in topo:
        by_role[role].add((src, dst, extra))
    must(set(by_role) == {'audio_pll', 'wave_clear', 'direct_D', 'downstream_clear', 'release_fanout'},
         'unexpected topology role')
    must(by_role['audio_pll'] == {(LOCK, pin, pin.rsplit('|', 1)[0]) for pin in AUDIO_CUTS},
         'audio PLL raw clear ends differ')
    clear = by_role['wave_clear']
    must({(s, d) for s, d, _ in clear} == {(MPLL + '|lock', pin) for pin in WAVE_CUTS} and
         len(clear) == 2 and all(set(peers.split()) in ({SDM, MPLL + '|lock'}, {SDM, MPLL + '~pll_ctrl_reg'})
                                 for _, _, peers in clear), 'wave raw-clear cone differs')
    must(by_role['direct_D'] == {(AUDIO_REG + 'lock_source[0]', AUDIO_REG + 'lock_source[1]|d', H),
                                (AUDIO_REG + 'lock_meta', AUDIO_REG + 'lock_sync|d', M),
                                (V + '[0]', WR + '|d', R)}, 'changed stage-one single D receiver')
    clears = {(WR, WAVE_REG + f'{domain}_rst[{index}]', c) for domain, c in (('fab', H), ('sd', R))
              for index in range(2)} | {(AUDIO_REG + 'lock_sync', AUDIO_REG + name, M)
                                        for name in ('pin_i2s', 'pin_lrclk')}
    must({(src, dst.rsplit('|', 1)[0], clk) for src, dst, clk in by_role['downstream_clear']} == clears and
         len(by_role['downstream_clear']) == len(clears) and
         all(dst.endswith(('|clrn', '|aclr')) for _, dst, _ in by_role['downstream_clear']),
         'source-synchronous recovery/reset sinks differ')
    must({(src, pin) for src, pin, _ in by_role['downstream_clear']} == clear_pins,
         'physical recovery/reset timing and topology pins disagree')
    fanout = defaultdict(set)
    for src, dst, extra in by_role['release_fanout']:
        must(not extra, 'release fanout extra attributes')
        fanout[src].add(dst)
    must(set(fanout) == {WR, AUDIO_REG + 'lock_source[1]', AUDIO_REG + 'lock_sync'}, 'wrong release fanout rows')
    for src, dst, _ in clears:
        must(dst in fanout[src], 'missing downstream reset sink')
    source_release, audio_release = fanout[AUDIO_REG + 'lock_source[1]'], fanout[AUDIO_REG + 'lock_sync']
    must({AUDIO_REG + f'held_sample[{b}]' for b in range(32)} <= source_release and
         all(dst.startswith(AUDIO_REG) for dst in source_release | audio_release), 'AICA reset left audio wrapper')
    must(all(dst.startswith(WAVE_SECTIONS) for dst in fanout[WR]) and
         all(any(dst.startswith(prefix) for dst in fanout[WR]) for prefix in WAVE_SECTIONS),
         'wet wave release has missing or unexpected consumer block')
    return fanout[WR]


def verify_reset_cones(edges):
    must(edges[P, 'in'] == edges[PD, 'in'] == PEND_INPUTS,
         'reset-pending copy or registered control roles differ')
    must(edges[PD, 'out'] == {P, PD}, 'reset-pending copy drives unexpected destinations')
    must(edges[WR, 'in'] == {V + '[0]', MPLL + '~pll_ctrl_reg', SDM, 'CLOCK0_50'} and
         edges[F, 'in'] == {WAVE_REG + 'fab_rst[0]', MPLL + '~c1cntr_reg', G + 'fabric_reset|sync_regs[1]', WR},
         'reset source stage or exact control roots differ')
    for reg, sections in ((P, WAVE_SECTIONS + (AUDIO_REG,)), (F, WAVE_SECTIONS)):
        must(edges[reg, 'out'] and all(node.startswith(sections) for node in edges[reg, 'out']),
             'wet reset tension endpoint left its reviewed functional scope')


HERE = Path(__file__).resolve().parent
POLICY = "de25-wet-reset-roles-v1"
REPORTS = frozenset({
    "assertion-cuts.tsv", "clocks.tsv", "endpoint-aliases.tsv", "endpoint-tension.tsv",
    "exceptions.rpt", "ignored.rpt", "paths.tsv", "topology.tsv",
    *(f"arc-{index:03d}.rpt" for index in range(72)),
})
PROJECT = Path("combined/hps/project")
PROFILE_KEY = "dreamcast_wet_wip_profile"
PROFILE = "de25-wet-wip-v1"


def digest(path):
    return hashlib.sha256(contents(path)).hexdigest()


def command(tool, project_copy, reports):
    return [str(tool), "-t", str(HERE / "wet-reset.tcl"), str(project_copy / PROJECT), str(reports)]


def selected_fit(directory, project_copy, bindings):
    """Bind the fit and the build record that authorizes this exact profile."""
    must(directory != project_copy and directory not in project_copy.parents and
         project_copy not in directory.parents, "wet reset needs a separate fitted project copy")
    record = contents(directory.parent / "build-inputs.json")
    must(json.loads(record)["parameters"].get(PROFILE_KEY) == PROFILE,
         "wet reset sidecar requires the fixed wet WIP profile")
    must(record == contents(project_copy.parent / "build-inputs.json"),
         "wet reset copied build record differs")
    fit = bindings(directory)
    must(fit == bindings(project_copy), "wet reset private project copy differs from fitted bindings")
    return {"fit_bindings": fit, "build_inputs_sha256": hashlib.sha256(record).hexdigest()}


def build_receipt(fit, inputs, argv, output):
    reports = output / "reports"
    result = inspect(reports)
    return {
        "policy": POLICY,
        "fit": fit,
        "inputs_sha256": inputs,
        "command": argv,
        "native_log_sha256": digest(output / "native.log"),
        "reports_sha256": {name: digest(reports / name) for name in sorted(REPORTS)},
        "result": result,
    }


def input_digests(tool):
    return {"tool": digest(tool), "collector": digest(HERE / "wet-reset.tcl"),
            "verifier": digest(Path(__file__))}


def collect(directory, project_copy, output, tool, bindings):
    """Collect from the caller's separate fitted project clone; never open the original DB."""
    directory, project_copy, output, tool = (Path(p).resolve() for p in (directory, project_copy, output, tool))
    must(output not in (directory, project_copy) and directory not in output.parents and
         project_copy not in output.parents, "wet reset reports must be outside fitted projects")
    fit = selected_fit(directory, project_copy, bindings)
    inputs = input_digests(tool)
    argv = command(tool, project_copy, output / "reports")
    output.mkdir()
    with (output / "native.log").open("xb") as log:
        subprocess.run(argv, stdout=log, stderr=subprocess.STDOUT, check=True, timeout=600)
    must(fit == selected_fit(directory, project_copy, bindings) and inputs == input_digests(tool),
         "fit or native inputs changed while collecting wet reset proof")
    receipt = build_receipt(fit, inputs, argv, output)
    (output / "receipt.json").write_text(json.dumps(receipt, sort_keys=True, indent=2) + "\n")


def verify(directory, project_copy, output, tool, bindings):
    """Verify fresh fitted evidence against the selected canonical build and tool."""
    directory, project_copy, output, tool = (Path(p).resolve() for p in (directory, project_copy, output, tool))
    must(output.is_dir() and {p.name for p in output.iterdir()} == {"reports", "native.log", "receipt.json"},
         "unexpected wet reset sidecar inventory")
    path = output / "receipt.json"
    data = contents(path)
    fit = selected_fit(directory, project_copy, bindings)
    inputs = input_digests(tool)
    actual = build_receipt(fit, inputs, command(tool, project_copy, output / "reports"), output)
    must(json.loads(data) == actual, "wet reset receipt differs from fitted inputs, outputs or command")
    return {"policy": POLICY, "receipt_sha256": hashlib.sha256(data).hexdigest(), **actual["result"]}
