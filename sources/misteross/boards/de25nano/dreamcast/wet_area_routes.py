"""Fitted AICA route snapshots with a retimed frame bit or retimed control logic."""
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
    'fes_sh4_bram_system.sv': '05eaaf0ef7b69d0249b60d96573b75779745526c9e0e90fb95f6120069e0a306',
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


OPB_MMIO = routes.OPB_COPIES | {A+f'access_address[{i}]' for i in (2, 5, 9, 10, 12, 14)}
OPB_CONTROL = ({A+f'control|phase[{i}]' for i in (7, 12, 16, 26)} |
               {W+f'effect|regs|program_words[{i}]' for i in (6, 7)} |
               {W+'output_mix|state.IDLE', G+'console|wave_service|reset_pending'})
OPB_SOURCES = {
    'fes_aica_boot_wet.sv': '4c7f604d42023a9757a719729bd828e754e25818de721e133058bd27c80a2be0',
    'fes_aica_boot_io.sv': 'cb4b52febb2bb47cd7f3a38a9565e0148a45c8f4bedb70f69c20082e8fa7a887',
    'fes_aica_mixer.sv': 'd3dc0d0fde6c386b53f67b9a19c1496f5ef7b697f69d794797032938e937182c',
    'aica_wet_pcm.sv': 'ec77b7183a50dd9de6286fdb053b78087e0cdb0772d832c0d03265a3e3bb5e71',
}


def opb_controls(net, reset):
    """Recover the current write and non-CLEAR decisions from their retimed feedback."""
    b = net.b
    var, inv, both, either, mux = b.var, b.invert, b.both, b.either, b.select
    wr, clear = A+'write_access~RTM', A+'state.CLEAR~RTM'
    grant = A+'arm_owner~0'
    pins = {}
    for stem, drivers in (
        (wr, (A+'write_access~0', A+'cpu|write~0', MACHINE+'g2_bus|port_write~0', A+'select_arm~0', grant)),
        (clear, (A+'state.REPLY~DUPLICATE', A+'i53097~6', G+'console|wave_service|audio_muted~0',
                 A+'i53097~0', A+'i53097~5')),
    ):
        for index, src in enumerate(drivers, 1):
            name = stem if index == 1 else stem+'_'+str(index)
            ff = net.clocked(name, CLOCK)
            port = 'q' if name == clear else 'combout'
            need(net.resolve(ff['d'])[::2] == (False, (src, port)) and
                 net.signal(ff['ena']) == 1 and net.signal(ff['sclr']) == 0,
                 'wrong retimed control driver or mode at '+name)
            pins[name] = ff['d']

    # The inverted ARM and G2 write terms, select and grant were captured
    # together. On a stall the feedback term retains the prior write bit.
    write = mux(var(wr+'_5'), inv(mux(var(wr+'_4'), var(wr+'_2'), var(wr+'_3'))), var(wr))
    ready = both(var(clear+'_3'), either(var(clear), var(clear+'_2'), inv(var(clear+'_4')), inv(var(clear+'_5'))))
    need(net.signal(pins[wr]) == write and net.signal(pins[clear+'_2']) == ready and
         net.signal(pins[clear+'_3']) == inv(reset), 'wrong retimed write or sample feedback')

    # Prove which bus wins and that the grant captures the very same data
    # and masks. Treat each request and the grant as independent inputs.
    grant_pin = (False, (grant, 'combout'))
    for src in [A+f'data[{i}]' for i in (*range(5), 8, 9, 10, 11)] + [A+'lanes[0]', A+'lanes[1]']:
        need(net.resolve(net.clocked(src, CLOCK)['ena'])[::2] == grant_pin, 'different write grant for '+src)
    need(not net.cutpoints, 'unexpected cutpoints before mixer arbitration')
    try:
        for name in (A+'cpu|valid~0', A+'i10~0', grant):
            wire = net.cell(name)[2]['combout']
            need(net.resolve(wire) == (False, wire, (name, 'combout')), 'aliased mixer arbiter input')
            net.cutpoints[wire] = name
        net.signal.cache_clear()
        select = both(inv(var(A+'cpu|valid~0')), either(var(A+'i10~0'), inv(var(A+'last_arm'))))
        owner = net.clocked(A+'arm_owner', CLOCK)
        need(net.signal(pins[wr+'_4']) == select and net.signal(owner['ena']) == 1 and
             net.signal(owner['sclr']) == 0 and
             net.signal(owner['d']) == mux(var(grant), select, var(A+'arm_owner')),
             'write selection disagrees with ARM ownership')
    finally:
        net.cutpoints.clear()
        net.signal.cache_clear()
    return write, ready


DISC_PAYLOAD = {i:'i52635~'+s for i,s in zip(routes.DISC_DATA,
                ('4','3','6','8','7','67xsyn','72xsyn','77xsyn','97xsyn'), strict=True)}


def disc_steering(net, reset):
    """Check the D logic before the retimed write and byte-enable registers.

    Leave CPU and G2 data bits independent at their port LUTs. The low
    byte's shift-out term was retimed separately from the other data.
    """
    b = net.b
    var, inv, both, either, mux = b.var, b.invert, b.both, b.either, b.select

    def wire(name):
        out = net.cell(name)[2]['combout']
        need(net.resolve(out) == (False, out, (name, 'combout')), 'ambiguous mixer input ' + name)
        return out

    def port(name):
        out = wire(name)
        need(out not in net.cutpoints, 'aliased mixer input ' + name)
        net.cutpoints[out] = name
        return var(name)

    def signal(name):
        return net.signal(wire(A + name))

    need(not net.cutpoints, 'unexpected cutpoints before mixer arbitration')
    net.signal.cache_clear()
    try:
        # G2 can win a simultaneous request only after the ARM has had a turn.
        idle = port(A+'i53098~1')
        arm = inv(port(A+'cpu|valid~0'))
        g2 = both(port(MACHINE+'g2_valid'), inv(port(A+'g2_selected~0')), inv(port(G+'console|i533~0xsyn')))
        choose = both(arm, inv(both(g2, port(A+'i53021~0'))))
        high = port(A+'cpu|address[0]~18')
        partial = port(A+'reduce_nor_5~1')
        wide = port(A+'reduce_nor_5~0')
        odd = port(A+'i31~0')
        # The local-voice win term has separate LUTs for the MMIO state
        # and register feedback. Compare them on the same independent inputs.
        wave = G+'console|wave_service|'
        for name in (M+'i27730~0', M+'cache_hit~9xsyn_12', A+'accept_local_voice~0',
                     A+'voice_cache_invalidate~1xsyn',wave+'look|i291~8',wave+'look|can_read~0xsyn_4'):
            port(name)
        lookup = port(wave+'mixer_look~6xsyn')
        g2bus = MACHINE+'g2_bus|'
        mask = port(G+'console|wave_service|eligible_start~2'), port(g2bus+'port_mask[0]~2')
        cpu = {i:port(A+'cpu|wdata[0]~'+str(s)) for i,s in zip(routes.DISC_DATA, (1,3,5,10,9,2,4,6,14), strict=True)}
        g2data = {i:port(g2bus+'port_wdata[0]~'+str(s)) for i,s in zip(routes.DISC_DATA, (6,5,8,10,9,1,2,3,11), strict=True)}

        need(signal('accept_local_voice~3') == either(inv(lookup),signal('accept_local_voice~1')),
             'inconsistent CPU and local-voice priority')
        need(signal('select_arm~0') == choose and signal('i20') == either(arm, g2),
             'inconsistent CPU request or arbitration')
        need(signal('i52522~0') == both(idle,either(arm,g2),inv(reset)), 'wrong address capture')
        need(signal('i52635~1') == both(choose, partial, odd), 'wrong low byte shift')
        lanes = (either(inv(partial), both(inv(high), inv(odd))),
                 either(inv(partial), both(inv(high), either(odd, wide))))
        for i, stem in enumerate(('i52603~2','i52603~9xsyn')):
            need(signal(stem) == mux(choose,lanes[i],mask[i]), 'wrong ARM/G2 byte enable ' + stem)
        for i, driver in DISC_PAYLOAD.items():
            value = both(cpu[i],inv(both(partial,high))) if i < 5 else mux(
                partial, both(inv(high),mux(odd,cpu[i-8],cpu[i])), cpu[i])
            need(signal(driver) == mux(choose,value,g2data[i]), 'wrong ARM/G2 write data ' + driver)
    finally:
        net.cutpoints.clear()
        net.signal.cache_clear()


def disc_input(net, name, driver, *, bypass=False, port='combout'):
    ff = net.clocked(name, CLOCK, bypass=bypass)
    need(net.signal(ff['ena']) == 1 and net.signal(ff['sclr']) == 0 and
         net.resolve(ff['d'])[::2] == (False, (driver,port)), 'wrong mixer driver or mode ' + name)
    return net.b.var(name)


def disc_mmio(net):
    """Recover the registered grant, CPU ownership and feedback for each field."""
    b = net.b
    var, inv, both, either, mux = b.var, b.invert, b.both, b.either, b.select
    wave = G+'console|wave_service|'
    reg = A+'state.REGISTERS~RTM'
    arm = A+'arm_access_size[1]~RTM'
    shared = A+'lanes[3]~RTM'
    def lut(name):
        return net.signal(net.cell(A+name)[2]['combout'])

    def capture(name, driver):
        return disc_input(net, name, A+driver)

    # Address capture can be speculative. The registered grant also
    # excludes a mixer request that wins over a simultaneous CPU request.
    address = 'i52522~0'
    enabled = arm+'_9.comb'
    disc_input(net,enabled,A+address,bypass=True)
    captured = disc_input(net,arm+'_9_Duplicate_13',enabled,port='q')
    request = capture(reg+'_7','i20')
    idle = capture(reg+'_6','i53098~1')
    select = capture(arm+'_8DUPLICATE','select_arm~0')
    last = disc_input(net,shared+'_8DUPLICATE',A+'last_mixer',port='q')
    no_wave = disc_input(net,shared+'_9',M+'wave_valid~0')
    miss = capture(shared+'_10','accept_local_voice~3')
    grant = both(captured,either(inv(miss),no_wave,both(request,last)))
    need(lut('arm_owner~0') == grant, 'different registered CPU grant')
    for bit in range(2,15):
        pins = net.clocked(A+f'access_address[{bit}]',CLOCK)
        need(net.resolve(pins['ena'])[::2] == (False,(A+address,'combout')) and
             net.signal(pins['sclr']) == 0, 'different address grant')

    # Preserve separate variables for the replicated state terms, even
    # though their drivers are the same. A change to either leg must fail.
    local = both(disc_input(net,arm+'_11',wave+'mixer_look~6xsyn'),inv(capture(arm+'_12','accept_local_voice~1')))
    cpu_wins = either(local,disc_input(net,shared+'_9DUPLICATE',M+'wave_valid~0'),
                      both(request,disc_input(net,shared+'_8',A+'last_mixer',port='q')))
    old = capture(reg,'i53094~6')
    valid = capture(reg+'_3','i53094~3xsyn')
    arm_io = inv(capture(reg+'_1','cpu|address[23]~13'))
    g2_io = disc_input(net,reg+'_2',wave+'reduce_nor_8')
    pending = capture(reg+'_8','select_mixer~0')
    pending_copy = capture(reg+'_8DUPLICATE','select_mixer~0')
    no_arm = both(idle,either(request,pending_copy),inv(both(cpu_wins,select)))
    no_g2 = both(idle,either(request,pending),inv(both(cpu_wins,inv(select))))
    state = both(valid,either(both(inv(no_arm),inv(no_g2),old),
                              both(inv(no_arm),no_g2,arm_io),both(no_arm,inv(no_g2),g2_io)))
    need(lut('i53094~6') == state, 'different retimed REGISTERS decode')

    def feedback(field, driver, value, *, copy=False):
        name = A+field+'~RTM'
        previous = capture(name,driver)
        if copy:
            previous = capture(name+'DUPLICATE',driver)
        result = mux(grant,value,previous)
        need(lut(driver) == result, 'wrong mixer feedback ' + field)
        return result

    feedback('arm_owner','arm_owner~RTMUX',select)
    wr = A+'write_access~RTM'
    write = feedback('write_access','write_access~0',
                     inv(mux(select,capture(wr+'_2','cpu|write~0'),
                             disc_input(net,wr+'_3',MACHINE+'g2_bus|port_write~0'))))
    upper = A+'lanes[1]~RTM_7'
    disc_input(net,upper+'.comb',A+'i52603~9xsyn',bypass=True)
    lanes = (feedback('lanes[0]','lanes[0]~RTMUX',capture(A+'lanes[0]~RTM_6','i52603~2')),
             feedback('lanes[1]','lanes[1]~RTMUX',disc_input(net,upper+'_Duplicate',upper+'.comb',port='q')))
    shift = capture(A+'data[6]~RTM_2','i52635~1')
    data = {}
    for i, index in routes.DISC_DATA.items():
        field = f'data[{i}]'
        value = capture(A+field+'~RTM_'+str(index),DISC_PAYLOAD[i])
        data[i] = feedback(field,field+'~RTMUX',both(value,inv(shift)) if i < 5 else value,copy=i == 2)
    return both(write,state),lanes,data


def disc_sample(net, reset):
    """Check sample start, dry metadata acceptance and DSP completion."""
    b = net.b
    var, inv, both, either, mux = b.var, b.invert, b.both, b.either, b.select
    wave = G+'console|wave_service|'
    reg = A+'state.REGISTERS~RTM'
    mix = A+'state.MIX_WAVE~RTM'
    dsp = W+'effect|dsp|'
    def tap(suffix, driver):
        return disc_input(net,mix+suffix,A+driver)
    # The inverted CLEAR feedback becomes the sample-enable term. Check
    # reset, the previous state and every retimed state-machine input.
    release = disc_input(net,mix+'_1DUPLICATE',wave+'audio_muted~0')
    prior = disc_input(net,A+'state.CLEAR~RTM',A+'i53097~0')
    waiting = tap('_2DUPLICATE','i53099~0')
    done, hold, ack = tap('_6','i53099~3'),tap('_7','i53099~4'),tap('_8','i53094~0')
    reply = tap('','i53093~2')
    state = disc_input(net,reg+'DUPLICATE',A+'i53094~6')
    pending, idle = var(reg+'_8'),var(reg+'_6')
    transition = inv(either(both(pending,idle),reply,state,both(hold,inv(done)),
                            both(inv(done),inv(ack),either(pending,inv(idle)))))
    ready = both(release,either(prior,transition,inv(waiting),reply))
    need(net.signal(net.clocked(A+'state.CLEAR~RTM',CLOCK)['d']) == ready and
         net.signal(net.clocked(mix+'_1DUPLICATE',CLOCK)['d']) == inv(reset),
         'incorrect sample release')
    phase = A+'control|phase[2]'
    carrier = net.clocked(phase+'~.comb',CLOCK,bypass=True)
    need(net.signal(carrier['sclr']) == reset and net.signal(carrier['ena']) == 1, 'wrong phase clear')
    threshold = disc_input(net,phase+'~BLOCK_INPUT_MUX_PASSTHROUGH_X119_Y27_N0_I29_dff',
                           phase+'~.comb',port='q')
    for bit in range(3,27):
        op = both if 99955900 & (1 << bit) else either
        threshold = op(var(A+f'control|phase[{bit}]'+('~DUPLICATE' if bit in (19,20,21) else '')),threshold)
    start = both(inv(reset),ready,inv(var(M+'state.IDLE~DUPLICATE')),threshold)

    # Disabled and deferred frames must retain the old accepted metadata.
    unsupported = dsp+'unsupported~DUPLICATE.comb'
    flag = net.clocked(unsupported,CLOCK,bypass=True)
    base = net.clocked(dsp+'unsupported~.comb',CLOCK,bypass=True)
    need(all(net.resolve(wire) == net.resolve(base[pin]) for pin,wire in flag.items() if pin != 'q'),
         'inconsistent unsupported DSP carriers')
    supported = inv(var(unsupported))
    program = either(*(var(W+f'effect|regs|program_words[{i}]'+('~DUPLICATE' if i in (3,6,7) else ''))
                       for i in range(10)))
    disc_input(net,DRY_VALID,M+'i28400~0')
    pcm = net.signal(net.clocked(DRY_VALID,CLOCK)['d'])
    finish = both(pcm,inv(var(W+'frame_drop')),inv(var(W+'deferred_begin~DUPLICATE')),
                  either(inv(var(W+'frame_wet')),program),supported)
    def term(index,driver,port='combout'):
        return disc_input(net,dsp+'mdec[15]~RTM_'+index,driver,port=port)
    clear = term('1',wave+'audio_muted~0xsyn')
    drain = term('19',dsp+'phase.WAVE_WRITE','q')
    last = term('20',dsp+'reduce_and_0')
    wait = term('21',dsp+'Select_438~0')
    response = term('23DUPLICATE',W+'dsp_wave_ack~0')
    complete = both(inv(clear),last,either(inv(wait),both(drain,response)))
    need(net.signal(net.cell(dsp+'sample_done~RTMUX')[2]['combout']) == complete, 'wrong DSP done')
    load = both(inv(reset),complete,supported,inv(var(W+'output_mix|state.IDLE~DUPLICATE')),
                var(W+'pending~DUPLICATE'))
    return start,finish,load


def disc_function(net):
    """Match all four physical banks against the wet RTL on every input valuation."""
    b = net.b
    var, inv, both, either, mux = b.var, b.invert, b.both, b.either, b.select
    wave = G+'console|wave_service|'
    active = G+'controller_sync[1]~DUPLICATE'
    reset = inv(both(var(G+'calibration_sync[1]'),var(active),var(G+'fabric_reset|sync_regs[1]'),
                     var(G+'console|boot_loader|running'),inv(var(wave+'reset_pending'))))
    disc_steering(net, reset)
    write, lanes, data = disc_mmio(net)
    copies = ({A+f'access_address[{i}]' for i in (2,10,12,13,14)} |
              {A+f'control|phase[{i}]' for i in (19,20,21)} |
              {W+f'effect|regs|program_words[{i}]' for i in (3,6,7)} |
              {M+'state.IDLE', W+'output_mix|state.IDLE',W+'deferred_begin',W+'pending'})
    net.replicas(copies,CLOCK)
    start, finish, load = disc_sample(net,reset)
    def check(reg, expected, direct=None):
        pins = net.clocked(reg,CLOCK)
        if direct:
            need(net.resolve(pins['d'])[::2] == (False,(direct,'q')),'wrong predecessor for '+reg)
        actual = mux(net.signal(pins['ena']),both(inv(net.signal(pins['sclr'])),net.signal(pins['d'])),var(reg))
        need(actual == expected,'different mixer transition at '+reg)
    used = set()
    for lane,bit in BITS:
        wet,frame,accepted,mix = bank_names(lane,bit)
        support = b.support(net.signal(net.clocked(wet,CLOCK)['ena']))
        select = []
        for i in range(2,15):
            base = A+f'access_address[{i}]'
            suffix = '~DUPLICATE' if base+'~DUPLICATE' in support else ''
            if suffix:
                need(base in copies,'unproved address copy '+base)
                used.add(base)
            value = var(base+suffix)
            select.append(value if (0x2000+lane*4) & (1<<i) else inv(value))
        enable = both(write,lanes[int(bit >= 5)],*select)
        field = data[bit if bit < 5 else bit+3]
        check(wet,mux(reset,0,mux(enable,field,var(wet))))
        check(frame,mux(reset,0,mux(start,var(wet),var(frame))),wet)
        check(accepted,mux(reset,0,mux(finish,var(frame),var(accepted))),frame)
        check(mix,mux(load,var(accepted),var(mix)),accepted)
    need(used == {n for n in copies if n.startswith(A+'access_address[')},'wrong address copy inventory')
    return {'verified_bank_bits':len(BITS), 'transitions':4*len(BITS), 'controller':active,
            'validated_source_replicas':sorted(s+'~DUPLICATE' for s in copies)}


def joint_steering(net, reset):
    """Check all ARM/G2 mux cases before the retimed capture registers."""
    b=net.b
    var, inv, both, either, mux=b.var,b.invert,b.both,b.either,b.select
    def port(n):
        wire=net.cell(n)[2]['combout']
        need(net.resolve(wire)==(False,wire,(n,'combout')) and wire not in net.cutpoints,'invalid steering input')
        net.cutpoints[wire]=n
        return var(n)
    def lut(n):
        return net.signal(net.cell(A+n)[2]['combout'])
    need(not net.cutpoints,'unexpected cutpoints before joint arbitration')
    net.signal.cache_clear()
    try:
        g2bus=MACHINE+'g2_bus|'
        arm=inv(port(A+'cpu|valid~0'))
        g2=both(port(A+'g2_selected~0'),inv(port(A+'i10~0')))
        choose=both(arm,inv(both(g2,port(A+'i53198~0'))))
        request=either(arm,g2)
        address=both(inv(reset),port(A+'i53275~1'),request)
        need(lut('select_arm~0')==choose and lut('i20')==request and lut('i52699~0')==address,
             'wrong register arbitration')
        high=port(A+'cpu|address[0]~18')
        partial=port(A+'reduce_nor_5~1')
        wide=port(A+'reduce_nor_5~0')
        odd=port(A+'i31~0')
        lanes=(either(inv(partial),both(inv(high),inv(odd))),
               either(inv(partial),both(inv(high),either(odd,wide))))
        for i,suffix in enumerate(('2','3')):
            mask=port(g2bus+f'port_mask[{i}]~'+suffix)
            need(lut(('i52780~0','i52780~11xsyn')[i])==mux(choose,lanes[i],mask),'wrong joint byte lane '+str(i))
        cpu={i:port(A+'cpu|wdata[0]~'+str(s)) for i,s in zip(routes.DISC_DATA,(0,3,5,8,7,2,4,6,15),strict=True)}
        need(lut('i52812~3')==both(choose,partial,odd),'wrong low byte shift')
        for i,suffix in zip(routes.DISC_DATA,(0,6,7,8,5,2,3,4,23),strict=True):
            value=both(cpu[i],inv(both(partial,high))) if i<5 else mux(
                partial,both(inv(high),mux(odd,cpu[i-8],cpu[i])),cpu[i])
            other=port(g2bus+'port_wdata[0]~'+str(suffix))
            need(lut('i52812~'+WIDTH_FIELDS[i][1])==mux(choose,value,other),'wrong joint payload '+str(i))
    finally:
        net.cutpoints.clear()
        net.signal.cache_clear()


WIDTH_FIELDS = {0:(3,'2'),1:(6,'6'),2:(7,'7'),3:(8,'8'),4:(5,'5'),
                8:(11,'69xsyn'),9:(12,'74xsyn'),10:(13,'79xsyn'),11:(18,'104xsyn')}


def area_transitions(net):
    """Recover the registered MMIO grant and verify all four 144-bit route banks."""
    b=net.b
    var, inv, both, either, mux=b.var,b.invert,b.both,b.either,b.select
    def lut(name):
        return net.signal(net.cell(A+name)[2]['combout'])
    def cap(name, source, port='combout'):
        return disc_input(net,A+name,A+source,port=port)
    wave = G+'console|wave_service|'
    reset = inv(both(var(G+'calibration_sync[1]'),var(G+'controller_sync[1]'),
                     var(G+'fabric_reset|sync_regs[1]'),var(G+'console|boot_loader|running~DUPLICATE'),
                     inv(var(wave+'reset_pending'))))
    need(net.signal(net.cell(wave+'audio_muted~0')[2]['combout'])==inv(reset), 'wave release')
    joint_steering(net, reset)
    reg='state.REGISTERS~RTM'
    wr='write_access~RTM'
    select=cap('arm_access_size[1]~RTM_8','select_arm~0')
    carrier='arm_access_size[1]~RTM_9.comb'
    disc_input(net,A+carrier,A+'i52699~0',bypass=True)
    enabled=cap('arm_access_size[1]~RTM_9_Duplicate_21',carrier,'q')
    request=cap(wr+'_6','i20')
    last=cap(wr+'_5','i53196~0')
    no_wave=disc_input(net,A+wr+'_7',M+'wave_valid~0')
    miss=cap(wr+'_8','accept_local_voice~3xsyn')
    grant=both(enabled,either(inv(miss),no_wave,both(request,last)))
    need(lut('arm_owner~0')==grant,'wrong registered mixer grant')
    local=cap('arm_access_size[1]~RTM_11','accept_local_voice~3xsyn_Duplicate')
    priority=either(local,no_wave,both(request,last))
    need(lut('select_mixer~1')==priority,'wrong registered mixer priority')
    idle=cap(reg+'_5','i53275~1')
    waits=cap(reg+'_6','select_mixer~0')
    no_arm=both(idle,either(request,waits),inv(both(select,priority)))
    no_g2=both(idle,either(request,waits),inv(both(inv(select),priority)))
    old=cap(reg,'i53271~0')
    valid=inv(cap(reg+'_7','i53273~3xsyn'))
    arm_io=inv(cap(reg+'_1','cpu|address[23]~13'))
    g2_io=disc_input(net,A+reg+'_2',wave+'reduce_nor_8')
    state=both(valid,either(both(inv(no_arm),inv(no_g2),old),
                            both(inv(no_arm),no_g2,arm_io),both(no_arm,inv(no_g2),g2_io)))
    need(lut('i53271~0')==state,'wrong CPU/G2 state feedback')
    def feedback(field,source,value):
        prior=cap(field+'~RTM',source)
        result=mux(grant,value,prior)
        need(lut(source)==result,'wrong registered feedback '+field)
        return result
    write=feedback('write_access','write_access~0',inv(mux(select,cap(wr+'_2','cpu|write~0'),
                   disc_input(net,A+wr+'_3',MACHINE+'g2_bus|port_write~0'))))
    lanes=[feedback(f'lanes[{i}]',f'lanes[{i}]~RTMUX',cap(f'lanes[{i}]~RTM_{i+3}',source))
           for i,source in enumerate(('i52780~0','i52780~11xsyn'))]
    shifted=cap('data[0]~RTM_2','i52812~3')
    data={}
    for i,(index,suffix) in WIDTH_FIELDS.items():
        value=cap(f'data[{i}]~RTM_{index}','i52812~'+suffix)
        data[i]=feedback(f'data[{i}]',f'data[{i}]~RTMUX',both(value,inv(shifted)) if i<5 else value)
    threshold=var(A+'control|phase[2]')
    phases=(7,19)
    for i in range(3,27):
        op=both if 99955900 & (1<<i) else either
        threshold=op(var(A+f'control|phase[{i}]'+('~DUPLICATE' if i in phases else '')),threshold)
    need(lut('control|LessThan_0~5xsyn')==inv(threshold),'wrong phase threshold')
    ready=lut('i53274~0xsyn')
    start=either(reset,both(ready,inv(var(M+'state.IDLE')),threshold))
    need(lut('i1868~0')==start,'wrong frame start')
    program=either(*(var(W+f'effect|regs|program_words[{i}]'+('~DUPLICATE' if i in (0,6,8) else '')) for i in range(10)))
    dsp=W+'effect|dsp|'
    flag=dsp+'unsupported~.comb'
    flag_copy=dsp+'unsupported~DUPLICATE.comb'
    ff=net.clocked(flag,CLOCK,bypass=True)
    clone=net.clocked(flag_copy,CLOCK,bypass=True)
    need(all(net.resolve(w)==net.resolve(clone[k]) for k,w in ff.items() if k!='q'),'different DSP carriers')
    dry=net.signal(net.cell(M+'i27792~3')[2]['combout'])
    finish=either(reset,both(dry,inv(var(W+'frame_drop')),inv(var(W+'deferred_begin~DUPLICATE')),
                              either(inv(var(W+'frame_wet')),program),inv(var(flag))))
    need(lut('i2021~0')==finish,'wrong sample acceptance')
    done=net.signal(net.cell(dsp+'sample_done~RTMUX')[2]['combout'])
    load=both(inv(reset),done,inv(var(flag_copy)),inv(var(W+'output_mix|state.IDLE')),var(W+'pending'))
    need(lut('wet_audio.output_mix|effects[15][15]~0')==load,'wrong DSP load')
    copies={A+f'control|phase[{i}]' for i in phases}
    copies.update({G+'console|boot_loader|running',W+'deferred_begin',
                   *(W+f'effect|regs|program_words[{i}]' for i in (0,6,8))})
    copies.update(routes.COMBINED_COPIES)
    net.replicas(copies,CLOCK)
    for lane,bit in BITS:
        wet,frame,accepted,mix=bank_names(lane,bit)
        select=[]
        support=b.support(net.signal(net.cell(wet)[2]['ena']))
        for i in range(2,15):
            base=A+f'access_address[{i}]'
            pins=net.clocked(base,CLOCK)
            need(net.resolve(pins['ena'])[::2]==(False,(A+'i52699~0','combout')) and net.signal(pins['sclr'])==0,'wrong address')
            use_copy=base+'~DUPLICATE' in support
            need(not use_copy or base in copies,'unproved address copy')
            addr=var(base+('~DUPLICATE' if use_copy else ''))
            select.append(addr if (0x2000+lane*4)&(1<<i) else inv(addr))
        enable=both(write,state,lanes[int(bit>=5)],*select)
        value=data[bit if bit<5 else bit+3]
        for reg,src,en,clear in ((wet,None,either(reset,enable),reset),(frame,wet,start,reset),
                                 (accepted,frame,finish,reset),(mix,accepted,load,0)):
            p=net.clocked(reg,CLOCK)
            if src:need(net.resolve(p['d'])[::2]==(False,(src,'q')),'predecessor')
            expected=mux(en,both(inv(clear),var(src) if src else value),var(reg))
            actual=mux(net.signal(p['ena']),both(inv(net.signal(p['sclr'])),net.signal(p['d'])),var(reg))
            need(expected==actual,'transition '+reg)
    return dict(verified_bank_bits=len(BITS),transitions=4*len(BITS),validated_source_replicas=sorted(copies))


def disc_reader(record):
    """Keep the original design and authenticate the post-fit reader separately."""
    import json
    from scripts.input_identity import DREAMCAST_WET_REVIEW_INPUTS, V2_PACKAGING_INPUTS

    root = Path(__file__).resolve().parents[3]
    paths = [root/name for name in sorted(DREAMCAST_WET_REVIEW_INPUTS | V2_PACKAGING_INPUTS)]
    selected = reader_record(record,paths,disc=True)
    return {'revision':json.loads(selected)['revision'], 'record_sha256':hashlib.sha256(selected).hexdigest()}


def check_function(net, *, opb=False):
    b = net.b
    var, inv, both, either, mux = b.var, b.invert, b.both, b.either, b.select
    controls = OPB_CONTROL if opb else {W+'effect|regs|program_words[2]'}
    sources = OPB_MMIO | controls if opb else SOURCES
    net.replicas(sources, CLOCK)

    def control(name):
        return var(name+'~DUPLICATE' if name in controls else name)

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
                     inv(control(G+'console|wave_service|reset_pending'))))
    write, ready = opb_controls(net, reset) if opb else (None, var(A+'state.CLEAR'))
    threshold = 1
    for bit in range(2, 27):
        op = both if 99955900 & (1 << bit) else either
        threshold = op(control(A+f'control|phase[{bit}]'), threshold)
    start = both(inv(reset),ready,inv(var(M+'state.IDLE')),threshold)
    program = either(*(control(W+f'effect|regs|program_words[{i}]') for i in range(10)))
    supported = inv(var(W+'effect|dsp|unsupported'+('~.comb' if opb else '~DUPLICATE.comb')))
    # The dry RTL raises pcm_valid in OUTPUT_PCM. Take its fitted next-value
    # cone independently of the retimed OUTPUT_PCM flops in the wet controller.
    finish = both(step(DRY_VALID,var(DRY_VALID)),inv(var(W+'frame_drop')),inv(var(W+'deferred_begin')),
                  either(inv(var(W+'frame_wet')),program),supported)
    load = both(inv(reset),var(W+'effect|dsp|sample_done'),supported,
                inv(control(W+'output_mix|state.IDLE')),var(W+'pending'))
    used = set()
    def logical(name, support):
        selected = {name, name+'~DUPLICATE'} & support
        need(len(selected) == 1, "ambiguous MMIO input " + name)
        actual = selected.pop()
        if actual != name:
            need(name in sources, "unproved MMIO input copy " + actual)
            used.add(name)
        return var(actual)

    for lane, bit in BITS:
        wet, frame, accepted, mix = bank_names(lane, bit)
        phys = step(wet, var(wet))
        support = b.support(phys)
        offset = 0x2000 + 4*lane
        address = [logical(A+f'access_address[{i}]', support) for i in range(2,15)]
        wr = both(*(x if offset & (1 << i) else inv(x) for i,x in enumerate(address,2)),
                  logical(A+f'lanes[{int(bit >= 5)}]', support), write if opb else logical(A+'write_access', support),
                  var(A+'state.REGISTERS'))
        data = logical(A+f'data[{bit if bit < 5 else bit+3}]', support)
        same(phys, mux(reset,0,mux(wr,data,var(wet))),wet)
        if frame == FRAME and not opb:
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
    need(used | controls == sources, "changed bank input replica inventory")
    return {'ordinary_frame_bits':144 if opb else 143, 'retimed_frame':None if opb else BYPASS,
            'verified_bank_bits':len(BITS), 'validated_source_replicas':sorted(s+'~DUPLICATE' for s in sources)}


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


def reader_record(fitted_record, checkers, *, opb=False, disc=False, combined=False):
    """Keep the original fit revision and authenticate the post-fit reader independently."""
    from boards.de25nano.package.export_core_package import (
        encode_build_record, source_input_closure, verify_record_source_at_revision,
    )
    from boards.de25nano.producers.build_menu_package import require_clean_source
    from scripts.input_identity import DREAMCAST_WET_REVIEW_INPUTS, identities

    need(sum((opb, disc, combined)) <= 1, 'ambiguous historical fit')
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
        expected = (routes.COMBINED_RECORD if combined else routes.DISC_RECORD if disc else
                    routes.OPB_RECORD if opb else SAVED_RECORD)
        need(hashlib.sha256(fitted_record).hexdigest() == expected,
             'unknown historical disc record' if disc else
             'unknown historical OPB record' if opb else 'unknown historical area-fit record')
        current = source_input_closure(root, fitted['source_roots'], policy=fitted['parameters']['source_closure_policy'])
        previous = fitted['source_inputs']
        changes = {p for p in current.keys() | previous.keys() if current.get(p) != previous.get(p)}
        allowed = readers.keys() if disc or combined else readers.keys() | DREAMCAST_WET_REVIEW_INPUTS | {'scripts/input_identity.py'}
        need(changes <= allowed,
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
    from scripts.run_share import share_query_tree

    project = Path('combined/hps/project')
    exported = output/'eda-inputs'
    reports = output/'reports'
    here = Path(__file__).parent
    opb = routes.opb_fit(fitted)
    combined = routes.combined_fit(fitted)
    if opb or combined:
        tcl = here/'wet-routes.tcl'
        sta_command = routes.command(tool, copied/project, reports, fit=fitted)
        sources, files = OPB_SOURCES, {*routes.REPORTS, 'controls.tsv'}
    else:
        need(routes.area_fit(fitted), 'unknown retimed mixer fit')
        tcl = here/'wet-area-routes.tcl'
        sta_command = [str(tool),'-t',str(tcl),str(copied/project),str(reports)]
        sources, files = TENSION_SOURCES, REPORTS
    eda_command = signoff.fitted_eda_command(tool)
    model = tool.parent.parent/'eda/fv_lib/verilog/tennm/tennm_atoms.sv'
    vendor_root = model.parents[len(Path(signoff.ControllerFunctionalProof.ATOMS_REL).parts)-1]
    primitives = vendor_root/signoff.ControllerFunctionalProof.PRIMS_REL
    checkers = [tcl,Path(__file__),here/'wet_area_netlist.py',here/'wet_area_wave.py',
                here/'wet_routes_signoff.py',here/'signoff.py',here/'wet_audio_cdc_topology.py']
    if opb:
        checkers.extend([here/'wet_reset.py', here/'wet_wave_cdc.py', here/'wet-pvr-folded.tcl',
                         here/'wet_pvr_folded_physical.py', here/'wet_pvr_folded_function.py',
                         here/'wet_pvr_folded_startup.py'])
    commands = [sta_command, eda_command]
    if combined:
        clear = output/'post-clear'
        commands.append([str(tool), '-t', str(here/'signoff.tcl'), str(copied/project), str(clear),
                         'combined-post-clear'])
        checkers.extend([here/'signoff.tcl', here/'wet_reset.py', here/'wet-reset.tcl',
                         here/'wet_wave_cdc.py', here/'wet_wave_cdc.tcl', here/'wet_pvr_reset.py',
                         here/'wet-pvr-folded.tcl', here/'wet_pvr_folded_function.py',
                         here/'wet_pvr_folded_physical.py', here/'wet_pvr_folded_startup.py'])
    record = directory.parent/'build-inputs.json'
    reviewed = reader_record(record.read_bytes(), checkers, opb=opb, combined=combined)
    need(binding_for(copied) == fitted, "different native AICA query inputs")
    if collect:
        output.mkdir()
        share_query_tree(directory, exported)
        shutil.copyfile(record,output/'build-inputs.json')
        (output/'reader-build-inputs.json').write_bytes(reviewed)
        need(binding_for(exported)==fitted, "different area-fit EDA inputs")
        with (output/'native.log').open('xb') as log:
            subprocess.run(sta_command,stdout=log,stderr=subprocess.STDOUT,check=True,timeout=600)
        with (output/'eda.log').open('xb') as log:
            subprocess.run(eda_command,cwd=exported/project,stdout=log,stderr=subprocess.STDOUT,check=True,timeout=600)
        if combined:
            with (output/'post-clear.log').open('xb') as log:
                subprocess.run(commands[-1],stdout=log,stderr=subprocess.STDOUT,check=True,timeout=600)
    need(routes.sha(output/'build-inputs.json')==routes.sha(record) and not exported.is_symlink(),
         "area-fit EDA build record changed")
    reader_digest = hashlib.sha256(reviewed).hexdigest()
    need(routes.sha(output/'reader-build-inputs.json') == reader_digest, 'post-fit reader record changed')
    for tree in (directory, copied, exported):
        for name, digest in sources.items():
            signoff.verify_reviewed_source(tree/project, 'dreamcast/'+name, digest)
    diagnostics = signoff.controller_eda_binding(directory,exported)
    need(reports.is_dir() and not reports.is_symlink() and {p.name for p in reports.iterdir()}==files,
         "unexpected fitted mixer report inventory")
    hashes = {name:routes.sha(reports/name) for name in sorted(files)}
    vo = exported/project/'simulation/questa/golden_top.vo'
    need(vo.is_file() and not vo.is_symlink(), "missing final simulation export")
    net = Netlist(vo,model,primitives)
    try:
        if combined:
            proof = routes.inspect(reports, fit=fitted, net=net)
            clear_files = signoff.CombinedClearProof.FILES | {
                'controller-grid.tsv','polarity-cmp.tsv','polarity-grid.tsv'}
            need(clear.is_dir() and not clear.is_symlink() and
                 {p.name for p in clear.iterdir()}==clear_files, 'unexpected POST timing inventory')
            before = {name:routes.sha(clear/name) for name in sorted(clear_files)}
            proof['polarity'] = signoff.CombinedClearProof.inspect(
                clear, (directory/project/routes.NATIVE_DRC).read_text(), net)
            need(before == {n:routes.sha(clear/n) for n in clear_files}, 'POST timing evidence changed')
            proof['polarity']['reports_sha256'] = before
            from boards.de25nano.dreamcast import wet_audio_cdc_topology
            proof['audio_transfer'] = wet_audio_cdc_topology.inspect_city_function(net,combined=True)
        elif opb:
            from boards.de25nano.dreamcast import wet_audio_cdc_topology

            proof = routes.inspect(reports, fit=fitted, net=net)
            proof['wave_handshake'] = wet_area_wave.inspect(net, opb=True)
            proof['audio_transfer'] = wet_audio_cdc_topology.inspect_city_function(net, opb=True)
        else:
            proof = check_function(net)
            proof['wave_handshake'] = wet_area_wave.inspect(net)
            tension_registers(net)
            proof.update(physical(reports))
        identity = {'vo':net.digest,'models':net.models}
    finally:
        net.close()
    with vo.open('rb') as stream:
        need(hashlib.file_digest(stream,'sha256').hexdigest()==identity['vo'], "area-fit export changed")
    need({name:routes.sha(reports/name) for name in files}==hashes and
         binding_for(directory)==fitted and binding_for(copied)==fitted and
         signoff.controller_eda_binding(directory,exported)==diagnostics, "area-fit evidence changed")
    raw_drc = directory/project/routes.NATIVE_DRC
    drc = raw_drc.read_text()
    _, advisory = routes.split_flp_rows(drc)
    if not (opb or combined):
        proof['tension'] = tension_timing(reports, drc)
    proof['reader'] = {'revision':json.loads(reviewed)['revision'], 'record_sha256':reader_digest}
    layout = 'combined-city-controls' if combined else 'opb-retimed-controls' if opb else 'retimed-frame-bit-1-0'
    actual = {'policy':routes.POLICY,'layout':layout,'bindings':fitted,
              'inputs':{p.name:routes.sha(p) for p in [*checkers,tool,Path(eda_command[0]),model,primitives,raw_drc]},
              'reports':hashes,'commands':commands,'export':identity,'diagnostics':diagnostics,
              'proof':proof,'advisory':advisory}
    path = output/'receipt.json'
    if collect:
        path.write_text(json.dumps(actual,sort_keys=True,indent=2)+'\n')
    else:
        need(path.is_file() and not path.is_symlink() and json.loads(path.read_bytes())==actual,
             "area-fit receipt changed")
    return {'policy':routes.POLICY,'receipt_sha256':routes.sha(path),'advisory':advisory,
            'three_route_register_banks_bits':len(BITS),'exact_route_output_mappings':3*len(BITS),**proof}


# Files in the staged project corresponding to the City bus and table
# registers. Historical area fits retain the separate source set above.
CITY_TENSION_SOURCES = {
    **TENSION_SOURCES,
    'fes_sh4_bram_system.sv':'a98ca8a731107d5ab9bac16917aeaeee72c5ced52058cdb9ac31917cc826c719',
    'fes_dreamcast_pvr_config.sv':'b1562d9a957266ef2280e2ed9045a0303999581a373d3d1631ca3e9275023e69',
    'fes_dreamcast_pvr_tables.sv':'68ac8a01e5a125b50c8157d7983e9ddb315b027bdf19a29f2a15702eb02132db',
    'fes_dreamcast_sort_dma.sv':'2c6a70c4a724beba13c2eae1bcd30f1b5cd4131fe9955d59f2032d2f2afee9e4',
    'fes_sh7091_bus.sv':'0b3cb4f8f8160dfc95385be5f2b59fc940c8d7c77a5146c950d78ea14080769c',
    'fes_dreamcast_vram_axi.sv':'83e07cedef9a4c2514f2855a7c657946d5d72b6433165cdc05e5bfaa55b09e87',
}
CITY_CONES = {
    'cell':(60,'d8615366917b4028ce935225fc45c54702f033f3b9c88069179967085c4e02f7'),
    'from':(9738,'7764759b7346fa9799a7a5d142fb775654b04cfb6caf6c2197fa25b02f1dac9a'),
    'root':(13088,'e3068ee3e18703472a2206dfd3379c6483d8bee976ca8e382ed04be36d8f46b4'),
    'to':(528928,'70abe26a5e97405485e730f17458b2d8b878c21ea18f65bd649741b31b1e4ff4'),
    'path':(960,'c013268330c51231313d7c28d86bbf5274b9c2f518c49217a714ff1de5e4fdde'),
}


ROAD_CONES = {
    'cell':(47, '86c038dd4202784a8786de4883d631e505c133ccab0ec2d760d81771942b20d2'),
    'from':(8222, 'b22136e18da010a05ba113d07f9ed73f62bfdcfa809b44b723c1b576e608793d'),
    'root':(12027, '26dc442bf7e8fe7ba4ce73e055132a0e6b8390e0a57c4ff742958ed53dd3dc9e'),
    'to':(441518, '43cf66171992d2d6b2424dd595c874b878bbc075683df95f58c02259f614f777'),
    'path':(752, 'c6a3c89f8a3c3e13d6b5af31c96dc4b557546cf1d94b5eca30d35540d1b693f9'),
}


OPB_CONES = {
    'cell': (48, '07ca07d737a2998c79180861b58effd90cc7a6e26cde59bd2bd6c5a32bb08cc8'),
    'from': (8117, '18b3c7144dec759277227e5d4ad743a34e9e0f183006c5499048630077c783a0'),
    'path': (768, '1690cce737d3c87b518c9a32f095226cc0d085038af5078847ed6cc3b88f8964'),
    'root': (11076, '740b0ac22be69e90f023fc9344db4f1f617cc20f6cd9cd584d0655a1e6c3be4a'),
    'to': (457490, 'cc837031654e9deb90dd1b260bd8e98f2dd29d81f7a6380d97cb7ef55dcd5a7d'),
}


DISC_CONES = {
    'cell': (55, 'e7857d862e6d9567b000bb70d1166516f3d0e6e486aaa3b680ce72df84924411'),
    'drc': (55, '17ab7173e06ac841b9fc850ec5524947f8f8223086e7347c267ee831c1b6a4ed'),
    'feedback': (19, '9f597df3c9686fb7444193de3aaa904c34d9fe14b476d2d5d5317fa1dcb3d8c3'),
    'from': (11008, '29cac077bd5e64c93e74bfc81c3a7aad11b88e332951c2250241b5a92519b45c'),
    'path': (880, '50d7d1adca96da28d4fd5ec411ddb7e3c1d502715cf34878bc27af5c15ed6b2b'),
    'reg': (55, '153d8b581137070ac515be591713b2921d2bad5787998f86c665782380e06e30'),
    'root': (14423, '03f267feb27828416bcb777f5be177161e56b9f45e20f48967ee5d7cb02824a0'),
    'to': (481180, '8c0af213b7e4d5c49bfe3117e4fdd7d58b8e30f6a3dbbda53480220c8bc71f57'),
}



COMBINED_CONES = {
    'cell': (72, 'acdb10e898365a1beb030087a925aa3ddead0ea0943d62bc77afa3f326553c47'),
    'drc': (72, 'b8b9d1f35f02a0760a7b2fcb99fce9d0615d0766bc09331948c0146b06a5bd6a'),
    'feedback': (43, '48e7a579f5f4e845a2a954f4f2bbd09f6d265a2a870e52cedcaf26c675a4300e'),
    'from': (13218, '756348e55e93e667b11ac758f0de8a6136b58b3d3c9b6f0027106dfd0484d21b'),
    'path': (1152, 'db6e0a0843a4ca9e2e9a52a22fc9263c55a031b20e649a96d2790478d7aa814e'),
    'reg': (72, '51bfc0539bf403046354097a82f69338089665ed8f7833c69a4a41f342c1a6ae'),
    'root': (13257, 'bb7897f26d9ea0f1494337e4e9ce525ad6357190b95d24a36e250f009ae5f497'),
    'to': (567661, 'b121df963a6c4ccc64a2a6bc548f34fc02017d118813ac18bd88234c914ef78a'),
}


def combined_crossings(c):
    return {(c.cpu+'bus_state.BUS_SEND', MACHINE+sink) for sink in (
        'channel0_owner.SORT_DEVICE', 'channel0_owner.G2_DEVICE~RTM_2', 'channel0_owner.G2_DEVICE~RTM_3',
        'pvr_dma|beat[1]~RTM_9', 'sort_dma|state[0]~RTM_13')}


def city_advisories(drc, *, road=False, opb=False, disc=False,combined=False):
    from boards.de25nano.dreamcast.wet_pvr_folded_physical import inventory
    from boards.de25nano.scanout import machine_findings

    names = {MACHINE+stem for stem in (
        'channel0_owner.SORT_DEVICE', 'external_memory.sq_request', 'g2|write_data', 'g2|write_word',
        'pvr_bus|pending','pvr_bus|pio_write','pvr_config|Mux_32','pvr_config|command_pending',
        'pvr_config|render_pending','pvr_config|write_slot','pvr_owned','pvr_owner',
        'renderer.port_valid','renderer.ta_pending','sort_dma|state',
        'staged_sq.slot|committed','staged_sq.slot|write_lane',
    )} | {G+'console|'+stem for stem in ('pvr_tables|pending','vram|fault','vram|region_snoop','vram|region_snoop_line')}
    need(sum((road,opb,disc,combined))<=1, 'ambiguous City bus layout')
    if disc:
        names -= {G+'console|pvr_tables|pending',MACHINE+'pvr_bus|pending',MACHINE+'pvr_bus|pio_write'}
        names.update(MACHINE+stem for stem in ('channel0_owner.PVR_DEVICE','pvr_dma|beat','pvr_dma|state.REQUEST',
                                               'pvr_dma|state.TRANSFER','renderer.texture_write_word',
                                               'staged_sq.slot|reduce_or_1'))
        names.add(G+'console|vram|vram_owner')
    if road or opb:
        names.remove(G+'console|pvr_tables|pending')
    if road:
        names.update((MACHINE+'renderer.framebuffer|write_valid', MACHINE+'renderer.snoop_armed',
                      G+'console|vram|vram_owner'))
    if combined:
        names.update(MACHINE+stem for stem in (
            'pvr_mem_write','pvr_bus|owner.PIO','pvr_dma|beat','pvr_dma|state.REQUEST','pvr_dma|state.TRANSFER',
            'channel0_owner.G2_DEVICE','channel0_owner.PVR_DEVICE','renderer.select_direct','renderer.select_port',
            'renderer.select_texture','renderer.select_writer','renderer.snoop_armed'))
    _,rows = machine_findings.table(drc,'TMC-20602')
    # Both direct owner.PIO registers are already timed in the common sidecar.
    selected = [r for r in rows if r[0].partition('~')[0].partition('[')[0] in names]
    if combined:
        from boards.de25nano.dreamcast.signoff import pvr_tension_endpoints
        owners = {MACHINE+"pvr_bus|owner.PIO"+s for s in ("","~DUPLICATE")}
        need(owners <= set(pvr_tension_endpoints(drc)), "missing common PIO timing")
        selected = [r for r in selected if r[0] not in owners]
    total = 406 if road else 519
    expected = ((47, '5d31b5204477e2f91db82855495fc7c78eaace826a110456094563a7a65cd7e6') if road else
                (60,'9ae331b10eca2cab3201f903b5837d4abbf7b426ac315b6d7fed6f9edb75755a'))
    if combined:
        total, expected = 361, COMBINED_CONES["drc"]
    if disc:
        total, expected = 498, DISC_CONES['drc']
    if opb:
        total, expected = 613, (48, '48510ea67f082c09e4b279e2b95f9f2f1cd3ae6c7762abd6af0a8096e0418f26')
    need(len(rows)==total and len({r[0] for r in rows})==total and all(not r[-1] for r in rows) and
         inventory('\t'.join(r) for r in selected)==expected,
         'changed City bus tension advisory set')
    return selected


def city_route_report(path,advisories,*,road=False,opb=False,disc=False,combined=False):
    from boards.de25nano.dreamcast.wet_pvr_folded_physical import CLOCK_ROOT, inventory

    names = {row[0] for row in advisories}
    expected = COMBINED_CONES if combined else DISC_CONES if disc else OPB_CONES if opb else ROAD_CONES if road else CITY_CONES
    need(len(names)==expected['cell'][0] and path.is_file() and not path.is_symlink() and path.stat().st_size<=110*1024*1024,
         'wrong City route count or file')
    cells, clocks, asyncs = {}, set(), set()
    cones = {k:defaultdict(set) for k in ('root','from','to')}
    paths = {}
    with path.open() as stream:
        for line in stream:
            row = line.rstrip('\n').split('\t')
            tag = row[0]
            if tag=='path':
                key = tuple(row[1:5])
                need(len(row)==11 and key not in paths, 'malformed or duplicate City route timing')
                paths[key] = row[5:]
                continue
            need(len(row)>=3 and row[1] in names,'unexpected City route node')
            name = row[1]
            if tag=='cell':
                need(len(row)==4 and name not in cells and row[2] in ('tennm_ff','tennm_ff_hipi'),
                     'invalid City route cell')
                cells[name] = row[2:]
            elif tag=='clocks':
                need(name not in clocks and row[2:]==[routes.H], 'wrong City route clock')
                clocks.add(name)
            elif tag=='async':
                need(name not in asyncs and row[2:]==['2340' if combined else '2688' if disc else '2706' if opb else '2707' if road else '2673','0'], 'wrong City async census')
                asyncs.add(name)
            else:
                need(tag in cones and len(row)==(4 if tag=='root' else 3), 'malformed City register cone')
                payload = '\t'.join(row[2:])
                items = cones[tag][name]
                need(payload not in items, 'repeated City register neighbor')
                items.add(payload)
    need(set(cells)==clocks==asyncs==names and
         inventory('\t'.join([n,*v]) for n,v in cells.items())==expected['cell'], 'changed City route placement')
    for tag,group in cones.items():
        need(set(group)==names and inventory(n+'\t'+p for n in group for p in group[n])==expected[tag],
             'changed City route cone '+tag)
    incoming, outgoing = cones['from'], cones['to']
    for n,roots in cones['root'].items():
        need('clk\t'+CLOCK_ROOT in roots and {p.split('\t')[1] for p in roots}==incoming[n],
             'City register and pin inputs disagree')
    minima = city_route_timing(paths,names,incoming,outgoing,road=road,opb=opb,disc=disc,combined=combined)
    controllers = sorted({n for group in incoming.values() for n in group if n.startswith(G+'controller_sync[')})
    feedback = {n for n in names if n in outgoing[n]}
    need(inventory(feedback)==(COMBINED_CONES['feedback'] if combined else DISC_CONES['feedback'] if disc else
                               (12, '1ce05a8f77bf1dfddd406d4c75cbf8c089a8345be50dd62fcf0c0c8270ed74cb') if opb else
                               (8, '28d9d63df6f8e1209d48dd2c07ee18534806a77da243c13c50cf39400b836486') if road else
                               (18,'970542e55b88d8e1ff1d080ac707418cbdc9621c1b7aa1352ba90d773e860ee1')),
         'different City feedback inventory')
    extra = {}
    if road or opb or disc or combined:
        minima, extra['crossings'] = minima
    return {**extra,'endpoints':sorted(names),'timing_rows':len(paths),'minimum_ns':minima,'controllers':controllers,
            'feedback':sorted(feedback),'async_loads':0,'fanout_edges':sum(map(len,outgoing.values()))}, outgoing


def city_route_timing(paths,names,incoming,outgoing,*,road=False,opb=False,disc=False,combined=False):
    from boards.de25nano.dreamcast.wet_pvr_folded_physical import CityLinks as c, inventory

    sent = {MACHINE+f'sort_dma|state[{i}]~DUPLICATE' for i in range(4)} | {MACHINE+'channel0_owner.SORT_DEVICE'}
    sq = MACHINE+'external_memory.sq_request'
    need(set(paths)==set(product(routes.CORNERS,('from','to'),names,('setup','hold'))),
         'missing City route timing at a corner or direction')
    minima = {}
    if road or opb or disc or combined:
        from boards.de25nano.dreamcast.wet_pvr_folded_physical import RoadLinks, OpbLinks, DiscLinks
        crossings = combined_crossings(c) if combined else set((DiscLinks if disc else OpbLinks if opb else RoadLinks).routing)
    observed = []
    for (corner,direction,n,kind),(src,dst,fc,tc,margin,route) in paths.items():
        points = route.split(';')
        if road or opb or disc or combined:
            need(tc==routes.H and fc in (routes.H,c.cpu_clock), 'wrong road route clocks')
            if fc==c.cpu_clock:
                need(direction=='to' and kind=='setup' and (src,dst) in crossings, 'wrong road SH-4 issuer')
                observed.append([corner,src,dst,margin])
        else:
            send = direction=='to' and kind=='setup' and n in sent|{sq}
            need(fc==(c.cpu_clock if send else routes.H) and tc==routes.H,'wrong City route clocks')
            if send:
                expected = (c.cpu+'bus_sq~RTM_4',MACHINE+'system_cpu|bus_mux|mem_sq|combout') if n==sq else (
                    c.send,c.cpu+'mem_valid|combout')
                need(src==expected[0] and expected[1] in points, 'wrong City SQ or sort issuer')
        need((src==n and dst in outgoing[n]) if direction=='from' else (dst==n and src in incoming[n]),
             'City route escaped register cone')
        launch = src+'|q'
        need(points[:2]==[src,launch] and points[-1]==dst and
             points[-2].startswith(dst.removesuffix('~reg0')+'|'), 'wrong City path pins')
        label = direction+'/'+kind
        value = routes.slack(margin)
        minima[label] = min(value,minima.get(label,value))
    need(inventory('\t'.join([*k,*v]) for k,v in paths.items())==(COMBINED_CONES if combined else DISC_CONES if disc else OPB_CONES if opb else ROAD_CONES if road else CITY_CONES)['path'],
         'changed City route through intermediate pins')
    result = {k:str(v) for k,v in minima.items()}
    if road or opb or disc or combined:
        need(len(observed)==(20 if combined else 36 if disc else 20 if opb else 14) and {(a,z) for _,a,z,_ in observed}==crossings,
             'missing SH-4 routing measurements')
        return result, sorted(observed)
    return result


def city_route_function(net,names,*,road=False,opb=False,disc=False,combined=False):
    """Match final register modes, G2 address steering and SH-4 store queue issue."""
    from boards.de25nano.dreamcast.wet_pvr_folded_physical import CityLinks as c, PLL, inventory

    b = net.b
    var,both,inv = b.var,b.both,b.invert
    def comb(n):
        return net.signal(net.cell(n)[2]['combout'])

    def direct(pins,port,driver):
        need(net.signal(pins[port])==var(driver),'changed City driver on '+port)

    rows = []
    g2, replica = set(),set()
    for name in sorted(names):
        pins = net.clocked(name,CLOCK)
        rows.append('\t'.join([name,*(net.resolve(pins[k])[1] for k in ('d','ena','sclr'))]))
        if name.startswith(MACHINE+'g2|'):
            stem = name.partition('~')[0]
            bit = int(stem.split('[')[1][:-1])
            carrier = stem+('~DUPLICATE.comb' if '~DUPLICATE_' in name else '~.comb')
            if combined and '~RTM_3_' in name:
                need(bit==2, 'unexpected G2 predecode')
                carrier=stem+'~RTM_3.comb'
            if opb and bit in (0,5):
                need(name==stem, 'unexpected routed G2 input')
                inputs = pins
            else:
                direct(pins,'d',carrier)
                inputs = net.clocked(carrier,CLOCK,bypass=True)
                need(net.signal(pins['sclr'])==0 and net.signal(pins['ena'])==1,
                     'wrong G2 receiver controls')
            data = MACHINE+'wdata[31]' if stem.endswith('write_data[31]') else MACHINE+f'addr[{bit+2}]'
            if bit in ((1,3,4,31) if combined else (0,1,5,31) if disc else (3,4,5) if opb else (4,5) if road else (2,4)):
                data += '~DUPLICATE'
            if combined and '~RTM_3_' in name:
                # The fitted G2 bit drives a predecoded table. Check every
                # aligned address, including off-set values, after copy proof.
                decode=MACHINE+'pvr_config|Mux_32~2xsyn'
                need(net.resolve(inputs['d'])[::2]==(False,(decode,'combout')), 'wrong G2 predecode driver')
                terms = [MACHINE+f'addr[{i}]' for i in range(2,9)]
                aliases = {n+suffix:n for n in terms for suffix in ('','~DUPLICATE')}
                value = comb(decode)
                need(b.support(value) <= set(aliases), 'G2 predecode escaped address bits')
                accepted = {0x20,0x2c,0x30,0x78,0x7c,0x80,0x84,0x88,0x98,0xbc,0xc0,0x118,0x124,0x128,
                            0x12c,0x130,0x13c,0x140,0x160,0x164}
                for address in range(0,512,4):
                    v=value
                    while v>=2:
                        label,low,high=b.nodes[v]
                        v=high if address & (4<<terms.index(aliases[label])) else low
                    need(v==int(address in accepted), 'wrong G2 predecode')
            else:
                direct(inputs,'d',data)
            need(net.signal(inputs['ena'])==comb(MACHINE+'c2dma|write_reg~0') and
                 net.signal(inputs['sclr'])==0,
                 'wrong G2 register controls')
            g2.add(name)
        if name.startswith(c.vram+'region_snoop_line[') and name.endswith('~DUPLICATE'):
            replica.add(name.removesuffix('~DUPLICATE'))
    if combined:
        need(inventory(rows)==COMBINED_CONES['reg'], 'changed combined register inputs')
        net.replicas(replica | {MACHINE+'wdata[31]',*(MACHINE+f'addr[{i}]' for i in (3,5,6,8))},CLOCK)
        clk = PLL+'~O_OUT_CLK0'
        sq = c.cpu+'bus_sq~RTM'
        fetch = c.cpu+'bus_fetch~RTM_'
        fill = c.cpu+'icache|fill_word[2]~RTM_'
        terms = [sq,sq+'_1',*(fetch+str(i) for i in range(3,7)),fill+'14',fill+'15']
        drivers = [sq+'UX',c.cpu+'stage[19]',*(c.cpu+n for n in
                   ('i8700~0','icache|i1163~2','fetch_read_ready~0','bus_fetch~0','i8944~4xsyn','store_accepted~0xsyn'))]
        for n,driver in zip(terms,drivers,strict=True):
            pins = net.clocked(n,clk)
            port='q' if driver==c.cpu+'stage[19]' else 'combout'
            need(net.resolve(pins['d'])[::2]==(False,(driver,port)) and
                 (pins['ena'],pins['sclr'])==('vcc','gnd'), 'wrong SQ retiming or hold')
        net.clocked(c.cpu+'stage[19]',clk)
        net.replicas({c.cpu+'bus_state.BUS_IDLE'},clk)
        prior,request,blocked,miss,ready,idle,stall,store = map(var,terms)
        select = both(idle,b.either(inv(blocked),both(miss,inv(ready),inv(stall),inv(store))))
        need(comb(c.cpu+'bus_fetch~0xsyn')==select, 'wrong combined SQ gate')
        issued = b.select(select,request,prior)
        mux = MACHINE+'system_cpu|bus_mux|'
        net.clocked(mux+'state.POST',CLOCK)
        net.replicas({mux+'dma_owner'},CLOCK)
        need(comb(sq+'UX')==issued and
             comb(mux+'mem_sq')==b.either(var(mux+'state.POST'),both(issued,inv(var(mux+'dma_owner~DUPLICATE')))),
             'wrong combined store queue issue')
        return {'registers':len(rows),'g2_receivers':len(g2),'snoop_replicas':len(replica),'sq_inputs':len(terms)}
    if opb or disc:
        if disc:
            need(inventory(rows)==DISC_CONES['reg'], 'different disc register data, enable or clear')
            net.replicas(replica|{MACHINE+'wdata[31]',*(MACHINE+f'addr[{i}]' for i in (2,3,7))},CLOCK)
        else:
            need(inventory(rows)==(48,'709d9bb245caa948f7abeef39d0c86dfbf61dc61e872aa21e9e7649afe55cf94'),
                 'different OPB register data, enable or clear')
            net.replicas(replica|{MACHINE+f'addr[{i}]' for i in (5,6,7)},CLOCK)
        # Store-queue selection stays registered on this placement.
        sq = c.cpu+'bus_sq'
        mux = MACHINE+'system_cpu|bus_mux|'
        pins = net.clocked(sq,PLL+'~O_OUT_CLK0')
        direct(pins,'d',c.cpu+'stage[19]')
        net.clocked(c.cpu+'stage[19]',PLL+'~O_OUT_CLK0')
        fetch = net.clocked(c.cpu+'bus_fetch',PLL+'~O_OUT_CLK0')
        gate = c.cpu+'bus_fetch~0'
        issued = both(var(sq),inv(var(mux+'dma_owner')))
        if disc:
            net.replicas({mux+'dma_owner'},CLOCK)
            net.clocked(mux+'state.POST',CLOCK)
            issued = b.either(var(mux+'state.POST'),both(var(sq),inv(var(mux+'dma_owner~DUPLICATE'))))
        need(net.resolve(pins['ena'])==net.resolve(fetch['ena'])==(False,gate+'_combout',(gate,'combout')) and
             net.signal(pins['sclr'])==net.signal(fetch['sclr'])==0 and
             comb(mux+'mem_sq')==issued, 'wrong registered store queue issue')
        return {'registers':len(rows),'g2_receivers':len(g2),'snoop_replicas':len(replica),'sq_inputs':3 if disc else 2}
    sq = c.cpu+'bus_sq~RTM'
    if road:
        need(inventory(rows)==(47,'c35a14659e03428fe07e66200ce38175934e553485b75e2c675f1424804d047d'),
             'different road FF data, enable or clear')
        net.replicas(replica|{MACHINE+'addr[6]',MACHINE+'addr[7]'},CLOCK)
        icache = c.cpu+'icache|fill_word[0]~RTM_'
        terms = [sq,sq+'_2',sq+'_3',c.cpu+'icache|state.REPLY~RTM_1',icache+'8',icache+'11',
                 icache+'10DUPLICATE',c.cpu+'bus_fetch~RTM_2']
    else:
        need(inventory(rows)==(60,'d31286126f6db74f0e1f0f69a69216069de1c200f8efb10e845004d89420314e'),
             'different City FF data, enable or clear')
        net.replicas(replica,CLOCK)
        terms = [sq,sq+'_2',sq+'_3',sq+'_4',sq+'_5',sq+'_6DUPLICATE',sq+'_7',c.cpu+'bus_fetch~RTM_2']
    for n in terms:
        net.clocked(n,PLL+'~O_OUT_CLK0')
    prior,request,stop,hold,gate,mask,busy,fetch = map(var,terms)
    select = both(gate,inv(stop),b.either(inv(fetch),both(inv(mask),inv(busy),inv(hold))))
    issued = b.select(select,request,prior)
    mux = MACHINE+'system_cpu|bus_mux|'
    if road:
        pins = net.clocked(sq,PLL+'~O_OUT_CLK0')
        need(net.signal(pins['d'])==issued and net.signal(pins['sclr'])==0 and net.signal(pins['ena'])==1,
             'wrong store queue feedback')
    owner = mux+('dma_owner' if road else 'dma_owner~DUPLICATE')
    need(comb(c.cpu+'bus_fetch~0')==select and comb(sq+'UX')==issued and
         comb(mux+'mem_sq')==both(issued,inv(var(owner))), 'wrong CPU store queue issue gate')
    return {'registers':len(rows),'g2_receivers':len(g2),'snoop_replicas':len(replica),'sq_inputs':len(terms)}
