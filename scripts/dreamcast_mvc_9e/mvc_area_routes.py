"""Placement-specific additions to wet_area_routes for the Marvel polygon-read fit."""
from boards.de25nano.dreamcast.wet_area_routes import *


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
        g2 = both(port(A+'g2_selected~0'),
                  port(MACHINE+'aica_rtc|selected~0xsyn'),
                  port(g2bus+'port_valid~0xsyn'),
                  port(G+'console|wave_service|group_route'))
        need(lut('i10~0')==inv(g2), 'wrong G2 request gating')
        net.cutpoints[net.cell(A+'i10~0')[2]['combout']]=A+'i10~0'
        net.signal.cache_clear()
        g2=inv(var(A+'i10~0'))
        choose=both(arm,inv(both(g2,var(A+'last_arm'))))
        request=either(arm,g2)
        address=both(inv(reset),port(A+'i53275~1'),request)
        for n, want in [('select_arm~0',choose),('i20',request),('i52699~0',address)]:
            actual=lut(n)
            if actual!=want:
                print(n,'extra',sorted(b.support(actual)-b.support(want)),'missing',sorted(b.support(want)-b.support(actual)),flush=True)
        need(lut('select_arm~0')==choose and lut('i20')==request and lut('i52699~0')==address,
             'wrong register arbitration')
        high=port(A+'cpu|address[0]~17')
        partial=port(A+'reduce_nor_5~1')
        wide=port(A+'reduce_nor_5~0')
        odd=port(A+'i31~0')
        lanes=(either(inv(partial),both(inv(high),inv(odd))),
               either(inv(partial),both(inv(high),either(odd,wide))))
        for i,suffix in enumerate(('0','3')):
            mask=port(g2bus+'port_mask[0]~'+suffix)
            need(lut(('i52780~0','i52780~11xsyn')[i])==mux(choose,lanes[i],mask),'wrong joint byte lane '+str(i))
        cpu = {}
        for bit, suffix in zip(routes.DISC_DATA, (0, 3, 5, 7, 10, 2, 4, 6, 15), strict=True):
            driver = A + f'cpu|wdata[0]~{suffix}'
            inputs = {net.resolve(wire)[1] for pin, wire in net.cell(driver)[2].items()
                      if pin.startswith('data')}
            cpu_root = A + 'cpu|'
            gpr = cpu_root + ('registers_rtl_0|auto_generated|altera_syncram_impl1|'
                              f'ram_block2a{bit}_PORTBDATAOUT_bus')
            need({root for root in inputs if root.startswith(cpu_root + 'mem_data[')}
                 == {cpu_root + f'mem_data[{bit}]'}, 'wrong ARM memory data lane')
            need({root for root in inputs if root.endswith('_PORTBDATAOUT_bus')}
                 == {gpr}, 'wrong ARM register file data lane')
            cpu[bit] = port(driver)
        need(lut('i52812~3')==both(choose,partial,odd),'wrong low byte shift')
        for i,suffix in zip(routes.DISC_DATA,(0,6,7,5,10,2,3,4,23),strict=True):
            value=both(cpu[i],inv(both(partial,high))) if i<5 else mux(
                partial,both(inv(high),mux(odd,cpu[i-8],cpu[i])),cpu[i])
            other=port(g2bus+'port_wdata[0]~'+str(suffix))
            actual=lut('i52812~'+WIDTH_FIELDS[i][1]); want=mux(choose,value,other)
            if actual!=want: print('payload',i,'extra',sorted(b.support(actual)-b.support(want)),'missing',sorted(b.support(want)-b.support(actual)),flush=True)
            need(lut('i52812~'+WIDTH_FIELDS[i][1])==mux(choose,value,other),'wrong joint payload '+str(i))
    finally:
        net.cutpoints.clear()
        net.signal.cache_clear()

WIDTH_FIELDS = {0:(3,'2'),1:(6,'6'),2:(7,'7'),3:(5,'5'),4:(10,'10'),
                8:(11,'69xsyn'),9:(12,'74xsyn'),10:(13,'79xsyn'),11:(18,'104xsyn')}

def area_transitions(net):
    """Recover the registered MMIO grant and verify all four 144-bit route banks."""
    b=net.b
    var, inv, both, either, mux=b.var,b.invert,b.both,b.either,b.select
    def lut(name):
        return net.signal(net.cell(A+name)[2]['combout'])
    def cap(name, source, port='combout'):
        if name.startswith('data['):
            name = name.replace('~RTM', '~LRTM')
        return disc_input(net,A+name,A+source,port=port)
    wave = G+'console|wave_service|'
    reset = inv(both(var(G+'calibration_sync[1]'),var(G+'controller_sync[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X80_Y27_N0_I25_dff'),
                     var(G+'fabric_reset|sync_regs[1]'),var(G+'console|boot_loader|running'),
                     inv(var(wave+'reset_pending~DUPLICATE'))))
    need(net.signal(net.cell(wave+'audio_muted~0')[2]['combout'])==inv(reset), 'wave release')
    joint_steering(net, reset)
    state_root='state.REGISTERS~LRTM'
    wr='write_access~RTM'
    select=cap(wr+'_4','select_arm~0')
    prefix='arm_owner~RTM_6LRTM'
    def through(name, carrier, source, port='combout'):
        disc_input(net,A+carrier,A+source,bypass=True,port=port)
        return cap(name,carrier,'q')
    enabled=through(prefix+'_8_Duplicate',prefix+'_8.comb','i52699~0')
    request=through(prefix+'_7_Duplicate',prefix+'_7.comb','i20')
    last=through(prefix+'_Duplicate',prefix+'.comb','last_mixer~DUPLICATE','q')
    no_wave=disc_input(net,A+prefix+'_9',M+'wave_valid~0')
    miss=cap(prefix+'_10','accept_local_voice~4')
    grant=both(enabled,either(inv(miss),no_wave,both(request,last)))
    need(lut('arm_owner~0')==grant,'wrong registered mixer grant')

    old=cap(state_root,'i53271~6')
    valid=inv(cap(state_root+'_3','i53271~3xsyn'))
    no_arm=cap(state_root+'_4','i53271~4')
    no_g2=cap(state_root+'_5','i53271~5')
    arm_io=inv(cap(state_root+'_1','cpu|address[23]~13'))
    g2_io=disc_input(net,A+state_root+'_2',wave+'reduce_nor_8')
    state=both(valid,either(both(inv(no_arm),inv(no_g2),old),
                            both(inv(no_arm),no_g2,arm_io),both(no_arm,inv(no_g2),g2_io)))
    need(lut('i53271~6')==state,'wrong CPU/G2 state feedback')
    def feedback(field,source,value,suffix):
        prior=cap(field+suffix,source)
        result=mux(grant,value,prior)
        need(lut(source)==result,'wrong registered feedback '+field)
        return result
    write=feedback('write_access','write_access~0',inv(mux(select,cap(wr+'_2','cpu|write~0'),
                   disc_input(net,A+wr+'_3',MACHINE+'g2_bus|port_write~0'))),'~RTM')
    lanes=[feedback(f'lanes[{i}]',f'lanes[{i}]~RTMUX',cap(f'lanes[{i}]~LRTM_{i+3}',source),'~LRTM')
           for i,source in enumerate(('i52780~0','i52780~11xsyn'))]
    shifted=cap('data[0]~LRTM_2','i52812~3')
    data={}
    for i,(index,suffix) in WIDTH_FIELDS.items():
        value=cap(f'data[{i}]~LRTM_{index}','i52812~'+suffix)
        data[i]=feedback(f'data[{i}]',f'data[{i}]~RTMUX',both(value,inv(shifted)) if i<5 else value,'~LRTM')
    threshold=var(A+'control|phase[2]')
    phases=(7,10,22,23,24)
    for i in range(3,27):
        op=both if 99955900 & (1<<i) else either
        threshold=op(var(A+f'control|phase[{i}]'+('~DUPLICATE' if i in phases else '')),threshold)
    phase=lut('control|LessThan_0~7xsyn')
    if phase!=inv(threshold):
        print('threshold supports',sorted(b.support(phase)-b.support(threshold)),sorted(b.support(threshold)-b.support(phase)),flush=True)
    need(phase==inv(threshold),'wrong phase threshold')
    start=either(reset,both(var(A+'state.CLEAR'),inv(var(M+'state.IDLE')),threshold))
    need(lut('i1823~0')==start,'wrong frame start')
    program=either(*(var(W+f'effect|regs|program_words[{i}]') for i in range(10)))
    dsp=W+'effect|dsp|'
    flag=dsp+'unsupported~.comb'
    flag_copy=dsp+'unsupported~DUPLICATE.comb'
    ff=net.clocked(flag,CLOCK,bypass=True)
    clone=net.clocked(flag_copy,CLOCK,bypass=True)
    need(all(net.resolve(w)==net.resolve(clone[k]) for k,w in ff.items() if k!='q'),'different DSP carriers')
    dry=net.signal(net.cell(M+'i27792~5')[2]['combout'])
    finish=either(reset,both(dry,inv(var(W+'frame_drop')),inv(var(W+'deferred_begin~DUPLICATE')),
                              either(inv(var(W+'frame_wet')),program),inv(var(flag_copy))))
    need(lut('i2107~0')==finish,'wrong sample acceptance')
    done=var(dsp+'sample_done')
    load=both(inv(reset),done,inv(var(flag)),inv(var(W+'output_mix|state.IDLE~DUPLICATE')),var(W+'pending'))
    need(lut('wet_audio.output_mix|effects[15][15]~0')==load,'wrong DSP load')
    copies={A+f'control|phase[{i}]' for i in phases}
    copies.update({G+'console|boot_loader|running',W+'deferred_begin'})
    address_roots={A+f'access_address[{i}]' for i in range(2,15)}
    copies.update(n for n in address_roots if n+'~DUPLICATE' in net.where)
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
