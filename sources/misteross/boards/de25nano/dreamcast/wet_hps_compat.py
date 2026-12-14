"""Bind a managed wet Dreamcast fit to the supported DE25 HPS-first I/O profile."""
from hashlib import sha256
import json
from pathlib import Path
import re
import subprocess

POLICY = 'de25-dreamcast-wet-hps-first-io-v1'
DEVICE = 'A5EB013BB23BE4SCS'
IDCODE = '0x4362C0DD'
TARGET = 'df9589f2122209af6d453bee8ba0dd18f3192fa556b0b6e245cd3cb1a8fe4b1f'
ASM = 'project/output_files/golden_top.asm.rpt'
PHASE1 = 'linux-boot.hps.jic'
CORE = 'linux-boot.core.rbf'
QSF = 'project/golden_top.qsf'
SDC = 'project/ghrd_timing.sdc'
BUILD = 'build.json'
PROGRAMMING = 'linux-programming.json'
INPUTS = 'inputs.json'
GENERATION = 'generation.json'
SOF = 'project/output_files/golden_top.sof'
STA = 'project/output_files/golden_top.sta.summary'
ARTIFACTS = (ASM, PHASE1, CORE, QSF, SDC, BUILD, PROGRAMMING, INPUTS, GENERATION, SOF, STA)
LOGS = ('phase1-pfg-info.log', 'phase2-pfg-info.log', 'phase2-pfg-integrity.log')
HEX = r'[0-9a-f]{64}'
VERSION = r'[0-9]+\.[0-9]+\.[0-9]+ Build [0-9]+'


def need(ok, problem):
    if not ok:
        raise ValueError(f'wet Dreamcast HPS I/O compatibility: {problem}')


def digest(data):
    return sha256(data).hexdigest()


def file_bytes(path, limit=32*2**20):
    need(path.is_file() and not path.is_symlink() and 0<path.stat().st_size<=limit,
         f'missing or invalid regular file {path.name}')
    data=path.read_bytes()
    need(0<len(data)<=limit,'artifact length changed while reading')
    return data


def asm_hash(data):
    hashes=re.findall(rb'^;[ \t]*HPS IO hash[ \t]*;[ \t]*([A-Fa-f0-9]{64})[ \t]*;',data,re.M)
    need(len(hashes)==1,'assembler did not report one HPS I/O hash')
    return hashes[0].decode().lower()


def info(data, phase):
    text=data.decode('latin-1')
    # The JIC can describe both its serial flash loader and the design. Anchor
    # the design at its complete OPN and require exactly one HPS hash overall.
    found=list(re.finditer(r'^Device name: '+DEVICE+'$',text,re.M))
    need(len(found)==1 and len(re.findall(r'^HPS IO hash:',text,re.M))==1,
         'PFG did not report one exact target design')
    main=text[found[0].start():]
    h=re.findall(r'^HPS IO hash: ([0-9A-Fa-f]{64})$',main,re.M)
    v=re.findall(r'^Software version: Quartus Prime Version ('+VERSION+')$',main,re.M)
    parts=set(re.findall(r'^([A-Z]+) Section$',main,re.M))
    match=(phase==1 and {'HPIO','HPS'}<=parts and 'CORE' not in parts or
           phase==2 and {'IO','CORE'}<=parts and not {'HPIO','HPS'}&parts)
    need(len(h)==len(v)==1 and match and
         re.findall(r'^JTAG ID: (0x[0-9A-Fa-f]+)$',main,re.M)==[IDCODE] and
         re.findall(r'^HPS/FPGA configuration order: (\w+)$',main,re.M)==['HPS_FIRST'],
         f'PFG report does not describe HPS-first phase {phase} of the DE25-Nano')
    return h[0].lower(),v[0]


def version_from_locked_tool(identity):
    v=re.match(r'^Version ('+VERSION+r')\b',identity)
    need(v is not None,'missing toolchain version from the authenticated build record')
    return v[1]


def evidence(asm, hps, core, *, tool_identity):
    a=asm_hash(asm)
    b, bv=info(hps,1)
    c, cv=info(core,2)
    need(bv==cv==version_from_locked_tool(tool_identity),'phase files do not match the locked Quartus version')
    need(a==b==c==TARGET, f'expected {TARGET}; assembler={a} phase1={b} phase2={c}')
    return bv


def checksum(data, pattern):
    values = re.findall(pattern, data, re.M)
    need(len(values) == 1, 'missing or ambiguous native SOF checksum')
    return values[0].lower()


def join_lineage(artifacts, phase2_report, record_bytes):
    asm = artifacts[ASM]
    need(checksum(asm, rb'^;[ \t]*Checksum[ \t]*;[ \t]*(0x[0-9A-Fa-f]{8})[ \t]*;') ==
         checksum(phase2_report, rb'^SOF file checksum: (0x[0-9A-Fa-f]{8})$'),
         'core RBF came from a different assembler SOF')
    record = json.loads(record_bytes)
    build, programming, inputs = (json.loads(artifacts[n]) for n in (BUILD, PROGRAMMING, INPUTS))
    revision = record.get('revision')
    build_id = inputs.get('scanout', {}).get('build_id')
    hashes = {name: digest(raw) for name, raw in artifacts.items()}
    reports = build.get('report_sha256', {})
    need(isinstance(revision, str) and re.fullmatch(r'[0-9a-f]{40}', revision) and
         revision == inputs.get('fes_revision') == build.get('fes_revision') == programming.get('fes_revision') and
         isinstance(build_id, str) and re.fullmatch(r'[0-9a-f]{32}', build_id) and
         build_id == build.get('scanout', {}).get('build_id') == programming.get('scanout_build_id') and
         build.get('artifact') == SOF and
         hashes[SOF] == build.get('sha256') == programming.get('compiled_sof_sha256') and
         hashes[INPUTS] == build.get('inputs_sha256') == programming.get('inputs_sha256') and
         hashes[GENERATION] == build.get('scanout_generation_sha256') == programming.get('generation_sha256') and
         all(hashes[name] == reports.get(name.removeprefix('project/')) for name in (ASM, STA)) and
         hashes[SDC] == build.get('generated_handoff_and_sdc_sha256', {}).get('ghrd_timing.sdc') and
         programming.get('hps_initialization') == 'HPS FIRST' and
         programming.get('format') == 1 and
         programming.get('classification') == 'unadmitted-HPS-first-scanout',
         'native fit and Linux conversion lineage differs')
    for name in (PHASE1, CORE):
        info = programming.get('artifacts', {}).get(name, {})
        need(info.get('sha256') == hashes[name] and info.get('size') == len(artifacts[name]),
             f'native conversion receipt differs for {name}')


def tool_identities(record_bytes):
    tools = json.loads(record_bytes).get('tools', {})
    need(isinstance(tools, dict), 'missing authenticated tool identities')
    quartus = tools.get('quartus', '')
    version = version_from_locked_tool(quartus)
    expected = {}
    for key, role in (('pfg', 'launcher'), ('pfg_native', 'native')):
        value = tools.get(key, '')
        need(isinstance(value, str) and value.rsplit(' sha256:', 1)[0] == quartus.rsplit(' sha256:', 1)[0] and
             re.search(r' sha256:(' + HEX + ')$', value), f'missing authenticated {role} PFG identity')
        expected[role] = value.rsplit(' sha256:', 1)[1]
    return quartus, version, expected


def integrity(data):
    need(re.findall(rb'^\s*Integrity status: (.+?)\s*$',data,re.M)==[b'OK'],
         'Quartus PFG did not report core integrity OK')


def pfg_digests(pfg):
    pfg=pfg.absolute()
    need(pfg.name=='quartus_pfg' and pfg.parent.name=='bin', 'unexpected PFG entrypoint')
    return {'launcher':digest(file_bytes(pfg)),
            'native':digest(file_bytes(pfg.parent.parent/'linux64/quartus_pfg'))}


def collect(directory, evidence_dir, pfg, canonical_record):
    # The caller runs in the native build's checked Quartus environment.
    # Verify original names before and after the vendor tool opens the files.
    pfg=pfg.absolute()
    tool_identity, _, expected_tools = tool_identities(canonical_record)
    vendor_tools=pfg_digests(pfg)
    need(vendor_tools == expected_tools, 'PFG differs from authenticated build toolchain')
    files = {n: file_bytes(directory/n) for n in ARTIFACTS}
    asm, qsf = files[ASM], files[QSF]
    need(asm_hash(asm)==TARGET, 'assembler does not match the supported boot profile')
    need(re.findall(rb'^set_global_assignment -name HPS_INITIALIZATION "([^"\n]+)"$',qsf,re.M)==[b'HPS FIRST'],
         'compiled QSF differs from HPS-first recipe')
    evidence_dir.mkdir(exist_ok=False)
    blobs=[]
    for filename, operation, artifact in zip(LOGS, ('-i','-i','--check_integrity'),(PHASE1,CORE,CORE)):
        result=subprocess.run([str(pfg),operation,str((directory/artifact).absolute())],cwd=evidence_dir,
                              stdout=subprocess.PIPE,stderr=subprocess.STDOUT,check=False,timeout=30)
        (evidence_dir/filename).write_bytes(result.stdout)
        need(result.returncode==0, f'Quartus PFG rejected {artifact}; inspect {filename}')
        blobs.append(result.stdout)
    integrity(blobs[-1])
    version=evidence(asm,*blobs[:2],tool_identity=tool_identity)
    join_lineage(files, blobs[1], canonical_record)
    current = {n: file_bytes(directory/n) for n in ARTIFACTS}
    need(current==files and pfg_digests(pfg)==vendor_tools,
         'HPS phase files, timing constraints or PFG changed after inspection')
    proof={'policy':POLICY,'hps_io_hash':TARGET,'quartus_version':version,'quartus_pfg_sha256':vendor_tools,
           'record_sha256':digest(canonical_record),'artifacts':{name:digest(raw) for name,raw in current.items()},
           'reports':dict(zip(LOGS,map(digest,blobs)))}
    (evidence_dir/'receipt.json').write_text(json.dumps(proof,indent=2,sort_keys=True)+'\n')
    return proof


def verify_payload(proof, record_bytes, payload):
    need(isinstance(proof,dict) and set(proof)=={'policy','hps_io_hash','quartus_version','quartus_pfg_sha256',
                                              'record_sha256','artifacts','reports'}, 'missing fitted receipt')
    _, version, expected_tools = tool_identities(record_bytes)
    need(proof['policy']==POLICY and proof['hps_io_hash']==TARGET and
         proof['quartus_version']==version, 'wrong fitted boot profile')
    for label, keys in [('artifacts',ARTIFACTS),('reports',LOGS)]:
        values=proof[label]
        need(isinstance(values,dict) and set(values)==set(keys) and
             all(isinstance(s,str) and re.fullmatch(HEX,s) for s in values.values()), 'wrong receipt digest inventory')
    p=proof['quartus_pfg_sha256']
    need(p==expected_tools and
         proof['record_sha256']==digest(record_bytes) and
         proof['artifacts'][CORE]==digest(file_bytes(payload)), 'receipt is for a different build or payload')


def verify_fitted(directory, evidence_dir, pfg, record_bytes, *, receipt_sha256):
    raw=file_bytes(evidence_dir/'receipt.json',limit=64*1024)
    need(digest(raw)==receipt_sha256,'fitted HPS I/O receipt changed')
    proof=json.loads(raw)
    verify_payload(proof,record_bytes,directory/CORE)
    artifacts={n:file_bytes(directory/n) for n in ARTIFACTS}
    reports={n:file_bytes(evidence_dir/n,limit=1<<20) for n in LOGS}
    need(proof['artifacts']=={n:digest(b) for n,b in artifacts.items()} and
         proof['reports']=={n:digest(b) for n,b in reports.items()} and
         proof['quartus_pfg_sha256']==pfg_digests(pfg),
         'inspected fit files, PFG logs or vendor tool changed')
    integrity(reports[LOGS[-1]])
    evidence(artifacts[ASM],reports[LOGS[0]],reports[LOGS[1]],tool_identity=tool_identities(record_bytes)[0])
    join_lineage(artifacts,reports[LOGS[1]],record_bytes)
    return proof
