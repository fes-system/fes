"""Fixed wet wave exact arcs, reply replica physical paths and Gray skew."""
import csv
from decimal import Decimal
import json
from pathlib import Path
import re
import subprocess

from boards.de25nano.dreamcast.wet_sdram import CORNERS, KINDS, need, profile_identity, sha, _bind_fit

TCL=Path(__file__).with_suffix('.tcl')
POLICY='de25-wet-wave-cdc-v1'
PREFIX='dreamcast_guest|console|wave_service|'
H='dreamcast_guest|fabric_pll|machine_pll_outclk1'
REF='fes_video_inst|video_clock|iopll_0_refclk'
PLL='dreamcast_guest|fabric_pll|machine_pll|tennm_ph2_iopll'
CLOCKS={'holly':H,'ref50':REF}
SRC=PREFIX+'bridge|reply_sync[0]'
BASE=PREFIX+'bridge|reply_sync[1]'
OUTPUTS={BASE,BASE+'~DUPLICATE'}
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


def numeric_paths(report):
    arcs=expected_arcs()+[('bridge_control_release',SRC,BASE+'~DUPLICATE','holly','holly')]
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


def full_reply(text,kind,corner):
    need(len(re.findall(r'^Report Timing: Found 2 '+kind+r' paths \(0 violated\)\.',text,re.M))==1,
         'wrong reply path count')
    chunks=re.split(r'^Path #[12]: '+kind.capitalize()+r' slack is ([+\-\d.]+)\s*\n',text,flags=re.M)
    need(len(chunks)==5,'wrong full reply path section count')
    result={}
    for slack,block in zip(chunks[1::2],chunks[2::2]):
        head=block.split('; Statistics',1)[0]
        def field(name):
            vals=re.findall(r'^;\s*'+re.escape(name)+r'\s*;\s*([^;\n]+?)\s*;',head,re.M)
            need(len(vals)==1,'missing or duplicate full reply field '+name)
            return vals[0]
        src,dst=field('From Node'),field('To Node')
        need(src==SRC and dst in OUTPUTS and dst not in result and field('Launch Clock')==H==field('Latch Clock') and
             field('Worst-Case Operating Conditions')==corner and field('SDC Exception')=='No SDC Exception on Path',
             'wrong full reply path endpoint, clock, corner or exception')
        need(nonnegative(field('Slack'))==nonnegative(slack),'inconsistent full reply slack')
        a=block.find('; Data Arrival Path'); b=block.find('; Data Required Path')
        need(0<=a<b,'missing full reply timing sections')
        arr=[[v.strip() for v in x.split(';')[1:-1]] for x in block[a:b].splitlines() if x.startswith(';')]
        def site(node):
            hits=[r[5] for r in arr if len(r)==8 and r[6:]==['ALM Register',node]]
            need(len(hits)==1 and re.fullmatch(r'FF_X\d+_Y\d+_N\d+',hits[0]),'missing exact physical reply register endpoint')
            return hits[0]
        source=site(src+'|q'); dest=site(dst+'|d')
        need(not any(len(r)==8 and r[5]==dest and r[7].endswith(('|ena','|clrn','|aclr')) for r in arr),
             'unexpected control pin in reply data path')
        result[dst]=(nonnegative(slack),source,dest)
    need(set(result)==OUTPUTS and len({x[1] for x in result.values()})==1 and
         len({x[2] for x in result.values()})==2 and all(x[1]!=x[2] for x in result.values()),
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


def review_paths(root):
    seen=numeric_paths(root/'paths.tsv')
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
        parsed=full_reply(raw.read_text(),k,c)
        need({n:v[0] for n,v in parsed.items()}=={n:seen[(c,k,'bridge_control_release',SRC,n,H,H)] for n in OUTPUTS},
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
    return {'arcs':71,'rows':len(seen),'sites':dict((n,{'source':a,'destination':b}) for n,a,b in next(iter(all_sites))),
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


def _inventory():
    return ''.join('\t'.join(arc) + '\n' for arc in expected_arcs())


def _receipt(output, build, tool, profile, constraint, bindings):
    reports=output/'reports'
    need((output/'expected-arcs.tsv').read_text()==_inventory(),'fitted wave CDC query inventory changed')
    need(isinstance(bindings,dict) and bool(bindings),'missing independent enclosing fit bindings')
    paths=review_paths(reports)
    skew=review_skew(reports)
    names=set(paths['reports'])|set(skew['reports'])|{'paths.tsv','clocks.tsv','reply-reports.tsv','skew-reports.tsv',
                                                        'exceptions.rpt','ignored.rpt'}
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
    inventory.write_text(_inventory())
    identity=(sha(tool),sha(TCL),sha(build),sha(inventory))
    command=[str(tool),'-t',str(TCL),str(project),str(output/'reports'),str(inventory)]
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
