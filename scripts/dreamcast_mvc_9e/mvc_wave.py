"""Placement-specific additions to wet_wave_cdc for the Marvel polygon-read fit."""
from boards.de25nano.dreamcast.wet_wave_cdc import *


def combined_launches(root):
    # The bulk toggle feeds back and drives stage zero. The sole bridge reply
    # on CLOCK0_50 drives reply_sync[0] and the i4482~2xsyn feedback LUT.
    for name, count, expected in (
            ('bulk-launch-cmp.tsv',28,'b26aec8956a53b4a77b2ecf4dc3a88b21bd42934bc9b415a456ad3cc295c3961'),
            ('reply-launch-cmp.tsv',10,'b8c87d893641de615b9a737bae955bf3a65fea460d14c4ba6ff68e277d890fea')):
        raw=tsv(root/name)
        contents=''.join('\t'.join(row)+'\n' for row in sorted(raw)).encode()
        need(len(raw)==count and hashlib.sha256(contents).hexdigest()==expected,
             'changed combined wave completion or bridge reply launch')

def numeric_paths(report, bulk_outputs=(), reply_outputs=OUTPUTS, *, fab_outputs=None, fab_live=None,
                  init_outputs=(), request_source=REQ_BASE, city=False, road=False, opb=False, combined=False):
    fab_outputs={FAB_BASE} if fab_outputs is None else fab_outputs
    fab_live=dict.fromkeys(FAB_LIVE,FAB_BASE) if fab_live is None else fab_live
    arcs=[(role,fab_live[b] if role=='live_cross' and a==FAB_BASE else a,b,x,y)
          for role,a,b,x,y in expected_arcs()]
    if request_source == REQ_COPY:
        arcs=[(role,REQ_COPY if (a,b)==(REQ_BASE,REQ_STAGE0) else a,b,x,y) for role,a,b,x,y in arcs]
    if request_source == REQ_COPY and not (city or opb or combined):
        if not road:
            arcs.append(('bridge_control_release',REQ_STAGE0,REQ_RELEASE+'~DUPLICATE','ref50','ref50'))
        arcs.append(('live_release',BULK_LIVE_FIRST,BULK_LIVE_RELEASE+'~DUPLICATE','ref50','ref50'))
    if FAB_COPY in fab_outputs:
        arcs.append(('local_reset_release',FAB_SRC,FAB_COPY,'holly','holly'))
    if BASE+'~DUPLICATE' in reply_outputs:
        arcs.append(('bridge_control_release',SRC,BASE+'~DUPLICATE','holly','holly'))
    if BULK_COPY in bulk_outputs:
        arcs.append(('bulk_complete',BULK_SRC,BULK_COPY,'holly','holly'))
    if INIT_COPY in init_outputs:
        arcs.append((INIT_ROLE,INIT_ZERO,INIT_COPY,'holly','holly'))
    expected={(c,k,role,a,b,CLOCKS[x],CLOCKS[y]) for c in CORNERS for k in KINDS for role,a,b,x,y in arcs}
    rows=tsv(report)
    need(rows.pop(0)==['corner','kind','role','source','sink','from_clock','to_clock','slack_ns'],'wrong wave timing schema')
    seen={}
    for c,k,role,a,b,x,y,s in rows:
        key=c,k,role,a,b.removesuffix('|d'),x,y
        need(key in expected and key not in seen,'unexpected or duplicate exact fitted wave arc')
        seen[key]=nonnegative(s)
    need(set(seen)==expected,'incomplete exact fitted wave arcs')
    return seen

def review_request(root, *, city=False, road=False, opb=False, disc=False, combined=False):
    """Prove a single physical Holly launch and its exact REF stage-0 D."""
    rows=tsv(root/'request-topology.tsv')
    entries=set(map(tuple,rows))
    need(len(entries)==len(rows),'duplicate request source topology row')
    members={r[1] for r in rows if len(r)==2 and r[0]=='REG'}
    need(members in ({REQ_BASE},{REQ_BASE,REQ_COPY}),'unexpected fitted request source inventory')
    fanouts={tuple(r) for r in rows if len(r)==3 and r[0]=='FANOUT'}
    source = REQ_COPY if ('D_ROOT',REQ_STAGE0,REQ_COPY) in entries else REQ_BASE
    releases = release_inventory(city,road,opb)
    if combined:
        need(source==REQ_BASE and members=={REQ_BASE},'expected single request launch')
    need(not (city or road or opb) or source==REQ_COPY, 'missing City physical request launch')
    feedback = REQ_BASE if source==REQ_COPY else REQ_COPY
    if source==REQ_COPY:
        need(members == {REQ_BASE,REQ_COPY},'missing original wave request')
        for file,expected in releases.items():
            raw = tsv(root/file)
            contents = ''.join('\t'.join(row)+'\n' for row in sorted(raw)).encode()
            need((len(raw),hashlib.sha256(contents).hexdigest())==expected,
                 'unexpected physical request/FIFO release topology '+file)
    required={('REG',n) for n in members}|{('CLOCK',n,H) for n in members}|{
        ('D_CONNECTION',source,REQ_STAGE0,REQ_STAGE0+'|d'),
        ('D_ROOT',REQ_STAGE0,source), ('D_DIRECT',REQ_STAGE0,source)}
    need(entries==required|fanouts and ('FANOUT',source,REQ_STAGE0) in fanouts
         and all(src in members and (not sink.startswith(REQ_BRIDGE+'request_sync') or
             (src,sink)==(source,REQ_STAGE0)) for _,src,sink in fanouts),
         'unexpected exact request D source or terminal fanout')
    if REQ_COPY in members:
        need(fanouts=={('FANOUT',source,REQ_STAGE0),('FANOUT',feedback,REQ_BASE),
                       ('FANOUT',feedback,REQ_COPY)},'unexpected fitted request feedback fanout')
    regs,pins,ports,out,edges={}, {}, {}, {}, set()
    for tag,role,n,*rest in tsv(root/'request-cmp.tsv'):
        need(role==REQ_BASE and n in members,'unknown physical request source')
        if tag=='REG':
            need(len(rest)==3 and n not in regs,'duplicate or malformed request CMP cell')
            atom,primitive,site=rest
            need(atom.isdecimal() and primitive=='FF' and re.fullmatch(r'FF_X\d+_Y\d+_N\d+',site),
                 'invalid fitted request FF')
            regs[n]=(atom,site); pins[n]={}; ports[n]=set()
        elif tag=='IN':
            need(len(rest)==10 and n in regs,'malformed request CMP pin')
            port,func,literal,gnd,vcc,invert,driver,op,origin,signal=rest
            need(port.isdecimal() and port not in ports[n] and func not in pins[n] and not literal
                 and (gnd,vcc,invert)==('0','0','0'),'bad request CMP pin identity or polarity')
            ports[n].add(port)
            if (func,port,driver,op,origin,signal)==('ENA','7','','','',''):
                need(n==REQ_BASE,'unexpected optional request replica enable')
                continue
            need(driver.isdecimal() and op.isdecimal() and origin and signal,'partial request CMP driver')
            pins[n][func]=(driver,op,origin,signal)
        elif tag=='OUT':
            need(len(rest)==4 and n in regs and n not in out,'malformed request CMP output')
            o,func,signal,count=rest
            need(o.isdecimal() and func=='Q' and signal==n and count.isdecimal(),'invalid request CMP Q')
            out[n]=(o,int(count))
        elif tag=='Q':
            need(len(rest)==6 and n in out and rest[0]==out[n][0]
                 and all(v.isdecimal() for v in rest[1:3]),'invalid request CMP receiver')
            item=(n,*rest)
            need(item not in edges,'duplicate request CMP receiver')
            edges.add(item)
        else:
            raise ValueError('unknown request CMP row')
    need(set(regs)==set(out)==members and all(len({v[i] for v in regs.values()})==len(members) for i in (0,1))
         and all(sum(e[0]==n for e in edges)==out[n][1] for n in members),
         'incomplete request physical inventory')
    base=pins[REQ_BASE]
    need(set(base)=={'CLK','D','SCLR'} and base['CLK'][-2:]==(PLL,PLL+'~O_OUT_CLK1')
         and base['SCLR'][-2:]==(PREFIX+'transport_fab',)*2 and base['D'][2].startswith(REQ_BRIDGE),
         'wrong fitted request clock, data or clear')
    need({(e[0],*e[-3:]) for e in edges if e[-3].startswith(REQ_BRIDGE+'request_sync')}==
         {(source,REQ_STAGE0,'FF','D')},'unexpected fitted request synchronizer Q receiver')
    if disc or combined:
        driver = REQ_BRIDGE+'Select_101~0'
        need(members=={REQ_BASE} and source==REQ_BASE and base['D'][2:]==(driver,driver) and
             fanouts=={('FANOUT',source,n) for n in (REQ_STAGE0,source)} and len(edges)==2 and
             {(e[2],*e[-3:]) for e in edges if e[-2]=='LCELL_COMB'}=={(base['D'][0],driver,'LCELL_COMB','DATAC' if combined else 'DATAB')},
             'unexpected disc request feedback or synchronizer')
    if REQ_COPY in members:
        need(base==pins[REQ_COPY],'request replica has different physical input driver')
        need({tuple(e[-3:]) for e in edges if e[0]==source}=={(REQ_STAGE0,'FF','D')},
             'unexpected original request Q receiver')
        d_atom,_,d_name,d_signal=base['D']
        feedback_pin = 'DATAE' if road or opb or source==REQ_BASE else 'DATAD' if city or combined else 'DATAC'
        need(d_name==d_signal==REQ_BRIDGE+'Select_101~0' and
             {(e[2],*e[-3:]) for e in edges if e[0]==feedback}==
             {(d_atom,d_name,'LCELL_COMB',feedback_pin)},'unexpected request replica Q receiver')
    return {'source':source,'d':REQ_STAGE0+'|d','sites':{n:site for n,(_,site) in regs.items()}}

def review_paths(root, *, city=False, road=False, opb=False, disc=False, combined=False):
    need(sum((city,road,opb,disc,combined))<=1, 'ambiguous wave timing layout')
    request=review_request(root,city=city,road=road,opb=opb,disc=disc,combined=combined)
    init_outputs=initialized_topology(root)
    fab_outputs,fab_live=fabric_topology(root)
    bulk_outputs=bulk_topology(root,fab_outputs)
    outputs=reply_topology(root)
    if combined:
        combined_launches(root)
        need(request['source']==REQ_BASE and fab_outputs=={FAB_BASE} and bulk_outputs=={BULK_BASE} and
             outputs=={BASE} and init_outputs=={INIT_BASE}, 'changed combined wave synchronizer layout')
    if disc:
        need(request['source']==REQ_BASE and fab_outputs=={FAB_BASE} and bulk_outputs=={BULK_BASE} and
             outputs=={BASE,BASE+'~DUPLICATE'} and init_outputs=={INIT_BASE},
             'changed disc request, reset, completion, reply or initialization stages')
    if opb:
        need(fab_outputs=={FAB_BASE} and bulk_outputs=={BULK_BASE} and outputs=={BASE} and
             init_outputs=={INIT_BASE}, 'changed OPB reset, completion, reply or initialization stages')
    if road:
        need(fab_outputs=={FAB_BASE} and bulk_outputs=={BULK_BASE} and outputs=={BASE,BASE+'~DUPLICATE'},
             'changed road reset, completion or reply stages')
    seen=numeric_paths(root/'paths.tsv',bulk_outputs,outputs,fab_outputs=fab_outputs,fab_live=fab_live,
                       init_outputs=init_outputs,request_source=request['source'],city=city,road=road,opb=opb,combined=combined)
    initialized=review_initialized(root,init_outputs,seen,city=city,road=road,opb=opb)
    bulk=review_bulk(root,bulk_outputs,seen)
    clocks=tsv(root/'clocks.tsv')
    need(clocks.pop(0)==['role','clock','period_ns','waveform','master','targets'] and len(clocks)==2,
         'wrong fitted wave clock inventory')
    actual={}
    for role,clock,period,wave,master,targets in clocks:
        need(role not in actual,'duplicate clock role')
        actual[role]=(clock,number(period),tuple(map(number,wave.split())),master,targets)
    need(actual=={'ref50':(REF,20,(0,10),'','CLOCK0_50'),
                  'holly':(H,10,(0,5),PLL+'|ref_clk0','{'+PLL+'|out_clk[1]}')},
         'wrong fitted wave clock identity, waveform or lineage')
    manifest=tsv(root/'reply-reports.tsv')
    need(manifest.pop(0)==['corner','kind','file'] and len(manifest)==8,'missing dedicated replica raw reports')
    pair_reports={}
    assignment={}
    all_sites=set()
    for c,k,path in manifest:
        m=re.fullmatch(r'reply-([0-3])-(setup|hold)\.rpt',path)
        need(c in CORNERS and k in KINDS and m and m[2]==k and (c,k) not in pair_reports,'wrong replica report manifest')
        raw=root/path
        need(raw.is_file() and not raw.is_symlink(),'missing or linked replica timing report')
        parsed=full_reply(raw.read_text(),k,c,outputs)
        need({n:v[0] for n,v in parsed.items()}=={n:seen[(c,k,'bridge_control_release',SRC,n,H,H)] for n in outputs},
             'replica full and numeric reports disagree')
        all_sites.add(tuple(sorted((n,*rest) for n,(_, *rest) in parsed.items())))
        pair_reports[c,k]=path
        if c in assignment:
            need(assignment[c]==m[1],'crossed setup and hold replica corners')
        assignment[c]=m[1]
    need(len(all_sites)==1 and len(set(assignment.values()))==4,'replica aliases or physical sites changed across corners')
    need('No constraints were ignored.' in (root/'ignored.rpt').read_text(),'unreviewed ignored CDC constraint')
    exceptions=(root/'exceptions.rpt').read_text()
    need('Report Exceptions Summary' in exceptions and PREFIX not in exceptions and CONSTRAINT not in exceptions,
         'unexpected explicit wave CDC timing exception')
    return {'arcs':len(seen)//(len(CORNERS)*len(KINDS)),'rows':len(seen),'bulk':bulk,'request':request,'initialized':initialized,'fabric_live_d_sources':fab_live,
            **({'bulk_live_release':BULK_LIVE_RELEASE if opb or disc else BULK_LIVE_RELEASE+'~DUPLICATE',
                'bulk_completion_source':PREFIX+'bulk_completion'} if road or opb or disc else {}),
            **({'bulk_completion_source':PREFIX+'bulk_completion'} if combined else {}),
            **({'fabric_clear_copy_used':FAB_COPY} if FAB_COPY in fab_outputs else {}),
            'sites':dict((n,{'source':a,'destination':b}) for n,a,b in next(iter(all_sites))),
            'minimum_ns':{k:str(min(v for key,v in seen.items() if key[1]==k)) for k in sorted(KINDS)},
            'reports':sorted(pair_reports.values())}
