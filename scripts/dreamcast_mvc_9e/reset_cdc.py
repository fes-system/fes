from cdc import *
from fitted_profile import receipt
def domains(net,chains):
    b=net.b
    v=lambda key:b.var('fes_video_inst|'+key)
    eq=b.select(v('system_ack'),v('system_epoch_sync[1]'),b.invert(v('system_epoch_sync[1]')))
    root='fes_video_inst|scanout_release'
    def check_ff(n,clock,reset):
        k,mode,p=net.cell(n)
        assert k=='tennm_ff' and mode=={'is_wysiwyg':'"true"','power_up':'"low"' if n==root else '"dont_care"'},(n,mode)
        assert p['clk']==clock.replace('_outclk0','|tennm_ph2_iopll~O_OUT_CLK0')
        assert net.resolve(p['clrn'])[::2]==(False,(reset,'q'))
        assert p['ena']=='vcc' and all(p[x]=='gnd' for x in ('sclr','sclr1','aload','sload'))
        return net.signal(p['d'])
    assert check_ff(root,sysclk,'fes_top_reset_inst|sync_regs[1]')==b.either(v('first_lock_seen'),b.both(v('monitor_ready_sync[1]'),eq))
    for clk in [sysclk,pixclk]:
        prefix=controller(clk).removesuffix('_out')
        expected=1
        for suffix in ['[1]','[0]','_out']:
            assert check_ff(prefix+suffix,clk,root)==expected
            expected=b.var(prefix+suffix)
    data=rows(receipt(5,'reset')/'clear.tsv')
    heads=[controller(clk).removesuffix('_out') for clk in (sysclk,pixclk)]+['fes_video_inst|config_reset|sync_regs']
    grid([r[1] for r in data if r[0]=='clear'],[x+f'[{i}]|clrn' for x in heads for i in range(2)])
    seen=[]
    for r in data:
        if r[0]=='clear':continue
        model,kind,n,slack=r
        good(slack)
        seen.append((model,kind,n))
    grid(seen,product(rr.CORNERS,['recovery','removal'],[heads[0]+x for x in ('[0]','[1]','_out')]))
    wanted={(base+x,base+y):(clk,clk) for _,x,y,clk in chains}
    for src,(dst,a,z,limit) in arcs().items():
        if limit!=8:wanted[src,dst]=(a,z)
    paths=rows(receipt(2,'crossings')/'paths.tsv')
    pairs=[]
    other=Counter()
    for model,role,k,a,z,fc,tc,slack in paths:
        good(slack)
        if role.startswith(('gray_','sync_','held_')):
            assert wanted[a,z]==(fc,tc)
            pairs.append((model,k,(a,z)))
        else:
            assert role in ('plane','mvc_in','mvc_out') and model in rr.CORNERS and k in ('setup','hold')
            other[role,model,k]+=1
    grid(pairs,product(rr.CORNERS,['setup','hold'],wanted.keys()))
    assert other==Counter({(role,c,k):n for role,n in [('plane',105),('mvc_in',349),('mvc_out',283)] for c,k in product(rr.CORNERS,['setup','hold'])}),other
    return dict(synchronizer_and_held=len(pairs),system_release=len(seen),mvc_and_plane=sum(other.values()))
