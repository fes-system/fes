from release import *
def prove(net):
    # Check the two hard primitives, including their PLL aliases, before treating
    # their outputs as independent Boolean inputs in the fitted release proof.
    def instance(name):
        marker=b'\n\\'+name.encode()+b' (\n'
        pos=net.raw.find(marker)
        assert pos>0 and net.raw.find(marker,pos+1)<0
        startpos=net.raw.rfind(b'\ntennm_',0,pos)
        end=net.raw.find(b');',pos)
        return net.raw[startpos+1:end+2].decode()
    gpio=instance(start.GPIO)
    assert ''.join(gpio.split())=='tennm_sdm_gpio_out#(.bitpos(15),.role("user_reset"))\\'+start.GPIO+'(.gpio_o(\\'+start.CONF+'));'
    pll=instance(start.PLL)
    assert pll.startswith('tennm_ph2_iopll #(')
    for pin,source in [('ref_clk0','CLOCK0_50~input_o'),('reset',start.CONF),('lock',start.PLL+'_LOCK_driver'),('out_clk',start.PLL+'_OUT_CLK_bus')]:
        assert re.findall(r'\.'+pin+r'\(\\(\S+)\s*\)',pll)==[source]
    assert net.resolve(start.CLK)[:2]==(False,start.PLL+'_OUT_CLK_bus[1]')
    assert net.resolve(start.PLL+'~O_LOCK')[:2]==(False,start.PLL+'_LOCK_driver')
    b=net.b
    w=s.PVR_MACHINE+'system_cpu|wdt|reset_request'
    def cone(n):return net.signal(net.cell(n)[2]['combout'])
    off=b.invert(b.both(*(b.var(n) for n in (start.F1,s.CAL_READY,s.CONTROLLER_READY,start.RUN))))
    power=b.either(off,b.var(w+'[0]'))
    assert cone(start.POWER)==power
    assert cone(start.CPU_RESET)==b.either(power,b.var(w+'[1]'))
    return True
