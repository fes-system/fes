"""Reconcile scanout STA with the independent post-fit physical view."""
from census import *
from collections import defaultdict
from decimal import Decimal as D
def controller(clock):
    return 'soc_inst|rst_controller_00'+('2' if clock==sysclk else '1')+'|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain_out'
def reset_population(net):
    cells=physical(net)
    dead=base+'frame_complete_ok_cap'
    k,mode,p=net.cell(dead)
    assert p['d']==base+'frame_complete_ok_pix~q' and p['ena']==base+'frame_end_edge~combout'
    assert len(re.findall(re.escape((p['q']+' ').encode()),net.raw))==2
    assert cells.pop(dead)[1]==(controller(sysclk),'q')
    expected={}
    for n,(clk,driver) in cells.items():
        clock={c.replace('_outclk0','|tennm_ph2_iopll~O_OUT_CLK0'):c for c in (sysclk,pixclk)}[clk]
        root=controller(clock)
        assert driver==(root,'q') and net.resolve(net.cell(n)[2]['clrn'])[0]==False
        expected[n]=(root,clock,clock)
    for i in range(96):
        n=base+'fifo_mem_rtl_0|auto_generated|altera_syncram_impl1|ram_block2a'+str(i)+'~reg1'
        expected[n]=(controller(pixclk),pixclk,pixclk)
    assert Counter(c for _,c,_ in expected.values())=={sysclk:1336,pixclk:345}
    return expected
def arcs():
    a={}
    for label,clock,dst,domain in [('wr','sys',pixclk,sysclk),('rd','pix',sysclk,pixclk)]:
        for i in range(10):
            a[base+f'{label}_gray_{clock}[{i}]']=(base+f'{label}_gray_sync0[{i}]',domain,dst,D('8.000'))
    a[base+'arm_crop_sys']=(base+'armed_crop_pix',sysclk,pixclk,D('9.5'))
    for src,dst in [('frame_started_ok_pix','frame_started_ok_cap'),('frame_underflow_pix','frame_underflow_cap')]+[(f'fault_{x}_pix[{i}]',f'fault_{x}_cap[{i}]') for x,w in [('h',11),('v',10),('lane',2)] for i in range(w)]:
        a[base+src]=(base+dst,pixclk,sysclk,D('9.5'))
    return a
def tables(path):
    for line in path.read_text().splitlines():
        if line.startswith(';') and base in line:yield [x.strip() for x in line.split(';')[1:-1]]
def coverage(d,pop):
    data=arcs()
    assert len(data)==46
    models={}
    results=defaultdict(list)
    checks=[]
    for row in rows(d/'data.tsv'):
        if row[0]=='model':
            _,model,index=row
            assert model not in models and index==str(len(models))
            models[model]=index
            continue
        model,kind,src,dst,lc,tc,slack,delay=row
        assert model in models
        margin=good(slack)
        if kind=='data_delay':
            end,launch,latch,limit=data[src]
            assert (end,launch,latch)==(dst,lc,tc) and good(delay)<=limit and margin<=limit
            checks.append((model,kind,src))
        else:
            assert kind in ('recovery','removal') and pop[dst]==(src,lc,tc)
            checks.append((model,kind,dst))
        results[kind].append(margin)
    assert set(models)==rr.CORNERS
    grid(checks,[(m,k,n) for m in models for k in ('data_delay','recovery','removal') for n in (data if k=='data_delay' else pop)])
    for m,i in models.items():
        for name in ('net','skew'):
            seen=[]
            groups=[]
            for row in tables(d/(name+i+'.rpt')):
                kind,slack,limit,actual,src,dst,*tail=row
                margin=good(slack)
                assert abs(margin+good(actual)-D(limit))<=D('.001')
                if kind=='--':
                    assert name=='net' and data[src][0]==dst and D(limit)==data[src][3] and tail==['max','']
                    seen.append(src)
                    results['net'].append(margin)
                else:
                    assert kind==('set_max_skew' if name=='skew' else 'set_net_delay')
                    group,=[key for key in ('wr_gray_sys','rd_gray_pix','frame_complete_ok_pix','arm_crop_sys','frame_started_ok_pix') if base+key in src]
                    gray='gray' in group
                    assert D(limit)==(8 if gray else D('9.5'))
                    line=(107 if gray else 142) if name=='skew' else (105 if gray else 140)
                    assert tail[-1]==f'fes_mailbox/clocks.sdc:{line}'
                    for a,(b,*_) in data.items():
                        if a.startswith(base+group) or (group=='frame_complete_ok_pix' and a.startswith((base+'fault_',base+'frame_underflow_pix'))):
                            assert re.sub(r'\[\d+\]','[*]',a) in src and re.sub(r'\[\d+\]','[*]',b) in dst
                    groups.append(group)
                    if name=='skew':results[group+' skew'].append(margin)
            common=['wr_gray_sys','rd_gray_pix','frame_complete_ok_pix']
            grid(groups,common+(['arm_crop_sys','frame_started_ok_pix'] if name=='net' else []))
            if name=='net':grid(seen,list(data))
    return {k:[len(v),str(min(v))] for k,v in results.items()}
