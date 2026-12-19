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

# gpu_videoout_async passes these multi-bit values between clk_1x/clk_2x and
# clk_vid through its three-stage per-bit synchronisers (videoout_settings_s2,
# videoout_request_s1). The shell runs pll and pll2 as asynchronous groups, so
# each bundle is bounded here as the shell bounds its own: physical net and data
# delay, and a skew under the faster side's period (clk_2x, 14.76 ns), so its
# bits reach the first stage within one capture edge of each other.
set psx_async "psx|ipsx_top|igpu|igpu_videoout|igpu_videoout_async"
foreach {label sources sink} {
    vcrop {hps_io|status[*]} {videoout_settings_s2.vCrop[*]}
    hrange {psx|ipsx_top|igpu|hDisplayRange[*]} {videoout_settings_s2.hDisplayRange[*]}
    vrange {psx|ipsx_top|igpu|vDisplayRange[*]} {videoout_settings_s2.vDisplayRange[*]}
    line_next {ASYNC|videoout_request.lineInNext[*]} {videoout_request_s1.lineInNext[*]}
    fetch_size {ASYNC|xmax[*] ASYNC|xmax[*]~DUPLICATE} {videoout_request_s1.fetchsize[*]}
} {
    set patterns {}
    foreach name $sources {lappend patterns "${base}|emu|[string map [list ASYNC $psx_async] $name]"}
    set launches [get_registers -nowarn $patterns]
    set captures [get_registers -nowarn "${base}|emu|${psx_async}|${sink}"]
    if {[get_collection_size $captures] == 0 || [get_collection_size $launches] == 0} {
        error "mister.psx video-out $label bundle changed"
    }
    set_net_delay -max 10.000 -from $launches -to $captures
    set_data_delay 10.000 -from $launches -to $captures
    set_max_skew 5.000 -from $launches -to $captures
}
