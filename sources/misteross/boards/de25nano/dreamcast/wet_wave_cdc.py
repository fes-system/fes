"""Fixed wet wave exact arcs, reply replica physical paths and Gray skew."""
import csv
import hashlib
from decimal import Decimal
import json
from pathlib import Path
import re
import subprocess

from boards.de25nano.dreamcast.wet_sdram import CORNERS, KINDS, need, profile_identity, sha, _bind_fit

TCL=Path(__file__).with_suffix('.tcl')
POLICY='de25-wet-wave-cdc-v6'
PREFIX='dreamcast_guest|console|wave_service|'
H='dreamcast_guest|fabric_pll|machine_pll_outclk1'
REF='fes_video_inst|video_clock|iopll_0_refclk'
PLL='dreamcast_guest|fabric_pll|machine_pll|tennm_ph2_iopll'
CLOCKS={'holly':H,'ref50':REF}
SRC=PREFIX+'bridge|reply_sync[0]'
BASE=PREFIX+'bridge|reply_sync[1]'
OUTPUTS={BASE,BASE+'~DUPLICATE'}
BULK_SRC=PREFIX+'bulk_completion_sync[1]'
BULK_BASE=PREFIX+'bulk_completion_sync[2]'
BULK_COPY=BULK_BASE+'~DUPLICATE'
BULK_CLOCK=PLL+'~c1cntr_reg'
FAB_SRC=PREFIX+'fab_rst[0]'
FAB_BASE=PREFIX+'fab_rst[1]'
FAB_COPY=FAB_BASE+'~DUPLICATE'
FAB_LIVE={PREFIX+name for name in ('look|requests|wlive1','look|results|rlive1','bulk_writes|wlive1')}
FAB_REPORTS={'fab-topology.tsv','fab-cmp.tsv'}
BULK_RESET={FAB_BASE, 'dreamcast_guest|fabric_reset|sync_regs[1]',
            'dreamcast_guest|wave_reset|sync_regs[1]'}
BULK_REPORTS={'bulk-topology.tsv','bulk-reports.tsv','bulk-cmp.tsv'}
REQ_BRIDGE=PREFIX+'bridge|'
REQ_BASE=REQ_BRIDGE+'request_level'
REQ_COPY=REQ_BASE+'~DUPLICATE'
REQ_STAGE0=REQ_BRIDGE+'request_sync[0]'
REQ_RELEASE=REQ_BRIDGE+'request_sync[1]'
BULK_LIVE_FIRST=PREFIX+'bulk_writes|wlive1'
BULK_LIVE_RELEASE=PREFIX+'bulk_writes|wlive2'
# Native atom/pin inventories on the fixed area fit. The joined VO proof
# independently replays the FFs and the consumers. Preserve every atom id,
# port, inversion, literal input, direct output pin and destination.
AREA_RELEASE_CMP = {
    'request-release-cmp.tsv': (19,'e7e9868ac9405f9ec2f352052368c6ea27f256168f81c58d30d703349dbc7852'),
    'bulk-live-cmp.tsv': (21,'d9ecb1ac3d50403b6ae408e3f945e8c4c97f1d6bf0babaa5ea544d7677b58fce'),
}
# Exact CMP inventories for the two single-release chains on the City fit.
# Include FF coordinates, CLK/D polarity, ENA/SCLR and every Q destination.
CITY_RELEASE_CMP = {
    'request-release-cmp.tsv': (14,'720f33bf3b26204d74a680656a6b164620df37672682e16b03a71172d53e23d9'),
    'bulk-live-cmp.tsv': (15,'540cc953ee51819643a25cd373e3f41b0f2d3b2e06b7989f2537fd0151c07823'),
}
# The road fit duplicates the live release, not the request release. The
# original completion FF crosses to Holly and the copy feeds local feedback.
# Include both launch FFs and all three capture stages in the CMP inventory.
ROAD_RELEASE_CMP = {
    'request-release-cmp.tsv': (15,'ba890dbe92eac60504bdd0bb27c0c8add10c2c8ad81cc37c0259875492fc83a8'),
    'bulk-live-cmp.tsv': (21,'b091888d6b572dca43862bb459cda609b4e93abd43d974fcac6392638f8d013c'),
    'bulk-launch-cmp.tsv': (35,'a09f4f16251d507d946eea3690bdfac58a5097db06957f4643acb0a2df1c9b79'),
}
# The forwarding fit has a single receiver in both release chains.
# The separate completion toggle still has two physical launch FFs.
OPB_RELEASE_CMP = {
    'bulk-launch-cmp.tsv': (35, 'f6a94a1caca89e536e1e26916fd17f4c3ef84457f7f450f440d2a430fd1e3b68'),
    'bulk-live-cmp.tsv': (15, '8226bfc54cd8070eddf99adcd4d89d3c81b823a22987306ff56322dc1442850a'),
    'request-release-cmp.tsv': (14, '34a559501f7c731ee330291cf2f2aad64422bfaf94634404505a9f355a68fd0d'),
}


def release_inventory(city, road, opb):
    need(sum((city,road,opb))<=1, 'ambiguous City layout')
    if opb:
        return OPB_RELEASE_CMP
    return ROAD_RELEASE_CMP if road else CITY_RELEASE_CMP if city else AREA_RELEASE_CMP


REQ_REPORTS={'request-topology.tsv','request-cmp.tsv'}
INIT_ZERO=REQ_BRIDGE+'initialized_sync[0]'
INIT_BASE=REQ_BRIDGE+'initialized_sync[1]'
INIT_COPY=INIT_BASE+'~DUPLICATE'
INIT_ROLE='bridge_initialized_release'
INIT_REPORTS={'initialized-topology.tsv','initialized-cmp.tsv','initialized-reports.tsv'}
CONSTRAINT='dreamcast/aica-wave-service-cdc.sdc'
BOARD_KEY='boards/de25nano/'+CONSTRAINT


def expected_arcs():
    arcs=[]
    def add(role,a,b,x,y):
        arcs.append((role,PREFIX+a,PREFIX+b,x,y))
    for queue,host_writer in (('look|requests',True),('look|results',False),('bulk_writes',True)):
        for how,stage,src_clock in (('wgray','wq','holly' if host_writer else 'ref50'),
                                    ('rgray','rq','ref50' if host_writer else 'holly')):
            dst_clock='ref50' if src_clock=='holly' else 'holly'
            for i in range(4):
                add('gray_cross',f'{queue}|{how}[{i}]',f'{queue}|{stage}1[{i}]',src_clock,dst_clock)
                add('gray_release',f'{queue}|{stage}1[{i}]',f'{queue}|{stage}2[{i}]',dst_clock,dst_clock)
        for end,host in (('w',host_writer),('r',not host_writer)):
            sc,dc=('holly','ref50') if host else ('ref50','holly')
            add('live_cross','fab_rst[1]' if host else 'sd_rst[1]',f'{queue}|{end}live1',sc,dc)
            add('live_release',f'{queue}|{end}live1',f'{queue}|{end}live2',dc,dc)
    for a,b,fc in [('bulk_completion','bulk_completion_sync[0]','ref50'),
                   ('bulk_completion_sync[0]','bulk_completion_sync[1]','holly'),
                   ('bulk_completion_sync[1]','bulk_completion_sync[2]','holly')]:
        add('bulk_complete',a,b,fc,'holly')
    for n,src,dst in (('request','holly','ref50'),('reply','ref50','holly')):
        add('bridge_control_cross',f'bridge|{n}_level',f'bridge|{n}_sync[0]',src,dst)
        add('bridge_control_release',f'bridge|{n}_sync[0]',f'bridge|{n}_sync[1]',dst,dst)
    add('bridge_initialized_release','bridge|initialized_sync[0]','bridge|initialized_sync[1]','holly','holly')
    add('local_reset_release','fab_rst[0]','fab_rst[1]','holly','holly')
    add('local_reset_release','sd_rst[0]','sd_rst[1]','ref50','ref50')
    return arcs


def tsv(path):
    need(path.is_file() and not path.is_symlink(),'missing or linked CDC report')
    with path.open(newline='') as f:
        return list(csv.reader(f,delimiter='\t',quoting=csv.QUOTE_NONE))


def number(s):
    need(re.fullmatch(r'[+-]?\d+(?:\.\d+)?',s),'malformed wave timing number')
    return Decimal(s)


def nonnegative(s):
    n=number(s)
    need(not n.is_signed(),'negative wave timing margin')
    return n


def combined_arcs():
    # The local toggle feeds back from the original FF. Its physical peer
    # alone drives the synchronizer. No other launch or sink is renamed.
    return [(role, a+'~DUPLICATE' if (role,a,b)==('bulk_complete',PREFIX+'bulk_completion',
                                                PREFIX+'bulk_completion_sync[0]') else a,b,x,y)
            for role,a,b,x,y in expected_arcs()]


def combined_bulk(root):
    # This placement uses plain reference FFs (no ENA or SCLR). Both have
    # the very same i695~0 D pin and CLOCK0_50 input. Check all port IDs,
    # feedback, stage 0 through 2, the clear net and downstream consumers.
    raw=tsv(root/'bulk-launch-cmp.tsv')
    contents=''.join('\t'.join(row)+'\n' for row in sorted(raw)).encode()
    need(len(raw)==32 and hashlib.sha256(contents).hexdigest()==
         'b88bdc15aea7571eb19c626b337dc90de4809081b58004b17c861e5d32ad5ebc',
         'changed combined wave completion replica or synchronizer')


def numeric_paths(report, bulk_outputs=(), reply_outputs=OUTPUTS, *, fab_outputs=None, fab_live=None,
                  init_outputs=(), request_source=REQ_BASE, city=False, road=False, opb=False, combined=False):
    fab_outputs={FAB_BASE} if fab_outputs is None else fab_outputs
    fab_live=dict.fromkeys(FAB_LIVE,FAB_BASE) if fab_live is None else fab_live
    arcs=[(role,fab_live[b] if role=='live_cross' and a==FAB_BASE else a,b,x,y)
          for role,a,b,x,y in (combined_arcs() if combined else expected_arcs())]
    if request_source == REQ_COPY:
        arcs=[(role,REQ_COPY if (a,b)==(REQ_BASE,REQ_STAGE0) else a,b,x,y) for role,a,b,x,y in arcs]
    if request_source == REQ_COPY and not (city or opb):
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


def full_reply(text,kind,corner,outputs=OUTPUTS):
    return full_data_paths(text,kind,corner,SRC,outputs)


def full_data_paths(text,kind,corner,source_name,sink_names):
    count=len(sink_names)
    noun='paths?' if count==1 else 'paths'
    need(len(re.findall(r'^Report Timing: Found '+str(count)+' '+kind+' '+noun+r' \(0 violated\)\.',text,re.M))==1,
         'wrong reply path count')
    chunks=re.split(r'^Path #[12]: '+kind.capitalize()+r' slack is ([+\-\d.]+)\s*\n',text,flags=re.M)
    need(len(chunks)==1+2*count,'wrong full reply path section count')
    result={}
    for slack,block in zip(chunks[1::2],chunks[2::2]):
        head=block.split('; Statistics',1)[0]
        def field(name):
            vals=re.findall(r'^;\s*'+re.escape(name)+r'\s*;\s*([^;\n]+?)\s*;',head,re.M)
            need(len(vals)==1,'missing or duplicate full reply field '+name)
            return vals[0]
        src,dst=field('From Node'),field('To Node')
        need(src==source_name and dst in sink_names and dst not in result and field('Launch Clock')==H==field('Latch Clock') and
             field('Worst-Case Operating Conditions')==corner and field('SDC Exception')=='No SDC Exception on Path',
             'wrong full reply path endpoint, clock, corner or exception')
        need(nonnegative(field('Slack'))==nonnegative(slack),'inconsistent full reply slack')
        if source_name in (SRC,INIT_ZERO):
            edges={}
            for line in block.splitlines():
                parts=[v.strip() for v in line.split(';')[1:-1]]
                if len(parts)==8 and parts[-1] in ('launch edge time','latch edge time'):
                    need(parts[-1] not in edges,'ambiguous reply clock edge')
                    edges[parts[-1]]=number(parts[0])
            need(edges=={'launch edge time':0,'latch edge time':10 if kind=='setup' else 0},
                 'reply timegraph selected an unexpected or opposite clock phase')
        a=block.find('; Data Arrival Path'); b=block.find('; Data Required Path')
        need(0<=a<b,'missing full reply timing sections')
        arr=[[v.strip() for v in x.split(';')[1:-1]] for x in block[a:b].splitlines() if x.startswith(';')]
        def site(node):
            hits=[r[5] for r in arr if len(r)==8 and r[6:]==['ALM Register',node]]
            need(len(hits)==1 and re.fullmatch(r'FF_X\d+_Y\d+_N\d+',hits[0]),'missing exact physical reply register endpoint')
            return hits[0]
        source=site(src+'|q'); dest=site(dst+'|d')
        need(not any(len(r)==8 and r[5]==dest and r[7].endswith(('|ena','|clrn','|aclr') + (('|sclr',) if source_name in (BULK_SRC,INIT_ZERO) else ())) for r in arr),
             'unexpected control pin in reply data path')
        result[dst]=(nonnegative(slack),source,dest)
    need(set(result)==sink_names and len({x[1] for x in result.values()})==1 and
         len({x[2] for x in result.values()})==count and all(x[1]!=x[2] for x in result.values()),
         'reply flops are not distinct physical D sinks')
    return result


def skew_limits():
    limits={}
    for queue,wb in (('look|requests',8),('look|results',16),('bulk_writes',8)):
        for a,b,n in [('wgray','wq1',wb),('rgray','rq1',24-wb)]:
            limits[(f'{PREFIX}{queue}|{a}',f'{PREFIX}{queue}|{b}')]=n
    return limits


def skew_rows(text, default_corner=None):
    """Parse native Max Skew Summary rows and verify scoped registered rule/clock periods."""
    limits=skew_limits(); seen={}
    corner=default_corner
    for line in text.splitlines():
        if not line.startswith(';'):continue
        row=[k.strip() for k in line.split(';')[1:-1]]
        if row and row[0].startswith('Max Skew Summary'):
            suffix=row[0].removeprefix('Max Skew Summary').strip()
            if suffix in CORNERS:
                need(default_corner is None or default_corner==suffix,'crossed max-skew corners')
                corner=suffix
        if not row or row[0]!='set_max_skew' or not any(PREFIX in v for v in row):continue
        need(len(row)>=6 and corner in CORNERS,'malformed scoped max skew row')
        def group(word):
            m=re.fullmatch(r'\[get_registers \{('+re.escape(PREFIX)+r'[^\[\]{}]+)\[\*\]\}\]',word)
            need(m,'invalid scoped Gray skew selector')
            return m[1]
        pair=group(row[4]),group(row[5])
        key=(corner,*pair)
        need(pair in limits and key not in seen,'unexpected or duplicate Gray max skew group')
        source=re.fullmatch(re.escape(CONSTRAINT)+r':[1-9]\d*',row[-1])
        actual,required,slack=map(nonnegative,row[1:4])
        need(source and required==limits[pair] and abs(required-actual-slack)<=Decimal('.001'),
             'wrong applicable Gray max skew constraint or negative margin')
        seen[key]=slack
    model_set={default_corner} if default_corner else CORNERS
    need(set(seen)=={(c,*p) for c in model_set for p in limits},'incomplete exact Gray max-skew rows')
    return seen


def fabric_topology(root):
    """Prove the two reset roles before admitting any reassigned arc."""
    rows=tsv(root/'fab-topology.tsv')
    entries=set(map(tuple,rows))
    need(len(entries)==len(rows),'duplicate fabric CDC topology row')
    outputs={r[1] for r in rows if len(r)==2 and r[0]=='REG'}
    need(outputs in ({FAB_BASE},{FAB_BASE,FAB_COPY}),'unexpected fitted fabric CDC stage-1 inventory')
    live={r[2]:r[1] for r in rows if len(r)==4 and r[0]=='LIVE_D'}
    need(set(live)==FAB_LIVE and set(live.values())<=outputs,'wrong fabric CDC live D ownership')
    expected={('REG',n) for n in outputs}|{('LOCAL_D',n,n+'|d',FAB_SRC) for n in outputs}|{
        ('LIVE_D',n,sink,sink+'|d') for sink,n in live.items()}
    need(entries==expected,'unexpected or ambiguous fitted fabric CDC D topology')
    rows=tsv(root/'fab-cmp.tsv')
    if outputs=={FAB_BASE}:
        need(not rows,'unexpected fabric CDC CMP replica evidence')
        return outputs,live
    cells,pins,ports={},{},{}
    for tag,role,n,*rest in rows:
        need(role==FAB_BASE and n in outputs,'unknown fabric CDC CMP register')
        if tag=='REG':
            need(len(rest)==3 and n not in cells,'malformed or duplicate fabric CDC CMP cell')
            atom,primitive,site=rest
            need(atom.isdecimal() and primitive=='FF' and re.fullmatch(r'FF_X\d+_Y\d+_N\d+',site),
                 'invalid fabric CDC CMP physical FF')
            cells[n]=(atom,site); pins[n]={}; ports[n]=set()
        else:
            need(tag=='IN' and len(rest)==10 and n in cells,'malformed fabric CDC CMP pin')
            port,func,literal,gnd,vcc,invert,driver,op,origin,signal=rest
            need(port.isdecimal() and port not in ports[n] and func not in pins[n] and not literal and
                 gnd==vcc=='0' and invert in ('0','1') and driver.isdecimal() and op.isdecimal(),
                 'invalid fabric CDC CMP pin identity')
            ports[n].add(port)
            pins[n][func]=(invert,driver,op,origin,signal)
    need(set(cells)==outputs and all(len({x[i] for x in cells.values()})==2 for i in (0,1))
         and pins[FAB_BASE]==pins[FAB_COPY],'fabric CDC replica not the same physical stage-1 function')
    hard=PREFIX+'hard_reset'
    expected={'CLK':('0',PLL,PLL+'~O_OUT_CLK1'),'D':('0',FAB_SRC,FAB_SRC),'CLRN':('1',hard,hard)}
    need({k:(v[0],*v[-2:]) for k,v in pins[FAB_BASE].items()}==expected,
         'wrong fitted fabric CDC clock, data, or asynchronous preset polarity')
    return outputs,live


def bulk_topology(root, fab_outputs=(FAB_BASE,)):
    rows=tsv(root/'bulk-topology.tsv')
    need(rows.pop(0)==['role','register','pin','peer'],'wrong bulk topology schema')
    seen=set()
    outputs=set()
    for role,reg,pin,peer in rows:
        need(role=='root' and reg in (BULK_BASE,BULK_COPY) and (reg,pin,peer) not in seen,
             'unknown or duplicate bulk physical topology row')
        outputs.add(reg)
        seen.add((reg,pin,peer))
    fixed_reset=BULK_RESET-{FAB_BASE}
    expected={(reg,reg+'|'+pin,peer) for reg in outputs
              for pin,peers in (('clk',{BULK_CLOCK}),('d',{BULK_SRC}),('sclr',fixed_reset)) for peer in peers}
    fab_roots=seen-expected
    need(BULK_BASE in outputs and expected<=seen and len(fab_roots)==len(outputs) and
         {reg for reg,_,_ in fab_roots}==outputs and
         all(pin==reg+'|sclr' and peer in fab_outputs for reg,pin,peer in fab_roots),
         'incomplete or unexpected bulk clock, D or synchronous clear roots')
    return outputs


def review_bulk_cmp(root, outputs, sites):
    rows=tsv(root/'bulk-cmp.tsv')
    if outputs=={BULK_BASE}:
        need(not rows,'unexpected bulk CMP replica evidence')
        return
    regs, pins, ports={}, {}, {}
    for typ,role,reg,*fields in rows:
        need(role==BULK_BASE and reg in outputs,'unknown bulk CMP register')
        if typ=='REG':
            need(len(fields)==3 and reg not in regs,'duplicate or malformed bulk CMP register')
            atom,primitive,site=fields
            need(atom.isdecimal() and primitive=='FF' and site==sites[reg][1],'bulk CMP and TimeQuest sites disagree')
            regs[reg]=atom
            pins[reg]={}
            ports[reg]=set()
        elif typ=='IN':
            need(len(fields)==10 and reg in pins,'malformed bulk CMP pin')
            port,func,literal,gnd,vcc,invert,driver,op,origin,signal=fields
            key=func,literal
            need(port.isdecimal() and port not in ports[reg] and func and key not in pins[reg] and
                 all(flag in ('0','1') for flag in (gnd,vcc,invert)) and (gnd,vcc)!=('1','1'),
                 'unexpected or duplicate bulk CMP pin role')
            ports[reg].add(port)
            if func=='ENA':
                # ab8 CMP enumerates an unconnected default ENA port on the
                # original but not on the copy. Never disregard a driven pin.
                need(reg==BULK_BASE and port=='7' and literal=='' and
                     (gnd,vcc,invert,driver,op,origin,signal)==('0','0','0','','','',''),
                     'unexpected physical bulk enable')
                continue
            need(driver.isdecimal() and op.isdecimal() and origin and signal,
                 'partial bulk CMP pin driver')
            pins[reg][key]=(gnd,vcc,invert,driver,op,origin,signal)
        else:
            raise ValueError('unknown bulk CMP row')
    need(set(regs)==outputs and len(set(regs.values()))==2,'missing distinct bulk CMP atoms')
    original=pins[BULK_BASE]
    need(original==pins[BULK_COPY],'bulk replica differs in physical inputs or polarity')
    expected={'CLK':(PLL,PLL+'~O_OUT_CLK1'),'D':(BULK_SRC,BULK_SRC),
              'SCLR':(PREFIX+'transport_fab',PREFIX+'transport_fab')}
    need(set(original)=={(func,'') for func in expected},'unexpected bulk CMP input roles')
    for func,role in expected.items():
        pin=original[func,'']
        need(pin[:3]==('0','0','0') and pin[-2:]==role,
             'bulk CMP source or polarity differs at '+func)


def review_bulk(root,outputs,seen):
    rows=tsv(root/'bulk-reports.tsv')
    need(rows.pop(0)==['corner','kind','sink','file'],'wrong bulk detail manifest')
    reports, sites={}, {}
    for c,k,n,file in rows:
        key=c,k,n
        need(c in CORNERS and k in KINDS and n in outputs and key not in reports and
             re.fullmatch(r'bulk-[0-3]-'+k+r'-[01]\.rpt',file) and file not in reports.values(),
             'unknown or duplicate bulk detail report')
        p=root/file
        need(p.is_file() and not p.is_symlink(),'missing or linked bulk report')
        slack,launch,latch=full_data_paths(p.read_text(),k,c,BULK_SRC,{n})[n]
        need(slack==seen[c,k,'bulk_complete',BULK_SRC,n,H,H],'bulk full detail and numerical timing differ')
        need(sites.setdefault(n,(launch,latch))==(launch,latch),'bulk physical location moved across corners')
        reports[key]=file
    need(set(reports)=={(c,k,n) for c in CORNERS for k in KINDS for n in outputs} and
         len({launch for launch,_ in sites.values()})==1 and len({latch for _,latch in sites.values()})==len(outputs),
         'incomplete or shared bulk physical timing endpoints')
    review_bulk_cmp(root,outputs,sites)
    return {'sites':{name:list(pair) for name,pair in sites.items()},'reports':sorted(reports.values())}


def reply_topology(root):
    rows=tsv(root/'reply-topology.tsv')
    entries=set(map(tuple,rows))
    need(len(entries)==len(rows),'duplicate reply topology row')
    outputs={r[1] for r in rows if len(r)==2 and r[0]=='REG' and r[1]!=SRC}
    need(outputs in ({BASE},OUTPUTS),'unexpected exact fitted reply destination inventory')
    required={('REG',n) for n in outputs|{SRC}}|{('DIRECT_FANOUT',n) for n in outputs}|{
        ('D_CONNECTION',n,n+'|d',n) for n in outputs}
    need(entries==required,'missing exact direct reply D topology')
    return outputs


def review_request(root, *, city=False, road=False, opb=False, disc=False):
    """Prove a single physical Holly launch and its exact REF stage-0 D."""
    rows=tsv(root/'request-topology.tsv')
    entries=set(map(tuple,rows))
    need(len(entries)==len(rows),'duplicate request source topology row')
    members={r[1] for r in rows if len(r)==2 and r[0]=='REG'}
    need(members in ({REQ_BASE},{REQ_BASE,REQ_COPY}),'unexpected fitted request source inventory')
    fanouts={tuple(r) for r in rows if len(r)==3 and r[0]=='FANOUT'}
    source = REQ_COPY if ('D_ROOT',REQ_STAGE0,REQ_COPY) in entries else REQ_BASE
    releases = release_inventory(city,road,opb)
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
    if disc:
        driver = REQ_BRIDGE+'Select_101~0'
        need(members=={REQ_BASE} and source==REQ_BASE and base['D'][2:]==(driver,driver) and
             fanouts=={('FANOUT',source,n) for n in (REQ_STAGE0,source)} and len(edges)==2 and
             {(e[2],*e[-3:]) for e in edges if e[-2]=='LCELL_COMB'}=={(base['D'][0],driver,'LCELL_COMB','DATAB')},
             'unexpected disc request feedback or synchronizer')
    if REQ_COPY in members:
        need(base==pins[REQ_COPY],'request replica has different physical input driver')
        need({tuple(e[-3:]) for e in edges if e[0]==source}=={(REQ_STAGE0,'FF','D')},
             'unexpected original request Q receiver')
        d_atom,_,d_name,d_signal=base['D']
        feedback_pin = 'DATAE' if road or opb or source==REQ_BASE else 'DATAD' if city else 'DATAC'
        need(d_name==d_signal==REQ_BRIDGE+'Select_101~0' and
             {(e[2],*e[-3:]) for e in edges if e[0]==feedback}==
             {(d_atom,d_name,'LCELL_COMB',feedback_pin)},'unexpected request replica Q receiver')
    return {'source':source,'d':REQ_STAGE0+'|d','sites':{n:site for n,(_,site) in regs.items()}}


def initialized_topology(root):
    rows=tsv(root/'initialized-topology.tsv')
    entries=set(map(tuple,rows))
    members={r[1] for r in rows if len(r)==2 and r[0]=='REG'}
    need(members in ({INIT_ZERO,INIT_BASE},{INIT_ZERO,INIT_BASE,INIT_COPY}),
         'unexpected initialized synchronizer FF inventory')
    sinks=members-{INIT_ZERO}
    need(len(entries)==len(rows) and entries=={('REG',n) for n in members}|{
        ('D',INIT_ZERO,n,n+'|d') for n in sinks},'unexpected initialized stage-0 Q to stage-1 D topology')
    return sinks


def review_initialized_cmp(root, sinks, sites, *, city=False, road=False, opb=False):
    members=sinks|{INIT_ZERO}
    regs,pins,outputs,edges={}, {}, {}, {}
    for typ,role,n,*rest in tsv(root/'initialized-cmp.tsv'):
        need(role==INIT_ZERO and n in members,'unknown physical initialized synchronizer FF')
        if typ=='REG':
            need(len(rest)==3 and n not in regs,'ambiguous physical initialized synchronizer FF')
            atom,primitive,site=rest
            need(atom.isdecimal() and primitive=='FF' and site==sites[n] and
                 re.fullmatch(r'FF_X\d+_Y\d+_N\d+',site),'initialized CMP and TimeQuest sites disagree')
            regs[n]=atom; pins[n]={}; edges[n]=set()
        elif typ=='IN':
            need(len(rest)==10 and n in regs,'malformed initialized CMP input')
            port,func,literal,gnd,vcc,invert,driver,op,origin,signal=rest
            expected_port={'CLK':'0','D':'1'}
            need(func in expected_port and port==expected_port[func] and func not in pins[n] and not literal and
                 (gnd,vcc,invert)==('0','0','0') and driver.isdecimal() and op.isdecimal() and origin and signal,
                 'unexpected initialized CMP input or control')
            pins[n][func]=(driver,op,origin,signal)
        elif typ=='OUT':
            need(len(rest)==4 and n in regs and n not in outputs,'ambiguous initialized CMP output')
            o,func,signal,count=rest
            need(o.isdecimal() and func=='Q' and signal==n and count.isdecimal() and int(count)>0,
                 'invalid initialized physical Q port')
            outputs[n]=(o,int(count))
        elif typ=='Q':
            need(len(rest)==6 and n in outputs and rest[0]==outputs[n][0] and
                 all(x.isdecimal() for x in rest[1:3]) and tuple(rest[1:]) not in edges[n],
                 'invalid initialized physical Q receiver')
            edges[n].add(tuple(rest[1:]))
        else:
            raise ValueError('unknown initialized CMP report row')
    need(set(regs)==set(outputs)==members and len(set(regs.values()))==len(members) and
         all(len(edges[n])==outputs[n][1] for n in members),'incomplete initialized physical FF/Q inventory')
    need(all(set(pins[n])=={'CLK','D'} and pins[n]['CLK']==pins[INIT_ZERO]['CLK'] for n in members)
         and pins[INIT_ZERO]['CLK'][-2:]==(PLL,PLL+'~O_OUT_CLK1'),
         'wrong initialized physical Holly clock or control')
    need(all(pins[n]['D']==(regs[INIT_ZERO],outputs[INIT_ZERO][0],INIT_ZERO,INIT_ZERO) for n in sinks) and
         edges[INIT_ZERO]=={(regs[n],'1',n,'FF','D') for n in sinks},'wrong initialized physical stage-1 D')
    need(not city or set(sinks)=={INIT_BASE,INIT_COPY}, 'missing City initialized split')
    if road or opb:
        console=PREFIX.removesuffix('wave_service|')
        allowed={(console+'boot_memory_ready~0','LCELL_COMB','DATAE'),
                 (REQ_BRIDGE+'started~0','LCELL_COMB','DATAB'),
                 (console+'i476~2xsyn','LCELL_COMB','DATAB')}
        if opb:
            allowed={(console+'boot_memory_ready~0','LCELL_COMB','DATAE'),
                     (REQ_BRIDGE+'started~0','LCELL_COMB','DATAD'),
                     (console+'i476~4','LCELL_COMB','DATAE')}
        need(set(sinks)=={INIT_BASE} and len(edges[INIT_BASE])==len(allowed) and
             {e[-3:] for e in edges[INIT_BASE]}==allowed, 'wrong initialized fanout')
    if INIT_COPY in sinks:
        # Exact fitted fanout of the reviewed split. Both branches reach
        # only their own combinational loads, never another sync receiver.
        console=PREFIX.removesuffix('wave_service|')
        if city:
            allowed={INIT_BASE:{(REQ_BRIDGE+'started~0','LCELL_COMB','DATAE')},
                     INIT_COPY:{(console+'i476~2','LCELL_COMB','DATAD'),
                                (console+'boot_memory_ready~0','LCELL_COMB','DATAD')}}
        else:
            allowed={INIT_BASE:{(console+'i476~0','LCELL_COMB','DATAB'),
                                (console+'boot_memory_ready~0','LCELL_COMB','DATAD'),
                                (console+'i476~2','LCELL_COMB','DATAD')},
                     INIT_COPY:{(PREFIX+'mixer_look~2xsyn_14','LCELL_COMB','DATAD'),
                                (REQ_BRIDGE+'started~0','LCELL_COMB','DATAD')}}
        need(all({e[-3:] for e in edges[n]}==allowed[n] and len(edges[n])==len(allowed[n]) for n in sinks),
             'unreviewed initialized replica Q receivers')


def review_initialized(root, sinks, seen, *, city=False, road=False, opb=False):
    manifest=tsv(root/'initialized-reports.tsv')
    need(manifest.pop(0)==['corner','kind','file'],'wrong initialized native full-report manifest')
    reports={}; numbers={}; sites={}
    for c,k,file in manifest:
        m=re.fullmatch(r'initialized-([0-3])-(setup|hold)\.rpt',file)
        need(c in CORNERS and k in KINDS and m and m[2]==k and (c,k) not in reports and
             file not in reports.values(),'unknown or duplicate initialized native full report')
        need(numbers.setdefault(c,m[1])==m[1],'crossed initialized native corners')
        path=root/file
        need(path.is_file() and not path.is_symlink(),'missing or linked initialized native full report')
        for n,(slack,launch,latch) in full_data_paths(path.read_text(),k,c,INIT_ZERO,sinks).items():
            need(slack==seen[c,k,INIT_ROLE,INIT_ZERO,n,H,H],'initialized full and numerical timing differ')
            need(sites.setdefault(INIT_ZERO,launch)==launch and sites.setdefault(n,latch)==latch,
                 'initialized native timing sites differ across paths')
        reports[c,k]=file
    need(set(reports)=={(c,k) for c in CORNERS for k in KINDS} and len(set(numbers.values()))==4 and
         set(sites)==sinks|{INIT_ZERO} and len(set(sites.values()))==len(sites),
         'incomplete initialized timing coverage or shared FF site')
    review_initialized_cmp(root,sinks,sites,city=city,road=road,opb=opb)
    return {'sites':sites,'reports':sorted(reports.values())}


def review_paths(root, *, city=False, road=False, opb=False, disc=False, combined=False):
    need(sum((city,road,opb,disc,combined))<=1, 'ambiguous wave timing layout')
    request=review_request(root,city=city,road=road,opb=opb,disc=disc or combined)
    init_outputs=initialized_topology(root)
    fab_outputs,fab_live=fabric_topology(root)
    bulk_outputs=bulk_topology(root,fab_outputs)
    outputs=reply_topology(root)
    if combined:
        combined_bulk(root)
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
            **({'bulk_completion_source':PREFIX+'bulk_completion~DUPLICATE'} if combined else {}),
            **({'fabric_clear_copy_used':FAB_COPY} if FAB_COPY in fab_outputs else {}),
            'sites':dict((n,{'source':a,'destination':b}) for n,a,b in next(iter(all_sites))),
            'minimum_ns':{k:str(min(v for key,v in seen.items() if key[1]==k)) for k in sorted(KINDS)},
            'reports':sorted(pair_reports.values())}


def review_skew(root):
    manifest=tsv(root/'skew-reports.tsv')
    need(manifest.pop(0)==['corner','file'] and len(manifest)==4,'missing skew manifest')
    seen={}
    seen_files=set()
    for c,name in manifest:
        need(c in CORNERS and re.fullmatch(r'skew-[0-3]\.rpt',name) and name not in seen_files,'wrong skew report manifest')
        raw=root/name
        need(raw.is_file() and not raw.is_symlink(),'missing or linked skew timing report')
        rows=skew_rows(raw.read_text(),c)
        need(not (seen.keys() & rows.keys()),'duplicate skew report corner')
        seen_files.add(name)
        seen.update(rows)
    need(len(seen)==24,'missing exact measured Gray skew coverage')
    return {'rows':len(seen),'minimum_ns':str(min(seen.values())),'reports':sorted(seen_files)}


def _inputs(directory, project_copy, tool):
    directory=Path(directory).resolve(strict=True)
    copy=Path(project_copy).resolve(strict=True)
    need(directory!=copy,'wave CDC requires a private fitted database')
    path=directory.parent/'build-inputs.json'
    build=json.loads(path.read_bytes())
    profile=profile_identity(build)
    need(sha(path)==sha(copy.parent/'build-inputs.json'),'private wave CDC build record differs')
    expected=build['source_inputs'].get(BOARD_KEY)
    need(isinstance(expected,str) and re.fullmatch(r'[0-9a-f]{64}',expected),'wave CDC SDC absent from build record')
    project=Path('combined/hps/project')
    for d in (directory,copy):
        sdc=d/project/CONSTRAINT
        need(sdc.is_file() and not sdc.is_symlink() and sha(sdc)==expected,'staged wave CDC SDC changed')
    return copy/project,Path(tool).resolve(strict=True),path,profile,expected


def _inventory(*, combined=False):
    return ''.join('\t'.join(arc) + '\n' for arc in (combined_arcs() if combined else expected_arcs()))


def _receipt(output, build, tool, profile, constraint, bindings):
    reports=output/'reports'
    from boards.de25nano.dreamcast.wet_routes_signoff import combined_fit
    combined=combined_fit(bindings)
    need((output/'expected-arcs.tsv').read_text()==_inventory(combined=combined),'fitted wave CDC query inventory changed')
    need(isinstance(bindings,dict) and bool(bindings),'missing independent enclosing fit bindings')
    from boards.de25nano.dreamcast.wet_routes_signoff import area_fit, opb_fit, city_record, CITY_RECORD, ROAD_RECORD, DISC_RECORD
    opb=opb_fit(bindings)
    record=city_record(bindings)
    city, road = record==CITY_RECORD, record==ROAD_RECORD
    paths=review_paths(reports,city=city,road=road,opb=opb,disc=record==DISC_RECORD,combined=combined)
    skew=review_skew(reports)
    names=set(paths['reports'])|set(skew['reports'])|set(paths['bulk']['reports'])|BULK_REPORTS|FAB_REPORTS|REQ_REPORTS|INIT_REPORTS|set(paths['initialized']['reports'])|{'paths.tsv','clocks.tsv','reply-reports.tsv','reply-topology.tsv','skew-reports.tsv',
                                                        'exceptions.rpt','ignored.rpt'}
    if combined:
        names.add('bulk-launch-cmp.tsv')
    if paths['request']['source']==REQ_COPY:
        need(city or road or opb or area_fit(bindings),'wave release proof requires its authenticated fitted payload')
        names.update(release_inventory(city,road,opb))
    need({p.name for p in reports.iterdir()}==names and
         all(p.is_file() and not p.is_symlink() for p in reports.iterdir()),'wrong wave CDC report inventory')
    return {'policy':POLICY,'identity':profile,'bindings':bindings,
            'build_inputs_sha256':sha(build),'tool_sha256':sha(tool),'collector_sha256':sha(TCL),
            'verifier_sha256':sha(Path(__file__)),'constraint_sha256':constraint,
            'reports_sha256':{k:sha(reports/k) for k in sorted(names)},
            'timed_arcs':paths,'gray_skew':skew}


def collect(directory, project_copy, output, tool, bindings):
    bound=_bind_fit(directory,project_copy,bindings)
    project,tool,build,profile,sdc=_inputs(directory,project_copy,tool)
    output=Path(output).resolve()
    need(not output.is_relative_to(project),'wave CDC reports must be outside fitted project')
    output.mkdir()
    inventory=output/'expected-arcs.tsv'
    from boards.de25nano.dreamcast.wet_routes_signoff import combined_fit
    combined=combined_fit(bound)
    inventory.write_text(_inventory(combined=combined))
    identity=(sha(tool),sha(TCL),sha(build),sha(inventory))
    from boards.de25nano.dreamcast.wet_routes_signoff import opb_fit, city_record, CITY_RECORD, ROAD_RECORD
    command=[str(tool),'-t',str(TCL),str(project),str(output/'reports'),str(inventory)]
    layout='opb' if opb_fit(bound) else {CITY_RECORD:'city', ROAD_RECORD:'road'}.get(city_record(bound))
    if combined:
        command.append('combined')
    elif layout:
        command.append(layout)
    with (output/'quartus-sta.log').open('xb') as log:
        subprocess.run(command,stdout=log,stderr=subprocess.STDOUT,check=True,timeout=600)
    need(_inputs(directory,project_copy,tool)==(project,tool,build,profile,sdc) and
         identity==(sha(tool),sha(TCL),sha(build),sha(inventory)),'wave CDC inputs changed during collection')
    need(_bind_fit(directory,project_copy,bindings)==bound,'wave CDC fit binding changed during collection')
    result=_receipt(output,build,tool,profile,sdc,bound)
    (output/'receipt.json').write_text(json.dumps(result,indent=2,sort_keys=True) + '\n')
    return result


def verify(directory, project_copy, output, tool, bindings):
    bound=_bind_fit(directory,project_copy,bindings)
    _,tool,build,profile,sdc=_inputs(directory,project_copy,tool)
    output=Path(output)
    stored=json.loads((output/'receipt.json').read_text())
    actual=_receipt(output,build,tool,profile,sdc,bound)
    need(stored==actual,'wave CDC receipt changed')
    return actual
