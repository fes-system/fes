"""Verify the original board pin/timing rules and report wet bundle coverage separately."""
from collections import Counter, defaultdict
from decimal import Decimal
import csv, hashlib, json
import subprocess
from pathlib import Path
import re

CORNERS={'Slow fix4 100C Model','Slow fix4 0C Model','Slow fix4a 0C Model','Fast fix4 0C Model'}
KINDS={'setup','hold'}
BR='dreamcast_guest|console|wave_service|bridge|'
PHY='dreamcast_guest|wave_phy|'
REF='fes_video_inst|video_clock|iopll_0_refclk'
BUS='dreamcast_guest|fabric_pll|machine_pll_outclk1'
CLOCK='DRAM_CLK'
DQ={f'DRAM_DQ[{i}]' for i in range(16)}
OUTS=DQ|{f'DRAM_{bus}[{i}]' for bus,n in [('ADDR',11),('BA',2),('CS_n',2)] for i in range(n)}
OUTS|={'DRAM_CKE','DRAM_RAS_n','DRAM_CAS_n','DRAM_WE_n','DRAM_LDQM','DRAM_UDQM'}
PINS=set(('sdram_input','sdram_output'))
BUNDLE=set(('sdram_request','sdram_reply'))
CACHE='sdram_cache_d'
PHASES=PINS|BUNDLE|{CACHE}
STATIC={'DRAM_ADDR[11]','DRAM_ADDR[12]'}

def need(v,msg):
    if not v:raise ValueError(msg)

def table(file):
    with file.open(newline='') as f:return list(csv.reader(f,delimiter='\t',quoting=csv.QUOTE_NONE))

def sha(p):
    with p.open('rb') as f:return hashlib.file_digest(f,'sha256').hexdigest()

def review_paths(root):
    cols=table(root/'clocks.tsv')
    clocks={}
    for tag,name,period,typ,waveform in (r for r in cols if r[0]=='CLK'):
        need(name not in clocks,'duplicate clock')
        clocks[name]=(Decimal(period),typ,tuple(map(Decimal,waveform.split())))
    need(set(clocks)=={REF,BUS,CLOCK},'wrong clocks')
    need(clocks[REF][0]==20 and clocks[REF][2]==(0,10) and clocks[BUS][0]==10 and
         clocks[CLOCK]==(Decimal(20),'generated',(Decimal(10),Decimal(20))),'clock period/phase mismatch')
    lineage, = [r for r in cols if r[0]=='DRAM_LINEAGE']
    _,inverted,source,master,target=lineage
    need(inverted.lower() in {'1','true','yes'} and source=='CLOCK0_50' and master==REF and target==CLOCK,
         'wrong original DRAM generated-clock lineage')
    inv=defaultdict(set)
    for k,n in table(root/'inventory.tsv'):
        need(k in {'input','output','req_src','req_dst','reply_src','reply_dst','cache_pin','cache_d'}
             and n not in inv[k],f'unexpected inventory {k}/{n}')
        inv[k].add(n)
    need(inv['input']==DQ and inv['output']==OUTS|STATIC,'mandatory full pin inventory changed')
    roles={'req_src':r'saved_(word|write|mask|data)', 'req_dst':r'active_(line|write|wdata|be)',
           'reply_src':r'reply_packet','reply_dst':r'rdata','cache_pin':r'lines_rtl','cache_d':r'lines_rtl'}
    need(all(all(re.match(re.escape(BR)+prefix,n) for n in inv[k]) for k,prefix in roles.items()),
         'timing inventory escaped the exact wet bridge')
    need(inv['cache_d']<=inv['cache_pin'],'optional cache D was not present in the pin inventory')
    observed=defaultdict(Counter)
    count_records={}
    for model,phase,kind,role,anchor,count,cap in table(root/'path-counts.tsv'):
        key=(model,phase,kind,role,anchor)
        need(model in CORNERS and phase in PHASES and kind in KINDS and key not in count_records,'duplicate / unknown timing query')
        count,cap=int(count),int(cap)
        need(0<=count<=cap, f'invalid result count {key}')
        if phase=='sdram_input':   need(role=='pin' and anchor in DQ and cap==2,'bad input query')
        if phase=='sdram_output':  need(role=='pin' and anchor in OUTS and cap==2,'bad output query')
        if phase in BUNDLE:
            src_inv=inv['req_src'] if phase=='sdram_request' else inv['reply_src']
            need((role=='collection' and anchor=='both' and cap==2048) or
                 (role=='source' and anchor in src_inv and cap==2),'bad payload query')
        if phase==CACHE: need(role=='pin' and anchor in inv['cache_d'] and cap==2,'bad optional cache query')
        count_records[key]=count,cap
    best={}
    sources=defaultdict(set)
    targets=defaultdict(set)
    errors=[]
    for model,phase,kind,src,dst,slack,launch,latch in table(root/'sdram-paths.tsv'):
        key=(model,phase,kind)
        need(model in CORNERS and phase in PHASES and kind in KINDS,'unexpected timing row group')
        value=Decimal(slack)
        need(value.is_finite(),'non-finite slack')
        best[key]=min(best.get(key,value),value)
        if value.is_signed():errors.append(f'negative {model}/{phase}/{kind} {src} → {dst}: {value}')
        if phase=='sdram_input':
            need(src in DQ and dst.startswith(PHY) and launch==CLOCK,'SDRAM input path escaped original clock and PHY scope')
            anchor=src
        elif phase=='sdram_output':
            need(dst in OUTS and src.startswith(PHY) and latch==CLOCK,'SDRAM output path escaped original clock and PHY scope')
            anchor=dst
        elif phase=='sdram_request':
            need(src in inv['req_src'] and dst in inv['req_dst'] and (launch,latch)==(BUS,REF),
                 'request path did not connect held payload registers with original clocks')
            anchor='both'
        elif phase=='sdram_reply':
            need(src in inv['reply_src'] and dst in inv['reply_dst'] and (launch,latch)==(REF,BUS),
                 'reply path did not connect held payload registers with original clocks')
            anchor='both'
        else:
            need(src in inv['reply_src'] and (dst in inv['cache_d'] or dst.startswith(BR+'lines_rtl')) and
                 (launch,latch)==(REF,BUS),'optional cache D result escaped discovered wet cache')
            anchor=dst
        observed[key][anchor]+=1
        sources[key].add(src)
        targets[key].add(dst)
    for model in CORNERS:
        for kind in KINDS:
            for phase,required in [('sdram_input',DQ),('sdram_output',OUTS)]:
                key=(model,phase,kind)
                need(observed[key]==Counter({n:1 for n in required}),f'incomplete strict pin coverage {key}')
                for pin in required:
                    need(count_records.get((*key,'pin',pin))==(1,2),f'pin query was absent or empty {key}/{pin}')
            for phase,si,di in [('sdram_request','req_src','req_dst'),('sdram_reply','reply_src','reply_dst')]:
                key=(model,phase,kind)
                col=count_records.get((*key,'collection','both'))
                require_per_source=[count_records.get((*key,'source',n)) for n in inv[si]]
                need(col is not None,'missing required bundle query attempt')
                if not inv[si] or not inv[di] or not col[0] or not observed[key]:
                    errors.append(f'unresolved required wet payload group {" / ".join(key)}')
                if col[0]>=col[1]:errors.append(f'truncated bundle query {" / ".join(key)}')
                if inv[di]:
                    need(all(x is not None for x in require_per_source),'incomplete source query inventory')
                    need(col[0]+sum(x[0] for x in require_per_source)==sum(observed[key].values()),
                         f'bundle timing row/count mismatch {key}')
    return {'strict_pin_counts':{'inputs':len(DQ),'driven_outputs':len(OUTS),'constant_output_slots':sorted(STATIC)},
            'timing_diagnostics_pass_predicate':not errors,'timing_flags':list(dict.fromkeys(errors)),
            'inventory_counts':{k:len(v) for k,v in inv.items()},
            'observed_per_corner':{f'{m} / {p} / {k}':dict(minimum_slack_ns=str(value),
                   distinct_sources=len(sources[m,p,k]),distinct_targets=len(targets[m,p,k]),
                   unobserved_candidate_sources=sorted(inv['req_src' if p=='sdram_request' else 'reply_src']-sources[m,p,k])
                                                if p in BUNDLE else [])
                  for (m,p,k),value in sorted(best.items())},
            'all_report_hashes':{p.name:sha(p) for p in sorted(root.iterdir()) if p.is_file()},
            'scope':'bounded scoped timing observations; no package seal, no fallback inferred from path absence'}


def leaf(n):
    return n.rsplit('|',1)[-1].split('~',1)[0]
def review_payload(d, summary):
    if not summary['timing_diagnostics_pass_predicate']:raise ValueError('primary SDRAM verifier failed')
    counts=defaultdict(Counter)
    req_a=defaultdict(set)
    req_b=defaultdict(set)
    rep_a=defaultdict(set)
    rep_b=defaultdict(set)
    cache_a=defaultdict(set)
    cache_b=defaultdict(set)
    req_expected={f'saved_word[{i}]' for i in range(2,21)}|{f'saved_mask[{i}]' for i in range(4)}|{f'saved_data[{i}]' for i in range(32)}|{'saved_write'}
    req_dest_expected={f'active_line[{i}]' for i in range(4,21)}|{f'active_be[{i}]' for i in range(16)}|{f'active_wdata[{i}]' for i in range(32)}|{'active_write'}
    for m,p,k,ss,dd,sl,a,b in table(d/'sdram-paths.tsv'):
        s=leaf(ss); t=leaf(dd); key=(m,k)
        if p in ('sdram_reply','sdram_cache_d'):
            x=int(re.fullmatch(r'reply_packet\[(\d+)\]',s)[1])
            if p=='sdram_reply':
                y=int(re.fullmatch(r'rdata\[(\d+)\]',t)[1])
                need(x%32==y,'incorrect reply byte lane')
                rep_a[key].add(x); rep_b[key].add(y)
            else:
                y=int(re.fullmatch(r'ram_block2a(\d+)',t)[1])
                need(x==y,'incorrect cache D bit lane')
                cache_a[key].add(x); cache_b[key].add(y)
        elif p=='sdram_request':
            match=lambda n: re.fullmatch(r'([a-z_]+)(?:\[(\d+)\])?',n).groups()
            u,x=match(s); w,y=match(t); x=int(x) if x else None; y=int(y) if y else None
            pair=u,w
            need(pair==('saved_write','active_write') or pair==('saved_word','active_line') and x==y or
                      pair==('saved_data','active_wdata') and x==y%32 or pair==('saved_mask','active_be') and x==y%4 or
                      pair==('saved_word','active_be') and x in (2,3),'incorrect request lane mapping')
            req_a[key].add(s); req_b[key].add(f'active_wdata[{y%32}]' if w=='active_wdata' else t)
            counts[key][' → '.join(pair)]+=1
    roles={}
    for m in sorted(CORNERS):
        for k in sorted(KINDS):
            key=m,k
            need(req_a[key]==req_expected and req_b[key]==req_dest_expected,'coverage missing on exact fitted request')
            need(rep_a[key]==set(range(128)) and rep_b[key]==set(range(32)),'coverage missing on exact fitted reply')
            # Cache D is supplemental. Record count without imposing a future mandatory count.
            roles[' / '.join(key)]=dict(request_src=len(req_a[key]),request_dst=len(req_b[key]),
                reply_src=len(rep_a[key]),reply_dst=len(rep_b[key]),cache_d_src=len(cache_a[key]),
                cache_d_dst=len(cache_b[key]),request_role_path_rows=counts[key])
    return dict(raw_path_sha256=sha(d/'sdram-paths.tsv'),roles=roles,
                scope='exact fitted native timing endpoint bit roles; no timing proof for unobserved aliases or extra cache pins')


# This module does not admit a package. A caller must first authenticate
# the exact source, fit project and tool under the enclosing seal policy.
POLICY='de25-wet-sdram-pins-payload-v1'
PROFILE='de25-wet-wip-v1'
SDC_REL="dreamcast/aica-sdram.sdc"
SDC_KEY="boards/de25nano/"+SDC_REL
TCL=Path(__file__).with_suffix('.tcl')
REPORTS=frozenset({'clock-detail.rpt','clocks.tsv','exceptions.rpt','ignored.rpt',
                   'inventory.tsv','path-counts.tsv','sdram-paths.tsv'})
PROFILE_FIELDS={
    'dreamcast_wet_wip_profile':PROFILE,
    'core_id':'fes.dreamcast',
    'dreamcast_aica':'fabric-arm-boot-board-sdram-v1',
    'dreamcast_aica_wet_dsp':'experimental-g2-wet-v1',
    'dreamcast_aica_wave_service':'experimental-open-dma-v1',
    'cpu_clock_hz':200000000,
    'holly_clock_hz':100000000,
}
SEED=4
PLAYABLE_SEED=5
EXCLUDED={'dreamcast_gapc_diagnostic','aica_live_trace_ram','aica_live_trace_rtl_sha256',
          'gdrom_copy_publish','gdrom_copy_publish_rtl_sha256'}


def profile_identity(record):
    """Check the selected wet scope against the authenticated build record."""
    params=record['parameters']
    seed=PLAYABLE_SEED if 'dreamcast_playable' in params else SEED
    need(params.get('seed')==seed and all(params.get(k)==v for k,v in PROFILE_FIELDS.items()) and not EXCLUDED.intersection(params),
         'record is not the fixed wet wave profile')
    rev,design=record['revision'],record['identities']['design']
    need(re.fullmatch(r'[0-9a-f]{40}',rev) and re.fullmatch(r'[0-9a-f]{64}',design),
         'malformed build identity')
    return {'profile':PROFILE,'revision':rev,'design':design}


def collect_command(quartus_sta, project, reports, record):
    """Command for the caller's authenticated private copy and separate report root."""
    profile_identity(record)
    project,reports=Path(project).resolve(strict=True),Path(reports).resolve(strict=True)
    need(reports.is_dir() and not reports.is_relative_to(project) and not any(reports.iterdir()),
         'expected an empty private report directory outside the project')
    return [str(quartus_sta),'-t',str(TCL),str(project),str(reports)]


def constraints_identity(record, fit_bindings):
    """Match the enclosing fit's active board SDRAM SDC to its build record."""
    expected=record['source_inputs'].get(SDC_KEY)
    need(isinstance(expected,str) and re.fullmatch(r'[0-9a-f]{64}',expected) and
         isinstance(fit_bindings,dict) and fit_bindings.get('sdram_constraints_sha256')==expected,
         'SDRAM constraints do not match the enclosing fit and build record')
    return expected


def audit_constraints(reports, *, require_resolved=True):
    """Review registrations and the only explicit wave SDRAM SDC exception."""
    reset='dreamcast_guest|wave_reset|sync_regs'
    pins=[r[1] for r in table(reports/'clocks.tsv') if r[0]=='RESET_RELEASE_PIN']
    if require_resolved or pins:
        need(len(pins)==2 and len(set(pins))==2 and all(re.fullmatch(
             re.escape(reset)+r'\[[01]\]\|(?:clrn|aclr)',p) for p in pins) and
             {re.search(r'\[([01])\]',p)[1] for p in pins}=={'0','1'},
             'unexpected resolved SDRAM reset release exception pins')
    exceptions=[]
    for line in (reports/'exceptions.rpt').read_text().splitlines():
        if 'aica-sdram.sdc' in line:
            cols=[v.strip() for v in line.split(';')[1:-1]]
            need(len(cols)==14 and cols[:7]==['Complete','set_false_path','','','','','-to'] and
                 re.fullmatch(r'\[get_pins -nocase -compatibility_mode \{'+re.escape(reset)+
                              r'\*\|(?:clrn|aclr)\}\]',cols[7]) and
                 re.fullmatch(re.escape(SDC_REL)+r':[1-9][0-9]*',cols[-1]),
                 'unexpected scoped SDRAM timing exception')
            exceptions.append({'source':cols[-1],'resolved_selector':cols[7]})
        elif any(s in line for s in (BR,PHY,'DRAM_DQ','DRAM_ADDR','DRAM_CLK')):
            raise ValueError('SDRAM pins or wet bridge named by an unrelated timing exception')
    need(len(exceptions)==1,'missing or duplicate registered SDRAM reset exception')
    if pins:
        suffix=pins[0].rsplit('|',1)[1]
        need(all(p.endswith('|'+suffix) for p in pins) and
             exceptions[0]['resolved_selector'].endswith('|'+suffix+'}]'),
             'reset exception selector and registered pins differ')
    ignored=(reports/'ignored.rpt').read_text()
    need('SDC Assignments' in ignored and not any(s in ignored for s in
         ('aica-sdram.sdc',BR,PHY,'DRAM_DQ','DRAM_ADDR','DRAM_CLK')),
         'missing ignored-constraint report or ignored wave SDRAM constraint')
    return {'scoped_exceptions':exceptions,'reset_release_pins':sorted(pins),
            'global_report_has_no_ignored_constraints':'No constraints were ignored.' in ignored,
            'limit':'registered wave board constraints only, not the separate wave CDC skew/exception policy'}


def receipt(reports, build_inputs, fit_bindings, quartus_sta):
    """Review raw outputs and bind this scoped result to the enclosing seal inputs.

    fit_bindings is the independently authenticated enclosing fit identity.
    Preserve it and pass the same expected value when verifying the receipt.
    This module does not authenticate a bare report directory as a fitted DB.
    """
    reports,build_inputs=Path(reports),Path(build_inputs)
    record=json.loads(build_inputs.read_bytes())
    identity=profile_identity(record)
    sdc_sha=constraints_identity(record,fit_bindings)
    need({p.name for p in reports.iterdir()}==REPORTS and
         all(p.is_file() and not p.is_symlink() for p in reports.iterdir()),
         'wrong wet SDRAM report inventory')
    summary=review_paths(reports)
    payload=review_payload(reports,summary)
    return {'policy':POLICY,'identity':identity,'build_inputs_sha256':sha(build_inputs),
            'fit_bindings':fit_bindings,'quartus_sta_sha256':sha(Path(quartus_sta)),
            'collector_sha256':sha(TCL),'verifier_sha256':sha(Path(__file__)),
            'constraints':{'staged_sdc_sha256':sdc_sha,**audit_constraints(reports)},
            'timing':summary,'payload':payload}


def verify_receipt(expected, reports, build_inputs, fit_bindings, quartus_sta):
    current=receipt(reports,build_inputs,fit_bindings,quartus_sta)
    need(current==expected,'wet SDRAM receipt changed')
    return current

def _inputs(directory, project_copy, tool, bindings):
    directory=Path(directory).resolve(strict=True)
    project_copy=Path(project_copy).resolve(strict=True)
    need(directory!=project_copy,'wet SDRAM collection requires a private fitted copy')
    root=Path('combined/hps/project')
    build_inputs=directory.parent/'build-inputs.json'
    record=json.loads(build_inputs.read_bytes())
    profile_identity(record)
    expected=constraints_identity(record,bindings)
    copied_record=project_copy.parent/'build-inputs.json'
    need(sha(copied_record)==sha(build_inputs),'private fitted build record changed')
    for managed in (directory,project_copy):
        sdc=managed/root/SDC_REL
        need(sdc.is_file() and not sdc.is_symlink() and sha(sdc)==expected,'staged SDRAM SDC differs from fitted build record')
    return project_copy/root,build_inputs,Path(tool).resolve(strict=True),record


def _bind_fit(directory, project_copy, binding_for):
    need(callable(binding_for),'expected managed fit binding callback')
    bound=binding_for(directory)
    need(bound==binding_for(project_copy),'private fitted project differs from authenticated original')
    return bound


def collect(directory, project_copy, output, tool, bindings):
    """Collect from the caller-prepared, independently authenticated private managed copy."""
    bound=_bind_fit(directory,project_copy,bindings)
    project,build_inputs,tool,record=_inputs(directory,project_copy,tool,bound)
    output=Path(output)
    output.mkdir()
    reports=output/'reports'
    reports.mkdir()
    command=collect_command(tool,project,reports,record)
    identity=(sha(tool),sha(TCL),sha(build_inputs))
    with (output/'quartus-sta.log').open('xb') as log:
        subprocess.run(command,stdout=log,stderr=subprocess.STDOUT,check=True,timeout=600)
    _inputs(directory,project_copy,tool,bound)
    need(_bind_fit(directory,project_copy,bindings)==bound,'wave SDRAM fit binding changed during collection')
    need(identity==(sha(tool),sha(TCL),sha(build_inputs)),'wet SDRAM tool, collector or build record changed during collection')
    result=receipt(reports,build_inputs,bound,tool)
    (output/'receipt.json').write_text(json.dumps(result,indent=2,sort_keys=True)+'\n')
    return result


def verify(directory, project_copy, output, tool, bindings):
    """Revalidate the report receipt against independently checked parent fit bindings."""
    bound=_bind_fit(directory,project_copy,bindings)
    _,build_inputs,tool,_=_inputs(directory,project_copy,tool,bound)
    output=Path(output)
    expected=json.loads((output/'receipt.json').read_text())
    return verify_receipt(expected,output/'reports',build_inputs,bound,tool)
