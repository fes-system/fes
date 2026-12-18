# SNES (fes-system/SNES_MiSTer, branch fes), built as mister.snes. Upstream's
# SNES.sdc, reviewed for the DE25 MiSTer shell, which builds the core's PLL as
# one HVIO IOPLL (hvio-reconfig: pll_cfg retunes it between NTSC and PAL).
#
# The SDRAM controller runs on outclk_0 (clk_mem, 85.9 MHz) and the core on
# outclk_2 (clk_sys, 21.5 MHz), a quarter of it from the same VCO in both
# settings. Every path between them meets a single clk_mem period in this
# fit, so upstream's set_max_delay 20/23 on the SDRAM request and reply
# registers is not carried: those paths are timed as they are.
#
# Upstream's GSU_CACHE_CLK and CX4_MEM_CLK are inverted copies of clk_sys on
# two block RAMs' second clocks. The fork runs both ports of those RAMs on
# one clock (rtl/bram.vhd dpram_difclk), so neither clock exists here.

# The controller's read word. The pins run on DRAM_CLK, clk_mem inverted, and
# the fork runs the chips at CAS 3: rbuf takes DQ on the clk_mem edge a clock
# and a half after the DRAM_CLK edge that launches the word (the read command
# plus two clocks), not the next half clock. The shell's pin delays (worst tAC
# of the three grades at CAS 2) stay as they are, as for mister.nes.
set snes_clk_mem [get_clocks -nowarn "${base}|emu|pll|u_hvio|fes_mister_core_pll_hvio_outclk0"]
if {[get_collection_size $snes_clk_mem] != 1} {error "mister.snes SDRAM clock changed"}
set_multicycle_path -from [get_clocks DRAM_CLK] -to $snes_clk_mem -setup -end 2
set_multicycle_path -from [get_clocks DRAM_CLK] -to $snes_clk_mem -hold -end 1

# The SDRAM controller's reset: the PLL lock enters clk_mem through init_sync,
# whose first register is the synchroniser's (the fork's rtl/sdram.sv). The
# backslashes keep Tcl from reading [0] as a command; the name pattern gets
# the bus index as written.
set snes_init_sync [get_registers -nowarn "${base}|emu|sdram|init_sync\[0\]"]
if {[get_collection_size $snes_init_sync] != 1} {error "mister.snes SDRAM init synchroniser changed"}
set_false_path -to $snes_init_sync

# The PAL switch: the CLK_50M block samples PAL (clk_sys) into pald, then
# pald2, before it drives pll_cfg; pald is the synchroniser's first register,
# as upstream's CLK_50M clock group cut it.
set snes_pald [get_registers -nowarn "${base}|emu|pald"]
if {[get_collection_size $snes_pald] != 1} {error "mister.snes PAL switch synchroniser changed"}
set_false_path -to $snes_pald

# Upstream also cuts paths from sdram_download_* and en216p. Both are
# registers in the core's own clocks feeding logic in the same VCO's clocks,
# so here they are timed like any other path: no cut.
