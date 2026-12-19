# PSX (fes-system/PSX_MiSTer, branch fes), built as mister.psx. Upstream's
# PSX.sdc, reviewed for the DE25 MiSTer shell, which builds the core's two
# PLLs as their own IOPLLs: pll (clk_1x, clk_2x, clk_3x) as a cascade, and
# pll2 (clk_vid) as one HVIO IOPLL that pll_cfg retunes between NTSC and PAL.

# The SDRAM controller's reset: the PLL lock enters clk_3x through init_sync,
# whose first register is the synchroniser's (the fork's rtl/sdram.sv).
set psx_init_sync [get_registers -nowarn "${base}|emu|sdram|init_sync\[0\]"]
if {[get_collection_size $psx_init_sync] != 1} {error "mister.psx SDRAM init synchroniser changed"}
set_false_path -to $psx_init_sync

# The PAL switch: the CLK_50M block samples isPal (clk_1x) into pald, then
# pald2, before it drives pll_cfg; pald is the synchroniser's first register.
set psx_pald [get_registers -nowarn "${base}|emu|*pald"]
if {[get_collection_size $psx_pald] != 1} {error "mister.psx PAL switch synchroniser changed"}
set_false_path -to $psx_pald

# TRIAL ONLY (claude/mister-psx-trial, not for review): pll2 (clk_vid) and pll
# (clk_1x, clk_2x, clk_3x) as asynchronous, to count the CDC rows Quartus then
# reports for review. Not a proposed constraint.
set psx_vid [get_clocks -nowarn "${base}|emu|pll2|u_hvio|fes_mister_core_pll2_hvio_outclk0"]
set psx_sys [get_clocks -nowarn "${base}|emu|pll|u_s2|fes_mister_core_pll_s2_outclk*"]
if {[get_collection_size $psx_vid] != 1 || [get_collection_size $psx_sys] != 3} {error "mister.psx trial clocks changed"}
set_clock_groups -asynchronous -group $psx_vid -group $psx_sys
