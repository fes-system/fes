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

# gpu_videoout_async passes its settings record (clk_1x to clk_vid) and its
# line request record (clk_vid to clk_2x) through three-stage per-bit
# synchronisers (videoout_settings_s2, videoout_request_s1). The shell runs pll
# and pll2 as asynchronous groups, so every multi-bit field of those records is
# bounded here as the shell bounds its own bundles: physical net and data
# delay, and a skew under the faster side's period (clk_2x, 14.76 ns), so a
# field's bits reach the first stage within one capture edge of each other.
# The launch side is any register in the core, so a fit that names or
# duplicates a source differently is still bounded.
set psx_async "${base}|emu|psx|ipsx_top|igpu|igpu_videoout|igpu_videoout_async"
set psx_launches [get_registers -nowarn "${base}|emu|*"]
# Fields a build keeps must be there; the last three are bounded when synthesis
# keeps them (build 13 did not).
foreach {field required} {
    videoout_settings_s2.vramRange 1 videoout_settings_s2.hDisplayRange 1
    videoout_settings_s2.vDisplayRange 1 videoout_settings_s2.vCrop 1
    videoout_request_s1.fetchsize 1 videoout_request_s1.lineInNext 1
    videoout_settings_s2.GPUSTAT_HorRes1 0 videoout_request_s1.xpos 0
    videoout_request_s1.lineDisp 0
} {
    set captures [get_registers -nowarn "${psx_async}|${field}\[*\]"]
    if {[get_collection_size $captures] == 0} {
        if {$required} {
            error "mister.psx video-out field $field changed"
        }
        continue
    }
    set_net_delay -max 10.000 -from $psx_launches -to $captures
    set_data_delay 10.000 -from $psx_launches -to $captures
    set_max_skew 5.000 -from $psx_launches -to $captures
}
