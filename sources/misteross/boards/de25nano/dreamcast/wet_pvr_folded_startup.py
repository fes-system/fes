"""Checked startup epoch for the exact folded PVR soft-reset receiver family.

The caller supplies the original, authenticated project and a fresh fitted VO
emitted from its checked private QDB copy. This does not admit a fitted alias
or prove its recurrence. It proves the common asserted edge that recurrence
requires, without interpreting a dont-care power-up as a known state.
"""
from hashlib import file_digest, sha256
from itertools import product
from pathlib import Path
import re

POLICY = 'de25-wet-folded-pvr-startup-v1'
G = 'dreamcast_guest|'
F = G + 'fabric_reset|'
PLL = G + 'fabric_pll|machine_pll|tennm_ph2_iopll'
CLK = PLL + '~O_OUT_CLK1'
BOOT = G + 'console|boot_loader|'
CPU_RESET = G + 'console|machine|system_cpu|system_reset~0'
PVR = G + 'console|machine|pvr_display|soft_reset[1]'
SDM = 'auto_fab_0|alt_sld_fab_0|alt_sld_fab_0|agilexconfigreset|user_reset|'
CONF = SDM + 'conf_reset'
GPIO = SDM + 'sdm_gpo_out_user_reset'
ASYNC = F + 'async_reset_n'
RELEASE_INV = F + 'sync_regs[1]~_wirecell'
F0 = F + 'sync_regs[0]'
F1 = F + 'sync_regs[1]'
C0, C1 = (G + f'calibration_sync[{i}]' for i in range(2))
B0, B1 = (G + f'controller_sync[{i}]' for i in range(2))
RUN = BOOT + 'running'
IP_PATH = 'ip/qsys_top/user_rst_clkgate_0/'
SOURCES = {
    'golden_top.v': 'd5a79e410e65e0c97bee37a70c618442a9e1f87875f3bbb75ff18a792e839056',
    'dreamcast/de25nano_dreamcast.sv': '2d9f52aab1af4fb8a8a593fe7234303483f605e4c949eb73b5449bce300f938e',
    'dreamcast/fes_de25_dreamcast_system.sv': 'e010f63d828421da2d154b39923634ae83af6634cad5c5920a064fdfe3cd03f2',
    'dreamcast/fes_de25_top_reset.v': '02b156aa9c08bbe5e1e4244f6c068fcfba84ea96f4132624d14de4034e79ce8a',
    'dreamcast/fes_dreamcast_loader.sv': '4e9f27c99cd25f3ff34312de47ff6733c79034ed9398521939f5fe27485c9113',
    'dreamcast/fes_dreamcast_hps_boot.sv': 'c32b8b250c6708311048e3cd76784d6b7045ad5917cb47cd46992b910f984dda',
    'dreamcast/fes_sh4_bram_system.sv': '05eaaf0ef7b69d0249b60d96573b75779745526c9e0e90fb95f6120069e0a306',
    'dreamcast/fes_dreamcast_pvr_display.sv': '81e8315b375fa8212b91fc8c2c0452aad628ecb9f1dbcbb2ff9df5b585b9ab26',
    'dreamcast/machine_pll.ip': '0f00ad62cea695cbd40cc83012060505e4b4bc1fcb6ea4b45529f2483f717dec',
    'qsys_top/synth/qsys_top.v': '4682f07784d451ee4060d265adfb56c94fe2eae25ee967e21f62cd7d8e6a46b2',
    IP_PATH + 'synth/user_rst_clkgate_0.v':
        'a181286feaf33713afea25dc49319274a87d7a02308e6ebcb09c0745ae001a3c',
    IP_PATH + 'intel_user_rst_clkgate_101/synth/intel_user_rst_clkgate.sv':
        'f01b63aa8c8c8dcd76cbe99eb605b68b83f70bbf229afb3db678a35255b507f6',
}


def need(ok, problem):
    if not ok:
        raise ValueError(f'wet folded PVR startup: {problem}')


def _path_digest(path):
    need(path.is_file() and not path.is_symlink() and 0 < path.stat().st_size <= 2**31,
         f'missing or invalid regular file {path.name}')
    with path.open('rb') as stream:
        return file_digest(stream, 'sha256').hexdigest()


def _normalized(raw):
    return re.sub(rb'[\s\\]+', b'', raw).decode('ascii')


CITY_TA = G + 'console|machine|pvr_display|soft_reset[0]'
CITY_RESET = G + 'console|i433~0'


POWER = G+'console|machine|system_cpu|power_reset~0'
C_DATA0, C_DATA1 = G+'i12~0', G+'i12~1'
B_DATA0, B_DATA1 = G+'i14~1', G+'i14~0'
CARRIER = B1+'~.comb'
ROUTED = B1+'~_Duplicate_3'


def _export(path, *, city=False, road=False, opb=False, disc=False, combined=False):
    wanted = {n.encode(): n for n in (GPIO, PLL, ASYNC, RELEASE_INV, F0, F1, C0, C1, B0, B1+("~DUPLICATE" if road or disc else ""), RUN, PVR, CPU_RESET)}
    if city:
        del wanted[PVR.encode()]
        if combined:
            for n in (G+'console|i397~0', G+'console|i397~0_Duplicate', POWER, RUN+'~DUPLICATE', B1+'~DUPLICATE', CITY_TA,
                      G+'console|machine|system_cpu|wdt|reset_request[0]',
                      G+'console|machine|system_cpu|wdt|reset_request[0]~DUPLICATE'):
                wanted[n.encode()] = n
        elif road or opb or disc:
            clone = CITY_RESET+'_Duplicate'
            wanted[clone.encode()] = clone
        stages = (POWER, C_DATA0, C_DATA1, B_DATA0, B_DATA1, CARRIER, ROUTED) if disc else (
            CPU_RESET+'xsyn',CPU_RESET+'xsyn_Duplicate')
        for n in (() if combined else (CITY_TA,CITY_RESET,*stages)):
            wanted[n.encode()] = n
    assigns = {n.encode(): n for n in (CLK, PLL + '~O_LOCK')}
    start = re.compile(rb'(tennm_\w+)\s*#\(')
    instance = re.compile(rb'\\(\S+)\s+\(')
    assignment = re.compile(rb'assign\s+\\(\S+)\s+=\s*(.*?)\s*;')
    param = re.compile(rb'\.([a-z0-9_]+)\s+\((.*?)\)[,)]?$')
    pin = re.compile(rb'\.([a-z0-9_]+)\((.*?)\)(?:,|\);)$')
    all_instances, all_assigns, body, selected, digest = {}, {}, [], None, sha256()
    mode, params = None, {}
    need(path.is_file() and not path.is_symlink() and 0 < path.stat().st_size <= 2**31,
         'missing or invalid fitted Verilog export')
    with path.open('rb') as stream:
        for line in stream:
            digest.update(line)
            t = line.strip()
            if not t or t.startswith(b'//'):
                continue
            if selected is not None:
                m = pin.fullmatch(t)
                need(m is not None and len(body)<512, f'invalid pin record: {selected}')
                body.append((m[1].decode(),_normalized(m[2])))
                if t.endswith(b');'):
                    ports=dict(body)
                    need(len(ports)==len(body), f'duplicate pin: {selected}')
                    all_instances[selected]=(mode,params,ports)
                    selected,body=None,[]
                continue
            if t.startswith(b'assign '):
                m=assignment.fullmatch(t)
                if m is not None and m[1] in assigns:
                    n=assigns[m[1]]
                    need(n not in all_assigns, f'duplicate fitted assignment: {n}')
                    all_assigns[n]=_normalized(m[2])
                continue
            if t.startswith(b'tennm_'):
                m=start.fullmatch(t)
                mode,params=(m[1].decode() if m else None),{}
            elif mode is not None and t.startswith(b'.'):
                m=param.fullmatch(t)
                if m is not None:
                    params[m[1].decode()]=_normalized(m[2])
            elif t.startswith(b'\\'):
                m=instance.fullmatch(t)
                if m is not None and m[1] in wanted:
                    selected=wanted[m[1]]
                    need(selected not in all_instances and mode is not None,
                         f'duplicate or untyped fitted atom: {selected}')
    need(selected is None and set(all_instances)==set(wanted.values()) and
         set(all_assigns)==set(assigns.values()), 'fitted startup cone inventory differs')
    return all_instances,all_assigns,digest.hexdigest()


def _lut(atom, node, inputs, output, truth):
    mode,params,ports=atom
    bits=re.fullmatch(r"64'h([0-9a-fA-F]{16})",params.get('lut_mask',''))
    need(mode=='tennm_lcell_comb' and params.get('extended_lut')=='"off"' and
         params.get('shared_arith')=='"off"' and bits is not None, f'unsupported LUT: {node}')
    wires={**{f'data{a}':'gnd' for a in 'abcdefgh'},**inputs}
    need(ports=={**wires,'cin':'gnd','sharein':'gnd','combout':output,'sumout':'','cout':'','shareout':''},
         f'changed physical LUT pin or polarity: {node}')
    mask=int(bits[1],16)
    for logical in product((0,1), repeat=len(inputs)):
        values=dict(zip(inputs,logical))
        index=sum((values.get(f'data{a}',0) ^ wires[f'data{a}'].startswith('~')) << i
                  for i,a in enumerate('abcdef'))
        need((mask>>index)&1 == truth(*logical),f'changed physical LUT function: {node}')


def _check_fit(atoms, assigned, *, city=False, road=False, opb=False, disc=False, combined=False):
    mode,params,ports=atoms[GPIO]
    need(mode=='tennm_sdm_gpio_out' and params=={'bitpos':'15','role':'"user_reset"'} and
         ports=={'gpio_o':CONF},'SDM configuration-reset primitive differs')
    mode,_,ports=atoms[PLL]
    need(mode=='tennm_ph2_iopll' and
         {k:ports.get(k) for k in ('ref_clk0','reset','lock','out_clk')}==
         {'ref_clk0':'CLOCK0_50~input_o','reset':CONF,'lock':PLL+'_LOCK_driver',
          'out_clk':PLL+'_OUT_CLK_bus'} and
         assigned=={CLK:PLL+'_OUT_CLK_bus[1]',PLL+'~O_LOCK':PLL+'_LOCK_driver'},
         'clock, PLL reset or lock producer differs')
    if combined:
        _lut(atoms[ASYNC],ASYNC,{'datac':'~'+CONF,'datae':'~'+PLL+'~O_LOCK'},
             ASYNC+'~combout',lambda conf,locked: bool(conf or not locked))
        _lut(atoms[RELEASE_INV],RELEASE_INV,{'datab':'~'+F1},RELEASE_INV+'_combout',lambda f: not f)
        reset = G+'console|i397~0'
        clone = reset+'_Duplicate'
        running = '~'+RUN+'~DUPLICATE_q'
        _lut(atoms[reset],reset,{'datab':'~'+C1,'datac':'~'+B1+'~DUPLICATE_q','datad':'~'+F1,'datae':running},
             reset+'_combout',lambda c,b,f,run: c and b and f and run)
        _lut(atoms[clone],clone,{'datac':'~'+F1,'datad':running,'datae':'~'+B1,'dataf':'~'+C1},
             clone+'_combout',lambda f,run,b,c: not (f and run and b and c))
        wdt = G+'console|machine|system_cpu|wdt|reset_request'
        _lut(atoms[POWER],POWER,{'dataa':'~'+wdt+'[0]~DUPLICATE_q','datab':'~'+F1,
             'datac':'~'+C1,'datad':'~'+B1,'datae':running},
             POWER+'_combout',lambda w,f,c,b,run: not (c and b and f and run) or w)
        _lut(atoms[CPU_RESET],CPU_RESET,{'datad':'~'+POWER+'_combout','datae':'~'+wdt+'[1]'},
             CPU_RESET+'_combout',lambda power,w: w or power)
        for original in (RUN,B1,wdt+'[0]'):
            mode, params, pins = atoms[original]
            copy = original+'~DUPLICATE'
            need(mode=='tennm_ff' and atoms[copy]==(mode, params, dict(pins,q=copy+'_q')),
                 'different input, reset or mode on '+copy)
    elif disc:
        _lut(atoms[ASYNC],ASYNC,{'datac':'~'+PLL+'~O_LOCK','datae':'~'+CONF},
             ASYNC+'~combout',lambda locked,conf: bool(conf or not locked))
        _lut(atoms[RELEASE_INV],RELEASE_INV,{'datad':'~'+F1},RELEASE_INV+'_combout',lambda f: not f)
        ready = '~'+B1+'~DUPLICATE_q'
        _lut(atoms[CITY_RESET],CITY_RESET,{'datab':ready,'datac':'~'+F1,'datad':'~'+C1,'datae':'~'+RUN+'~q'},
             CITY_RESET+'_combout',lambda b,f,c,run: not (b and f and c and run))
        clone = CITY_RESET+'_Duplicate'
        _lut(atoms[clone],clone,{'dataa':'~'+ROUTED+'_q','datab':'~'+RUN+'~q','datac':'~'+F1,'datad':'~'+C1},
             clone+'_combout',lambda b,run,f,c: b and f and c and run)
        wdt = '~'+G+'console|machine|system_cpu|wdt|reset_request'
        _lut(atoms[POWER],POWER,{'datab':ready,'datac':'~'+RUN+'~q','datad':wdt+'[0]',
             'datae':'~'+F1,'dataf':'~'+C1},POWER+'_combout',lambda b,run,w,f,c: not (b and run and f and c) or w)
        _lut(atoms[CPU_RESET],CPU_RESET,{'datad':'~'+POWER+'_combout','datae':wdt+'[1]'},
             CPU_RESET+'_combout',lambda r,w: r or w)
    elif opb:
        _lut(atoms[ASYNC],ASYNC,{'dataa':'~'+CONF,'datad':'~'+PLL+'~O_LOCK'},
             ASYNC+'~combout',lambda conf,locked: bool(conf or not locked))
        _lut(atoms[RELEASE_INV],RELEASE_INV,{'datae':'~'+F1},RELEASE_INV+'_combout',lambda f: not f)
        _lut(atoms[CITY_RESET],CITY_RESET,{'dataa':'~'+C1,'datac':'~'+RUN+'~q','datad':'~'+F1,'datae':'~'+B1},
             CITY_RESET+'_combout',lambda c,run,f,b: not (b and f and c and run))
        clone=CITY_RESET+'_Duplicate'
        _lut(atoms[clone],clone,{'datab':'~'+RUN+'~q','datac':'~'+C1,'datae':'~'+B1,'dataf':'~'+F1},
             clone+'_combout',lambda run,c,b,f: b and f and c and run)
        wdt = '~'+G+'console|machine|system_cpu|wdt|reset_request'
        _lut(atoms[CPU_RESET],CPU_RESET,{'datad':wdt+'[1]','datae':wdt+'[0]~DUPLICATE_q'},
             CPU_RESET+'_combout',lambda w1,w0: w0 or w1)
        run = CPU_RESET+'xsyn'
        stop = run+'_Duplicate'
        _lut(atoms[run],run,{'datad':'~'+CPU_RESET+'_combout','datae':'~'+CITY_RESET+'_combout'},
             run+'_combout',lambda w,r: not (w or r))
        _lut(atoms[stop],stop,{'datac':'~'+CPU_RESET+'_combout','datae':'~'+CITY_RESET+'_combout'},
             stop+'_combout',lambda w,r: r or w)
    elif city:
        _lut(atoms[ASYNC],ASYNC,{'datad':'~'+PLL+'~O_LOCK','datae':'~'+CONF},
             ASYNC+'~combout',lambda locked,conf: bool(conf or not locked))
        if road:
            _lut(atoms[RELEASE_INV],RELEASE_INV,{'datac':'~'+F1},RELEASE_INV+'_combout',lambda f: not f)
            ready='~'+B1+'~DUPLICATE_q'
            _lut(atoms[CITY_RESET],CITY_RESET,{'dataa':'~'+F1,'datac':ready,'datad':'~'+RUN+'~q','datae':'~'+C1},
                 CITY_RESET+'_combout',lambda f,b,run,c: not (b and f and c and run))
            clone=CITY_RESET+'_Duplicate'
            _lut(atoms[clone],clone,{'dataa':'~'+RUN+'~q','datab':ready,'datac':'~'+C1,'datae':'~'+F1},
                 clone+'_combout',lambda run,b,c,f: b and f and c and run)
            wdt = '~'+G+'console|machine|system_cpu|wdt|reset_request'
            _lut(atoms[CPU_RESET],CPU_RESET,{'datad':wdt+'[0]~DUPLICATE_q','datae':wdt+'[1]'},
                 CPU_RESET+'_combout',lambda w0,w1: w0 or w1)
            # Quartus split the watchdog term from the shared machine reset
            # and implemented two active-high copies of system_reset.
            run = CPU_RESET+'xsyn'
            stop = run+'_Duplicate'
            _lut(atoms[run],run,{'datad':'~'+CITY_RESET+'_combout','datae':'~'+CPU_RESET+'_combout'},
                 run+'_combout',lambda r,w: r or w)
            _lut(atoms[stop],stop,{'datac':'~'+CPU_RESET+'_combout','datad':'~'+CITY_RESET+'_combout'},
                 stop+'_combout',lambda r,w: r or w)
        else:
            _lut(atoms[RELEASE_INV],RELEASE_INV,{'datad':'~'+F1},RELEASE_INV+'_combout',lambda f: not f)
            _lut(atoms[CITY_RESET],CITY_RESET,{'dataa':'~'+B1,'datac':'~'+F1,'datad':'~'+C1,'datae':'~'+RUN+'~q'},
                 CITY_RESET+'_combout',lambda b,f,c,run: not (b and f and c and run))
            wdt = '~'+G+'console|machine|system_cpu|wdt|reset_request'
            _lut(atoms[CPU_RESET],CPU_RESET,{'datac':wdt+'[0]~DUPLICATE_q','datae':wdt+'[1]~DUPLICATE_q'},
                 CPU_RESET+'_combout',lambda w0,w1: w0 or w1)
            # Quartus split the watchdog term from the shared machine reset
            # and implemented both polarities of system_reset.
            run = CPU_RESET+'xsyn'
            stop = run+'_Duplicate'
            _lut(atoms[run],run,{'datad':'~'+CPU_RESET+'_combout','datae':'~'+CITY_RESET+'_combout'},
                 run+'_combout',lambda w,r: not (w or r))
            _lut(atoms[stop],stop,{'datae':'~'+CITY_RESET+'_combout','dataf':'~'+CPU_RESET+'_combout'},
                 stop+'_combout',lambda r,w: r or w)
    else:
        _lut(atoms[ASYNC],ASYNC,{'datac':'~'+CONF,'datae':'~'+PLL+'~O_LOCK'},
             ASYNC+'~combout',lambda conf,locked: bool(conf or not locked))
        _lut(atoms[RELEASE_INV],RELEASE_INV,{'datae':'~'+F1},RELEASE_INV+'_combout',lambda f: not f)
        _lut(atoms[CPU_RESET],CPU_RESET,
             {'dataa':'~'+RUN+'~q','datab':'~'+G+'console|machine|system_cpu|wdt|reset_request[0]',
              'datac':'~'+G+'console|machine|system_cpu|wdt|reset_request[1]~DUPLICATE_q',
              'datad':'~'+C1,'datae':'~'+B1,'dataf':'~'+F1},
             CPU_RESET+'_combout',lambda run,w0,w1,c,b,f: not(run and c and b and f) or w0 or w1)
    ordinary={'clk':CLK,'asdata':'vcc','aload':'gnd','sload':'gnd','ena':'vcc','sclr1':'gnd',
              'devclrn':'devclrn','devpor':'devpor'}
    masked = {C0:C_DATA0,C1:C_DATA1,B0:B_DATA0,B1+'~DUPLICATE':B_DATA1} if disc else {}
    if disc:
        # The second branch feeds the complementary run gate. It must
        # sample the same masked D through an always-enabled bypass.
        for n,d,q in ((CARRIER,B_DATA1+'_combout',CARRIER+'_q'),(ROUTED,CARRIER+'_q',ROUTED+'_q')):
            mode,params,ports = atoms[n]
            need(mode=='tennm_ff' and params.get('is_wysiwyg')=='"true"' and
                 params.get('bypassed','"false"')==('"true"' if n==CARRIER else '"false"') and
                 set(params)<= {'is_wysiwyg','power_up','bypassed'} and
                 ports=={**ordinary,'d':d,'q':q,'clrn':'vcc','sclr':'gnd'}, 'wrong routed ready '+n)
    for n,d,q in ((F0,'vcc',F0),(F1,F0,F1),(C0,G+'calibration|r_cal_done_rst_n~q',C0),(C1,C0,C1),
                  (B0,G+'memory|emif_lpddr4b|emif_qsys_emif_ddr4a_0|emif_arch_top|arch_emif_0.arch0_1ch_per_io.arch_0|lock_sync_inst|dreg[1]',B0),
                  ((B1+"~DUPLICATE",B0,B1+"~DUPLICATE_q") if road or disc else (B1,B0,B1)),
                  (RUN,BOOT+('i459~2xsyn_combout' if disc else 'i459~1xsyn_combout' if city else 'i459~2_combout'),RUN+'~q')):
        mode,params,ports=atoms[n]
        asynchronous=n in (F0,F1)
        if n in masked:
            gate = masked[n]
            if n==B1+'~DUPLICATE':
                _lut(atoms[gate],gate,{'dataa':'~'+d,'datac':'~'+F1},
                     gate+'_combout',lambda x,f: x and f)
            else:
                _lut(atoms[gate],gate,{'datac':'~'+F1,'datae':'~'+d},
                     gate+'_combout',lambda f,x: x and f)
            d = gate+'_combout'
        need(mode=='tennm_ff' and params.get('is_wysiwyg')=='"true"' and set(params)=={'is_wysiwyg','power_up'} and
             ports=={**ordinary,'d':d,'q':q,'clrn':'~'+ASYNC+'~combout' if asynchronous else 'vcc',
                     'sclr':'gnd' if asynchronous or n in masked else RELEASE_INV+'_combout'},
             f'physical FF clock, reset or predecessor differs: {n}')
    target = CITY_TA if city else PVR
    need(atoms[target][0]=='tennm_ff' and atoms[target][2].get('clk')==CLK,
         'folded PVR family is not clocked by the establishment-edge clock')


def _prove_epochs():
    # Assume only the defined SDM user_reset assertion on configuration or
    # PLL unlock, not initial values of any synchronous datapath registers.
    # An asserted asynchronous clear makes F0=F1=0 without a Holly clock.
    initial_cases=0
    for arbitrary in product((0,1), repeat=5):
        c0,c1,b0,b1,run=arbitrary
        f0=f1=0
        for _ in range(2):
            need(not(c1 and b1 and run and f1), 'reset establishment failed')
            need(not f1,'guest release preceded its two-edge synchronizer')
            f0,f1=1,f0
            c0=c1=b0=b1=run=0
        initial_cases+=1
    # STOP and failed memory-ready are synchronous causes of running=0.
    # Even an immediately following permitted RUN can raise running only
    # after the next rising edge has sampled its old zero. Fabric reset
    # between those edges restarts the independent establishment proof.
    restart_cases=0
    for c,b,f,next_run in product((0,1), repeat=4):
        run=0
        need(not(c and b and run and f),'STOP restart can deassert reset before its next edge')
        run=next_run  # nonblocking loader update occurs after that sample
        restart_cases+=1
    return initial_cases,restart_cases


def inspect(project, export_vo=None, *, city=False, road=False, opb=False, disc=False, combined=False):
    """Raise qualified ValueError unless the checked fit proves startup."""
    try:
        need(not combined or (city and not (road or opb or disc)), 'invalid combined startup placement')
        need(not disc or (city and not (road or opb)), 'invalid disc startup placement')
        need(not road or city, 'road layout requires City profile')
        need(not opb or (city and not road), 'invalid OPB startup placement')
        project=Path(project)
        need(export_vo is not None,'checked fitted Verilog is required')
        export_vo=Path(export_vo)
        sources = dict(SOURCES)
        if city:
            from boards.de25nano.dreamcast.wet_pvr_reset import CITY_SOURCES
            for name in ('fes_sh4_bram_system','fes_de25_dreamcast_system'):
                sources['dreamcast/'+name+'.sv'] = CITY_SOURCES[name]
        if combined:
            sources['dreamcast/fes_dreamcast_pvr_display.sv'] = CITY_SOURCES['fes_dreamcast_pvr_display']
            from boards.de25nano.dreamcast.holly_city import HPS_ONLY_SYSTEM_SHA256
            sources['dreamcast/de25nano_dreamcast.sv']='bc495b13f4056e1e592b72331d90e03abca4b4be4b5dca1bd7db50d42d4501de'
            sources['dreamcast/fes_de25_dreamcast_system.sv']=HPS_ONLY_SYSTEM_SHA256
        for name,value in sources.items():
            need(_path_digest(project/name)==value,f'source or generated reset IP differs: {name}')
        atoms,assigned,digest=_export(export_vo,city=city,road=road,opb=opb,disc=disc,combined=combined)
        _check_fit(atoms,assigned,city=city,road=road,opb=opb,disc=disc,combined=combined)
        initial,restart=_prove_epochs()
        return {'policy':POLICY,'reset_edge_before_observation':True,
                'source_sha256':sources,'export_vo_sha256':digest,
                'holly_clock_atom':CLK,'reset_release_chain':[F0,F1],
                'sdm_user_reset_atom':GPIO,'registered_run_gate':RUN,
                'initial_arbitrary_ready_state_cases':initial,'loader_restart_cases':restart,
                'minimum_asserted_holly_edges_before_fabric_release':2,
                'limit':'assumes SDM user_reset assertion on configuration or a PLL-loss reset; '
                        'STOP/RUN uses the exact pinned synchronous loader, not a new unclocked POR claim'}
    except (OSError, UnicodeError, TypeError) as error:
        raise ValueError(f'wet folded PVR startup: unreadable source or invalid evidence: {error}') from error
