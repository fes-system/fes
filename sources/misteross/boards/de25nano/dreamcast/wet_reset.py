"""Fitted wet Dreamcast audio/wave reset topology and timing sidecar."""

import csv
import hashlib
import json
import re
import subprocess
from collections import defaultdict
from decimal import Decimal
from pathlib import Path

from boards.de25nano.dreamcast import wet_routes_signoff
from boards.de25nano.scanout import machine_findings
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
def inspect(out, *, wide_pending=False, wide_layout=None, area_pending=False, hps_only=False):
    """Check report semantics only. This does not admit a fitted artifact."""
    out = Path(out)
    must(out.is_dir() and not out.is_symlink(), "unexpected wet reset evidence inventory")
    names = {p.name for p in out.iterdir()}
    pending_sources = PENDING_SOURCE_REPORT in names
    must(not (wide_pending and pending_sources) and names == report_names(wide_pending, pending_sources),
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
            "arc_minimum_ns": minima_as_strings(minima),
            **supplemental(out, clear_pins, wide_pending=wide_pending, wide_layout=wide_layout,
                           pending_sources=pending_sources, area_pending=area_pending, hps_only=hps_only)}
P=W+"|reset_pending"
PD=P+"~DUPLICATE"
F=W+"|fab_rst[1]"
F_COPY=F+"~DUPLICATE"
WR=V+"[1]"
LOCK=A+"|audio_clock|iopll_0|tennm_ph2_iopll|lock"
AST="aica-audio-cdc.sdc:"
WST="aica-sdram.sdc:"
AUDIO_CUTS={A+"|"+v+"|clrn" for v in ("lock_source[0]","lock_source[1]","lock_meta","lock_sync")}
WAVE_CUTS={V+f"[{i}]|clrn" for i in range(2)}
def contents(p):
    must(p.is_file() and not p.is_symlink(),f"missing/linked {p}")
    return p.read_bytes()
def supplemental(out, clear_pins, *, wide_pending=False, wide_layout=None, pending_sources=False, area_pending=False, hps_only=False):
    wave_fanout = verify_topology(out, clear_pins, hps_only=hps_only)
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
        must(role=={P:P,PD:P,WR:WR,F:F,F_COPY:F}.get(reg) and direction in ("in","out") and term and term not in edges[reg,direction],
             "unexpected/duplicate exact TMC cone edge")
        edges[reg,direction].add(term)
    has_copy = any(reg == F_COPY for reg, _ in edges)
    if wide_layout is not None:
        _, _, clear_replica, _ = wide_layout_roles(wide_layout)
        must(has_copy == clear_replica, 'selected pending layout has a different fitted fabric clear role')
    wide_proof = verify_wide_pending(out, edges, layout=wide_layout) if wide_pending else None
    verify_reset_cones(edges, wide_pending=wide_pending, has_copy=has_copy, pending_sources=pending_sources,
                       area_pending=area_pending, hps_only=hps_only, city=wide_layout==CITY_WIDE_LAYOUT, road=wide_layout==ROAD_WIDE_LAYOUT,
                       opb=wide_layout==OPB_WIDE_LAYOUT, disc=wide_layout==DISC_WIDE_LAYOUT,
                       combined=wide_layout==COMBINED_LAYOUT)
    physical_sources = None
    if pending_sources:
        path = out/PENDING_SOURCE_REPORT
        must(path.is_file() and not path.is_symlink(), 'missing or linked pending input replica proof')
        physical_sources = wet_routes_signoff.inspect_copies(path, PEND_NEW_SOURCES)
    must(edges[WR, "out"] == wave_fanout, "wave release fanout disagrees with tension cone")
    table=rows(out/"endpoint-tension.tsv")
    must(table.pop(0)==["corner","role","direction","kind","source","sink","from_clock","to_clock","slack"],
         "wrong TMC schema")
    anchors = (P, PD, WR, F, F_COPY) if has_copy else (P, PD, WR, F)
    if wide_layout in (DISC_WIDE_LAYOUT,COMBINED_LAYOUT):
        anchors = (P, WR, F)
    exp={(c,r,d,k) for c in CORNERS for r in anchors for d in ("-from","-to") for k in ("setup","hold")}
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
            "endpoint_tension_paths": len(seen), "endpoint_minimum_ns": minima_as_strings(minima),
            **({'wave_clear_replica_required': F_COPY} if has_copy else {}),
            **({'area_pending_receivers':sorted(edges[PD,'out'])} if area_pending else {}),
            **({'pending_source_replicas': physical_sources} if pending_sources else {}),
            **({"wide_pending_replica": wide_proof} if wide_pending else {})}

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
# Second literal narrow layout. Both pending FFs use the same terminals, but
# three other logical roots are replicated while reply and group use originals.
PEND_NEW_SOURCES = {WAVE_REG + name for name in (
    'bridge|host_state.IDLE', 'look|outstanding[3]', 'storeq|occupancy[3]')}
PEND_REPLICA_LAYOUT_COPIES = (PEND_INPUT_COPIES - {WAVE_REG + name for name in (
    'bridge|reply_sync[1]', 'group|active')}) | PEND_NEW_SOURCES
PEND_INPUTS_REPLICA_LAYOUT = ((LOGICAL_PEND_INPUTS - PEND_REPLICA_LAYOUT_COPIES) |
                             {name + '~DUPLICATE' for name in PEND_REPLICA_LAYOUT_COPIES})
PENDING_SOURCE_REPORT = 'pending-source-cmp.tsv'
WAVE_SECTIONS = tuple(G + p for p in (
    'console|aica|', 'console|boot_loader|', 'console|gdrom|aica_trace|', 'console|hps_boot|',
    'console|machine|', 'console|vram|', 'console|wave_service|', 'memory|loader_jtag|', 'wave_phy|controller|'))


def wave_sources(hps_only):
    if not hps_only:
        return SDM, WAVE_SECTIONS
    from boards.de25nano.dreamcast.signoff import HPS_SDM
    excluded = {G + 'memory|loader_jtag|', G + 'console|gdrom|aica_trace|'}
    return HPS_SDM, tuple(section for section in WAVE_SECTIONS if section not in excluded)


def combined_fit(fit):
    from boards.de25nano.dreamcast import build
    return (fit.get(build.LOADER_HOST_KEY) == build.LOADER_HOST_HPS_ONLY and
            fit.get(build.LEAN_TELEMETRY_KEY) == build.LEAN_TELEMETRY_POLICY)


def minima_as_strings(minima):
    return {kind: str(min(values)) for kind, values in sorted(minima.items())}


def verify_topology(out, clear_pins, *, hps_only=False):
    sdm, sections = wave_sources(hps_only)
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
         len(clear) == 2 and all(set(peers.split()) in ({sdm, MPLL + '|lock'}, {sdm, MPLL + '~pll_ctrl_reg'})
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
    must(all(dst.startswith(sections) for dst in fanout[WR]) and
         all(any(dst.startswith(prefix) for dst in fanout[WR]) for prefix in sections),
         'wet wave release has missing or unexpected consumer block')
    return fanout[WR]


def verify_reset_cones(edges, *, wide_pending=False, has_copy=False, pending_sources=False, area_pending=False,
                       city=False, road=False, opb=False, disc=False, hps_only=False, combined=False):
    sdm, sections = wave_sources(hps_only)
    if combined:
        must(wide_pending and hps_only and not (city or road or opb or disc or has_copy or pending_sources or area_pending)
             and not any(reg==PD for reg,_ in edges) and edges[P,'in']==COMBINED_INPUTS
             and wide_terminal_digest(edges[P,'out'])==COMBINED_LOADS[P],
             'unexpected combined reset sources or feedback')
    elif disc:
        must(wide_pending and not (city or road or opb or has_copy or pending_sources or area_pending) and
             not any(reg==PD for reg,_ in edges) and edges[P,'in']==DISC_INPUTS and
             wide_terminal_digest(edges[P,'out'])==DISC_WIDE_LOADS[P], 'different single pending cone')
    elif area_pending:
        copies = {P,WAVE_REG+'loader_owner',WAVE_REG+'look|outstanding[1]'}
        inputs = (LOGICAL_PEND_INPUTS - copies) | {name+'~DUPLICATE' for name in copies}
        sealed = WAVE_REG+'group|sealed'
        must(not (wide_pending or pending_sources or has_copy) and
             edges[P,'in'] == edges[PD,'in'] == inputs and
             edges[PD,'out'] == {P,PD,sealed,sealed+'~DUPLICATE'} and
             wide_terminal_digest(edges[P,'out']) == (9442,'0087847e6297928c1da3bbdae58b9b0dc00e8245bbc613ba2a7887d8bc223e70'),
             'different area-fit pending reset sources or destinations')
    elif wide_pending:
        must(edges[P, 'in'] == edges[PD, 'in'] and
             pending_roots(edges[P, 'in'],city,road,opb),
             'wide reset-pending registered control roles differ')
    else:
        expected = PEND_INPUTS_REPLICA_LAYOUT if pending_sources else PEND_INPUTS
        must(edges[P, 'in'] == edges[PD, 'in'] == expected,
             'reset-pending copy or registered control roles differ')
        must(edges[PD, 'out'] == {P, PD}, 'reset-pending copy drives unexpected destinations')
    must(edges[WR, 'in'] == {V + '[0]', MPLL + '~pll_ctrl_reg', sdm, 'CLOCK0_50'} and
         edges[F, 'in'] == {WAVE_REG + 'fab_rst[0]', MPLL + '~c1cntr_reg', G + 'fabric_reset|sync_regs[1]', WR},
         'reset source stage or exact control roots differ')
    if has_copy:
        must(edges[F_COPY, 'in'] == edges[F, 'in'] and F_COPY in edges[WR, 'out'],
             'fabric clear replica lacks the fitted release or stage-0 input')
    scopes = {P: sections + (AUDIO_REG,), F: sections}
    if combined:
        # CDDA pop drives FIFO read data, read position, fill and validity.
        audio=G+'console|gdrom|audio_'
        fifo=audio+'fifo_rtl_0|auto_generated|altera_syncram_impl1|ram_block2a'
        expected = {audio+'valid', *(fifo+str(i)+'~reg'+str(j) for i in range(32) for j in (0,1)),
                    *(audio+f'fill[{i}]' for i in range(10)), *(audio+f'read[{i}]' for i in range(9)),
                    *(audio+f'fill[{i}]~DUPLICATE' for i in (3,4,5,7,8)), audio+'read[1]~DUPLICATE'}
        must({n for n in edges[P,'out'] if n.startswith(audio)}==expected,
             'unexpected CDDA reset pending consumer')
        scopes[P] += (audio,)
    if has_copy:
        scopes[F_COPY] = sections
    for reg, allowed in scopes.items():
        must(edges[reg, 'out'] and all(node.startswith(allowed) for node in edges[reg, 'out']),
             'wet reset tension endpoint left its reviewed functional scope')



PENDING_NODES = {P, PD}
PENDING_ASYNC = {'clrn', 'prn', 'aclr', 'aset', 'aload', 'asdata'}
PENDING_SCOPES = tuple(G + p for p in (
    'console|aica|', 'console|wave_service|', 'console|gdrom|aica_trace|',
    'console|boot_loader|', 'guest_audio|', 'console|machine|g2|',
    'console|machine|g2_bus|', 'console|machine|g1|', 'console|machine|external_memory.'))
# Exact reviewed sorted terminal-name inventories from the ab8 native pin
# readout. A future mapping may need review; DRC Endpoint Count is not this list.
WIDE_LOADS = {
    P: (4178, 'c32fe63a281b0d13f4378b465701e144628135c1b81523e52e1b35a00422a30f'),
    PD: (9716, 'bc94f5bf4dba234f3a41aab66644ceb055247425cc0b4881260116b83a8573d4'),
}
# Direct CMP Q roots observed before combinational expansion to the terminals above.
WIDE_Q_ROLES = {
    P: {(WAVE_REG + 'storeq|i1223~0', 'LCELL_COMB', 'DATAD')},
    PD: {(WAVE_REG + leaf, 'LCELL_COMB', pin) for leaf, pin in (
        ('i14~0', 'DATAE'), ('audio_muted~0', 'DATAA'), ('group|i1916~0', 'DATAE'),
        ('storeq|accept_post~0', 'DATAC'), ('storeq|snoop~2xsyn', 'DATAC'))},
}
WIDE_INPUT_SIGNALS = {
    'CLK': (MPLL, MPLL + '~O_OUT_CLK1'),
    'D': (WAVE_REG + 'i14~0', WAVE_REG + 'i14~0'),
    'SCLR': (WAVE_REG + 'transport_fab', WAVE_REG + 'transport_fab'),
}
WIDE_SVC_SOURCE = 'boards/de25nano/dreamcast/fes_dreamcast_aica_wave_service.sv'
WIDE_SVC_SHA = '5746e76af05aa4e59cc3f9fdc6ce8af70f2b156194cd7fcbcf057f1ee6daf29d'
WIDE_DRC = 'output_files/golden_top.tq.drc.signoff.rpt'
WIDE_DRC_COUNT = '9651'
REPLICATED_CLEAR_LAYOUT = 'physical-fabric-clear-copy-v1'
REPLICATED_CLEAR_DRC = ('(88, 25)', '9539')
REPLICATED_CLEAR_LOADS = {
    P: (4217, '153da3f9abe0e03c87c951c006eda1ed5b07c06623179646305c1e9a8ba0e778'),
    PD: (9603, '2b0e9d270a5702628aa062caa2306bffa72458df3ef49b0bd6a253828a0562ac'),
}
REPLICATED_CLEAR_Q = {
    P: {(WAVE_REG + leaf, 'LCELL_COMB', pin) for leaf, pin in (
        ('group|i1916~0', 'DATAD'), ('storeq|i1223~0', 'DATAA'),
        ('i14~0', 'DATAC'), ('storeq|accept_post~0', 'DATAF'))},
    PD: {(WAVE_REG + leaf, 'LCELL_COMB', pin) for leaf, pin in (
        ('storeq|snoop~2xsyn', 'DATAC'), ('audio_muted~0', 'DATAD'))},
}
DIRECT_CLEAR_LAYOUT = 'physical-fabric-clear-direct-v1'
DIRECT_CLEAR_DRC = (PD, '(84, 25)', '9949', '(102, 21)', '16', '168215', '')
DIRECT_CLEAR_LOADS = {
    P: (1811, 'd99f61672ce4ea1e36555a5bb9f0232d7be5a80d283fafdc80b8ac1a4eb8ab4a'),
    PD: (10014, '6ece5e7665bb74b639add1c995b1dff1482b9c6491546248b5885426cb33960e'),
}
DIRECT_CLEAR_Q = {
    P: {(WAVE_REG + 'storeq|accept_post~0', 'LCELL_COMB', 'DATAC')},
    PD: {(WAVE_REG + leaf, 'LCELL_COMB', pin) for leaf, pin in (
        ('i14~0', 'DATAD'), ('group|i1916~0', 'DATAD'), ('audio_muted~0', 'DATAE'))},
}


B99D_WIDE_LAYOUT = 'physical-fabric-clear-direct-arm-partition-v1'
B99D_WIDE_DRC = (PD, '(85, 26)', '9168', '(101, 20)', '17', '156760', '')
B99D_WIDE_SITES = {P: 'FF_X85_Y26_N56', PD: 'FF_X85_Y26_N55'}
B99D_WIDE_LOADS = {
    P: (1972, '146003cf8df53fbe14c7f7eed88feff969fe18bd39cdac1b8202e8b5e5b5fb7e'),
    PD: (9232, 'ec735ce4cc35185bf18affc666073b3b692c61bb9025cd14ab1542a6285c821f'),
}
B99D_WIDE_ORIGINAL_ONLY = (586, 'ffd980056c33f2380126b9d0a6c8dcdc0161376d2cb8753123b8ba6f0e9a36dc')
B99D_WIDE_Q = {
    P: {(G + 'console|aica|i201~0', 'LCELL_COMB', 'DATAB'),
        (WAVE_REG + 'i14~0', 'LCELL_COMB', 'DATAD')},
    PD: {(WAVE_REG + 'audio_muted~0', 'LCELL_COMB', 'DATAA'),
         (WAVE_REG + 'group|i1916~0', 'LCELL_COMB', 'DATAA')},
}
# The changed original-only fanout contains AICA ARM synchronous loads.
# Keep the selected implementation of that guard, and the related wave
# lookahead source, tied to the exact staged bytes.
B99D_WIDE_SOURCES = {
    'cores/fes-common/rtl/sh4/fes_aica_boot_wet.sv':
        '4c7f604d42023a9757a719729bd828e754e25818de721e133058bd27c80a2be0',
    'boards/de25nano/dreamcast/fes_aica_wave_lookahead.sv':
        'cf37acd1d54f716d48e7633ca9e99b91b7747eac1fcfd87f409bf62281409a22',
}


# The City controller proof verifies this clocked routing copy against
# controller_sync[0]. The wave proof verifies the six retimed IDLE inputs.
CITY_WIDE_LAYOUT = 'physical-city-pending-v1'
CITY_WIDE_DRC = (PD, '(88, 25)', '9799', '(102, 21)', '15', '156115', '')
CITY_WIDE_SITES = {P:'FF_X88_Y25_N20', PD:'FF_X88_Y25_N19'}
CITY_WIDE_LOADS = {
    P: (2, '01f7d134b0e5cd7d72ca1882bf93a4a3ef2c05d68bc60bf9a8adf4989714309b'),
    PD: (9864, 'd519e6c6b9ab7da3ab11ff4c925c87e85c8f14ff5523cd79ee96b6945ff9f481'),
}
CITY_WIDE_Q = {
    P: {(WAVE_REG+'i14~0','LCELL_COMB','DATAD')},
    PD: {(WAVE_REG+'audio_muted~0','LCELL_COMB','DATAC'),
         (WAVE_REG+'group|i1916~0','LCELL_COMB','DATAC')},
}
CITY_CONTROLLER_COPY = G+'controller_sync[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X94_Y23_N0_I34_dff'
CITY_BRIDGE_IDLE = {WAVE_REG+'bridge|host_state.IDLE~LRTM'} | {
    WAVE_REG+'bridge|host_state.DRAIN~RTM'+(f'_{i}' if i else '') for i in range(5)}
CITY_INPUT_COPIES = {WAVE_REG+n for n in ('bridge|reply_sync[1]', 'look|outstanding[0]')} | {
    WAVE_REG+f'storeq|occupancy[{i}]' for i in range(4)}
CITY_INPUTS = ((LOGICAL_PEND_INPUTS - CITY_INPUT_COPIES - {WAVE_REG+'bridge|host_state.IDLE'}) |
               {n+'~DUPLICATE' for n in CITY_INPUT_COPIES} | {PD,CITY_CONTROLLER_COPY} | CITY_BRIDGE_IDLE)
CITY_DATA_ROOTS = CITY_INPUTS - {F,WR,MPLL+'~c1cntr_reg'}
CITY_WIDE_SOURCES = B99D_WIDE_SOURCES | {
    'boards/de25nano/dreamcast/fes_aica_wave_store_queue.sv':
        'f83b16192177667fa8821e678b41e134eb715535bd8a52385ce399973e03316d',
    'boards/de25nano/dreamcast/aica_g2_unit_combine.sv':
        'c33f774200c38b9c3d4e7c0e31184fde86d828bdac1c8180e9450f0f95dd8b11',
    'boards/de25nano/dreamcast/fes_dreamcast_wave_service_bridge.sv':
        'befa87b40b520f281c367709b9285a5a3612adcbb1a6c4c4928ddc6d146899e8',
}


# On the projected-road fit the original FF drives audio_muted. Its copy
# drives the feedback and group seal logic. Both are synchronous to Holly.
ROAD_WIDE_LAYOUT = 'physical-city-road-pending-v1'
ROAD_WIDE_DRC = (P, '(88, 25)', '9592', '(102, 21)', '15', '150437', '')
ROAD_WIDE_SITES = {P:'FF_X88_Y25_N8', PD:'FF_X88_Y25_N7'}
ROAD_WIDE_LOADS = {
    P: (9657, 'fd11ee786599be901761d18af61caddc6f8d414c36a17ea041d073932b7c03e0'),
    PD: (4, 'cd6f416ec262d64dd0a814ef1131ef949d28a7c9d3fe0fbb7b9a6e5874614bb9'),
}
ROAD_WIDE_Q = {
    P: {(WAVE_REG+'audio_muted~0','LCELL_COMB','DATAB')},
    PD: {(WAVE_REG+'i14~0','LCELL_COMB','DATAE'), (WAVE_REG+'group|i1916~1','LCELL_COMB','DATAA')},
}
ROAD_CONTROLLER_COPY = G+'controller_sync[1]~DUPLICATE'
ROAD_INPUT_COPIES = {WAVE_REG+n for n in ('bridge|reply_sync[1]', 'bridge|host_state.IDLE',
                                          'group|active', 'loader_owner')}
ROAD_INPUTS = ((LOGICAL_PEND_INPUTS - ROAD_INPUT_COPIES - {G+'controller_sync[1]'}) |
               {n+'~DUPLICATE' for n in ROAD_INPUT_COPIES} | {PD,ROAD_CONTROLLER_COPY})
ROAD_DATA_ROOTS = ROAD_INPUTS - {F,WR,MPLL+'~c1cntr_reg'}


# The marker-forwarding placement drives only group sealing from the
# original. Feedback and mute both use its physical replica.
OPB_WIDE_LAYOUT = 'physical-city-opb-pending-v1'
OPB_WIDE_DRC = (PD, '(82, 24)', '10147', '(102, 20)', '16', '171952', '')
OPB_WIDE_SITES = {P:'FF_X82_Y24_N8', PD:'FF_X82_Y24_N7'}
OPB_WIDE_LOADS = {
    P: (2, '42ea4846277c56d7d70f373755e4999e87fe6463d6e14f5857040e40c30a1289'),
    PD: (10212, '58a8102b0be0d3898f61b01fd4d8b07161ae47f8c191a4fc85c25c02855a4f4b'),
}
OPB_WIDE_Q = {
    P: {(WAVE_REG+'group|i1916~1','LCELL_COMB','DATAE')},
    PD: {(WAVE_REG+'i14~0','LCELL_COMB','DATAE'), (WAVE_REG+'audio_muted~0','LCELL_COMB','DATAA')},
}
OPB_INPUT_COPIES = {P} | {WAVE_REG+n for n in ('bridge|host_state.IDLE', 'group|active',
    'look|outstanding[2]', 'look|outstanding[3]', 'storeq|occupancy[3]', 'storeq|owner.NONE')}
OPB_INPUTS = (LOGICAL_PEND_INPUTS - OPB_INPUT_COPIES) | {n+'~DUPLICATE' for n in OPB_INPUT_COPIES}
OPB_DATA_ROOTS = OPB_INPUTS - {F,WR,MPLL+'~c1cntr_reg'}


# The disc placement uses one pending FF. The IDLE, loader-owner and
# store-queue owner predicates are decoders over retimed FFs. The wave
# check independently refines all three from synchronous reset.
DISC_WIDE_LAYOUT = 'physical-city-disc-pending-v1'
DISC_CONTROLLER_COPY = G+'controller_sync[1]~DUPLICATE'
DISC_BRIDGE_IDLE = {WAVE_REG+'bridge|host_state.'+n+'~RTM'+suffix
                    for n,suffixes in (('DRAIN',('','_1','_2','_3')),('IDLE',('',)),('WAIT_REPLY',('','_1')))
                    for suffix in suffixes} | {WAVE_REG+'storeq|owner.DIRECT~RTM_4'}
DISC_OWNER_INPUTS = {WAVE_REG+n for n in ('loader_owner~RTM','loader_owner~RTM_1','loader_owner~RTM_2',
    'storeq|favour_drain~RTM_1','storeq|favour_drain~RTM_3','storeq|owner.DIRECT~RTM_1',
    'storeq|owner.DIRECT~RTM_2','storeq|owner.DIRECT~RTM_4','storeq|owner.NONE~RTM')}
DISC_INPUT_COPIES = {WAVE_REG+f'look|outstanding[{i}]' for i in (0,3)} | {
    WAVE_REG+f'storeq|occupancy[{i}]' for i in range(4)}
DISC_INPUTS = ((LOGICAL_PEND_INPUTS - DISC_INPUT_COPIES - {G+'controller_sync[1]',WAVE_REG+'bridge|host_state.IDLE',
                WAVE_REG+'loader_owner',WAVE_REG+'storeq|owner.NONE'}) | DISC_BRIDGE_IDLE | DISC_OWNER_INPUTS |
               {n+'~DUPLICATE' for n in DISC_INPUT_COPIES} | {DISC_CONTROLLER_COPY})
DISC_DATA_ROOTS = DISC_INPUTS - {F,WR,MPLL+'~c1cntr_reg'}


DISC_WIDE_DRC = (P, '(80, 22)', '9650', '(102, 21)', '15', '152922', '')
DISC_WIDE_LOADS = {P: (9715, '83a2c40e732e86adc96348c238083a6fb6dcb41efdcdf1d10a3db168d5e568bd')}
DISC_WIDE_Q = {P: {(WAVE_REG+n,'LCELL_COMB',pin) for n,pin in (
    ('audio_muted~0','DATAB'),('group|i1916~0','DATAC'),('i14~0','DATAA'))}}


def pending_roots(names, city, road=False, opb=False):
    if opb:
        return not (city or road) and names==OPB_INPUTS
    if road:
        return not city and names==ROAD_INPUTS
    if city:
        return names==CITY_INPUTS
    return {n.removesuffix('~DUPLICATE') for n in names}==LOGICAL_PEND_INPUTS


# Both copies feed the two D inputs. Only the duplicate also feeds mute
# and group logic. Neither has asynchronous loads.
COMBINED_LAYOUT = 'physical-city-combined-pending-v1'
COMBINED_DRC = (P, '(85, 26)', '10007', '(102, 28)', '17', '170191', '')
COMBINED_LOADS = {P: (10104,'bafe6ba44b4e636a2b1450c18ed093dea3934a26f5fa982683bb4310cf52d82a')}
COMBINED_Q = {P: {(WAVE_REG+n,'LCELL_COMB',pin) for n,pin in (
    ('audio_muted~0','DATAA'),('i14~0','DATAC'),('group|i1916~2','DATAE'))}}
COMBINED_DATA = {G+name for name in (
    'calibration_sync[1]',
    'console|boot_loader|running~DUPLICATE',
    'console|wave_service|bridge|host_state.DRAIN~RTM',
    'console|wave_service|bridge|host_state.DRAIN~RTM_1',
    'console|wave_service|bridge|host_state.DRAIN~RTM_2',
    'console|wave_service|bridge|host_state.DRAIN~RTM_3',
    'console|wave_service|bridge|host_state.IDLE~RTM',
    'console|wave_service|bridge|host_state.IDLE~RTMDUPLICATE',
    'console|wave_service|bridge|host_state.WAIT_REPLY~RTM',
    'console|wave_service|bridge|host_state.WAIT_REPLY~RTM_1',
    'console|wave_service|bridge|reply_sync[1]~DUPLICATE',
    'console|wave_service|group|active~DUPLICATE',
    'console|wave_service|loader_owner~RTM',
    'console|wave_service|loader_owner~RTM_1',
    'console|wave_service|loader_owner~RTM_2',
    'console|wave_service|look|outstanding[0]',
    'console|wave_service|look|outstanding[1]~DUPLICATE',
    'console|wave_service|look|outstanding[2]~DUPLICATE',
    'console|wave_service|look|outstanding[3]~DUPLICATE',
    'console|wave_service|reset_pending',
    'console|wave_service|storeq|direct_word[11]~RTM_4',
    'console|wave_service|storeq|direct_word[11]~RTM_6',
    'console|wave_service|storeq|favour_drain~RTM_1',
    'console|wave_service|storeq|favour_drain~RTM_3',
    'console|wave_service|storeq|occupancy[0]',
    'console|wave_service|storeq|occupancy[1]~DUPLICATE',
    'console|wave_service|storeq|occupancy[2]',
    'console|wave_service|storeq|occupancy[3]~DUPLICATE',
    'console|wave_service|storeq|owner.DRAIN~RTM_1',
    'console|wave_service|storeq|owner.NONE~RTM',
    'controller_sync[1]',
    'controller_sync[1]~DUPLICATE',
    'fabric_reset|sync_regs[1]',
)}
COMBINED_INPUTS = COMBINED_DATA | {F,WR,MPLL+'~c1cntr_reg'}


def wide_layout_roles(layout):
    if layout == COMBINED_LAYOUT:
        return COMBINED_LOADS, COMBINED_Q, False, COMBINED_DRC[1]
    """Keep the physical placement and clear topology independent."""
    if layout == DISC_WIDE_LAYOUT:
        return DISC_WIDE_LOADS, DISC_WIDE_Q, False, DISC_WIDE_DRC[1]
    if layout == REPLICATED_CLEAR_LAYOUT:
        return REPLICATED_CLEAR_LOADS, REPLICATED_CLEAR_Q, True, REPLICATED_CLEAR_DRC[0]
    if layout == DIRECT_CLEAR_LAYOUT:
        return DIRECT_CLEAR_LOADS, DIRECT_CLEAR_Q, False, DIRECT_CLEAR_DRC[1]
    if layout == CITY_WIDE_LAYOUT:
        return CITY_WIDE_LOADS, CITY_WIDE_Q, False, CITY_WIDE_DRC[1]
    if layout == ROAD_WIDE_LAYOUT:
        return ROAD_WIDE_LOADS, ROAD_WIDE_Q, False, ROAD_WIDE_DRC[1]
    if layout == OPB_WIDE_LAYOUT:
        return OPB_WIDE_LOADS, OPB_WIDE_Q, False, OPB_WIDE_DRC[1]
    if layout == B99D_WIDE_LAYOUT:
        return B99D_WIDE_LOADS, B99D_WIDE_Q, False, B99D_WIDE_DRC[1]
    must(layout is None, 'unreviewed pending reset layout')
    return WIDE_LOADS, WIDE_Q_ROLES, False, None

def wide_cmp(cmp, *, layout=None):
    _, q_roles, _, advisory_site = wide_layout_roles(layout)
    roles = set(q_roles)
    ff={}; nodes={}; qedges=defaultdict(set); out_count={}; inports=defaultdict(dict)
    functions=defaultdict(list); truncated=set()
    for tag,n,*x in rows(cmp):
        must(n in roles,'unexpected physical reset scope')
        if tag=='REG':
            must(n not in ff and len(x)==3 and x[2],'invalid FF role record'); ff[n]=x
        elif tag=='NODE':
            must(len(x)==3 and (n,x[0]) not in nodes,'ambiguous atom');nodes[n,x[0]]=x[1:]
        elif tag=='IN':
            a,port,kind,index,ground,vcc,inverted,drv,dport,driver,signal=x
            must(all(v in {'0','1'} for v in (ground,vcc,inverted)) and port not in inports[n,a],'bad fitted input')
            inports[n,a][port]=(kind,index,ground,vcc,inverted,drv,dport,driver,signal)
        elif tag=='FUNC':
            functions[n,x[0]].append(x[1:])
        elif tag=='QCOUNT':
            o,c=x;must((n,o) not in out_count and c.isdecimal(),'duplicate physical fanout counter');out_count[n,o]=int(c)
        elif tag=='QEDGE':
            o,*values=x; vals=tuple(values)
            must(vals not in qedges[n,o],'duplicate physical Q edge');qedges[n,o].add(vals)
        elif tag=='TRUNC':
            truncated.add(n)
        else:
            raise ValueError('unknown CMP row')
    must(set(ff) == roles and len({ff[n][0] for n in ff}) == len({ff[n][2] for n in ff}) == len(roles) and
         all(kind == 'FF' and re.fullmatch(r'FF_X[0-9]+_Y[0-9]+_N[0-9]+', location)
             for _, kind, location in ff.values()), 'reset replicas do not occupy separate physical FFs')
    must(all(nodes.get((n, atom)) == [n, 'FF'] for n, (atom, _, _) in ff.items()),
         'missing exact fitted atom row')
    ni={}; qe={}
    for n,(a,kind,loc) in ff.items():
        p=list(inports[n,a].values())
        must(p and len({(x[0],x[1]) for x in p})==len(p) and
             any(re.fullmatch(r'(?:CLK|CLOCK)[0-9]*',x[0]) and x[5] for x in p) and
             any(re.fullmatch(r'D|DATAIN|DATA',x[0]) and x[5] for x in p),'ambiguous FF input pin roles')
        # Native original may retain an unconnected optional ENA object while
        # replica has no such terminal. Never drop a driver or constant ENA.
        ni[n]=sorted(x for x in p if x!=('ENA','','0','0','0','','','',''))
        ports = functions[n, a]
        must(len(ports) == 1 and ports[0][1:] == ['Q', n, ''], 'missing exact physical Q port')
        outputs = {(n, ports[0][0])}
        must(outputs == {k for k in out_count if k[0] == n} and
             all(len(qedges[k]) == out_count[k] for k in outputs), 'incomplete physical Q fanout')
        qe[n]=sorted([o,*edge] for _,o in outputs for edge in qedges[n,o])
        must(qe[n],'empty physical Q fanout')
    # The exact physical atom/port, signal and polarity must agree for
    # every FF input (D, clock, enables and any reset/data controls).
    # If fitting duplicates a combinational driver, CMP NODE/IN/FUNC
    # records permit a separate LUT-equivalence follow-up. Don't relax to
    # a shared transitive terminal set: that does not prove a function.
    must(all(ni[P] == ni[n] for n in roles), 'different physical wide reset input driver or polarity')
    must(len(ni[P]) == len(WIDE_INPUT_SIGNALS) and {
        port[0]: tuple(port[7:]) for port in ni[P] if port[2:5] == ('0', '0', '0') and port[5]
    } == WIDE_INPUT_SIGNALS, 'wide reset input does not match the reviewed clock/data/synchronous clear')
    must({n: {tuple(edge[-3:]) for edge in qe[n]} for n in roles} == q_roles and
         all(len(qe[n]) == len(q_roles[n]) for n in roles), 'unreviewed direct wide reset Q load')
    if advisory_site is not None:
        # Match the advisory to the physical role after proving its FF and Q loads.
        subject = P if layout in (ROAD_WIDE_LAYOUT, DISC_WIDE_LAYOUT, COMBINED_LAYOUT) else PD
        x, y = re.fullmatch(r'FF_X([0-9]+)_Y([0-9]+)_N[0-9]+', ff[subject][2]).groups()
        must(f'({x}, {y})' == advisory_site, 'wide pending placement differs from the native advisory')
    if layout == COMBINED_LAYOUT:
        must({n: ff[n][2] for n in ff} == {P:'FF_X85_Y26_N7'},
             'unexpected combined pending placement')
    if layout == DISC_WIDE_LAYOUT:
        must(ff[P][2] == 'FF_X80_Y22_N50', 'unknown disc pending FF site')
    if layout == B99D_WIDE_LAYOUT:
        must({n: ff[n][2] for n in ff} == B99D_WIDE_SITES, 'unknown b99d pending pair FF sites')
    if layout == CITY_WIDE_LAYOUT:
        must({n: ff[n][2] for n in ff} == CITY_WIDE_SITES, 'unknown City pending reset FF sites')
    if layout == ROAD_WIDE_LAYOUT:
        must({n: ff[n][2] for n in ff} == ROAD_WIDE_SITES, 'unknown road pending reset FF sites')
    if layout == OPB_WIDE_LAYOUT:
        must({n: ff[n][2] for n in ff} == OPB_WIDE_SITES, 'unknown OPB pending reset FF sites')
    must(not truncated,'bounded physical function evidence truncated')
    return {'atoms':ff,'raw_common_input_signature':ni[P],'direct_physical_Q_edges':qe}


def wide_terminal_digest(terminals):
    return len(terminals), hashlib.sha256(('\n'.join(sorted(terminals)) + '\n').encode()).hexdigest()


def wide_timing(path, *, layout=None):
    loads, _, clear_replica, _ = wide_layout_roles(layout)
    roles = set(loads)
    cone=defaultdict(set); clocks={}; regs={}; aps={}; async_terms=defaultdict(set)
    async_pins=defaultdict(set); pins=defaultdict(dict); roots=defaultdict(set); counts={}; results={}
    for tag,*x in rows(path):
        if tag=='TQREG':
            n,kind=x; must(n not in regs and n in roles and kind=='tennm_ff','bad TQ reset FF');regs[n]=kind
        elif tag=='CLK':
            n,clk,period,wave=x
            must(n in roles and n not in clocks and clk==H and Decimal(period)==10 and
                 tuple(map(Decimal,wave.split()))==(0,5),'wrong exact reset FF clock')
            clocks[n]=clk
        elif tag in ('INFAN','OUTFAN'):
            n,v=x;must(n in roles and v and v not in cone[n,tag],'duplicate exact TQ terminal');cone[n,tag].add(v)
        elif tag=='INPUT_PIN':
            n,p,s=x;must(n in roles and p.startswith(n+'|') and p not in pins[n],'bad FF pin census');pins[n][p]=s
        elif tag=='PIN_ROOT':
            n,p,r=x;must(p in pins[n] and r not in roots[n,p],'bad FF pin root');roots[n,p].add(r)
        elif tag=='ASYNC':
            n,bound,hits=x
            must(n in roles and n not in aps and int(bound)>0 and int(hits)>=0,'incomplete async census')
            aps[n]=(int(bound),int(hits))
        elif tag=='ASYNC_TERM':
            n,t=x;must(n in roles and t not in async_terms[n],'duped async terminal');async_terms[n].add(t)
        elif tag=='ASYNC_PIN':
            n,t,pin=x;must(t in async_terms[n] and pin.rsplit('|',1)[-1] in PENDING_ASYNC and pin not in async_pins[n,t],'bad actual async pin')
            async_pins[n,t].add(pin)
        elif tag=='COUNT':
            m,r,n,k,c=x;key=(m,r,n,k)
            must(key not in counts and c=='1','empty or repeated native timing result');counts[key]=1
        elif tag=='TIMING':
            m,r,n,k,src,dst,fc,tc,slack,points=x;key=m,r,n,k
            must(key in counts and key not in results and m in CORNERS and
                 re.fullmatch(r'[+]?[0-9]+\.[0-9]+',slack),'negative or malformed timing path')
            pts = points.split(';')
            must(len(pts) >= 4 and pts[:2] == [src, src + '|q'], 'missing exact physical Q launch pin')
            if r=='async':
                origin,p=n.split(' -> ',1)
                must(origin in roles and p in {v for (o,t),z in async_pins.items() if o==origin for v in z} and
                     src==origin and dst in (p,p.rsplit('|',1)[0]) and fc==H and tc in (H,R) and
                     k in ('recovery','removal') and p in pts,'async result missing exact register pin or clock')
            else:
                must(n in roles and k in ('setup','hold') and fc in (H,R) and tc in (H,R),
                     'unexpected reset timing clock or role')
                if r=='outgoing':
                    peer = dst.removesuffix('|d')
                    sync_pin = pts[-2] in {peer + '|' + pin for pin in ('d', 'sclr', 'ena', 'sload')}
                    # The native M20K registered input names the atom pin
                    # separately from its TimeQuest endpoint ~reg0.
                    m20k_input = (re.search(r'\|ram_block2a[0-9]+~reg0$', peer) is not None and
                                  pts[-2] == peer.removesuffix('~reg0') + '|portadatain[0]')
                    must(src == n and peer in cone[n, 'OUTFAN'] and fc == H and pts[-1] == peer and
                         (sync_pin or m20k_input), 'outgoing path outside observed synchronous role')
                elif r in ('incoming','data'):
                    must(dst in (n, n+'|d') and src in cone[n, 'INFAN'] and tc == H and
                         pts[-1] == n and pts[-2] in {n + '|d', n + '|sclr'},
                         'incoming path outside observed synchronous role')
                    if r=='data':must(n+'|d' in pts,'missing exact physical D arrival point')
                else:raise ValueError('unrecognized timing role')
            results[key]=Decimal(slack)
        else:raise ValueError('unknown TimeQuest row')
    must(set(regs)==set(clocks)==set(aps)==roles and len(set(a for a,_ in aps.values()))==1,'incomplete pending clock/async inventory')
    must(all(len(async_terms[n])==aps[n][1] and all(async_pins[n,t] for t in async_terms[n]) for n in roles),
         'async physical endpoints incomplete')
    pin_roles={}
    for role in roles:
        must(pins[role]=={role+'|'+s:s for s in ('clk','d','sclr')},'unexpected functional TimeQuest FF input pins')
        pin_roles[role]={s:sorted(roots[role,role+'|'+s]) for s in ('clk','d','sclr')}
        must(pin_roles[role]['clk']==[G+'fabric_pll|machine_pll|tennm_ph2_iopll~c1cntr_reg'] and
             set(pin_roles[role]['sclr'])=={G+'fabric_reset|sync_regs[1]', WR, F_COPY if clear_replica else F},
             'unexpected physical clock or synchronous-clear roots')
    must(all(pin_roles[P]==pin_roles[n] for n in roles),'physical registered pins have different terminal roots')
    exp={(m,r,n,k) for m in CORNERS for r in ('incoming','outgoing','data') for n in roles for k in ('setup','hold')}
    exp|={(m,'async',f'{n} -> {p}',k) for m in CORNERS for (n,_),pp in async_pins.items()
          for p in pp for k in ('recovery','removal')}
    must(set(counts)==set(results)==exp,'timing does not cover every required role/corner/kind')
    scopes = PENDING_SCOPES
    if layout == COMBINED_LAYOUT:
        # CDDA pop advances the synchronous GD-ROM FIFO read side.
        scopes += tuple(G+'console|gdrom|audio_'+leaf for leaf in
                        ('fifo_rtl_0|', 'read[', 'fill[', 'valid'))
    must(all(cone[n,'INFAN'] and cone[n,'OUTFAN'] and
             all(x.startswith(scopes) for x in cone[n,'OUTFAN']) for n in roles),'unreviewed terminal section')
    must(all(not async_terms[n] for n in roles), 'unreviewed asynchronous wide reset pending load')
    if layout == COMBINED_LAYOUT:
        must(cone[P,'INFAN']==COMBINED_INPUTS and set(pin_roles[P]['d'])==COMBINED_DATA and
             {P,WAVE_REG+'group|sealed'}<=cone[P,'OUTFAN'] and aps=={P:(2340,0)},
             'unexpected combined pending inputs, feedback or async census')
    elif layout == DISC_WIDE_LAYOUT:
        seal = WAVE_REG+'group|sealed'
        must(cone[P,'INFAN']==DISC_INPUTS and set(pin_roles[P]['d'])==DISC_DATA_ROOTS and
             {P,seal,seal+'~DUPLICATE'}<=cone[P,'OUTFAN'] and aps=={P:(2688,0)},
             'unexpected disc pending feedback, D pins or async census')
    else:
        must(cone[P,'INFAN']==cone[PD,'INFAN'] and
             pending_roots(cone[P,'INFAN'],layout==CITY_WIDE_LAYOUT,layout==ROAD_WIDE_LAYOUT,layout==OPB_WIDE_LAYOUT),
             'different or unreviewed transitive reset root inventories')
        original_only = cone[P, 'OUTFAN'] - cone[PD, 'OUTFAN']
        if layout == CITY_WIDE_LAYOUT:
            must(not original_only and cone[P,'OUTFAN']==roles and
                 set(pin_roles[P]['d'])==CITY_DATA_ROOTS and all(v==(2673,0) for v in aps.values()),
                 'unexpected City pending feedback, D pins or async census')
        elif layout == OPB_WIDE_LAYOUT:
            seal = WAVE_REG+'group|sealed'
            must(not original_only and cone[P,'OUTFAN']=={seal,seal+'~DUPLICATE'} and
                 roles<=cone[PD,'OUTFAN'] and set(pin_roles[P]['d'])==OPB_DATA_ROOTS and
                 all(v==(2706,0) for v in aps.values()), 'unexpected OPB pending feedback, D pins or async census')
        elif layout == ROAD_WIDE_LAYOUT:
            seal = WAVE_REG+'group|sealed'
            must(cone[PD,'OUTFAN']=={P,PD,seal,seal+'~DUPLICATE'} and cone[PD,'OUTFAN']<=cone[P,'OUTFAN'] and
                 set(pin_roles[P]['d'])==ROAD_DATA_ROOTS and all(v==(2707,0) for v in aps.values()),
                 'unexpected road pending feedback, D pins or async census')
        elif layout == B99D_WIDE_LAYOUT:
            must({P, PD} <= original_only and
                 all(x.startswith(G + 'console|aica|cpu|') for x in original_only - {P, PD}) and
                 wide_terminal_digest(original_only) == B99D_WIDE_ORIGINAL_ONLY,
                 'wide reset original terminal redistribution differs')
        else:
            must(original_only == ({P, PD} if clear_replica else set()),
                 'wide reset original terminal redistribution differs')
    for n in roles:
        actual = cone[n, 'OUTFAN']
        must(wide_terminal_digest(actual) == loads[n], 'unreviewed complete wide reset terminal inventory')
    return {'clock':H,'inputs':sorted(cone[P,'INFAN']),'functional_pin_roots':pin_roles[P],
            'terminal_loads':{n:sorted(cone[n,'OUTFAN']) for n in roles},
            'async_pins':{n:sorted({p for (o,_),z in async_pins.items() if o==n for p in z}) for n in roles},
            'timing_count':len(results),'minimum_ns':{k:str(min(v for key,v in results.items() if key[-1]==k))
                   for k in sorted({key[-1] for key in results})}}



def verify_wide_pending(out, legacy_edges=None, *, layout=None):
    """Prove the sampled physical reset allocation and its full local use."""
    cmp = wide_cmp(out / 'cmp.tsv', layout=layout)
    timing = wide_timing(out / 'timing.tsv', layout=layout)
    loads, _, _, _ = wide_layout_roles(layout)
    if legacy_edges is not None:
        for n in loads:
            must(set(timing['inputs']) == legacy_edges[n, 'in'] and
                 set(timing['terminal_loads'][n]) == legacy_edges[n, 'out'],
                 'legacy wet reset topology disagrees with exact wide pending proof')
    return {
        'advisory': P if layout in (ROAD_WIDE_LAYOUT,DISC_WIDE_LAYOUT,COMBINED_LAYOUT) else PD,
        'clock': timing['clock'],
        **({'data_sources':timing['functional_pin_roots']['d']} if layout in (CITY_WIDE_LAYOUT,ROAD_WIDE_LAYOUT,OPB_WIDE_LAYOUT,DISC_WIDE_LAYOUT,COMBINED_LAYOUT) else {}),
        'physical_sites': {n: cmp['atoms'][n][2] for n in sorted(loads)},
        'direct_physical_Q_load_counts': {n: len(cmp['direct_physical_Q_edges'][n]) for n in sorted(loads)},
        'terminal_loads': {n: {'count': loads[n][0], 'sha256': loads[n][1]}
                           for n in sorted(loads)},
        'async_pins': timing['async_pins'],
        'timing_count': timing['timing_count'],
        'minimum_ns': timing['minimum_ns'],
    }


HERE = Path(__file__).resolve().parent
POLICY = "de25-wet-reset-roles-v2"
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


def report_names(wide_pending, pending_sources=False):
    return (REPORTS | ({'cmp.tsv', 'timing.tsv'} if wide_pending else set()) |
            ({PENDING_SOURCE_REPORT} if pending_sources else set()))


def command(tool, project_copy, reports, *, wide_pending=False, single=False, hps_only=False):
    must(not single or wide_pending, 'single pending needs the full native proof')
    return [str(tool), "-t", str(HERE / "wet-reset.tcl"), str(project_copy / PROJECT), str(reports),
            *(["single-pending" if single else "wide-pending"] if wide_pending else [""] if hps_only else []),
            *(["hps-only"] if hps_only else [])]


def wide_pending_advisory(directory, project_copy, record, *, city=False, road=False, opb=False, disc=False, combined=False):
    """Select the additional reviewed evidence, not an admission by rule/name."""
    drc = directory / PROJECT / WIDE_DRC
    must(sum((city,road,opb,disc,combined))<=1, 'ambiguous pending fit')
    fixed = city or road or opb or disc or combined
    if fixed:
        must(drc.is_file() and not drc.is_symlink(), 'missing City pending DRC')
    if not drc.exists():
        # The enclosing real fitted bindings require this artifact already.
        # Leave the legacy no-advisory shape usable by focused report fixtures.
        return None
    data = contents(drc)
    text = data.decode()
    subject = P if road or disc or combined else PD
    if combined:
        from boards.de25nano.dreamcast.signoff import CITY_RAM_REPORTS
        drc_sha = CITY_RAM_REPORTS[wet_routes_signoff.COMBINED_RECORD][1]
        must(hashlib.sha256(data).hexdigest()==drc_sha and subject in text, 'wrong combined pending DRC')
    elif disc:
        from boards.de25nano.dreamcast.signoff import CITY_RAM_REPORTS
        drc_sha = CITY_RAM_REPORTS[wet_routes_signoff.DISC_RECORD][1]
        must(hashlib.sha256(data).hexdigest()==drc_sha and subject in text, 'wrong disc pending DRC')
    elif opb:
        from boards.de25nano.dreamcast.signoff import CITY_RAM_REPORTS
        drc_sha = CITY_RAM_REPORTS[wet_routes_signoff.OPB_RECORD][1]
        must(not (city or road) and hashlib.sha256(data).hexdigest()==drc_sha and subject in text,
             'wrong OPB pending DRC')
    elif city or road:
        from boards.de25nano.dreamcast.signoff import CityControllerPhysicalProof, RoadControllerPhysicalProof
        controller = RoadControllerPhysicalProof if road else CityControllerPhysicalProof
        must(not (city and road) and hashlib.sha256(data).hexdigest()==controller.DRC_SHA and subject in text,
             'wrong City pending DRC')
    if subject not in text:
        return None
    cols, findings = machine_findings.table(text, 'TMC-20602')
    relevant = [row for row in findings if row[0] == subject]
    if combined:
        must(relevant==[list(COMBINED_DRC)] and not any(row[0]==PD for row in findings),
             'different combined pending reset advisory')
    elif disc:
        must(relevant==[list(DISC_WIDE_DRC)] and not any(row[0]==PD for row in findings),
             'different disc pending reset advisory')
    elif opb:
        must(relevant == [list(OPB_WIDE_DRC)] and not any(row[0]==P for row in findings),
             'different OPB pending reset advisory')
    elif road:
        must(relevant == [list(ROAD_WIDE_DRC)] and not any(row[0]==PD for row in findings),
             'different road pending reset advisory')
    elif city:
        must(relevant == [list(CITY_WIDE_DRC)], 'different City pending reset advisory')
    else:
        must(len(cols) >= 4 and cols[:3] == ['Register Name', 'Register Location', 'Number of Endpoints'] and
             cols[-1] == 'Waived' and len(relevant) == 1 and len(relevant[0]) == len(cols) and
             relevant[0][-1] == '' and (relevant[0][2] == WIDE_DRC_COUNT or
                                        tuple(relevant[0][1:3]) == REPLICATED_CLEAR_DRC or
                                        tuple(relevant[0]) in (DIRECT_CLEAR_DRC, B99D_WIDE_DRC)),
             'unreviewed or waived wide reset pending DRC role')
    must(contents(project_copy / PROJECT / WIDE_DRC) == data,
         'wide pending copied DRC differs from selected fit')
    must(record.get('source_inputs', {}).get(WIDE_SVC_SOURCE) == WIDE_SVC_SHA and
         all(digest(root / PROJECT / 'dreamcast/fes_dreamcast_aica_wave_service.sv') == WIDE_SVC_SHA
             for root in (directory, project_copy)), 'changed wide reset pending source function')
    reviewed_sources = {}
    if fixed or tuple(relevant[0]) == B99D_WIDE_DRC:
        from boards.de25nano.dreamcast.wet_pvr_reset import TMC_COLUMNS
        count = re.findall(r'^; TMC-20602 - [^;]+; Low\s*;\s*(\d+)\s*;\s*(\d+)\s*;', text, re.M)
        must(cols == TMC_COLUMNS and count == [(str(len(findings)), '0')] and
             all(len(r) == len(cols) and not r[-1] for r in findings) and
             len({r[0] for r in findings}) == len(findings),
             'wide reset needs a complete unwaived TMC inventory')
        source_inputs = record.get('source_inputs', {})
        sources = CITY_WIDE_SOURCES if fixed else B99D_WIDE_SOURCES
        if combined:
            sources = sources | {'boards/de25nano/dreamcast/fes_dreamcast_gdrom.sv':
                                 'e66bbd426e4b47b2a1d9f340c26531f299cdad2ccdcd408fcd62f2578e0910cf'}
        for name, sha in sources.items():
            must(source_inputs.get(name) == sha and
                 all(digest(root / PROJECT / 'dreamcast' / Path(name).name) == sha
                     for root in (directory, project_copy)), 'changed City wide reset consumer source' if fixed else 'changed b99d wide reset consumer source')
        reviewed_sources = {'reviewed_consumer_sources_sha256': sources}
        layout = (COMBINED_LAYOUT if combined else DISC_WIDE_LAYOUT if disc else OPB_WIDE_LAYOUT if opb else ROAD_WIDE_LAYOUT if road else
                  CITY_WIDE_LAYOUT if city else B99D_WIDE_LAYOUT)
    else:
        layout = (DIRECT_CLEAR_LAYOUT if tuple(relevant[0]) == DIRECT_CLEAR_DRC else
                  REPLICATED_CLEAR_LAYOUT if tuple(relevant[0][1:3]) == REPLICATED_CLEAR_DRC else None)
    return {'row': relevant[0], 'report_sha256': hashlib.sha256(data).hexdigest(),
            'reviewed_source_sha256': WIDE_SVC_SHA, **reviewed_sources,
            **({'layout': layout} if layout else {})}


def pending_record(fit):
    if wet_routes_signoff.combined_fit(fit):
        return wet_routes_signoff.COMBINED_RECORD
    if wet_routes_signoff.opb_fit(fit):
        return wet_routes_signoff.OPB_RECORD
    return wet_routes_signoff.city_record(fit)


def selected_fit(directory, project_copy, bindings):
    """Bind the fit and the build record that authorizes this exact profile."""
    must(directory != project_copy and directory not in project_copy.parents and
         project_copy not in directory.parents, "wet reset needs a separate fitted project copy")
    record = contents(directory.parent / "build-inputs.json")
    fields = json.loads(record)
    must(fields["parameters"].get(PROFILE_KEY) == PROFILE,
         "wet reset sidecar requires the fixed wet WIP profile")
    must(record == contents(project_copy.parent / "build-inputs.json"),
         "wet reset copied build record differs")
    fit = bindings(directory)
    must(fit == bindings(project_copy), "wet reset private project copy differs from fitted bindings")
    selected = pending_record(fit)
    if selected:
        must(hashlib.sha256(record).hexdigest()==selected, 'changed City hardware record')
    wide = wide_pending_advisory(directory, project_copy, fields,
                                 city=selected==wet_routes_signoff.CITY_RECORD,
                                 road=selected==wet_routes_signoff.ROAD_RECORD,
                                 opb=selected==wet_routes_signoff.OPB_RECORD,
                                 disc=selected==wet_routes_signoff.DISC_RECORD,
                                 combined=selected==wet_routes_signoff.COMBINED_RECORD)
    return {"fit_bindings": fit, "build_inputs_sha256": hashlib.sha256(record).hexdigest(),
            **({"wide_pending_advisory": wide} if wide else {})}

def read_reset_roles(fit, output):
    reports = output / "reports"
    advisory = fit.get('wide_pending_advisory')
    wide = advisory is not None
    selected = pending_record(fit['fit_bindings'])
    expected = {COMBINED_LAYOUT:wet_routes_signoff.COMBINED_RECORD,
                CITY_WIDE_LAYOUT:wet_routes_signoff.CITY_RECORD,
                ROAD_WIDE_LAYOUT:wet_routes_signoff.ROAD_RECORD,
                DISC_WIDE_LAYOUT:wet_routes_signoff.DISC_RECORD,
                OPB_WIDE_LAYOUT:wet_routes_signoff.OPB_RECORD}.get(advisory.get('layout') if wide else None)
    must(selected==expected,
         'City pending proof and selected hardware disagree')
    result = inspect(reports, wide_pending=wide, wide_layout=advisory.get('layout') if wide else None,
                     area_pending=wet_routes_signoff.area_fit(fit['fit_bindings']),
                     hps_only=combined_fit(fit['fit_bindings']))
    if wide:
        result['wide_pending_replica']['drc_binding'] = fit['wide_pending_advisory']
    return result


def fabric_clear_replica(directory, project_copy, output, tool, *, collect=False):
    from boards.de25nano.dreamcast import wet_wave_reset_replica as replica

    project = project_copy / PROJECT
    original = directory / PROJECT
    native = output / 'fabric-clear-copy'
    log_path = output / 'fabric-clear-copy.log'
    record = json.loads(contents(directory.parent / 'build-inputs.json'))
    def immutable_inputs():
        source = replica.source_bindings(original)
        must(source == replica.source_bindings(project) and
             record['source_inputs'][WIDE_SVC_SOURCE] == source[replica.SOURCE],
             'fabric clear replica staged source differs from the original fitted record')
        return {'tool': digest(tool), 'collector': digest(replica.TCL),
                'verifier': digest(Path(replica.__file__)), 'source': source}
    inputs = immutable_inputs()
    argv = [str(tool), '-t', str(replica.TCL), str(project), str(native)]
    if collect:
        with log_path.open('xb') as log:
            subprocess.run(argv, stdout=log, stderr=subprocess.STDOUT, check=True, timeout=600)
    result = replica.inspect(native)
    must(immutable_inputs() == inputs, 'fabric clear replica tool, collector or staged source changed')
    return {'inputs': inputs, 'command': argv, 'native_log_sha256': digest(log_path),
            'reports_sha256': {name: digest(native / name) for name in sorted(replica.report_names())},
            'result': result}


def build_receipt(fit, inputs, argv, output, result, replica):
    reports = output / 'reports'
    wide = 'wide_pending_advisory' in fit
    must((result.get('wave_clear_replica_required') == F_COPY) == (replica is not None),
         'missing or unexpected physical fabric clear replica proof')
    if replica:
        result = {**result, 'fabric_clear_replica': replica['result']}
    return {
        "policy": POLICY,
        "fit": fit,
        "inputs_sha256": inputs,
        "command": argv,
        "native_log_sha256": digest(output / "native.log"),
        "reports_sha256": {name: digest(reports / name) for name in sorted(
            report_names(wide, 'pending_source_replicas' in result))},
        "result": result,
        **({'fabric_clear_replica': replica} if replica else {}),
    }


def input_digests(tool, *, wide_pending=False):
    return {"tool": digest(tool), "collector": digest(HERE / "wet-reset.tcl"),
            "verifier": digest(Path(__file__)),
            **({"pending_source_verifier": digest(Path(wet_routes_signoff.__file__))} if not wide_pending else {}),
            **({"wide_pending_collector": digest(HERE / "wet-pending-reset.tcl")} if wide_pending else {})}


def collect(directory, project_copy, output, tool, bindings):
    """Collect from the caller's separate fitted project clone; never open the original DB."""
    directory, project_copy, output, tool = (Path(p).resolve() for p in (directory, project_copy, output, tool))
    must(output not in (directory, project_copy) and directory not in output.parents and
         project_copy not in output.parents, "wet reset reports must be outside fitted projects")
    fit = selected_fit(directory, project_copy, bindings)
    wide = 'wide_pending_advisory' in fit
    inputs = input_digests(tool, wide_pending=wide)
    argv = command(tool, project_copy, output / "reports", wide_pending=wide,
                   single=fit.get("wide_pending_advisory",{}).get("layout") in (DISC_WIDE_LAYOUT,COMBINED_LAYOUT),
                   hps_only=combined_fit(fit["fit_bindings"]))
    output.mkdir()
    with (output / "native.log").open("xb") as log:
        subprocess.run(argv, stdout=log, stderr=subprocess.STDOUT, check=True, timeout=600)
    result = read_reset_roles(fit, output)
    replica = (fabric_clear_replica(directory, project_copy, output, tool, collect=True)
               if result.get('wave_clear_replica_required') else None)
    must(fit == selected_fit(directory, project_copy, bindings) and inputs == input_digests(tool, wide_pending=wide),
         "fit or native inputs changed while collecting wet reset proof")
    receipt = build_receipt(fit, inputs, argv, output, result, replica)
    (output / "receipt.json").write_text(json.dumps(receipt, sort_keys=True, indent=2) + "\n")


def verify(directory, project_copy, output, tool, bindings):
    """Verify fresh fitted evidence against the selected canonical build and tool."""
    directory, project_copy, output, tool = (Path(p).resolve() for p in (directory, project_copy, output, tool))
    path = output / "receipt.json"
    data = contents(path)
    fit = selected_fit(directory, project_copy, bindings)
    wide = 'wide_pending_advisory' in fit
    inputs = input_digests(tool, wide_pending=wide)
    result = read_reset_roles(fit, output)
    required = result.get('wave_clear_replica_required') == F_COPY
    inventory = {"reports", "native.log", "receipt.json"}
    if required:
        inventory.update(('fabric-clear-copy', 'fabric-clear-copy.log'))
    must(output.is_dir() and not output.is_symlink() and {p.name for p in output.iterdir()} == inventory,
         "unexpected wet reset sidecar inventory")
    replica = fabric_clear_replica(directory, project_copy, output, tool) if required else None
    actual = build_receipt(fit, inputs, command(tool, project_copy, output / "reports", wide_pending=wide,
                   single=fit.get("wide_pending_advisory",{}).get("layout") in (DISC_WIDE_LAYOUT,COMBINED_LAYOUT),
                   hps_only=combined_fit(fit["fit_bindings"])),
                           output, result, replica)
    must(json.loads(data) == actual, "wet reset receipt differs from fitted inputs, outputs or command")
    return {"policy": POLICY, "receipt_sha256": hashlib.sha256(data).hexdigest(), **actual["result"]}
