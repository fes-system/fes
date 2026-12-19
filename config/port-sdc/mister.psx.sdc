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
set psx_pald [get_registers -nowarn "${base}|emu|cfg_block.pald"]
if {[get_collection_size $psx_pald] != 1} {error "mister.psx PAL switch synchroniser changed"}
set_false_path -to $psx_pald
