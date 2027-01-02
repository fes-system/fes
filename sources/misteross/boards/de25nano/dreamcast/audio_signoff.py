"""Verify native Dreamcast HDMI audio and fitted CDC observations."""

import csv
import json
import math
from pathlib import Path
import re
import shutil
import subprocess

from boards.de25nano.dreamcast.audio import PINS
from boards.de25nano.scanout import async_inputs
from scripts.fes_build_common import BuildError
from scripts.run_share import share_query_tree


BASE = 'dreamcast_guest|guest_audio'
SRC = 'dreamcast_guest|fabric_pll|machine_pll_outclk1'
MCLK = BASE+'|audio_clock|iopll_0_outclk0'
BCLK = 'dreamcast_i2s_bclk'
BOUT = BCLK+'_output'
MODELS = {'Slow fix4 100C Model','Slow fix4 0C Model','Slow fix4a 0C Model','Fast fix4 0C Model'}
SDC = '6aa40edf79d7b1860c9abd3cdf86c918f1b2994e34142d68cc6a4057afefae56'
RTL = '66176b3d48f0eb9a18480a938c1eeac848ff1ea47b047a7d01b8cd056150f6be'
LOCK = ('lock_source[0]','lock_source[1]','lock_meta','lock_sync')
CDC = [('request','request_meta',MCLK,SRC),('acknowledge','ack_meta',SRC,MCLK),
     ('source_hold','hold_meta',SRC,MCLK)]+[(f'held_sample[{b}]',f'pcm[{b}]',SRC,MCLK) for b in range(32)]
RELEASE = [('lock_source[0]','lock_source[1]',SRC),('lock_meta','lock_sync',MCLK),
         ('request_meta','request_sync',SRC),('ack_meta','ack_sync',MCLK),('hold_meta','hold_sync',MCLK)]
PADS = [('pin_i2s','HDMI_I2S'),('pin_lrclk','HDMI_LRCLK')]

def need(cond, msg):
    if not cond:
        raise BuildError('DE25 Dreamcast audio timing: ' + msg)

def fl(x):
    v=float(x)
    need(math.isfinite(v),f'bad number {x}')
    return v

def rows(p):
    with p.open() as stream:
        return list(csv.reader(stream, delimiter='\t'))

def check_paths(root):
    paths=rows(root/'paths.tsv')
    need(paths.pop(0)==['corner','role','kind','source','sink','from_clock','to_clock','slack'],'bad path schema')
    expected=set()
    for c in MODELS:
        for kind in ('setup','hold'):
            expected|={(c,'cdc',kind,f'{BASE}|{a}',f'{BASE}|{b}',fc,tc) for a,b,fc,tc in CDC}
            expected|={(c,'release',kind,f'{BASE}|{a}',f'{BASE}|{b}',fc,fc) for a,b,fc in RELEASE}
            expected|={(c,'hdmi',kind,f'{BASE}|{a}',b,MCLK,BOUT) for a,b in PADS}
        for kind in ('recovery','removal'):
            expected|={(c,'local_reset',kind,f'{BASE}|lock_sync',f'{BASE}|{a}',MCLK,MCLK) for a,_ in PADS}
    seen = {}
    for model,role,kind,a,b,ac,bc,s in paths:
        suffix='|clrn' if role=='local_reset' else '|d' if role in ('cdc','release') else ''
        if suffix and b.endswith(suffix): b=b[:-len(suffix)]
        key=model,role,kind,a,b,ac,bc
        need(key not in seen and key in expected and fl(s)>=0,f'bad or duplicate path: {key}, slack={s}')
        seen[key] = fl(s)
    need(seen.keys() == expected, f'missing {len(expected - seen.keys())} paths')
    return seen

def check_topology(root):
    table=rows(root/'lock-topology.tsv')
    need(len(table)==6,'wrong count of lock observations')
    need({tuple(row) for row in table[:4]}=={('raw_clear',f'{BASE}|{r}|clrn') for r in LOCK},'wrong lock clear set')
    need({tuple(row[:3]) for row in table[4:]}=={('local_release',f'{BASE}|{a}',f'{BASE}|{b}|d')
         for a,b,_ in RELEASE[:2]} and all(len(r)==4 and r[3] for r in table[4:]),'wrong release set')

def check_clocks(root):
    table=rows(root/'clocks.tsv')
    need(len(table)==4 and {r[0] for r in table}=={MCLK,SRC,BCLK,BOUT},'wrong evaluated clocks')
    clk={n:(fl(p),tuple(map(fl,w.split())),e.strip(),m.strip(),t.strip()) for n,p,w,e,m,t in table}
    m=clk[MCLK][0]
    need(abs(m-81.380208333)<.015 and abs(clk[SRC][0]-10)<.002,'wrong audio source clocks')
    need(clk[BCLK][2]=='3 7 11' and clk[BCLK][3]==MCLK and
         clk[BCLK][4] in (f'{BASE}|serializer|phase[1]', f'{{{BASE}|serializer|phase[1]}}'),'wrong internal BCLK lineage')
    need(clk[BOUT][3]==BCLK and clk[BOUT][4]=='HDMI_SCLK','wrong forwarded BCLK lineage')
    for b in (BCLK,BOUT):
        period,wave,*_=clk[b]
        need(abs(period-4*m)<.015 and len(wave)==2 and abs(wave[1]-wave[0]-2*m)<.02,'wrong BCLK waveform')
    return clk

def check_retained_report(path):
    report=path.read_text()
    for ln in report.splitlines():
        need(not ('aica-audio-cdc.sdc:' in ln and
                  ('Assignment contains errors' in ln or 'will not be analyzed' in ln or 'was ignored' in ln)),
             'ignored audio constraint: '+ln.strip())
    net = set()
    skew = set()
    corner = None
    for line in report.splitlines():
        f = [part.strip() for part in line.split(';')]
        if len(f) < 3:
            continue
        label = f[1]
        if label.startswith('Max Skew Summary '):
            corner = label.removeprefix('Max Skew Summary ')
        if 'aica-audio-cdc.sdc:' not in line:
            continue
        if label == 'set_net_delay' and len(f) == 11:
            need(fl(f[2]) >= 0 and fl(f[3]) == 10 and 0 <= fl(f[4]) <= 10 and f[7] == 'max' and f[9] in MODELS,
                 'bad audio NET bound')
            pairs = [(a, b) for a, b, _, _ in CDC
                     if f[5:7] == [f'[get_registers {{{BASE}|{a}}}]', f'[get_registers {{{BASE}|{b}}}]']]
            need(len(pairs) == 1 and pairs[0] not in net, 'unexpected/repeated audio NET pair')
            net.add(pairs[0])
        if label == 'set_max_skew' and len(f) == 12:
            endpoints = [f'[get_registers {{{BASE}|held_sample[*]*}}]', f'[get_registers {{{BASE}|pcm[*]*}}]']
            need(f[5:7] == endpoints and corner in MODELS - skew and
                 fl(f[2]) >= 0 and fl(f[3]) == 10 and 0 <= fl(f[4]) <= 10, 'bad PCM skew')
            skew.add(corner)
    need(len(net) == len(CDC) and skew == MODELS, 'missing evaluated NET or per-corner skew constraints')

def check_pin_detail(root, clk, corners, timing_paths):
    def edges(path, expected, slack, external):
        start, end = [], []
        properties = {}
        external_rows = []
        for line in path.read_text().splitlines():
            fields = [part.strip() for part in line.split(';')]
            if len(fields) == 4 and fields[1] in expected.keys() | {'Slack'}:
                name = fields[1]
                need(name not in properties, f'duplicate path property {name} in {path.name}')
                properties[name] = fields[2]
            if 'launch edge time' in line:
                start.append(fl(fields[1]))
            if 'latch edge time' in line:
                end.append(fl(fields[1]))
            if len(fields) > 4 and fields[4] == 'oExt':
                need(len(fields) == 10, f'malformed native receiver output delay in {path.name}')
                external_rows.append((fields[8], fl(fields[2]), fields[6], fields[7]))
        native_slack = properties.pop('Slack', None)
        need(properties == expected, f'wrong pin/reset path properties in {path.name}')
        need(native_slack is not None and fl(native_slack) == slack, f'pin/reset slack mismatch in {path.name}')
        need(external_rows == external, f'wrong native receiver output delay in {path.name}')
        need(len(start) == len(end) == 1, f'missing native edge time in {path.name}')
        return start[0], end[0]

    def phase(value, target, period):
        return abs((value - target + period / 2) % period - period / 2) < .02

    m_period, m_wave, *_ = clk[MCLK]
    b_period, b_wave, *_ = clk[BOUT]
    need(len(m_wave) == 2, 'missing MCLK edges')
    inverted_mclk = MCLK + ' (INVERTED)'
    for index, corner in corners.items():
        for flop, pin in PADS:
            for kind in ('setup', 'hold', 'recovery', 'removal'):
                is_data = kind in ('setup', 'hold')
                expected = {
                    'From Node': f'{BASE}|{flop}' if is_data else f'{BASE}|lock_sync',
                    'To Node': pin if is_data else f'{BASE}|{flop}',
                    'Launch Clock': inverted_mclk if is_data else MCLK,
                    'Latch Clock': BOUT if is_data else inverted_mclk,
                    'SDC Exception': 'No SDC Exception on Path',
                    'Worst-Case Operating Conditions': corner,
                }
                target = expected['To Node']
                timing_key = (corner, 'hdmi' if is_data else 'local_reset', kind,
                              expected['From Node'], target, MCLK, BOUT if is_data else MCLK)
                external = [(pin, -2.0 if kind == 'setup' else 2.0, 'PIN_' + PINS[pin], 'I/O pad')] if is_data else []
                launch, latch = edges(root / f'{index}-{flop}-{kind}.rpt', expected,
                                      timing_paths[timing_key], external)
                if is_data:
                    good = phase(launch, m_wave[1], m_period) and phase(latch, b_wave[0], b_period)
                else:
                    good = phase(launch, m_wave[0], m_period) and phase(latch, m_wave[1], m_period)
                need(good, f'wrong {kind} launch/latch edge for {flop} at corner {corner}')


PATH_KEYS = {'From Node','To Node','Launch Clock','Latch Clock','SDC Exception',
           'Slack','Worst-Case Operating Conditions'}
DELAY_KEYS = {'max':'Max Delay Exception','min':'Min Delay Exception',
            'data':'Max Delay Exception (Datapath Only)'}
ROLE = {'max':('set_max_delay',10),'min':('set_min_delay',0),'data':('set_data_delay',10)}
# Do not match names by suffix. Only extractor property rows or complete
# exception table records whose exact timing collections are understood.

def check_priority(root):
    corners=dict(rows(root/'corners.tsv'))
    need(set(corners)=={'1','2','3','4'} and set(corners.values())==MODELS,'wrong corner inventory')
    targets={(f'{BASE}|{a}',f'{BASE}|{b}'):(x,y) for a,b,x,y in CDC}
    worst={}
    for i,c in corners.items():
        for role,(cmd,bound) in ROLE.items():
            text=(root/f'{i}-{role}.rpt').read_text()
            paths=[]
            active=None
            summary_keys=PATH_KEYS | {DELAY_KEYS[role]}
            for l in text.splitlines():
                f=[s.strip() for s in l.split(';')]
                if f==['','Path Summary','']:
                    need(active is None,f'unterminated Path Summary at {c}/{role}')
                    active={}
                    continue
                if f==['','Statistics','']:
                    need(active is not None,f'Statistics without Path Summary at {c}/{role}')
                    need(set(active)==summary_keys,f'incomplete path at {c}/{role}')
                    paths.append(active)
                    active=None
                    continue
                if active is None or len(f)!=4: continue
                if f[1] in DELAY_KEYS.values():
                    need(f[1]==DELAY_KEYS[role],f'wrong evaluated delay family at {c}/{role}')
                if f[1] not in summary_keys: continue
                need(f[1] not in active,f'ambiguous property at {c}/{role}')
                active[f[1]]=f[2]
            need(active is None,f'unterminated last Path Summary at {c}/{role}')
            seen=set()
            for props in paths:
                need(fl(props[DELAY_KEYS[role]])==bound,f'wrong evaluated delay bound at {c}/{role}')
                source=props['From Node'];sink=props['To Node'].removesuffix('|d')
                pair=source,sink
                need(pair in targets and pair not in seen,f'wrong or duplicate pair {pair} at {c}/{role}')
                seen.add(pair)
                need(targets[pair]==(props['Launch Clock'],props['Latch Clock']),'crossed clocks')
                need(props['Worst-Case Operating Conditions']==c,'wrong path corner')
                slack=re.fullmatch(r'([+-]?[0-9]+(?:\.[0-9]+)?)\s*(?:\(MET\))?',props['Slack'])
                need(slack and fl(slack[1])>=0,'nonpositive or malformed path slack')
                candidate=(fl(slack[1]),c,source,sink)
                if role not in worst or candidate < worst[role]:
                    worst[role]=candidate
                e=props['SDC Exception']
                names=re.findall(r'\{([^{}]+)\}',e)
                ns=re.findall(r'(?<![:\w.])[+-]?[0-9]+\.[0-9]+(?![\w.])',e)
                need(re.search(r'(?<!\S)'+cmd+r'(?!\S)',e) and 'aica-audio-cdc.sdc:' in e and
                       names==[source,sink+'|d'] and len(ns)==1 and fl(ns[0])==bound,
                       f'{c}/{role} has wrong effective exception: {e}')
            need(seen==targets.keys(),f'{c}/{role} missing {len(targets.keys()-seen)} paths')
    ignored=(root/'ignored.rpt').read_text()
    need('aica-audio-cdc.sdc:' not in ignored,'an audio constraint was ignored')
    return worst

def check_raw_cuts(report):
    expected={f'{BASE}|{x}|clrn' for x in LOCK}
    raw=f'{BASE}|audio_clock|iopll_0|tennm_ph2_iopll|lock'
    seen=set()
    for line in report.read_text().splitlines():
        if 'aica-audio-cdc.sdc:' not in line or 'set_false_path' not in line: continue
        row=[s.strip() for s in line.split(';')][1:-1]
        need(len(row)>=13 and row[0]=='Complete','incomplete audio raw-lock SDC match')
        names=re.findall(r'\{([^{}]+)\}',line)
        need(len(names)==2 and names[0]==raw and names[1] in expected-seen,
                'wrong, extra or duplicate audio raw-lock exception')
        need(row[3]=='' and row[4]=='' and raw in row[5] and row[6]=='-to',
               'raw-lock cut is not exact through-pin to pin')
        seen.add(names[1])
    need(seen==expected,'missing raw-lock exception')

POLICY = 'dreamcast-native-aica-timing-v1'
HERE = Path(__file__).resolve().parent
SCRIPTS = {'timing': HERE / 'audio-timing.tcl', 'priority': HERE / 'audio-cdc-priority.tcl'}
REPORTS = {
    'timing': {'clocks.tsv', 'paths.tsv', 'lock-topology.tsv', 'exceptions.rpt'} |
              {f'{i}-{name}-{kind}.rpt' for i in range(1, 5) for name, _ in PADS
               for kind in ('setup', 'hold', 'recovery', 'removal')},
    'priority': {'corners.tsv', 'exceptions.rpt', 'ignored.rpt'} |
                {f'{i}-{role}.rpt' for i in range(1, 5) for role in ROLE},
}


def checked_file(path):
    need(path.is_file() and not path.is_symlink(), f'missing or linked {path.name}')
    return path


def original_inputs(project):
    paths = ('output_files/golden_top.sta.rpt', 'dreamcast/aica-audio-cdc.sdc',
             'dreamcast/fes_dreamcast_audio.sv')
    digests = {name: async_inputs.sha(checked_file(project / name)) for name in paths}
    need(digests[paths[1]] == SDC and digests[paths[2]] == RTL,
         'compiled audio RTL or timing constraints differ from reviewed bytes')
    return digests


def report_inventory(output):
    reports = {}
    for role, expected in REPORTS.items():
        root = output / role
        need(root.is_dir() and not root.is_symlink() and {p.name for p in root.iterdir()} == expected,
             f'missing or extra native {role} report')
        reports[role] = {name: async_inputs.sha(checked_file(root / name)) for name in sorted(expected)}
    return reports


def query_directory(output, role):
    return output / (role + '-input') / 'selected'


def commands(tool, output):
    return {role: [str(Path(tool).resolve()), '-t', str(script),
                   str((query_directory(output, role) / 'combined/hps/project').resolve()),
                   str((output / role).resolve())] for role, script in SCRIPTS.items()}


def script_inventory():
    return {p.name: async_inputs.sha(p) for p in (Path(__file__).resolve(), *SCRIPTS.values())}


def collect(directory, output, tool, fitted_binding, bindings):
    project = directory / 'combined/hps/project'
    original = original_inputs(project)
    tool = Path(tool).resolve()
    tool_sha = async_inputs.sha(tool)
    scripts = script_inventory()
    output.mkdir()
    invocation = commands(tool, output)
    for role, command in invocation.items():
        copied = query_directory(output, role)
        copied.parent.mkdir()
        try:
            # TimeQuest may regenerate files within QDB. Never give a
            # later query a database another query has already opened.
            share_query_tree(directory, copied)
            shutil.copyfile(directory.parent / 'build-inputs.json', copied.parent / 'build-inputs.json')
            need(bindings(copied) == fitted_binding and
                 original_inputs(copied / 'combined/hps/project') == original,
                 'private audio audit fitted inputs changed')
            with (output / (role + '.log')).open('wb') as stream:
                subprocess.run(command, stdout=stream, stderr=subprocess.STDOUT, check=True, timeout=600)
        finally:
            shutil.rmtree(copied.parent)
        need(bindings(directory) == fitted_binding and original_inputs(project) == original and
             async_inputs.sha(tool) == tool_sha and script_inventory() == scripts,
             'audio query inputs or tools changed')
    receipt = {'policy': POLICY, 'original_inputs_sha256': original, 'tool_sha256': tool_sha,
               'scripts_sha256': scripts, 'commands': invocation, 'reports_sha256': report_inventory(output)}
    observations(project, output)
    (output / 'receipt.json').write_text(json.dumps(receipt, indent=2, sort_keys=True) + '\n')
    return async_inputs.sha(output / 'receipt.json')


def observations(project, output):
    native = output / 'timing'
    priority = output / 'priority'
    check_retained_report(checked_file(project / 'output_files/golden_top.sta.rpt'))
    check_topology(native)
    clocks = check_clocks(native)
    timing_paths = check_paths(native)
    corner_rows = rows(priority / 'corners.tsv')
    corners = dict(corner_rows)
    need(len(corner_rows) == len(MODELS) and set(corners) == {'1', '2', '3', '4'} and
         set(corners.values()) == MODELS, 'wrong corner inventory')
    check_pin_detail(native, clocks, corners, timing_paths)
    check_raw_cuts(native / 'exceptions.rpt')
    check_raw_cuts(priority / 'exceptions.rpt')
    limits = check_priority(priority)
    pins = {}
    for row in rows(native / 'paths.tsv')[1:]:
        _, role, kind, _, pin, _, _, slack = row
        if role == 'hdmi':
            values = pins.setdefault(pin, {})
            values[kind] = min(values.get(kind, math.inf), fl(slack))
    return {'native_timing_paths': len(timing_paths), 'fitted_corner_count': len(MODELS), 'net_delay_pairs': len(CDC),
            'skew_corners': len(MODELS), 'effective_exception_paths': len(CDC) * len(MODELS) * len(ROLE),
            'raw_lock_clear_count': len(LOCK), 'pin_worst_slack_ns': pins,
            'effective_exception_worst_slack_ns': {role: value[0] for role, value in limits.items()},
            'receiver_setup_hold_ns': 2, 'assumed_board_flight_ns': 0,
            'independent_pcb_timing_qualified': False, 'hardware_acceptance': False}


def verify(project, output, tool, receipt_sha):
    need(output.is_dir() and not output.is_symlink(), 'missing or linked audio proof')
    path = checked_file(output / 'receipt.json')
    need(async_inputs.sha(path) == receipt_sha, 'audio receipt changed')
    receipt = json.loads(path.read_text())
    need(receipt == {'policy': POLICY, 'original_inputs_sha256': original_inputs(project),
                     'tool_sha256': async_inputs.sha(Path(tool)), 'scripts_sha256': script_inventory(),
                     'commands': commands(tool, output), 'reports_sha256': report_inventory(output)},
         'audio fit, tool, command or native reports changed')
    return {'policy': POLICY, 'receipt_sha256': receipt_sha, **observations(project, output)}
