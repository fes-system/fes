# NES (fes-system/NES_MiSTer, branch fes), built as mister.nes. Upstream's
# NES.sdc, reviewed for the DE25 MiSTer shell, which builds the core's PLL as
# one HVIO IOPLL (hvio-reconfig: pll_cfg retunes it between NTSC and PAL).
#
# The SDRAM controller runs on outclk_0 (clk85, 85.9 MHz) and the core on
# outclk_2 (clk, 21.5 MHz), a quarter of it from the same VCO in both
# settings. The controller holds a read word, and the core holds a request,
# for more than one of the core's clocks, as upstream's multicycles say.
set nes_clk [get_clocks -nowarn "${base}|emu|pll|u_hvio|fes_mister_core_pll_hvio_outclk2"]
if {[get_collection_size $nes_clk] != 1} {error "mister.nes core clock changed"}
set nes_sdram [get_registers -nowarn "${base}|emu|sdram|*"]
if {[get_collection_size $nes_sdram] == 0} {error "mister.nes SDRAM controller changed"}
set_multicycle_path -from $nes_sdram -to $nes_clk -start -setup 2
set_multicycle_path -from $nes_sdram -to $nes_clk -start -hold 1
set_multicycle_path -from $nes_clk -to $nes_sdram -setup 2
set_multicycle_path -from $nes_clk -to $nes_sdram -hold 1

# Mapper flags and the download flag change only while the core is held or
# loading, as upstream cuts them.
foreach name {mapper_flags* downloading*} {
    set from [get_registers -nowarn "${base}|emu|${name}"]
    if {[get_collection_size $from] == 0} {error "mister.nes $name changed"}
    set_false_path -from $from
}
