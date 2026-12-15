from grids import *
def inspect(net,d):
    m=s.PVR_MACHINE
    cpu=m+'system_cpu|bus_mux|'
    root=cpu+'state.POST'
    inv=root+'~xsyn'
    names={}
    for i in range(4):
        for suffix in ('',):
            names[m+f'unused_mem_rmask[{i}]'+suffix]=(root,cpu+f'mem_rmask[0]~{i}',m+'addr[31]~0')
    for i,suffix in product((1,2),('',)):
        names[cpu+f'written[{i}]'+suffix]=(inv,cpu+f'add_0~{i-1}',cpu+'written[2]~1')
    net.clocked(root,route.CLOCK)
    sites={root:'FF_X68_Y34_N7',inv:'MLABCELL_X60_Y37_N9'}
    expected=[['DRIVER',root,root,'FF',sites[root]],['DRIVER',root,inv,'LCELL_COMB',sites[inv]]]
    phy=rows(d/'polarity-cmp.tsv')
    timing=rows(d/'polarity-grid.tsv')
    topo=[['CENSUS','2773','14757'],['ROOT',root,s.BUS,'0']]
    for name,(clear,data,enable) in names.items():
        site,=[r[5] for r in phy if r[0]=='LOAD' and r[2]==name]
        assert re.fullmatch(r'FF_X\d+_Y\d+_N\d+',site) and site not in sites.values()
        sites[name]=site
        expected.append(['LOAD',root,name,name,'FF',site,'LAB','0','0','0','0'])
        for pin,source in [('CLK','dreamcast_guest|fabric_pll|machine_pll|tennm_ph2_iopll'),('D',data),('ENA',enable),('SCLR',clear)]:
            expected.append(['PIN',name,pin,source,'0','0','0'])
        cell=net.clocked(name,route.CLOCK)
        value=net.b.var(root)
        assert net.signal(cell['sclr'])==(value if clear==root else net.b.invert(value))
        topo.extend([['END',name,s.BUS,'tennm_ff',site],['FROM',name,root]])
    assert sorted(phy)==sorted(expected)
    points=[]
    slacks=[]
    seen=[]
    for row in timing:
        if row[0]!='PATH':continue
        _,corner,n,name,domain,kind,start,end,fc,tc,t0,t1,fi,ti,mc,slack,file=row
        assert n==start==root and name==end and domain==fc==tc==s.BUS
        assert t0=='0.000' and t1==('10.000' if kind=='setup' else '0.000') and fi==ti=='0' and mc=='1 1 0 0'
        assert file==f'path-{len(seen):03d}.rpt' and (d/file).stat().st_size>0
        seen.append((corner,name,kind))
        slacks.append(good(slack))
        path=[(root,'none',sites[root]),(root+'|q','utco',sites[root])]
        if names[name][0]==inv:path.extend([(inv+'|datae','ic',sites[inv]),(inv+'|combout','cell',sites[inv])])
        path.extend([(name+'|sclr','ic',sites[name]),(name,'cell',sites[name])])
        points.extend([['POINT',file,str(i),*p] for i,p in enumerate(path)])
    grid(seen,product(rr.CORNERS,names,['setup','hold']))
    from collections import Counter
    a=Counter(tuple(r) for r in timing if r[0]!='PATH'); b=Counter(map(tuple,topo+points))
    if a!=b: print('actual delta',list((a-b).items())[:3],'expected delta',list((b-a).items())[:3])
    assert sorted(r for r in timing if r[0]!='PATH')==sorted(topo+points)
    print('POST 4 direct and 2 inverted SCLR, 48 paths, minimum ns',min(slacks))
