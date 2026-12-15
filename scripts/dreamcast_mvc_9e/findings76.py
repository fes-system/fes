from grids import *
def detail(rule):return mf.table(q,rule)[1]
def inspect(net):
    cal=s.RELEASES['calibration'][0]
    loads={n for role,root,n in rows(reports('proof','common')/'loads.tsv') if role=='calibration' and root==cal}
    warnings=detail('RES-50010')
    matched={n for n,root,src,dst,w in warnings if n in loads and [root,src,dst,w]==[cal,s.REF,s.REF,'']}
    from scan import base, controller, sysclk
    crop=base+'arm_crop_sys'
    root=controller(sysclk)
    assert len(matched)==90 and [row for row in warnings if row[0] not in matched]==[[crop,root,sysclk,sysclk,'']]
    kind,mode,pins=net.cell(crop)
    assert kind=='tennm_ff' and mode=={'is_wysiwyg':'"true"','power_up':'"low"'}
    assert net.resolve(pins['clrn'])[::2]==(False,(root,'q'))
    assert pins['ena']=='vcc' and pins['sclr']=='gnd' and net.signal(pins['d'])==0
    assert detail('TMC-20021')==[[f'-to [get_registers {{{s.BANK}*arch_0*hmc_core_reg}}]','Min delay for this path exists but no max delay was set.',s.BANK_SDC+':334 (from IP)','']]
    assert detail('TMC-20025')==[['set_false_path -to [get_pins -nocase -compatibility_mode {'+' '.join('{soc_inst|rst_controller_001|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain['+str(i)+']|'+pin+'}' for pin in ('aclr','clrn'))+'}]','clocks.sdc:29','Exception is fully overridden',''] for i in range(2)]
    m=s.PVR_MACHINE
    cpu=m+'system_cpu|bus_mux|'
    assert detail('LNT-30023')==[[cpu+'state.POST',m+'unused_mem_rmask[0]|SCLR','4',cpu+'written[1]|SCLR','2','']]
    raster=m+'renderer.frame|raster|'
    root=raster+'load_context~xsyn_R12_X21_Y20_N0_I2_dff'
    tex=raster+'texture_raster.'
    assert detail('LNT-30010')==[[root,'--',tex+'geom_u_center[12]~.comb|SCLR',tex+'depth[0][3]~.comb|ENA','0','3','1','']]
    p=net.clocked(root,route.CLOCK)
    assert p['ena']=='vcc' and p['sclr']=='gnd'
    assert net.resolve(p['d'])[::2]==(False,(raster+'load_context~xsyn','combout'))
    targets={tex+f'geom_u_center[{i}]~.comb':'sclr' for i in [0,2,12]}
    targets[tex+'depth[0][3]~.comb']='ena'
    assert len(re.findall(re.escape((p['q']+' ').encode()),net.raw))==len(targets)+2
    for target,pin in targets.items():
        cell=net.clocked(target,route.CLOCK,bypass=True)
        assert cell[pin]==p['q']
    print('90 calibration loads, Bank B and overridden pixel pins, raster 3 clears and 1 enable')
def crossings():
    p='soc_inst|subsys_periph|fes_scanout|fes_scanout|'
    a='dreamcast_guest|guest_audio|'
    sys='pll_inst|iopll_0_outclk0'
    pix='fes_video_inst|video_clock|iopll_0_outclk0'
    snd=a+'audio_clock|iopll_0_outclk0'
    assert detail('CDC-50008')==[[p+'rd_gray_pix[*]',p+'rd_gray_sync0[*]',pix,sys,'2',''],[p+'wr_gray_sys[*]',p+'wr_gray_sync0[*]',sys,pix,'2','']]
    assert detail('CDC-50002')==[[a+x,a+y,c,d,'Asynchronous transfer',''] for x,y,c,d in [('acknowledge','ack_meta',s.BUS,snd),('request','request_meta',snd,s.BUS),('source_hold','hold_meta',s.BUS,snd)]]
    buses=[(a+'held_sample[*]',a+'pcm[*]',s.BUS,snd,32),(p+'arm_crop_sys',p+'armed_crop_pix',sys,pix,1)]
    buses.extend((p+'fault_'+n+'_pix[*]',p+'fault_'+n+'_cap[*]',pix,sys,w) for n,w in [('h',11),('lane',2),('v',10)])
    assert detail('CDC-50102')==[[x,y,c,d,'2','CE-Type CDC Bus',str(w),''] for x,y,c,d,w in buses]
    print('10 exact CDC finding identities')
