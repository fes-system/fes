"""Fixed wet wave exact arcs, reply replica physical paths and Gray skew."""
import csv
import hashlib
from itertools import product
import shutil
from decimal import Decimal
import json
from pathlib import Path
import re
import subprocess

from boards.de25nano.dreamcast.wet_sdram import CORNERS, KINDS, need, profile_identity, sha, _bind_fit

TCL=Path(__file__).with_suffix('.tcl')
POLICY='de25-wet-wave-cdc-v8'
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
SD_SRC=PREFIX+'sd_rst[0]'
SD_BASE=PREFIX+'sd_rst[1]'
SD_COPY=SD_BASE+'~DUPLICATE'
SD_LIVE={PREFIX+name for name in ('look|requests|rlive1','look|results|wlive1','bulk_writes|rlive1')}
SD_REPORTS={'sd-topology.tsv','sd-cmp.tsv','sd-clear-reports.tsv'}
SD_FABRIC_RELEASE='dreamcast_guest|fabric_reset|sync_regs[1]'
SD_CLEAR_SOURCES={SD_FABRIC_RELEASE: H,
                  'dreamcast_guest|wave_reset|sync_regs[1]': REF}
BULK_RESET={FAB_BASE, 'dreamcast_guest|fabric_reset|sync_regs[1]',
            'dreamcast_guest|wave_reset|sync_regs[1]'}
BULK_REPORTS={'bulk-topology.tsv','bulk-reports.tsv','bulk-cmp.tsv'}
PRODUCER=PREFIX+'bulk_completion'
PRODUCER_COPY=PRODUCER+'~DUPLICATE'
PRODUCERS={PRODUCER,PRODUCER_COPY}
PRODUCER_STAGE0=PREFIX+'bulk_completion_sync[0]'
PRODUCER_D=PREFIX+'i695~0'
PRODUCER_REPORTS={'bulk-producer-topology.tsv','bulk-producer-cmp.tsv','bulk-producer-reports.tsv'}

REQ_BRIDGE=PREFIX+'bridge|'
REQ_BASE=REQ_BRIDGE+'request_level'
REQ_COPY=REQ_BASE+'~DUPLICATE'
REQ_STAGE0=REQ_BRIDGE+'request_sync[0]'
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


def numeric_paths(report, bulk_outputs=(), reply_outputs=OUTPUTS, *,
                  fab_outputs=None, fab_live=None, sd_outputs=None, sd_live=None, init_outputs=(), producer_copy=False):
    fab_outputs={FAB_BASE} if fab_outputs is None else fab_outputs
    fab_live=dict.fromkeys(FAB_LIVE,FAB_BASE) if fab_live is None else fab_live
    sd_outputs={SD_BASE} if sd_outputs is None else sd_outputs
    sd_live=dict.fromkeys(SD_LIVE,SD_BASE) if sd_live is None else sd_live
    live={**fab_live,**sd_live}
    arcs=[(role,live[b] if role=='live_cross' else a,b,x,y)
          for role,a,b,x,y in expected_arcs()]
    if FAB_COPY in fab_outputs:
        arcs.append(('local_reset_release',FAB_SRC,FAB_COPY,'holly','holly'))
    if SD_COPY in sd_outputs:
        arcs.append(('local_reset_release',SD_SRC,SD_COPY,'ref50','ref50'))
    if BASE+'~DUPLICATE' in reply_outputs:
        arcs.append(('bridge_control_release',SRC,BASE+'~DUPLICATE','holly','holly'))
    if BULK_COPY in bulk_outputs:
        arcs.append(('bulk_complete',BULK_SRC,BULK_COPY,'holly','holly'))
    if INIT_COPY in init_outputs:
        arcs.append((INIT_ROLE,INIT_ZERO,INIT_COPY,'holly','holly'))
    if producer_copy:
        arcs.extend(('bulk_producer_feedback',PRODUCER_COPY,n,'ref50','ref50') for n in PRODUCERS)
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


def full_data_paths(text,kind,corner,source_name,sink_names, *, clock=H, cycle_ns=10, allow_self=False):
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
        need(src==source_name and dst in sink_names and dst not in result and field('Launch Clock')==clock==field('Latch Clock') and
             field('Worst-Case Operating Conditions')==corner and field('SDC Exception')=='No SDC Exception on Path',
             'wrong full reply path endpoint, clock, corner or exception')
        need(nonnegative(field('Slack'))==nonnegative(slack),'inconsistent full reply slack')
        if source_name in (SRC,INIT_ZERO,PRODUCER_COPY):
            edges={}
            for line in block.splitlines():
                parts=[v.strip() for v in line.split(';')[1:-1]]
                if len(parts)==8 and parts[-1] in ('launch edge time','latch edge time'):
                    need(parts[-1] not in edges,'ambiguous reply clock edge')
                    edges[parts[-1]]=number(parts[0])
            need(edges=={'launch edge time':0,'latch edge time':cycle_ns if kind=='setup' else 0},
                 'reply timegraph selected an unexpected or opposite clock phase')
        a=block.find('; Data Arrival Path'); b=block.find('; Data Required Path')
        need(0<=a<b,'missing full reply timing sections')
        arr=[[v.strip() for v in x.split(';')[1:-1]] for x in block[a:b].splitlines() if x.startswith(';')]
        def site(node):
            hits=[r[5] for r in arr if len(r)==8 and r[6:]==['ALM Register',node]]
            need(len(hits)==1 and re.fullmatch(r'FF_X\d+_Y\d+_N\d+',hits[0]),'missing exact physical reply register endpoint')
            return hits[0]
        source=site(src+'|q'); dest=site(dst+'|d')
        need(not any(len(r)==8 and r[5]==dest and r[7].endswith(('|ena','|clrn','|aclr') + (('|sclr',) if source_name in (BULK_SRC,INIT_ZERO,PRODUCER_COPY) else ())) for r in arr),
             'unexpected control pin in reply data path')
        result[dst]=(nonnegative(slack),source,dest)
    need(set(result)==sink_names and len({x[1] for x in result.values()})==1 and
         len({x[2] for x in result.values()})==count and (allow_self or all(x[1]!=x[2] for x in result.values())),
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


def reset_topology(root, domain, stage0, base, receivers, clock_input):
    """Bind the physical release pair before timing either literal D and Q."""
    prefix, label = ('fab', 'fabric') if domain=='holly' else ('sd', 'SDRAM')
    copy=base+'~DUPLICATE'
    rows=tsv(root/f'{prefix}-topology.tsv')
    entries=set(map(tuple,rows))
    need(len(entries)==len(rows),f'duplicate {label} CDC topology row')
    outputs={r[1] for r in rows if len(r)==2 and r[0]=='REG'}
    need(outputs in ({base},{base,copy}),f'unexpected fitted {label} CDC stage-1 inventory')
    live={r[2]:r[1] for r in rows if len(r)==4 and r[0]=='LIVE_D'}
    need(set(live)==receivers and set(live.values())<=outputs,f'wrong {label} CDC live D ownership')
    expected={('REG',n) for n in outputs}|{('LOCAL_D',n,n+'|d',stage0) for n in outputs}|{
        ('LIVE_D',n,sink,sink+'|d') for sink,n in live.items()}
    need(entries==expected,f'unexpected or ambiguous fitted {label} CDC D topology')
    rows=tsv(root/f'{prefix}-cmp.tsv')
    if outputs=={base}:
        need(not rows,f'unexpected {label} CDC CMP replica evidence')
        return outputs,live,{}
    cells,pins,ports={},{},{}
    for tag,role,n,*rest in rows:
        need(role==base and n in outputs,f'unknown {label} CDC CMP register')
        if tag=='REG':
            need(len(rest)==3 and n not in cells,f'malformed or duplicate {label} CDC CMP cell')
            atom,primitive,site=rest
            need(atom.isdecimal() and primitive=='FF' and re.fullmatch(r'FF_X\d+_Y\d+_N\d+',site),
                 f'invalid {label} CDC CMP physical FF')
            cells[n]=(atom,site); pins[n]={}; ports[n]=set()
        else:
            need(tag=='IN' and len(rest)==10 and n in cells,f'malformed {label} CDC CMP pin')
            port,func,literal,gnd,vcc,invert,driver,op,origin,signal=rest
            need(port.isdecimal() and port not in ports[n] and func not in pins[n] and not literal and
                 gnd==vcc=='0' and invert in ('0','1') and driver.isdecimal() and op.isdecimal(),
                 f'invalid {label} CDC CMP pin identity')
            ports[n].add(port)
            pins[n][func]=(invert,driver,op,origin,signal)
    need(set(cells)==outputs and all(len({x[i] for x in cells.values()})==2 for i in (0,1))
         and pins[base]==pins[copy],f'{label} CDC replica not the same physical stage-1 function')
    hard=PREFIX+'hard_reset'
    expected={'CLK':('0',*clock_input),'D':('0',stage0,stage0),'CLRN':('1',hard,hard)}
    need({k:(v[0],*v[-2:]) for k,v in pins[base].items()}==expected,
         f'wrong fitted {label} CDC clock, data, or asynchronous preset polarity')
    return outputs,live,{n:x[1] for n,x in cells.items()}



def fabric_topology(root):
    outputs,live,_=reset_topology(root,'holly',FAB_SRC,FAB_BASE,FAB_LIVE,(PLL,PLL+'~O_OUT_CLK1'))
    return outputs,live


def sdram_topology(root):
    return reset_topology(root,'ref50',SD_SRC,SD_BASE,SD_LIVE,('CLOCK0_50~input',)*2)


def sdram_clears(root, outputs, sites):
    """Prove assertion/release to every physical receiver when stage 1 is copied."""
    from boards.de25nano.dreamcast.wet_reset import detail

    rows=tsv(root/'sd-clear-reports.tsv')
    need(rows and rows.pop(0)==['corner','kind','source','pin','slack_ns','file'],
         'wrong SDRAM reset clear report schema')
    expected={(c,k,s,t+'|clrn') for c in CORNERS for k in ('recovery','removal')
              for s in SD_CLEAR_SOURCES for t in outputs|{SD_SRC}} if SD_COPY in outputs else set()
    seen,files,minima=set(),set(),{}
    fabric_to_copy={}
    positions=dict(sites)
    for c,k,s,pin,slack,file in rows:
        key=c,k,s,pin
        m=re.fullmatch(r'sd-clear-[0-9]{2}\.rpt',file)
        need(key in expected and key not in seen and m and file not in files,
             'unexpected or repeated SDRAM reset clear report')
        raw=root/file
        need(raw.is_file() and not raw.is_symlink(),'missing or linked SDRAM reset clear report')
        value=nonnegative(slack)
        start,end=detail(raw.read_text(),k,s,pin,SD_CLEAR_SOURCES[s],REF,c,value)
        sink=pin.removesuffix('|clrn')
        need(positions.setdefault(s,start)==start and positions.setdefault(sink,end)==end,
             'SDRAM reset clear timed a different physical register')
        minima[k]=min(value,minima.get(k,value))
        if s==SD_FABRIC_RELEASE and pin==SD_COPY+'|clrn':
            need(re.fullmatch(r'[0-9]+\.[0-9]{3}',slack) is not None,
                 'invalid exact fabric-to-SDRAM-copy slack precision')
            fabric_to_copy[f'{c}/{k}']=slack
        seen.add(key)
        files.add(file)
    need(seen==expected and len(set(positions.values()))==len(positions),
         'incomplete or aliased SDRAM reset clear timing')
    if SD_COPY in outputs:
        need(set(fabric_to_copy)=={f'{c}/{k}' for c in CORNERS for k in ('recovery','removal')},
             'incomplete exact fabric-to-SDRAM-copy slack evidence')
    return {'arcs':len(seen),'sites':positions,'minimum_ns':{k:str(v) for k,v in sorted(minima.items())},
            'reports':sorted(files),
            **({'fabric_to_sdram_copy_slack_ns':fabric_to_copy} if SD_COPY in outputs else {})}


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


def review_request(root):
    """Prove the literal Holly source remains the sole exact REF stage-0 D."""
    rows=tsv(root/'request-topology.tsv')
    entries=set(map(tuple,rows))
    need(len(entries)==len(rows),'duplicate request source topology row')
    members={r[1] for r in rows if len(r)==2 and r[0]=='REG'}
    need(members in ({REQ_BASE},{REQ_BASE,REQ_COPY}),'unexpected fitted request source inventory')
    fanouts={tuple(r) for r in rows if len(r)==3 and r[0]=='FANOUT'}
    required={('REG',n) for n in members}|{('CLOCK',n,H) for n in members}|{
        ('D_CONNECTION',REQ_BASE,REQ_STAGE0,REQ_STAGE0+'|d'),
        ('D_ROOT',REQ_STAGE0,REQ_BASE), ('D_DIRECT',REQ_STAGE0,REQ_BASE)}
    need(entries==required|fanouts and ('FANOUT',REQ_BASE,REQ_STAGE0) in fanouts
         and all(src in members and (not sink.startswith(REQ_BRIDGE+'request_sync') or
             (src,sink)==(REQ_BASE,REQ_STAGE0)) for _,src,sink in fanouts),
         'unexpected exact request D source or terminal fanout')
    if REQ_COPY in members:
        need(fanouts=={('FANOUT',REQ_BASE,REQ_STAGE0),('FANOUT',REQ_COPY,REQ_BASE),
                       ('FANOUT',REQ_COPY,REQ_COPY)},'unexpected fitted request feedback fanout')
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
         {(REQ_BASE,REQ_STAGE0,'FF','D')},'unexpected fitted request synchronizer Q receiver')
    if REQ_COPY in members:
        need(base==pins[REQ_COPY],'request replica has different physical input driver')
        need({tuple(e[-3:]) for e in edges if e[0]==REQ_BASE}=={(REQ_STAGE0,'FF','D')},
             'unexpected original request Q receiver')
        d_atom,_,d_name,d_signal=base['D']
        need(d_name==d_signal==REQ_BRIDGE+'Select_101~0' and
             {(e[2],*e[-3:]) for e in edges if e[0]==REQ_COPY}==
             {(d_atom,d_name,'LCELL_COMB','DATAE')},'unexpected request replica Q receiver')
    return {'source':REQ_BASE,'d':REQ_STAGE0+'|d','sites':{n:site for n,(_,site) in regs.items()}}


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


def review_initialized_cmp(root, sinks, sites):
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
    if INIT_COPY in sinks:
        # Exact fitted fanout of the reviewed split. Both branches reach
        # only their own combinational loads, never another sync receiver.
        console=PREFIX.removesuffix('wave_service|')
        allowed={INIT_BASE:{(console+'i476~0','LCELL_COMB','DATAB'),
                            (console+'boot_memory_ready~0','LCELL_COMB','DATAD'),
                            (console+'i476~2','LCELL_COMB','DATAD')},
                 INIT_COPY:{(PREFIX+'mixer_look~2xsyn_14','LCELL_COMB','DATAD'),
                            (REQ_BRIDGE+'started~0','LCELL_COMB','DATAD')}}
        need(all({e[-3:] for e in edges[n]}==allowed[n] and len(edges[n])==len(allowed[n]) for n in sinks),
             'unreviewed initialized replica Q receivers')


def review_initialized(root, sinks, seen):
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
    review_initialized_cmp(root,sinks,sites)
    return {'sites':sites,'reports':sorted(reports.values())}


def producer_present(root):
    topology=tsv(root/'bulk-producer-topology.tsv')
    if topology==[['REG',PRODUCER]]:
        for name in PRODUCER_REPORTS-{'bulk-producer-topology.tsv'}:
            need(not (root/name).exists() and not (root/name).is_symlink(),'unexpected singleton bulk producer evidence')
        return False
    need(['REG',PRODUCER_COPY] in topology,'malformed bulk producer topology inventory')
    return True

def review_bulk_producer(root, seen):
    topology=tsv(root/'bulk-producer-topology.tsv')
    expect={('REG',n) for n in PRODUCERS}|{('CLOCK',n,REF) for n in PRODUCERS}|{
        ('FANOUT',PRODUCER,PRODUCER_STAGE0),('FANOUT',PRODUCER_COPY,PRODUCER),
        ('FANOUT',PRODUCER_COPY,PRODUCER_COPY),('CROSS',PRODUCER,PRODUCER_STAGE0+'|d')}
    need(len(topology)==len(expect) and set(map(tuple,topology))==expect,
         'wrong fitted bulk producer scope or crossing source')
    regs,pins,ports,out,edges={}, {}, {}, {}, set()
    for tag,role,n,*rest in tsv(root/'bulk-producer-cmp.tsv'):
        need(role==PRODUCER and n in PRODUCERS,'unknown physical bulk producer')
        if tag=='REG':
            need(len(rest)==3 and n not in regs,'duplicate or malformed producer CMP cell')
            atom,primitive,site=rest
            need(atom.isdecimal() and primitive=='FF' and re.fullmatch(r'FF_X\d+_Y\d+_N\d+',site),
                 'invalid fitted bulk producer FF')
            regs[n]=(atom,site); pins[n]={}; ports[n]=set()
        elif tag=='IN':
            need(len(rest)==10 and n in regs,'malformed bulk producer CMP pin')
            port,func,literal,gnd,vcc,invert,driver,op,origin,signal=rest
            need(port.isdecimal() and port not in ports[n] and func not in pins[n] and not literal
                 and (gnd,vcc,invert)==('0','0','0'),'bad bulk producer CMP pin identity or polarity')
            ports[n].add(port)
            if func=='ENA':
                need((driver,op,origin,signal)==('','','',''),'active bulk producer enable')
                continue
            need(driver.isdecimal() and op.isdecimal() and origin and signal,'partial bulk producer CMP driver')
            pins[n][func]=(driver,op,origin,signal)
        elif tag=='OUT':
            need(len(rest)==4 and n in regs and n not in out,'malformed bulk producer Q output')
            o,func,signal,count=rest
            need(o.isdecimal() and func=='Q' and signal==n and count=='1','wrong fitted producer Q fanout count')
            out[n]=o
        elif tag=='Q':
            need(len(rest)==6 and n in out and rest[0]==out[n]
                 and all(v.isdecimal() for v in rest[1:3]),'invalid fitted bulk producer Q receiver')
            item=(n,*rest)
            need(item not in edges,'duplicate fitted bulk producer Q receiver')
            edges.add(item)
        else:
            raise ValueError('unknown bulk producer CMP row')
    need(set(regs)==set(out)==PRODUCERS and all(len({v[i] for v in regs.values()})==2 for i in (0,1))
         and len(edges)==2 and all(sum(e[0]==n for e in edges)==1 for n in PRODUCERS),
         'incomplete bulk producer physical inventory')
    base=pins[PRODUCER]
    need(base==pins[PRODUCER_COPY] and set(base)=={'CLK','D'} and
         base['CLK'][-2:]==('CLOCK0_50~input',)*2 and base['D'][-2:]==(PRODUCER_D,)*2,
         'bulk producer physical CLK/D or control differs')
    need({(e[0],*e[-3:]) for e in edges}=={
        (PRODUCER,PRODUCER_STAGE0,'FF','D'),(PRODUCER_COPY,PRODUCER_D,'LCELL_COMB','DATAE')} and
        next(e[2] for e in edges if e[0]==PRODUCER_COPY)==base['D'][0],
        'wrong fitted bulk producer physical Q receiver')
    manifest=tsv(root/'bulk-producer-reports.tsv')
    need(manifest.pop(0)==['corner','kind','sink','file'],'wrong bulk producer timing manifest')
    reports={}; indexes={}; mins={}
    for c,k,n,name in manifest:
        m=re.fullmatch(r'bulk-producer-([0-3])-(setup|hold)-([01])\.rpt',name)
        need(c in CORNERS and k in KINDS and n in PRODUCERS and m and m[2]==k and
             int(m[3])==int(n==PRODUCER_COPY) and (c,k,n) not in reports and
             indexes.setdefault(c,m[1])==m[1], 'wrong bulk producer native full report filename')
        path=root/name
        need(path.is_file() and not path.is_symlink(),'missing or linked bulk producer full timing report')
        slack,launch,latch=full_data_paths(path.read_text(),k,c,PRODUCER_COPY,{n},clock=REF,
                                           cycle_ns=20,allow_self=True)[n]
        need(launch==regs[PRODUCER_COPY][1] and latch==regs[n][1] and
             slack==seen[c,k,'bulk_producer_feedback',PRODUCER_COPY,n,REF,REF],
             'bulk producer timing does not match CMP sites or numerical path')
        mins[k]=min(slack,mins.get(k,slack))
        reports[c,k,n]=name
    need(len(set(indexes.values()))==4 and set(reports)=={(c,k,n) for c in CORNERS for k in KINDS for n in PRODUCERS},
         'incomplete bulk producer local timing coverage')
    return {'crossing_source':PRODUCER,'crossing_destination':PRODUCER_STAGE0+'|d',
            'sites':{n:site for n,(_,site) in regs.items()},'feedback_lut':PRODUCER_D,
            'reports':sorted(reports.values()),'minimum_ns':{k:str(v) for k,v in sorted(mins.items())}}


def review_paths(root):
    request=review_request(root)
    init_outputs=initialized_topology(root)
    fab_outputs,fab_live=fabric_topology(root)
    sd_outputs,sd_live,sd_sites=sdram_topology(root)
    sd_clears=sdram_clears(root,sd_outputs,sd_sites)
    bulk_outputs=bulk_topology(root,fab_outputs)
    outputs=reply_topology(root)
    seen=numeric_paths(root/'paths.tsv',bulk_outputs,outputs,fab_outputs=fab_outputs,fab_live=fab_live,
                       sd_outputs=sd_outputs,sd_live=sd_live,init_outputs=init_outputs,producer_copy=producer_present(root))
    producer=review_bulk_producer(root,seen) if producer_present(root) else None
    initialized=review_initialized(root,init_outputs,seen)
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
            **({'fabric_clear_copy_used':FAB_COPY} if FAB_COPY in fab_outputs else {}),
            'sdram_live_d_sources':sd_live, 'sdram_clear_timing':sd_clears,
            **({'sdram_clear_copy_used':SD_COPY} if SD_COPY in sd_outputs else {}),
            'sites':dict((n,{'source':a,'destination':b}) for n,a,b in next(iter(all_sites))),
            'minimum_ns':{k:str(min(v for key,v in seen.items() if key[1]==k)) for k in sorted(KINDS)},
            'reports':sorted(pair_reports.values()),
            **({'bulk_producer':producer} if producer else {})}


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


def _inventory():
    return ''.join('\t'.join(arc) + '\n' for arc in expected_arcs())


def _receipt(output, build, tool, profile, constraint, bindings, *, directory=None, collect=False):
    reports=output/'reports'
    need((output/'expected-arcs.tsv').read_text()==_inventory(),'fitted wave CDC query inventory changed')
    need(isinstance(bindings,dict) and bool(bindings),'missing independent enclosing fit bindings')
    paths=review_paths(reports)
    skew=review_skew(reports)
    producer=paths.get('bulk_producer')
    if producer:
        need(directory is not None,'bulk producer requires independent fitted Boolean/startup evidence')
        eda=_producer_eda(directory,output,tool,producer,collect=collect)
        need(eda['fit']==bindings and eda['result']['reset_edge_before_observation'] is True,
             'bulk producer function is not bound to the exact admitted fit/startup')
        paths['bulk_producer']['fitted_function']=eda
    else:
        need(not (output/'producer-eda').exists() and not (output/'producer-eda').is_symlink(),
             'unexpected bulk producer fitted EDA evidence')
    names=set(paths['reports'])|set(skew['reports'])|set(paths['bulk']['reports'])|BULK_REPORTS|FAB_REPORTS|SD_REPORTS|set(paths['sdram_clear_timing']['reports'])|REQ_REPORTS|INIT_REPORTS|set(paths['initialized']['reports'])|{'paths.tsv','clocks.tsv','reply-reports.tsv','reply-topology.tsv','skew-reports.tsv',
                                                        'exceptions.rpt','ignored.rpt'}
    names.add('bulk-producer-topology.tsv')
    if 'bulk_producer' in paths:
        names.update(PRODUCER_REPORTS | set(paths['bulk_producer']['reports']))
    need({p.name for p in reports.iterdir()}==names and
         all(p.is_file() and not p.is_symlink() for p in reports.iterdir()),'wrong wave CDC report inventory')
    return {'policy':POLICY,'identity':profile,'bindings':bindings,
            'build_inputs_sha256':sha(build),'tool_sha256':sha(tool),'collector_sha256':sha(TCL),
            'verifier_sha256':sha(Path(__file__)),'constraint_sha256':constraint,
            'reports_sha256':{k:sha(reports/k) for k in sorted(names)},
            'timed_arcs':paths,'gray_skew':skew}


# The fit binding authenticates the enclosing generated sources and native
# DB. These two source hashes separately freeze the RTL recurrence and its
# release-chain semantics before using a fitted Boolean/startup proof.
PRODUCER_SOURCES={
    'dreamcast/fes_dreamcast_aica_wave_service.sv':
        '5746e76af05aa4e59cc3f9fdc6ce8af70f2b156194cd7fcbcf057f1ee6daf29d',
    'dreamcast/fes_de25_top_reset.v':
        '02b156aa9c08bbe5e1e4244f6c068fcfba84ea96f4132624d14de4034e79ce8a',
}
PRODUCER_PROJECT=Path('combined/hps/project')
PRODUCER_VO=Path('simulation/questa/golden_top.vo')
_P_STEM='dreamcast_guest|'
_P_WR=_P_STEM+'wave_reset|sync_regs'
_P_FR=_P_STEM+'fabric_reset|sync_regs'
_P_RESET=_P_STEM+'fabric_reset|async_reset_n'
_P_SDM='auto_fab_0|alt_sld_fab_0|alt_sld_fab_0|agilexconfigreset|user_reset|'
_P_REF='CLOCK0_50~input_o'
_P_HOLLY=PLL+'~O_OUT_CLK1'
_P_ACK=PREFIX+'bulk_seen_ack'
_P_PHY='dreamcast_guest|wave_phy|controller|'


def _producer_atom(text, name, model):
    literal='\n\\'+name+' (\n'
    offset=text.find(literal)
    need(offset>=0 and text.find(literal,offset+len(literal))<0,'missing or duplicate fitted bulk atom '+name)
    end=offset+len(literal)
    start=text.rfind('// Location: ', max(0,offset-32768),offset)
    stop=text.find(');',end,end+32768)
    head=re.fullmatch(r'// Location: (\S+)\n'+model+r' #\(\n(.+?)\)\n',text[start:offset+1],re.S)
    need(start>=0 and stop>=0 and head is not None,'unrecognized fitted bulk primitive '+name)
    ports=re.findall(r'^\s*\.([a-z0-9_]+)\(([^()]*)\)[,]?',
                     re.sub(r'(?m)^\s*//[^\n]*','',text[end:stop]),re.M)
    need(len(dict(ports))==len(ports),'duplicate fitted bulk pin')
    ports={k:re.sub(r'\s+','',v).replace('\\','') for k,v in ports}
    return head[1],head[2],ports


def _producer_ff(text,name,clk,d,q,*,clrn='vcc',sclr='gnd',power='dont_care'):
    site,params,ports=_producer_atom(text,name,'tennm_ff')
    expected={'clk':clk,'d':d,'q':q,'asdata':'vcc','clrn':clrn,'aload':'gnd','sclr':sclr,
              'sload':'gnd','ena':'vcc','sclr1':'gnd','devclrn':'devclrn','devpor':'devpor'}
    need(re.findall(r'\.([a-z_]+)\s*\("([a-z_]+)"\)',params)==
         [('is_wysiwyg','true'),('power_up',power)] and ports==expected,
         'wrong fitted bulk clock, D, Q or control: '+name)
    return site


def _producer_lut(text,name,inputs,out,f):
    site,params,ports=_producer_atom(text,name,'tennm_lcell_comb')
    mask=re.fullmatch(r'\s*\.extended_lut \("off"\),\s*\.lut_mask \(64\x27h([\dA-Fa-f]{16})\),'
                      r'\s*\.shared_arith \("off"\)\s*',params)
    actual={p:inputs.get(p,'gnd') for p in (f'data{a}' for a in 'abcdefgh')}
    actual.update({'cin':'gnd','sharein':'gnd','combout':out,'sumout':'','cout':'','shareout':''})
    need(mask is not None and ports==actual,'unreviewed fitted bulk pin list, controls or LUT mode: '+name)
    for bits in product((0,1), repeat=len(inputs)):
        values=dict(zip(inputs,bits))
        i=sum((values.get(p,0)^actual[p].startswith('~'))<<k
              for k,p in enumerate(f'data{a}' for a in 'abcdef'))
        need((int(mask[1],16)>>i)&1==f(*bits),'fitted bulk LUT differs from expected Boolean function: '+name)
    return site,mask[1]


def bulk_producer_boolean_startup(text, sites):
    # Literal EDA joins the post-fit atom's Q/controls to the exact native
    # timing and CMP sites. Don't infer power-up values from a spelling.
    q=PRODUCER+'~q'; copy_q=PRODUCER_COPY+'_q'
    d=PRODUCER_D+'_combout'
    found={PRODUCER:_producer_ff(text,PRODUCER,_P_REF,d,q),
           PRODUCER_COPY:_producer_ff(text,PRODUCER_COPY,_P_REF,d,copy_q)}
    need(found==sites,'bulk producer EDA and CMP register sites differ')
    local,mask=_producer_lut(text,PRODUCER_D,{
        'dataa':'~'+PREFIX+'bulk_active~q','datab':'~'+_P_ACK+'~DUPLICATE_q',
        'datac':'~'+PREFIX+'transport_sd~0_combout','datad':'~'+_P_PHY+'busy~1_combout',
        'datae':'~'+copy_q},d,lambda a,k,run,idle,old:run&(old^(a&k&idle)))
    for n,wire in ((_P_ACK,_P_ACK+'~q'),(_P_ACK+'~DUPLICATE',_P_ACK+'~DUPLICATE_q')):
        _producer_ff(text,n,_P_REF,PREFIX+'i694~0_combout',wire)
    _producer_lut(text,_P_PHY+'busy~1',{
        'dataa':'~'+_P_PHY+'wr_left[2]~LRTM_q','datab':'~'+_P_PHY+'reduce_or_21~combout',
        'datac':'~'+_P_PHY+'q1_v~LRTM_q','datad':'~'+_P_PHY+'rd_beat[2]~LRTM_q'},
        _P_PHY+'busy~1_combout',lambda *busy:not any(busy))
    for n in range(3):
        stage=PREFIX+f'bulk_completion_sync[{n}]'
        input_q=q if n==0 else PREFIX+f'bulk_completion_sync[{n-1}]'
        _producer_ff(text,stage,_P_HOLLY,input_q,stage,sclr=PREFIX+'transport_fab~combout')
    _producer_lut(text,PREFIX+'transport_sd~0',{'datac':'~'+_P_WR+'[1]','datad':'~'+_P_FR+'[1]',
                  'datae':'~'+SD_BASE},PREFIX+'transport_sd~0_combout',lambda w,f,s:w&f&s)
    _producer_lut(text,PREFIX+'hard_reset',{'datac':'~'+_P_FR+'[1]','datae':'~'+_P_WR+'[1]'},
                  PREFIX+'hard_reset~combout',lambda f,w:not(f&w))
    _producer_lut(text,PREFIX+'transport_fab',{'datac':'~'+PREFIX+'hard_reset~combout','datae':'~'+FAB_BASE},
                  PREFIX+'transport_fab~combout',lambda hard,ready:hard or not ready)
    gpio=_producer_atom(text,_P_SDM+'sdm_gpo_out_user_reset','tennm_sdm_gpio_out')
    need(gpio[2]=={'gpio_o':_P_SDM+'conf_reset'} and re.fullmatch(r'\s*\.bitpos \(15\),\s*\.role \("user_reset"\)\s*',gpio[1]),
         'wrong fitted bulk configuration reset origin')
    pll=_producer_atom(text,PLL,'tennm_ph2_iopll')[2]
    need(all(pll.get(k)==v for k,v in {'ref_clk0':_P_REF,'reset':_P_SDM+'conf_reset','lock':PLL+'_LOCK_driver',
                                      'out_clk':PLL+'_OUT_CLK_bus'}.items()) and
         re.search(r'(?m)^assign\s+\\'+re.escape(PLL+'~O_LOCK')+r'\s+=\s+\\'+re.escape(PLL+'_LOCK_driver')+r'\s*;',text) and
         re.search(r'(?m)^assign\s+\\'+re.escape(_P_HOLLY)+r'\s+=\s+\\'+
                   re.escape(PLL+'_OUT_CLK_bus')+r'\s*\[1\]\s*;',text),
         'wrong fitted bulk clock or reset lineage')
    ar=_P_RESET+'~combout'
    _producer_lut(text,_P_RESET,{'dataa':'~'+_P_SDM+'conf_reset','datad':'~'+PLL+'~O_LOCK'},ar,
                  lambda conf,lock:conf or not lock)
    _producer_ff(text,_P_WR+'[0]',_P_REF,'vcc',_P_WR+'[0]',clrn='~'+ar)
    _producer_ff(text,_P_WR+'[1]',_P_REF,_P_WR+'[0]',_P_WR+'[1]',clrn='~'+ar)
    # Config reset or PLL loss first clears WR[0:1]. For either value
    # of fabric/SD/traffic/unspecified completion, until WR is released
    # common D=0 and the consumer transport reset holds. The first
    # running REF edge after this clear therefore writes both to zero.
    return {'fitted_lut':local,'lutmask':mask,'recurrence_cases':32,
            'configuration_or_pll_reset_asserts_wave_pair':True,
            'reset_edge_before_observation':True,'dont_care_por_not_used':True}


def _producer_eda(directory, output, tool, structural, *, collect=False):
    from boards.de25nano.dreamcast import signoff
    directory=Path(directory).resolve(strict=True)
    eda=output/'producer-eda'
    exported=eda/'project-inputs'
    project=exported/PRODUCER_PROJECT
    selected=directory/PRODUCER_PROJECT
    argv=signoff.fitted_eda_command(tool)
    tool_path=Path(argv[0])
    log=eda/'eda.log'
    vo=project/PRODUCER_VO
    original=signoff.bindings(directory)
    source=lambda p:{name:sha(p/name) for name in PRODUCER_SOURCES}
    need(source(selected)==PRODUCER_SOURCES,'unreviewed bulk producer startup RTL')
    tool_sha=sha(tool_path)
    if collect:
        eda.mkdir()
        shutil.copytree(directory,exported)
        shutil.copyfile(directory.parent/'build-inputs.json',eda/'build-inputs.json')
        need(signoff.bindings(exported)==original and source(project)==PRODUCER_SOURCES and not vo.exists(),
             'bulk producer EDA inputs changed or VO is stale')
        with log.open('xb') as f:
            subprocess.run(argv,cwd=project,stdout=f,stderr=subprocess.STDOUT,check=True,timeout=600)
    need(eda.is_dir() and not eda.is_symlink() and {p.name for p in eda.iterdir()}==
         {'project-inputs','build-inputs.json','eda.log'} and source(project)==PRODUCER_SOURCES,
         'wrong bulk producer EDA evidence inventory or staged RTL')
    diagnostics=signoff.controller_eda_binding(directory,exported)
    need(log.is_file() and not log.is_symlink(),'missing bulk producer EDA native log')
    message=log.read_text()
    need('Info (16677): Loading final database.' in message and
         all(f'Loading "final" snapshot for partition "{part}".' in message for part in ('root_partition','auto_fab_0')) and
         f'Generated file golden_top.vo in folder "{vo.parent}/"' in message and
         'Quartus Prime EDA Netlist Writer was successful. 0 errors, 0 warnings' in message,
         'unverified bulk producer fitted export provenance')
    need(vo.is_file() and not vo.is_symlink() and 0<vo.stat().st_size<=512*2**20,'missing or oversized fitted bulk VO')
    raw=vo.read_bytes()
    vo_sha=hashlib.sha256(raw).hexdigest()
    function=bulk_producer_boolean_startup(raw.decode(),structural['sites'])
    need(sha(vo)==vo_sha and sha(tool_path)==tool_sha and signoff.bindings(directory)==original and
         signoff.controller_eda_binding(directory,exported)==diagnostics,
         'bulk producer original fit, fitted export or tool changed while verifying')
    return {'fit':original,'eda_diagnostics':diagnostics,'tool':tool_sha,'command':argv,
            'log_sha256':sha(log),'vo_sha256':vo_sha,'source_sha256':PRODUCER_SOURCES,'result':function}


def collect(directory, project_copy, output, tool, bindings):
    bound=_bind_fit(directory,project_copy,bindings)
    project,tool,build,profile,sdc=_inputs(directory,project_copy,tool)
    output=Path(output).resolve()
    need(not output.is_relative_to(project),'wave CDC reports must be outside fitted project')
    output.mkdir()
    inventory=output/'expected-arcs.tsv'
    inventory.write_text(_inventory())
    identity=(sha(tool),sha(TCL),sha(build),sha(inventory))
    command=[str(tool),'-t',str(TCL),str(project),str(output/'reports'),str(inventory)]
    with (output/'quartus-sta.log').open('xb') as log:
        subprocess.run(command,stdout=log,stderr=subprocess.STDOUT,check=True,timeout=600)
    need(_inputs(directory,project_copy,tool)==(project,tool,build,profile,sdc) and
         identity==(sha(tool),sha(TCL),sha(build),sha(inventory)),'wave CDC inputs changed during collection')
    need(_bind_fit(directory,project_copy,bindings)==bound,'wave CDC fit binding changed during collection')
    result=_receipt(output,build,tool,profile,sdc,bound,directory=directory,collect=True)
    (output/'receipt.json').write_text(json.dumps(result,indent=2,sort_keys=True) + '\n')
    return result


def verify(directory, project_copy, output, tool, bindings):
    bound=_bind_fit(directory,project_copy,bindings)
    _,tool,build,profile,sdc=_inputs(directory,project_copy,tool)
    output=Path(output)
    stored=json.loads((output/'receipt.json').read_text())
    actual=_receipt(output,build,tool,profile,sdc,bound,directory=directory)
    need(stored==actual,'wave CDC receipt changed')
    return actual
