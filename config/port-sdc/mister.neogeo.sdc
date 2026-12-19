# Neo Geo (fes-system/NeoGeo_MiSTer, branch fes), built as mister.neogeo.
# Upstream's NeoGeo.sdc and FX68K's fx68k.sdc, reviewed for the DE25 MiSTer
# shell, which builds the core's PLL as one HVIO IOPLL (hvio-reconfig:
# pll_cfg retunes it between the AES and MVS clocks).
#
# The SDRAM controller and the DDRAM side run on outclk_0 (CLK_96M) and the
# core on outclk_1 (CLK_48M), half of it from the same VCO in both settings.

# The SDRAM controller's reset: the PLL lock enters CLK_96M through
# init_sync, whose first register is the synchroniser's (the fork's
# rtl/mem/sdram.sv). The backslashes keep Tcl from reading [0] as a command;
# the name pattern gets the bus index as written.
set neogeo_init_sync [get_registers -nowarn "${base}|emu|ram1|init_sync\[0\]"]
if {[get_collection_size $neogeo_init_sync] != 1} {error "mister.neogeo SDRAM init synchroniser changed"}
set_false_path -to $neogeo_init_sync

# The AES/MVS switch: the CLK_50M block samples SYSTEM_MVS (CLK_48M) into
# sys_mvs, then sys_mvs2, before it drives pll_cfg; sys_mvs is the
# synchroniser's first register.
set neogeo_sys_mvs [get_registers -nowarn "${base}|emu|sys_mvs"]
if {[get_collection_size $neogeo_sys_mvs] != 1} {error "mister.neogeo AES/MVS switch synchroniser changed"}
set_false_path -to $neogeo_sys_mvs
