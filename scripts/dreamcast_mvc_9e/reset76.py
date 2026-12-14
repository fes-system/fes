"""Placement-specific additions to wet_reset for the Marvel polygon-read fit."""
from boards.de25nano.dreamcast.wet_reset import *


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
    if wide_layout in (DISC_WIDE_LAYOUT,):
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

def verify_reset_cones(edges, *, wide_pending=False, has_copy=False, pending_sources=False, area_pending=False,
                       city=False, road=False, opb=False, disc=False, hps_only=False, combined=False):
    sdm, sections = wave_sources(hps_only)
    if combined:
        must(wide_pending and hps_only and not (city or road or opb or disc or has_copy or pending_sources or area_pending)
             and all(edges[n,"in"]==COMBINED_INPUTS and wide_terminal_digest(edges[n,"out"])==COMBINED_LOADS[n] for n in (P,PD)),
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
                    *(audio+f'fill[{i}]~DUPLICATE' for i in (1,2,3,6,9)), audio+'read[6]~DUPLICATE'}
        must({n for n in edges[PD,'out'] if n.startswith(audio)}==expected,
             'unexpected CDDA reset pending consumer')
        scopes[PD] = scopes[P] + (audio,)
    if has_copy:
        scopes[F_COPY] = sections
    for reg, allowed in scopes.items():
        must(edges[reg, 'out'] and all(node.startswith(allowed) for node in edges[reg, 'out']),
             'wet reset tension endpoint left its reviewed functional scope')

COMBINED_LAYOUT='diagnostic-9e9bf5c85'

COMBINED_DRC=(PD,'(80, 27)','9692','(102, 28)','16','160711','')

COMBINED_LOADS={
 P:(2,'01f7d134b0e5cd7d72ca1882bf93a4a3ef2c05d68bc60bf9a8adf4989714309b'),
 PD:(9789,'028620451ffbf8272394f1803150919bbb654149687683a5fb41dad772aaa54a')}

COMBINED_Q={P:{(WAVE_REG+'i14~0','LCELL_COMB','DATAF')},
 PD:{(WAVE_REG+'audio_muted~0','LCELL_COMB','DATAE'),(WAVE_REG+'group|i1916~2','LCELL_COMB','DATAB')}}

COMBINED_DATA={P,PD,G+'controller_sync[1]',G+'controller_sync[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X80_Y27_N0_I25_dff',
 G+'calibration_sync[1]',G+'fabric_reset|sync_regs[1]',
 G+'console|boot_loader|running',G+'console|boot_loader|running~DUPLICATE',
 *(WAVE_REG+f'storeq|occupancy[{i}]'+('~DUPLICATE' if i in (0,2) else '') for i in range(4)),
 *(WAVE_REG+f'look|outstanding[{i}]'+('~DUPLICATE' if i in (1,3) else '') for i in range(4)),
 *(WAVE_REG+x for x in ('storeq|owner.NONE','loader_owner','group|active~DUPLICATE','bridge|host_state.IDLE','bridge|reply_sync[1]'))}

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
        subject = P if layout in (ROAD_WIDE_LAYOUT, DISC_WIDE_LAYOUT) else PD
        x, y = re.fullmatch(r'FF_X([0-9]+)_Y([0-9]+)_N[0-9]+', ff[subject][2]).groups()
        must(f'({x}, {y})' == advisory_site, 'wide pending placement differs from the native advisory')
    if layout == COMBINED_LAYOUT:
        must({n: ff[n][2] for n in ff} == {P:"FF_X80_Y27_N8", PD:"FF_X80_Y27_N7"},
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
        must(cone[P,"INFAN"]==cone[PD,"INFAN"]==COMBINED_INPUTS and set(pin_roles[P]["d"])==COMBINED_DATA and
             cone[P,"OUTFAN"]=={P,PD} and {P,PD,WAVE_REG+"group|sealed"}<=cone[PD,"OUTFAN"] and aps=={P:(2773,0),PD:(2773,0)},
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
        'advisory': P if layout in (ROAD_WIDE_LAYOUT,DISC_WIDE_LAYOUT) else PD,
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
