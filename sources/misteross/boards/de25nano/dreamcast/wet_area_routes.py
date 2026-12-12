"""Quartus area fit with a retimed bit in the 16 x 9 AICA route snapshots."""
from collections import defaultdict
import csv
import hashlib
from itertools import product
from pathlib import Path

from boards.de25nano.dreamcast.wet_area_netlist import Netlist, need
from boards.de25nano.dreamcast import wet_routes_signoff as routes

G = 'dreamcast_guest|'
A, W = routes.A, routes.W
M = A + 'dry_audio.with_dsp_voice.mixer|'
CLOCK = routes.HOLLY_PLL + '~O_OUT_CLK1'
BANKS = (*routes.ROLES, 'output_mix|controls')
BITS = tuple(product(range(16), range(9)))
WET, FRAME, ACCEPT, MIX = (W + role + '[1][0]' for role in BANKS)
TAP = WET + '~BLOCK_INPUT_MUX_PASSTHROUGH_X102_Y12_N0_I13_dff'
ENABLE = FRAME + '~ENA_dff'
CLEAR = W + 'effect|dsp|unsupported~DUPLICATESCLR_dff'
BYPASS = FRAME + '~.comb'
DRY_VALID = M + 'pcm_valid'
SOURCES = {A + name for name in ('write_access','lanes[0]','access_address[3]',
                                'access_address[7]','access_address[8]','data[8]')} | {
    W + 'effect|regs|program_words[2]'}
REPORTS = {'inventory.tsv', 'native-paths.tsv', 'native-ffs.tsv', 'tension-cones.tsv', 'tension-paths.tsv'}
MACHINE = G + 'console|machine|'
HALF = MACHINE + 'renderer.texture_half_offset'
G2 = MACHINE + 'g2|write_word'
TENSION_REGS = {'half_offset': HALF + '~_Duplicate_1', 'g2_word': G2 + '[2]'}
TENSION_SOURCES = {
    'fes_dreamcast_g2.sv': 'fcc7a2e41d894138e8cc5127cba35f188be04ab086e93bda386e61ba008f494e',
    'fes_sh4_bram_system.sv': '79c16178eff949daeb96ef33d76c9421ccb99462b9d300bf21b6dad07e931007',
}
TENSION_CONES = {
    ('half_offset','in'): (29, '9806fa87826698bbb5c4894462da55e72782335155cb71c4435f4694113b0f5b'),
    ('half_offset','out'): (8775, '17458d6ed878b24d39456f5ae192c2cde660892e8547230f616cf5bbb15c6f82'),
    ('g2_word','in'): (54, '8d1354769dc6c45367820ad1056d23b1b831386cc10c74e88a83b1f76dd6aaf5'),
    ('g2_word','out'): (6094, '5cde9c2a43647ae8b3d6b281bd10c94c502204409607a327ab04715fb557d803'),
}
SAVED_RECORD = '342cf2857bb95a5bf19a50d6a99ed904e970474d5bc32e06151856aaaedc780b'


def tension_registers(net):
    """Identify the two high-fanout registers independently of the DRC names."""
    bypass = HALF + '~.comb'
    net.clocked(bypass, CLOCK, bypass=True)
    for replica in ('~_Duplicate', '~_Duplicate_1', '~_Duplicate_2'):
        ff = net.clocked(HALF + replica, CLOCK)
        need(net.resolve(ff['d'])[::2] == (False, (bypass, 'q')) and
             net.signal(ff['ena']) == 1 and net.signal(ff['sclr']) == 0,
             'texture half-offset register does not carry the shared mode')
    # register_word is reg_address[7:2]. The same qualified full-word store
    # captures each of the three slot bits, including the reported bit 2.
    for bit, suffix in enumerate(('~.comb', '~.comb', '')):
        ff = net.clocked(G2 + f'[{bit}]' + suffix, CLOCK, bypass=bool(suffix))
        need(ff['d'] == MACHINE + f'addr[{bit+2}]' and net.signal(ff['sclr']) == 0 and
             net.resolve(ff['ena'])[::2] == (False, (MACHINE + 'c2dma|write_reg~0', 'combout')),
             'G2 slot capture has a different data, enable or clear')


def bank_names(lane, bit):
    return tuple(W + role + f'[{lane}][{bit}]' for role in BANKS)


def check_function(net):
    b = net.b
    var, inv, both, either, mux = b.var, b.invert, b.both, b.either, b.select
    net.replicas(SOURCES, CLOCK)
    def pins(reg):
        return net.clocked(reg, CLOCK, bypass=reg == BYPASS)

    def signal(reg, pin):
        return net.signal(pins(reg)[pin])

    def step(reg, old, *, data=None, enable=None, clear=None):
        data = signal(reg, 'd') if data is None else data
        enable = signal(reg, 'ena') if enable is None else enable
        clear = signal(reg, 'sclr') if clear is None else clear
        return mux(enable, both(inv(clear), data), old)

    def same(lhs, rhs, reg):
        need(lhs == rhs, "different registered transition at " + reg)

    def direct(reg, port, src):
        inverse, _, driver = net.resolve(pins(reg)[port])
        need(not inverse and driver == (src, 'q'), "wrong direct driver at " + reg + '|' + port)

    reset = inv(both(var(G+'calibration_sync[1]'), var(G+'controller_sync[1]'),
                     var(G+'fabric_reset|sync_regs[1]'), var(G+'console|boot_loader|running'),
                     inv(var(G+'console|wave_service|reset_pending'))))
    threshold = 1
    for bit in range(2, 27):
        op = both if 99955900 & (1 << bit) else either
        threshold = op(var(A+f'control|phase[{bit}]'), threshold)
    start = both(inv(reset),var(A+'state.CLEAR'),inv(var(M+'state.IDLE')),threshold)
    program = either(*(var(W+f'effect|regs|program_words[{i}]'+('~DUPLICATE' if i == 2 else ''))
                       for i in range(10)))
    supported = inv(var(W+'effect|dsp|unsupported~DUPLICATE.comb'))
    # The dry RTL raises pcm_valid in OUTPUT_PCM. Take its fitted next-value
    # cone independently of the retimed OUTPUT_PCM flops in the wet controller.
    finish = both(step(DRY_VALID,var(DRY_VALID)),inv(var(W+'frame_drop')),inv(var(W+'deferred_begin')),
                  either(inv(var(W+'frame_wet')),program),supported)
    load = both(inv(reset),var(W+'effect|dsp|sample_done'),supported,
                inv(var(W+'output_mix|state.IDLE')),var(W+'pending'))
    used = set()
    def logical(name, support):
        selected = {name, name+'~DUPLICATE'} & support
        need(len(selected) == 1, "ambiguous MMIO input " + name)
        actual = selected.pop()
        if actual != name:
            need(name in SOURCES, "unproved MMIO input copy " + actual)
            used.add(name)
        return var(actual)

    for lane, bit in BITS:
        wet, frame, accepted, mix = bank_names(lane, bit)
        phys = step(wet, var(wet))
        support = b.support(phys)
        offset = 0x2000 + 4*lane
        address = [logical(A+f'access_address[{i}]', support) for i in range(2,15)]
        wr = both(*(x if offset & (1 << i) else inv(x) for i,x in enumerate(address,2)),
                  logical(A+f'lanes[{int(bit >= 5)}]', support), logical(A+'write_access', support),
                  var(A+'state.REGISTERS'))
        data = logical(A+f'data[{bit if bit < 5 else bit+3}]', support)
        same(phys, mux(reset,0,mux(wr,data,var(wet))),wet)
        if frame == FRAME:
            frame = BYPASS
            for reg, port, src in ((TAP,'d',wet),(frame,'d',TAP),(frame,'ena',ENABLE),(frame,'sclr',CLEAR)):
                direct(reg,port,src)
            tap_next = step(TAP,var(TAP))
            ena_next = step(ENABLE,var(ENABLE))
            clear_next = step(CLEAR,var(CLEAR))
            same(tap_next,var(wet),TAP)
            same(ena_next,either(reset,start),ENABLE)
            same(clear_next,reset,CLEAR)
            # In bypass mode the combinational Q uses the stored previous Q
            # while disabled. After the edge its three HIPI inputs have advanced.
            visible = step(frame,var('$previous frame storage'))
            after = step(frame,visible,data=tap_next,enable=ena_next,clear=clear_next)
            same(after,mux(reset,0,mux(start,var(wet),visible)),frame)
        else:
            direct(frame,'d',wet)
            same(step(frame,var(frame)),mux(reset,0,mux(start,var(wet),var(frame))),frame)
        direct(accepted,'d',frame)
        direct(mix,'d',accepted)
        same(step(accepted,var(accepted)),mux(reset,0,mux(finish,var(frame),var(accepted))),accepted)
        same(step(mix,var(mix)),mux(load,var(accepted),var(mix)),mix)
    need(used | {W+'effect|regs|program_words[2]'} == SOURCES, "changed bank input replica inventory")
    return {'ordinary_frame_bits':143, 'retimed_frame':BYPASS, 'verified_bank_bits':len(BITS),
            'validated_source_replicas':sorted(s+'~DUPLICATE' for s in SOURCES)}


def rows(path):
    need(path.is_file() and not path.is_symlink(), "missing or linked " + path.name)
    with path.open(newline='') as stream:
        return list(csv.reader(stream, delimiter='\t', quoting=csv.QUOTE_NONE))


def tension_timing(reports, drc):
    """Bind the unwaived rows to the complete cones and both worst timed directions."""
    from boards.de25nano.dreamcast.signoff import ControllerPhysicalProof
    columns, findings = routes.machine_findings.table(drc, 'TMC-20602')
    expected = {TENSION_REGS['half_offset']: ['(55, 20)', '8754', '(32, 16)', '20', '175303', ''],
                TENSION_REGS['g2_word']: ['(69, 27)', '6094', '(69, 28)', '18', '110895', '']}
    selected = [row for row in findings if row[0] in expected]
    need(columns == ControllerPhysicalProof.TMC_COLUMNS and len(selected) == len(expected) and
         {name: fields for name,*fields in selected} == expected, 'changed area-fit tension advisories')
    cones = defaultdict(set)
    for role, direction, peer in rows(reports/'tension-cones.tsv'):
        key = role, direction
        need(key in TENSION_CONES and peer not in cones[key], 'unknown or repeated tension cone')
        cones[key].add(peer)
    for key, (count, digest) in TENSION_CONES.items():
        names = cones[key]
        native = ('\n'.join(sorted(names))+'\n').encode()
        need(len(names) == count and hashlib.sha256(native).hexdigest() == digest,
             'changed first-register tension cone ' + '/'.join(key))
    expected_rows = set(product(routes.CORNERS, TENSION_REGS, ('-from','-to'), ('setup','hold')))
    seen, minima = set(), {}
    for corner, label, kind, src, dst, fc, tc, margin in rows(reports/'tension-paths.tsv'):
        role, direction = label.split('/')
        key = corner, role, direction, kind
        need(key in expected_rows and key not in seen and fc == tc == routes.H, 'unexpected tension timing row')
        seen.add(key)
        endpoint, peer, cone = (src,dst,'out') if direction == '-from' else (dst,src,'in')
        need(endpoint == TENSION_REGS[role] and peer in cones[role,cone], 'tension path escaped its cone')
        value = routes.slack(margin)
        minimum = label+'/'+kind
        minima[minimum] = min(value,minima.get(minimum,value))
    need(seen == expected_rows, 'missing four-corner tension paths')
    return {'endpoints': sorted(expected), 'timing_rows': len(seen),
            'cone_members': {'/'.join(k): len(v) for k,v in sorted(cones.items())},
            'worst_slack_ns': {k:str(v) for k,v in sorted(minima.items())}}


def physical(reports):
    expected = {(role, reg, routes.H) for role, regs in zip(BANKS,zip(*(bank_names(*i) for i in BITS)))
                for reg in regs}
    expected.remove(('frame_routes',FRAME,routes.H))
    expected.update({('wet_routes',TAP,routes.H),('frame_routes',BYPASS,routes.H),('frame_routes',ENABLE,routes.H)})
    inventory = rows(reports/'inventory.tsv')
    need(len(inventory) == len(expected) and set(map(tuple,inventory)) == expected,
         "unexpected area-fit AICA register, clock or extra bank member")
    branches = defaultdict(set)
    for lane, bit in BITS:
        w,f,a,m = bank_names(lane,bit)
        branches['wet_frame'].add((w,f) if f != FRAME else (TAP,BYPASS))
        branches['frame_accept'].add((f,a) if f != FRAME else (ENABLE,a))
        branches['accept_mix'].add((a,m))
    branches['special'] = {(WET,TAP),(TAP,BYPASS),(ENABLE,BYPASS),(CLEAR,BYPASS),
                           (TAP,ACCEPT),(ENABLE,ACCEPT),(CLEAR,ACCEPT),(ACCEPT,MIX)}
    svc = G+'console|wave_service|'
    branches['pending_seal'] = {(svc+'reset_pending~DUPLICATE',svc+'group|sealed'+copy)
                                for copy in ('','~DUPLICATE')}
    expected = {(c,role,k,a,d) for c in routes.CORNERS for k in ('setup','hold')
                for role,pairs in branches.items() for a,d in pairs}
    seen, minima = set(), {}
    for c,role,k,a,d,fc,tc,margin in routes.tsv(reports/'native-paths.tsv',
            ['corner','role','kind','source','sink','from_clock','to_clock','slack_ns']):
        key = c,role,k,a,d
        need(key in expected and key not in seen and fc == tc == routes.H, "wrong or repeated routed AICA path")
        seen.add(key)
        value = routes.slack(margin)
        minima[role,k] = min(value,minima.get((role,k),value))
    need(seen == expected, "missing routed AICA path")
    ff, modes, pins = {}, defaultdict(dict), defaultdict(dict)
    for tag,n,*values in rows(reports/'native-ffs.tsv'):
        if tag == 'FF':
            need(len(values)==2 and n not in ff and values[0]=='FF', "wrong physical FF row")
            ff[n] = values[1]
        else:
            need(tag in ('MODE','PIN') and n in ff and values, "unknown physical FF field")
            dest = modes[n] if tag=='MODE' else pins[n]
            field,*val = values
            need(field not in dest, "duplicate physical FF field")
            dest[field] = val
    need(set(ff)=={WET,TAP,ENABLE,CLEAR,BYPASS,ACCEPT,MIX,DRY_VALID} and len(set(ff.values()))==8,
         "incomplete physical FF census")
    for n in ff:
        need(modes[n]=={'BOOL_FF_IS_BYPASSED':[str(int(n==BYPASS))], 'BOOL_IS_LATCH':['0'],
                        'BOOL_IS_TRANSPARENT':['0'],'BOOL_IS_TBFF':['0'],
                        'ENUM_PHYS_MODE':['HIPI' if n in (TAP,ENABLE,CLEAR) else 'LAB']} and
             pins[n]['CLK']==['0','0','0',routes.HOLLY_PLL,CLOCK], "wrong physical FF mode or clock " + n)
    for n,port,src in ((TAP,'D',WET),(BYPASS,'D',TAP),(BYPASS,'ENA',ENABLE),(BYPASS,'SCLR',CLEAR),
                       (ACCEPT,'D',BYPASS),(MIX,'D',ACCEPT)):
        need(pins[n][port][:4]==['0','0','0',src], "wrong physical AICA data or control driver")
    return {'timing_rows':len(seen),'sites':ff,
            'path_minima_ns':{'/'.join(key):str(n) for key,n in sorted(minima.items())}}


def reader_record(fitted_record, checkers):
    """Keep the original fit revision and authenticate the post-fit reader independently."""
    from boards.de25nano.package.export_core_package import (
        encode_build_record, source_input_closure, verify_record_source_at_revision,
    )
    from boards.de25nano.producers.build_menu_package import require_clean_source
    from scripts.input_identity import DREAMCAST_WET_REVIEW_INPUTS, identities

    root = Path(__file__).resolve().parents[3]
    fitted = verify_record_source_at_revision(root, fitted_record)
    repo, revision = require_clean_source(root, pinned_inputs=(fitted['recipe'], fitted['abi_definition']))
    need(repo == fitted['repository'], 'different post-fit source repository')
    prefix = 'boards/de25nano/dreamcast/'
    readers = {prefix+p.name:routes.sha(p) for p in checkers}
    if revision == fitted['revision']:
        verified = fitted
        record = fitted_record
    else:
        # All original Quartus inputs, PFG receipts and the package manifest
        # must continue to identify the checkout that produced the hardware.
        need(hashlib.sha256(fitted_record).hexdigest() == SAVED_RECORD, 'unknown historical area-fit record')
        current = source_input_closure(root, fitted['source_roots'], policy=fitted['parameters']['source_closure_policy'])
        previous = fitted['source_inputs']
        changes = {p for p in current.keys() | previous.keys() if current.get(p) != previous.get(p)}
        need(changes <= readers.keys() | DREAMCAST_WET_REVIEW_INPUTS | {'scripts/input_identity.py'},
             'historical fit has changes outside its post-fit checkers')
        selected = dict(fitted, revision=revision, source_inputs=current)
        selected['identities'] = identities(selected)
        need(all(selected['identities'][k] == fitted['identities'][k] for k in ('design','toolchain','evidence')),
             'post-fit checkout has a different design, toolchain or evidence identity')
        record = encode_build_record(selected)
        verified = verify_record_source_at_revision(root, record)
    need(all(verified['source_inputs'].get(key) == digest for key,digest in readers.items()),
         'unbound post-fit reader')
    return record


def receipt(directory, copied, output, tool, fitted, binding_for, *, collect):
    """Recompute the proof from a final export of the exact native QDB."""
    import json
    import shutil
    import subprocess
    from boards.de25nano.dreamcast import signoff, wet_area_wave

    project = Path('combined/hps/project')
    exported = output/'eda-inputs'
    reports = output/'reports'
    here = Path(__file__).parent
    tcl = here/'wet-area-routes.tcl'
    sta_command = [str(tool),'-t',str(tcl),str(copied/project),str(reports)]
    eda_command = signoff.fitted_eda_command(tool)
    model = tool.parent.parent/'eda/fv_lib/verilog/tennm/tennm_atoms.sv'
    vendor_root = model.parents[len(Path(signoff.ControllerFunctionalProof.ATOMS_REL).parts)-1]
    primitives = vendor_root/signoff.ControllerFunctionalProof.PRIMS_REL
    checkers = [tcl,Path(__file__),here/'wet_area_netlist.py',here/'wet_area_wave.py',
                here/'wet_routes_signoff.py',here/'signoff.py',here/'wet_audio_cdc_topology.py']
    record = directory.parent/'build-inputs.json'
    reviewed = reader_record(record.read_bytes(), checkers)
    need(binding_for(copied) == fitted, "different native AICA query inputs")
    if collect:
        output.mkdir()
        shutil.copytree(directory,exported)
        shutil.copyfile(record,output/'build-inputs.json')
        (output/'reader-build-inputs.json').write_bytes(reviewed)
        need(binding_for(exported)==fitted, "different area-fit EDA inputs")
        with (output/'native.log').open('xb') as log:
            subprocess.run(sta_command,stdout=log,stderr=subprocess.STDOUT,check=True,timeout=600)
        with (output/'eda.log').open('xb') as log:
            subprocess.run(eda_command,cwd=exported/project,stdout=log,stderr=subprocess.STDOUT,check=True,timeout=600)
    need(routes.sha(output/'build-inputs.json')==routes.sha(record) and not exported.is_symlink(),
         "area-fit EDA build record changed")
    reader_digest = hashlib.sha256(reviewed).hexdigest()
    need(routes.sha(output/'reader-build-inputs.json') == reader_digest, 'post-fit reader record changed')
    for tree in (directory, copied, exported):
        for name, digest in TENSION_SOURCES.items():
            signoff.verify_reviewed_source(tree/project, 'dreamcast/'+name, digest)
    diagnostics = signoff.controller_eda_binding(directory,exported)
    need(reports.is_dir() and not reports.is_symlink() and {p.name for p in reports.iterdir()}==REPORTS,
         "unexpected area-fit report inventory")
    hashes = {name:routes.sha(reports/name) for name in sorted(REPORTS)}
    vo = exported/project/'simulation/questa/golden_top.vo'
    need(vo.is_file() and not vo.is_symlink(), "missing final simulation export")
    net = Netlist(vo,model,primitives)
    try:
        proof = check_function(net)
        proof['wave_handshake'] = wet_area_wave.inspect(net)
        tension_registers(net)
        proof.update(physical(reports))
        identity = {'vo':net.digest,'models':net.models}
    finally:
        net.close()
    with vo.open('rb') as stream:
        need(hashlib.file_digest(stream,'sha256').hexdigest()==identity['vo'], "area-fit export changed")
    need({name:routes.sha(reports/name) for name in REPORTS}==hashes and
         binding_for(directory)==fitted and binding_for(copied)==fitted and
         signoff.controller_eda_binding(directory,exported)==diagnostics, "area-fit evidence changed")
    raw_drc = directory/project/routes.NATIVE_DRC
    drc = raw_drc.read_text()
    _, advisory = routes.split_flp_rows(drc)
    proof['tension'] = tension_timing(reports, drc)
    proof['reader'] = {'revision':json.loads(reviewed)['revision'], 'record_sha256':reader_digest}
    actual = {'policy':routes.POLICY,'layout':'retimed-frame-bit-1-0','bindings':fitted,
              'inputs':{p.name:routes.sha(p) for p in [*checkers,tool,Path(eda_command[0]),model,primitives,raw_drc]},
              'reports':hashes,'commands':[sta_command,eda_command],'export':identity,'diagnostics':diagnostics,
              'proof':proof,'advisory':advisory}
    path = output/'receipt.json'
    if collect:
        path.write_text(json.dumps(actual,sort_keys=True,indent=2)+'\n')
    else:
        need(path.is_file() and not path.is_symlink() and json.loads(path.read_bytes())==actual,
             "area-fit receipt changed")
    return {'policy':routes.POLICY,'receipt_sha256':routes.sha(path),'advisory':advisory,
            'three_route_register_banks_bits':len(BITS),'exact_route_output_mappings':3*len(BITS),**proof}
