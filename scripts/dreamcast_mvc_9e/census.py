from grids import *
base='soc_inst|subsys_periph|fes_scanout|fes_scanout|'
sysclk='pll_inst|iopll_0_outclk0'
pixclk='fes_video_inst|video_clock|iopll_0_outclk0'
def physical(net):
    cells={}
    for n in net.where:
        if not n.startswith(base):continue
        if not net.raw[net.where[n]:net.where[n]+30].startswith(b'tennm_ff'):continue
        k,params,p=net.cell(n)
        if p['clrn']=='vcc':continue
        cells[n]=(p['clk'],net.resolve(p['clrn'])[2])
    return cells
