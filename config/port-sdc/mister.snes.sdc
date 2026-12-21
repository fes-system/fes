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

# The SDRAM controller's reset: init is !locked, and the shell's locked_sync
# already registers the PLL lock in outclk_0, which is clk_mem, the
# controller's clock. Its asynchronous drop on lock loss is the shell's own
# cut (the locked_sync clears). So the path into the fork's init_sync is a
# same-clock path and is timed, not cut: a cut there is Design Assistant's
# CDC-50101 (intra-clock false path synchroniser). The backslashes keep Tcl
# from reading [0] as a command; the name pattern gets the bus index as
# written.
set snes_init_sync [get_registers -nowarn "${base}|emu|sdram|init_sync\[0\]"]
if {[get_collection_size $snes_init_sync] != 1} {error "mister.snes SDRAM init synchroniser changed"}

# The PAL switch: the CLK_50M block samples PAL (clk_sys) into pald, then
# pald2, before it drives pll_cfg; pald is the synchroniser's first register,
# as upstream's CLK_50M clock group cut it.
set snes_pald [get_registers -nowarn "${base}|emu|pald"]
if {[get_collection_size $snes_pald] != 1} {error "mister.snes PAL switch synchroniser changed"}
set_false_path -to $snes_pald

# Upstream also cuts paths from sdram_download_* and en216p. Both are
# registers in the core's own clocks feeding logic in the same VCO's clocks,
# so here they are timed like any other path: no cut.
