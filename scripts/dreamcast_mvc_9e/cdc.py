from scan import *
def controls(net):
    def ff(n,clk):
        name=base+n
        k,mode,p=net.cell(name)
        assert k=='tennm_ff' and mode=={'is_wysiwyg':'"true"','power_up':'"low"'},(n,mode)
        assert p['clk']==clk.replace('_outclk0','|tennm_ph2_iopll~O_OUT_CLK0')
        assert net.resolve(p['clrn'])[::2]==(False,(controller(clk),'q'))
        assert all(p[j]=='gnd' for j in ('sclr','aload','sclr1','sload'))
        return p
    def direct(src,dst,clk):
        p=ff(dst,clk)
        if src=='vblank_prefetch_pix':
            assert net.signal(p['d'])==net.b.invert(net.b.var(base+src)) and p['ena']=='vcc'
            return
        assert net.resolve(p['d'])[::2]==(False,(base+src,'q')) and p['ena']=='vcc',(src,dst,p['d'])
    chains=[(f'{d}_gray_{c}[{i}]',f'{d}_gray_sync0[{i}]',f'{d}_gray_sync1[{i}]',clk) for d,c,clk in [('wr','sys',pixclk),('rd','pix',sysclk)] for i in range(10)]
    launches='stop_now_sys drain_req_toggle_sys frame_arm_toggle_sys display_ready_src_pix stream_ready_src_pix vblank_prefetch_pix frame_started_toggle_pix frame_end_toggle_pix drain_ack_toggle_pix'.split()
    roles='stop_now drain_req frame_arm display_ready stream_ready vblank_pref frame_started frame_end drain_ack'.split()
    chains.extend((src,r+'_sync[0]',r+'_sync[1]',pixclk if i<3 else sysclk) for i,(src,r) in enumerate(zip(launches,roles,strict=True)))
    for a,b,c,clock in chains:
        direct(a,b,clock)
        direct(b,c,clock)
    bdd=net.b
    clear=net.cell(base+"i308")[2]["combout"]
    net.cutpoints[clear]="legal_clear"
    net.signal.cache_clear()
    for role in ['frame_end','frame_started']:
        direct(role+'_sync[1]',role+'_seen',sysclk)
        a,b=[bdd.var(base+role+x) for x in ['_sync[1]','_seen']]
        pulse=bdd.select(a,bdd.invert(b),b)
        p=ff(role+'_fire',sysclk)
        assert p['ena']=='vcc' and net.signal(p['d'])==bdd.both(pulse,bdd.invert(bdd.var("legal_clear")))
        for src,(dst,lc,tc,limit) in arcs().items():
            if limit==8 or tc==pixclk or ('started' in src)!=(role=='frame_started'):continue
            p=ff(dst[len(base):],tc)
            assert net.resolve(p['d'])[::2]==(False,(src,'q')) and net.signal(p['ena'])==pulse,dst
    del net.cutpoints[clear]
    net.signal.cache_clear()
    return chains
