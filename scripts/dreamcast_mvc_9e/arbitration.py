"""Marvel fit PVR request and retirement logic."""
from census import *
def prove(net):
    b=net.b
    var,both,either,inv,mux=b.var,b.both,b.either,b.invert,b.select
    m=s.PVR_MACHINE
    def cell(n):return net.cell(m+n)[2]['combout']
    def lut(n):return net.signal(cell(n))
    def reg(n):return var(m+n)
    old=net.cutpoints.copy()
    inputs=['pvr_bus|owner~3','system_cpu|dmac|reduce_nor_20~0','system_cpu|dmac|device_valid~0',
        'staged_sq.slot|selected_source[0]~0','staged_sq.slot|selected_source[0]~1','renderer.frame|i712~0',
        'pvr_mem_write~0','pvr_dma|i1096~0']
    net.cutpoints.update({cell(n):n for n in inputs})
    core='dreamcast_guest|console|core_pvr_mem_ready~0'
    net.cutpoints[net.cell(core)[2]['combout']]=core
    net.signal.cache_clear()
    try:
        dma_block,limit,device_block,src0,src1,tex_ready,write,table_block=map(var,inputs)
        pio=reg('pvr_bus|owner.PIO')
        pending=reg('pvr_bus|pending')
        port=mux(pio,pending,both(reg('pvr_bus|owner.DMA~DUPLICATE'),inv(dma_block)))
        assert lut('pvr_bus|i14~0')==inv(port)
        c2=both(reg('c2dma|state.IDLE'),reg('system_cpu|dmac|state[0]~DUPLICATE'),reg('c2dma|state.TRANSFER'),inv(limit),inv(device_block))
        assert lut('c2dma|pvr_valid~0')==inv(c2)
        direct=both(reg('c2dma|destination[24]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X60_Y20_N0_I52_dff'),src0,inv(src1))
        assert lut('renderer.direct_selected~0')==direct
        held=reg('renderer.frame|texture_held')
        abort=reg('renderer.frame|aborting~BLOCK_INPUT_MUX_PASSTHROUGH_X58_Y18_N0_I27_dff')
        texture=both(tex_ready,reg('renderer.frame|raster|texture_raster.sampler|cache|state.MISS~DUPLICATE'),either(inv(abort),held))
        assert lut('renderer.frame|texture_valid~0')==inv(texture)
        def capture(n, source):
            p=net.clocked(m+n,route.CLOCK)
            assert p['ena']=='vcc' and p['sclr']=='gnd'
            assert net.resolve(p['d'])[::2] == (False,(m+source,'combout' if source == 'renderer.port_valid~0' else 'q'))
            return reg(n)
        def carrier(n):
            p=net.clocked(m+n,route.CLOCK,bypass=True)
            assert p['ena']=='vcc'
            return reg(n)
        writer=reg('renderer.framebuffer|write_valid')
        writer_grant=capture('renderer.select_writer~DUPLICATE_Duplicate_11','renderer.select_writer~DUPLICATE.comb')
        direct_grant=capture('renderer.select_direct~_Duplicate_16','renderer.select_direct~.comb')
        texture_grant=capture('renderer.select_texture~BLOCK_INPUT_MUX_PASSTHROUGH_X58_Y18_N0_I32_dff','renderer.select_texture~.comb')
        port_grant=capture('renderer.select_port~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X58_Y17_N0_I33_dff','renderer.select_port~DUPLICATE.comb')
        combined=either(
            both(carrier('renderer.select_writer~.comb'),carrier('renderer.framebuffer|write_valid~DUPLICATE.comb')),
            both(carrier('renderer.select_scene~DUPLICATE.comb'),carrier('renderer.frame|scene_valid~DUPLICATE.comb')))
        assert lut('renderer.port_valid~0')==inv(combined)
        merged=inv(capture('renderer.port_valid~0_BLOCK_INPUT_MUX_PASSTHROUGH_X58_Y18_N0_I37_dff','renderer.port_valid~0'))
        assert lut('renderer.port_valid~1')==either(merged,both(direct_grant,c2),both(texture_grant,texture))
        live=net.signal(net.cell(rr.G+'console|i402~0')[2]['combout'])
        valid=either(both(port_grant,live,port),merged,both(direct_grant,c2),both(texture_grant,texture))
        assert lut('renderer.port_valid~2')==valid
        blocked=both(inv(reg('i2078~1_BLOCK_INPUT_MUX_PASSTHROUGH_X58_Y21_N0_I35_dff')),inv(reg('renderer.snoop_armed')),write)
        assert lut('renderer.port_open~0')==blocked
        table=both(inv(table_block),var(rr.G+'console|pvr_tables|pending'),reg('i2078~1_BLOCK_INPUT_MUX_PASSTHROUGH_X58_Y17_N0_I77_dff'))
        assert lut('renderer.port_done~0')==table
        ready=either(var(core),both(table,valid))
        assert lut('renderer.port_done~0xsyn')==ready
        done=both(inv(blocked),ready)
        assert lut('i1629~0')==either(inv(valid),done)
        assert lut('renderer.framebuffer|i4282')==both(writer,inv(both(writer_grant,done)))
        # Every reachable grant is empty or one-hot. Holds retain the previous owner.
        for req in product([0,1],repeat=5):
            for current,reset,retire in product(range(6),range(2),range(2)):
                enabled=not current
                result=[]
                for i,r in enumerate(req,1):
                    result.append(not reset and ((enabled and r) or (current==i and not retire)))
                    enabled=enabled and not r
                expect=0 if reset else (0 if retire else current) if current else next((i for i,r in enumerate(req,1) if r),0)
                assert [i for i,r in enumerate(result,1) if r]==([expect] if expect else [])
        return 768
    finally:
        net.cutpoints=old
        net.signal.cache_clear()
