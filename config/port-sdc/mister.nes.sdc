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

# The controller's read word. The pins run on DRAM_CLK, clk85 inverted, and
# data_reg samples DQ on every clk85 rising edge; the word the controller
# keeps (at STATE_READY) is the one the chips drove for the edge a clock and a
# half after the edge before it, so the read is timed to the second clk85 edge
# after its DRAM_CLK launch, not the next half clock. The shell's pin delays
# (worst tAC of the three grades at CAS 2) stay as they are; NES runs CAS 3.
set nes_clk85 [get_clocks -nowarn "${base}|emu|pll|u_hvio|fes_mister_core_pll_hvio_outclk0"]
if {[get_collection_size $nes_clk85] != 1} {error "mister.nes SDRAM clock changed"}
set_multicycle_path -from [get_clocks DRAM_CLK] -to $nes_clk85 -setup -end 2
set_multicycle_path -from [get_clocks DRAM_CLK] -to $nes_clk85 -hold -end 1

# The SDRAM controller's reset: the PLL lock enters clk through init_sync,
# whose first register is the synchroniser's (the fork's rtl/sdram.sv). The
# index's brackets are escaped for Tcl and for the name pattern, as the
# shell's own constraints write them.
set nes_init_sync [get_registers -nowarn "${base}|emu|sdram|init_sync\\\[0\\\]"]
if {[get_collection_size $nes_init_sync] != 1} {error "mister.nes SDRAM init synchroniser changed"}
set_false_path -to $nes_init_sync

# The PAL switch: cfg_block samples effective_sys_type (clk) on CLK_50M into
# pald, then pald2, before it drives pll_cfg; pald is the synchroniser's first
# register, as upstream's CLK_50M clock group cut it.
set nes_pald [get_registers -nowarn "${base}|emu|cfg_block.pald"]
if {[get_collection_size $nes_pald] != 1} {error "mister.nes PAL switch synchroniser changed"}
set_false_path -to $nes_pald

# Upstream also cuts every path from mapper_flags and downloading. Both are
# registers in clk feeding logic in clk (and clk85, from the same VCO), so
# here they are timed like any other path: no cut.
