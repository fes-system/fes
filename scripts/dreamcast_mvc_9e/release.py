from census import *
from boards.de25nano.dreamcast import wet_pvr_folded_startup as start, wet_pvr_reset as w
def inspect(net,d):
    g=rr.G
    b=net.b
    var,both,inv=b.var,b.both,b.invert
    def ff(n,bypass=False):return net.clocked(n,route.CLOCK,bypass=bypass)
    f0=g+'fabric_reset|sync_regs[0]'
    f1=w.WRITER_SOURCE
    init=g+'fabric_reset|async_reset_n'
    lock=start.PLL+'_LOCK_driver'
    saved=net.cutpoints.copy()
    net.cutpoints.update({n:n for n in (start.CONF,lock)})
    net.signal.cache_clear()
    for n in (f0,f1):
        k,params,p=net.cell(n)
        assert k=='tennm_ff' and params=={'is_wysiwyg':'"true"','power_up':'"dont_care"'}
        assert p['clk']==route.CLOCK and p['ena']=='vcc'
        assert all(p[i]=='gnd' for i in ('sclr','sload','sclr1','aload'))
        assert net.signal(p['clrn'])==both(var(lock),inv(var(start.CONF)))
        assert net.signal(p['d'])==(1 if n==f0 else var(f0))
    pairs=[(f0,f1)]
    for dst,source in [(s.CAL_READY,g+'calibration|r_cal_done_rst_n'),(s.CONTROLLER_READY,g+'memory|emif_lpddr4b|emif_qsys_emif_ddr4a_0|emif_arch_top|arch_emif_0.arch0_1ch_per_io.arch_0|lock_sync_inst|dreg[1]')]:
        meta=dst[:-2]+'0]'
        replicas=sorted(n for n in net.where if n.startswith(dst+'~DUPLICATE'))
        if dst==s.CONTROLLER_READY:
            carrier=dst+'~DUPLICATE.comb'
            assert len(replicas)==6 and carrier in replicas
            pins=ff(carrier,True)
            reference=ff(dst)
            assert all(net.resolve(pin)==net.resolve(reference[key]) for key,pin in pins.items() if key!='q')
            for n in set(replicas)-{carrier}:
                p=ff(n)
                assert p['ena']=='vcc' and p['sclr']=='gnd'
                assert net.resolve(p['d'])[::2]==(False,(carrier,'q'))
        else:
            assert not replicas
        for name,src in [(meta,source),(dst,meta)]:
            p=ff(name)
            assert net.resolve(p['d'])[::2]==(False,(src,'q'))
            assert p['ena']=='vcc' and net.signal(p['sclr'])==inv(var(f1))
            pairs.append((f1,name))
        pairs.append((meta,dst))
    boot=g+'console|boot_loader|running'
    net.replicas({boot},route.CLOCK)
    for n in (boot,boot+'~DUPLICATE'):
        p=ff(n)
        assert net.signal(p['sclr'])==inv(var(f1)) and p['ena']=='vcc'
        pairs.append((f1,n))
    def lut(n):return net.signal(net.cell(n)[2]['combout'])
    live=both(*(var(n) for n in (boot+'~DUPLICATE',s.CAL_READY,s.CONTROLLER_READY,f1)))
    assert lut(g+'console|i402~0')==live
    assert lut(g+'console|i402~0_Duplicate')==inv(live)
    soft=s.PVR_MACHINE+'pvr_display|soft_reset'
    carrier=soft+'[1]~.comb'
    soft_gate=s.PVR_MACHINE+'pvr_display|i1087~0'
    carrier_pins=ff(carrier,True)
    assert carrier_pins['sclr']=='gnd'
    assert net.resolve(carrier_pins['ena'])[::2]==(False,(soft_gate,'combout'))
    soft_copies=[]
    for name in sorted(net.where):
        if not name.startswith(soft+'[1]~') or name==carrier:
            continue
        p=ff(name)
        assert p['ena']=='vcc' and p['sclr']=='gnd'
        assert net.resolve(p['d'])[::2]==(False,(carrier,'q'))
        soft_copies.append(name)
        pairs.append((f1,name))
    assert len(soft_copies)==15
    for bit in (0,2):
        n=soft+f'[{bit}]'
        p=ff(n)
        assert net.resolve(p['ena'])[::2]==(False,(soft_gate,'combout')) and p['sclr']=='gnd'
        pairs.append((f1,n))
    fb=s.PVR_MACHINE+'renderer.framebuffer|'
    boundary=net.cell(fb+'i4282')[2]['combout']
    net.cutpoints[boundary]='writer_busy'
    net.signal.cache_clear()
    soft_writer=soft+'[1]~BLOCK_INPUT_MUX_PASSTHROUGH_X58_Y22_N0_I76_dff'
    assert soft_writer in soft_copies
    enable=both(live,inv(var(soft_writer)),var(fb+'state.QUEUE_ROW'),inv(var('writer_busy')))
    writer=[]
    for i,tag in [(16,'X60_Y18_N0_I31'),(16,'X61_Y18_N0_I32'),(19,'X60_Y18_N0_I25')]:
        n=w.WRITER_STEM+f'[{i}]'
        target=n+'~BLOCK_INPUT_MUX_PASSTHROUGH_'+tag+'_dff'
        pins=ff(n+'~.comb',True)
        assert net.signal(pins['ena'])==enable and pins['sclr']=='gnd'
        assert net.resolve(pins['d'])[::2]==(False,(fb+f'first_address[{i}]','q'))
        p=ff(target)
        assert net.resolve(p['d'])[::2]==(False,(n+'~.comb','q')) and p['sclr']=='gnd' and p['ena']=='vcc'
        pairs.append((f1,target))
        writer.append(target)
    net.cutpoints=saved
    net.signal.cache_clear()
    seen=[]
    margins=[]
    for model,k,a,t,c1,c2,v in rows(d/'paths.tsv'):
        assert c1==c2==s.BUS
        seen.append((model,k,(a,t)))
        margins.append(good(v))
    grid(seen,product(rr.CORNERS,['setup','hold'],pairs))
    assert start._prove_epochs()==(32,16)
    return dict(paths=len(seen),min_ns=str(min(margins)),initial=32,restart=16)
