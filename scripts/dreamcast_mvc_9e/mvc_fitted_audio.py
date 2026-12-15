"""Placement-specific additions to wet_audio_cdc_topology for the Marvel polygon-read fit."""
from boards.de25nano.dreamcast.wet_audio_cdc_topology import *

COMBINED_TICK = {BASE + 'lock_sync'} | {BASE + f'serializer|phase[{i}]' for i in range(8)}


def verify_sample_tick(net, tick, *, opb=False, disc=False, combined=False):
    """Prove the asynchronous lock clear and the exact serializer phase tap."""
    pll, index = PLL[AUDIO]
    pins = {'clk': pll + '~O_OUT_CLK' + index,
            'asdata': 'vcc', 'clrn': BASE + 'lock_sync~q', 'aload': 'gnd', 'sclr': 'gnd',
            'sload': 'gnd', 'ena': 'vcc', 'sclr1': 'gnd', 'devclrn': 'devclrn', 'devpor': 'devpor'}
    phases = DISC_PHASES if disc else OPB_PHASES if opb else {PHASE_2: BASE + 'serializer|add_0~6_sumout'}
    if combined:
        phases = {BASE+f'serializer|phase[{i}]':BASE+f'serializer|add_0~{adder}_sumout'
                  for i,adder in ((1,1),(2,6),(3,21),(4,26),(5,11),(6,31),(7,16))}
        phases[BASE+"serializer|phase[0]"]=BASE+"serializer|phase[0]~xsyn_combout"
    for phase, data in phases.items():
        bit = int(phase.split("[")[-1][0])
        variants = ((phase, phase),)
        if not combined or bit in (0, 2, 5):
            variants += ((phase + '~DUPLICATE', phase + '~DUPLICATE_q'),)
        for n, q in variants:
            kind, params, ports = net.cell(n)
            need(kind == 'tennm_ff' and params == {'is_wysiwyg': '"true"', 'power_up': '"low"'} and
                 ports == {**pins, 'd': data, 'q': q}, 'wrong serializer phase register ' + n)
    # fes_audio_i2s asserts sample_tick only while locked at phase 0xff.
    need(net.signal(net.cell(tick)[2]['combout']) == net.b.both(*(net.b.var(n) for n in sorted(COMBINED_TICK if combined else DISC_TICK if disc else OPB_TICK if opb else ROAD_TICK))),
         'wrong serializer sample tick')

def inspect_city_function(net, *, road=False, opb=False, disc=False, combined=False):
    """Check the City register equations on the same final export as the controller.

    The physical source_hold bit is active low. Treat serializer tick and
    the wave service run enable as independent inputs on every edge.
    """
    b = net.b
    def var(name):
        return b.var(BASE+name)
    muted = 'dreamcast_guest|console|wave_service|audio_muted~0'
    tick = BASE+'serializer|sample_tick~1'
    need(sum((road,opb,disc,combined)) <= 1, 'ambiguous fitted audio logic')
    if opb or disc:
        net.replicas({BASE+'rate|pair_valid'}, PLL[HOLLY][0]+'~O_OUT_CLK1')
    if road or opb or disc or combined:
        verify_sample_tick(net, tick, opb=opb, disc=disc, combined=combined)
    for name in (muted,tick):
        net.cutpoints[net.cell(name)[2]['combout']] = name
    net.signal.cache_clear()
    live = b.both(b.var(muted),var('lock_source[1]'))
    valid = b.both(live,var('rate|pair_valid~DUPLICATE' if opb or disc else 'rate|pair_valid'))
    take = b.select(var('request_sync'),b.invert(var('acknowledge')),var('acknowledge'))
    capture = b.select(var('ack_sync'),var('request'),b.invert(var('request')))

    def verify(name, clock, data, enable=1, clear=0):
        pll,index = PLL[clock]
        pins = net.clocked(BASE+name,pll+'~O_OUT_CLK'+index)
        need(net.cell(BASE+name)[1]['power_up']=='"low"', 'wrong audio power-up '+name)
        for pin,want in [('d',data),('ena',enable),('sclr',clear)]:
            need(net.signal(pins[pin])==want, 'wrong fitted audio equation '+name+'/'+pin)

    for src,meta,sync,_,clk in CHAINS:
        verify(meta,clk,var(src))
        verify(sync,clk,var(meta))
    toggle = b.both(capture,b.var(tick))
    verify('request',AUDIO,b.select(toggle,b.invert(var('request')),var('request')))
    if combined:
        # ENA is request_sync XOR acknowledge. When disabled, the held
        # value is already exactly the next acknowledge.
        need(b.select(take,var('request_sync'),var('acknowledge'))==var('request_sync'),
             'changed acknowledge next state')
    verify('acknowledge',HOLLY,var('request_sync'),take if combined else 1)
    verify('source_hold',HOLLY,b.both(live,b.either(var('source_hold'),b.both(take,valid))))
    verify('pcm_current',AUDIO,capture)
    for bit in range(32):
        held = f'held_sample[{bit}]'
        verify(held,HOLLY,var(f'rate|pair_{"r" if bit<16 else "l"}[{bit%16}]'),take,b.invert(b.both(live,var("rate|pair_valid")) if combined else valid))
        verify(f'pcm[{bit}]',AUDIO,var(held),capture)
    def driver(name,pin):
        inverse,_,source = net.resolve(net.cell(BASE+name)[2][pin])
        need(not inverse and source and source[1]=='combout', 'invalid City audio LUT driver '+name+'/'+pin)
        return source[0]

    return {'held_enable':driver('held_sample[0]','ena'),'capture_enable':driver('pcm[0]','ena'),
            'held_sync_clear':driver('held_sample[0]','sclr'),
            'pcm_lanes':32,'control_chains':len(CHAINS),'source_hold_driver':driver('source_hold','d')}
