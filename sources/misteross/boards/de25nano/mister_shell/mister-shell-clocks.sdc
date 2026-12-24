# fes.mister-shell 1.6 on the managed DE25 board (see ../machine/board.py).
#
# The shell uses the same qualified board, reset and fabric shell as MENU and
# the standard machines: select only its display hierarchy in that shared
# constraint. The machine clock is CLOCK1_50 itself (50 MHz, the core's
# CLK_50M); the PLL on that pin makes the audio master clock. The core's own
# IOPLL takes the machine clock as its reference, and Quartus derives its
# outputs from the IP. No
# clock group is cut, so an unnamed crossing is timed. Every crossing the
# shell makes is named here: a single-bit level or toggle enters one first
# synchronizer stage, and a word held behind its toggle is a bounded bundle.
set fes_de25_min_scanout_base {soc_inst|subsys_periph|fes_scanout|fes_scanout|display|memory}
source [file join [file dirname [info script]] clocks.sdc]
unset fes_de25_min_scanout_base
set base {soc_inst|subsys_periph|fes_scanout|fes_scanout}

# One launch register into one first-stage D pin.
foreach {label source head} {
    core_reset {core_reset_source} {core_reset_sync[0]}
    gp_request {gp_crossing|request_toggle} {gp_crossing|request_sync[0]}
    gp_request_echo {gp_crossing|request_seen} {gp_crossing|request_echo[0]}
    gp_reply {gp_crossing|reply_toggle} {gp_crossing|reply_sync[0]}
    gp_reply_echo {gp_crossing|reply_seen} {gp_crossing|reply_echo[0]}
    video_ready {video_ready_source} {transport|video_ready_sync[0]}
    picture_valid {capture|pic_valid_r} {transport|picture_valid_sync[0]}
    capture_reset {capture|reset_source} {capture|vid_reset_sync[0]}
    capture_line {capture|wr_toggle} {capture|rd_toggle_sync[0]}
    capture_ack {capture|rd_ack} {capture|wr_ack_sync[0]}
    execution {exec_reset_source} {display|execution_sync[0]}
    hdmi_vsync {display|memory|hdmi_vsync_toggle} {hdmi_vsync_sync[0]}
    hdmi_line16 {display|memory|hdmi_line16_toggle} {hdmi_line16_sync[0]}
    window_drained {window_control|drained_source} {window_control|drained_sync[0]}
    window_held {window_control|held_source} {window_control|held_sync[0]}
    window_fault_request {window_control|fault_request} {window_control|fault_request_sync[0]}
    window_fault_ack {window_control|fault_ack} {window_control|fault_ack_sync[0]}
    window_granted {window_control|granted} {window_control|granted_sync[0]}
    window_clear {window_control|clear_toggle} {window_control|clear_sync[0]}
    audio_toggle {audio_toggle} {audio_toggle_sync[0]}
    audio_ack {audio_seen} {audio_ack_sync[0]}
    aspect_toggle {aspect|core_toggle} {aspect|toggle_sync[0]}
    aspect_ack {aspect|seen} {aspect|ack_sync[0]}
    audio_cap_toggle {audio_cap_toggle} {audio_cap_toggle_sync[0]}
    audio_cap_ack {audio_cap_seen} {audio_cap_ack_sync[0]}
    file_commit_a {file_burst|commit_a} {file_burst|commit_a_sync[0]}
    file_commit_b {file_burst|commit_b} {file_burst|commit_b_sync[0]}
    file_done_a {file_burst|done_a} {file_burst|done_a_sync[0]}
    file_done_b {file_burst|done_b} {file_burst|done_b_sync[0]}
} {
    set launches [get_registers "${base}|${source}"]
    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]
    if {[get_collection_size $launches] != 1 || [get_collection_size $first_d] != 1} {
        error "DE25 MiSTer shell $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}

# The core's UART_TXD (1.2) is a level in whatever clock the core drives it
# from, and enters clk_sys through one first-stage register. A core that ties
# it to a constant leaves a synchroniser that synthesis removes, so there is
# one first-stage D pin or none.
set uart_head [get_pins -nowarn -compatibility_mode -nocase "${base}|uart_rx|txd_sync[0]|d"]
if {[get_collection_size $uart_head] > 1} {error "DE25 MiSTer shell UART synchronizer changed"}
if {[get_collection_size $uart_head] == 1} {set_false_path -to $uart_head}

# SCRATCH: fes_pll_diag looks at the top bit of a counter in each of three PLL
# clocks, each through its own two-stage synchroniser.
set diag_heads [get_pins -nowarn -compatibility_mode -nocase "${base}|emu|pll|u_diag|diag_sync_*[0]|d"]
if {[get_collection_size $diag_heads] == 0} {
    set diag_heads [get_pins -nowarn -compatibility_mode -nocase "${base}|emu|u_diag|diag_sync_*[0]|d"]
}
if {[get_collection_size $diag_heads] != 3} {error "SCRATCH: the PLL diagnosis' synchronizers changed"}
set_false_path -to $diag_heads
# With PLL_START = "auto" nothing but this looks at the second PLL's lock.
set lock2_head [get_pins -nowarn -compatibility_mode -nocase "${base}|emu|pll|lock2_sync[0]|d"]
if {[get_collection_size $lock2_head] == 1} {set_false_path -to $lock2_head}
# With PLL_START = "single" the one PLL's lock goes the same way.
set lock_head [get_pins -nowarn -compatibility_mode -nocase "${base}|emu|fes_lock_sync[0]|d"]
if {[get_collection_size $lock_head] == 1} {set_false_path -to $lock_head}

# The output raster's vertical sync enters the core's I/O clock for UIO 0x30
# (wait for vsync). It is the display's registered pixel-clock output; only
# the first stage's D pin is asynchronous ingress.
set out_vs_head [get_pins -compatibility_mode -nocase "${base}|link|out_vs_sync[0]|d"]
if {[get_collection_size $out_vs_head] != 1} {error "DE25 MiSTer shell output vsync synchronizer changed"}
set_false_path -to $out_vs_head

# The core's own vertical sync (VGA_VS, on CLK_VIDEO) enters clk_sys for the
# UIO 0x42 frame counter. In a two-PLL core (1.5) CLK_VIDEO is a pll2 clock and
# only the first stage's D pin is asynchronous ingress. In a one-PLL core
# CLK_VIDEO is clk_sys's own clock: the path is synchronous and timed, as in
# 1.4, and a cut there would be a false path within one clock (CDC-50101).
set core_vs_head [get_pins -compatibility_mode -nocase "${base}|link|core_vs_sync[0]|d"]
if {[get_collection_size $core_vs_head] != 1} {error "DE25 MiSTer shell core vsync synchronizer changed"}
if {[get_collection_size [get_clocks -nowarn "${base}|emu|pll2|*"]] > 0} {
    set_false_path -to $core_vs_head
}

# hps_io's video_calc measures the core's raster and the output raster on
# HPS_BUS[43], which is the shell's clk_sys. The core's vs/hs/de and the
# output vsync each enter one first-stage register there, the same as
# out_vs_sync above, and only that stage's D pin is asynchronous ingress.
# The core's own clock reads the clk_100 measurement words into dout when the
# host asks for them over UIO. As upstream, which cuts these clock groups
# whole, a read that lands on an update may tear one word; the host reads
# video information again on every resolution change. The fork's hps_io
# instance name is its own, so the hierarchy below emu is a wildcard and
# exactly one video_calc must match.
foreach head {vs_sync hs_sync de_sync vs_hdmi_sync} {
    set calc_head [get_pins -compatibility_mode -nocase "${base}|emu|*|video_calc|${head}|d"]
    if {[get_collection_size $calc_head] != 1} {error "DE25 MiSTer shell video_calc $head synchronizer changed"}
    set_false_path -to $calc_head
}
set calc_words [get_registers [list "${base}|emu|*|video_calc|vid_htime[*]" "${base}|emu|*|video_calc|vid_vtime[*]" \
    "${base}|emu|*|video_calc|vid_pix[*]" "${base}|emu|*|video_calc|vid_vtime_hdmi[*]"]]
set calc_dout [get_registers "${base}|emu|*|video_calc|dout[*]"]
if {[get_collection_size $calc_words] == 0 || [get_collection_size $calc_words] > 128 ||
    [get_collection_size $calc_dout] == 0 || [get_collection_size $calc_dout] > 16} {
    error "DE25 MiSTer shell video_calc measurement words changed"
}
set_false_path -from $calc_words -to $calc_dout

# RESET is asynchronous to the core by upstream's contract (sys_top drives it
# from its own clock). It is one machine-clock register, held for the whole
# time the host keeps RUN clear; the core synchronizes it, or uses it as a
# level, in its own clocks. The cut applies only when RESET reaches a core
# register, so a core whose RESET logic synthesis removes (NES uses it only for a
# button the shell does not read) has no exception that covers no paths.
set core_reset [get_registers "${base}|exec_reset_source"]
if {[get_collection_size $core_reset] != 1} {error "DE25 MiSTer shell core reset register changed"}
set core_reset_emu 0
foreach_in_collection load [get_fanouts $core_reset] {
    if {[string match "${base}|emu|*" [get_node_info -name $load]]} {incr core_reset_emu}
}
if {$core_reset_emu > 0} {
    set_false_path -from $core_reset -to [get_registers "${base}|emu|*"]
}

# Held bundles. Each word is held from its toggle until the receiver has
# copied it (the GP words, the file burst's bank counts, capture descriptors,
# the audio samples, the picture shape,
# and HPS window control), or
# while the receiver's synchronized valid is high (the picture size reported by
# transport). A ten-nanosecond flight is less than either two-stage control delay.
# Keep physical net, data, skew and min/max path bounds rather than cutting payloads.
foreach {label source sink minimum maximum} {
    gp_request {gp_crossing|request_payload[*]} {gp_crossing|core_gpo[*]} 17 32
    gp_reply {gp_crossing|reply_payload[*]} {gp_crossing|gpi[*]} 17 32
    file_count {file_burst|count_a[*] file_burst|count_b[*]} {file_burst|held_a[*] file_burst|held_b[*]} 22 22
    capture_desc {capture|desc_eof capture|desc_bank capture|desc_y[*] capture|desc_w[*] capture|desc_h[*] capture|desc_beats[*]}
        {capture|rd_eof capture|rd_bank capture|rd_y[*] capture|rd_w[*] capture|rd_h[*] capture|rd_beats[*]} 30 39
    picture_size {capture|pic_w_r[*] capture|pic_h_r[*]} {transport|picture_q[*]} 18 24
    audio_sample {core_signed core_left[*] core_right[*] core_mix[*]} {signed_q left_q[*] right_q[*] mix_q[*]} 35 35
    aspect {aspect|core_shape[*]} {aspect|shape_q[*]} 28 28
    audio_cap_sample {audio_cap_hold_l[*] audio_cap_hold_r[*]} {audio_cap_sys_l[*] audio_cap_sys_r[*]} 32 32
    window_base {window_control|base_lo[*] window_control|base_lo[*]~DUPLICATE*} {window_control|base_machine[*]} 20 64
    window_fault_record {window_control|fault_launch[*]} {window_control|machine_fault[*]} 5 5
} {
    set patterns {}
    foreach name $source {lappend patterns "${base}|${name}"}
    set launches [get_registers -nowarn $patterns]
    set patterns {}
    foreach name $sink {lappend patterns "${base}|${name}"}
    set captures [get_registers -nowarn $patterns]
    set launch_size [get_collection_size $launches]
    set capture_size [get_collection_size $captures]
    if {$launch_size < $minimum || $launch_size > $maximum ||
        $capture_size < $minimum || $capture_size > 64} {
        error "DE25 MiSTer shell held $label bundle endpoints changed ($launch_size -> $capture_size)"
    }
    set_net_delay -max 10.000 -from $launches -to $captures
    set_data_delay 10.000 -from $launches -to $captures
    set_max_skew 10.000 -from $launches -to $captures
    set_max_delay 10.000 -from $launches -to $captures
    if {[string match gp_* $label] || $label in {file_count capture_desc audio_sample aspect}} {
        # The GP, file-bank, capture-line, audio-sample and aspect transfers are enabled only after
        # the toggle's two-stage synchronizer, so the payload is held steady across
        # two receiving clock edges. The core's IOPLL takes CLK_50M through the
        # core clock network, so its tree arrives 3-5 ns after CLOCK1_50/clk_sys
        # and a zero hold bound cannot be padded at every corner. Hold is checked
        # one receiving edge earlier instead (set_min_delay would override this).
        set_multicycle_path -hold -end 1 -from $launches -to $captures
    } else {
        set_min_delay 0.000 -from $launches -to $captures
    }
}

# The peripheral reset asserts no machine-clock state here: the core's reset
# is the RUN synchronizer above. The shared PCM and I2S constraints follow,
# as for the Spectrum (see ../spectrum/spectrum-clocks.sdc).
set audio_sample [get_registers {fes_audio_inst|audio|held_sample[*]}]
set audio_pcm [get_registers {fes_audio_inst|audio|pcm[*]}]
if {[get_collection_size $audio_sample] == 0 || [get_collection_size $audio_sample] > 32 ||
    [get_collection_size $audio_pcm] == 0 || [get_collection_size $audio_pcm] > 32} {
    error "DE25 MiSTer shell PCM bundle endpoints changed"
}
set_net_delay -max 10.000 -from $audio_sample -to $audio_pcm
set_data_delay 10.000 -from $audio_sample -to $audio_pcm
set_max_skew 10.000 -from $audio_sample -to $audio_pcm
set_max_delay 10.000 -from $audio_sample -to $audio_pcm
# The PLL runs in direct mode, so its clock tree arrives about 5 ns after
# CLOCK1_50's, and the fitter cannot pad a zero bound at every corner. The
# request/acknowledge handshake in fes_audio_output.v keeps held_sample still
# from two audio edges before pcm reads it until two source edges (40 ns) after
# the last read, so a sample may arrive up to 10 ns early (Deano, 22 Dec 2026).
set_min_delay -10.000 -from $audio_sample -to $audio_pcm
foreach {label source head} {
    pcm_request {fes_audio_inst|audio|request} {fes_audio_inst|audio|request_meta}
    pcm_acknowledge {fes_audio_inst|audio|acknowledge} {fes_audio_inst|audio|ack_meta}
    scanout_fault {fes_video_inst|fault} {fes_audio_inst|fault_sync[0]}
    pcm_mute {fes_audio_inst|mute} {fes_audio_inst|audio|hold_meta}
} {
    set launches [get_registers $source]
    set first_d [get_pins -compatibility_mode -nocase "${head}|d"]
    if {[get_collection_size $launches] != 1 || [get_collection_size $first_d] != 1} {
        error "DE25 MiSTer shell $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}
set audio_release [get_registers {fes_audio_inst|audio|lock_meta fes_audio_inst|audio|lock_sync}]
set audio_clear [get_pins -compatibility_mode -nocase -nowarn {fes_audio_inst|audio|lock_meta|aclr fes_audio_inst|audio|lock_meta|clrn fes_audio_inst|audio|lock_sync|aclr fes_audio_inst|audio|lock_sync|clrn}]
if {[get_collection_size $audio_release] != 2 || [get_collection_size $audio_clear] != 2} {
    error "DE25 MiSTer shell audio reset-release endpoints changed"
}
set_false_path -to $audio_clear

# I2S, as the Spectrum's: divided clocks on the bit and word clock pins, and
# the ADV7513's setup and hold on the data pin (ADV7513 data sheet, audio AC
# specifications: tASU >= 2 ns, tAHLD >= 2 ns; zero board flight assumed).
foreach {label bit edges port} {
    bit_clock 1 {3 7 11} HDMI_SCLK
    word_clock 7 {255 511 767} HDMI_LRCLK
} {
    set phase_name [format {fes_audio_inst|audio|serializer|phase[%d]} $bit]
    set phase [get_registers $phase_name]
    set source_clock [get_pins -compatibility_mode -nocase "${phase_name}|clk"]
    set divided_clock [get_pins -compatibility_mode -nocase "${phase_name}|q"]
    set target [get_ports $port]
    if {[get_collection_size $phase] != 1 || [get_collection_size $source_clock] != 1 ||
        [get_collection_size $divided_clock] != 1 || [get_collection_size $target] != 1} {
        error "DE25 MiSTer shell I2S $label endpoints changed"
    }
    create_generated_clock -name "de25_i2s_${label}" -source $source_clock -edges $edges $phase
    create_generated_clock -name "de25_i2s_${label}_output" -master_clock "de25_i2s_${label}" \
        -source $divided_clock -divide_by 1 $target
}
set i2s_data [get_ports {HDMI_I2S}]
set i2s_launch [get_registers {fes_audio_inst|audio|serializer|sdata}]
if {[get_collection_size $i2s_data] != 1 || [get_collection_size $i2s_launch] != 1} {
    error "DE25 MiSTer shell I2S data endpoints changed"
}
set_output_delay -clock de25_i2s_bit_clock_output -max 2.000 $i2s_data
set_output_delay -clock de25_i2s_bit_clock_output -min -2.000 $i2s_data
set_false_path -hold -from $i2s_launch -to $i2s_data
set i2s_lock [get_registers {fes_machine_pll|machine_pll|tennm_ph2_iopll~pll_ctrl_reg}]
if {[get_collection_size $i2s_lock] != 1} {error "DE25 MiSTer shell I2S lock gate changed"}
set_false_path -from $i2s_lock -to $i2s_data

# DDRAM (1.4). The core's DDRAM_* run in its own DDRAM_CLK, which the core
# takes from its own IOPLL; fes_mister_ddram carries them to machine_clk in
# three dual-clock FIFOs (commands and packed write beats in, returned beats
# out) and one flush handshake. Each FIFO's Gray-coded pointer crosses as a
# bounded bundle into a two-register synchroniser: its bits must arrive within
# less than one period of either clock of each other (max skew 5 ns, under a
# 7.5 ns DDRAM_CLK period at 133 MHz), and the pointer may lag by any whole
# number of cycles, so its latency is bounded as the shell's other held
# bundles are (10 ns). The core's IOPLL takes CLK_50M through the core clock
# network, so its tree arrives 3-5 ns after machine_clk's: the setup bound
# keeps that room, and hold is checked one receiving edge earlier, since a
# pointer taken an edge early is one more whole cycle of lag the Gray rule
# allows. The FIFO entries themselves stay in M20K between their write and
# read, as the file burst's banks do (1.6): a bank's words are written before
# its commit toggle flips and read only after it has crossed. The flush request and its acknowledgement are levels into one first
# stage each. A core that ties DDRAM_* off leaves no DDRAM_CLK registers and
# none of these crossings.
set ddram_head [get_pins -compatibility_mode -nocase -nowarn "${base}|ddram|flush_req_sync[0]|d"]
if {[get_collection_size $ddram_head] > 1} {error "DE25 MiSTer shell DDRAM flush synchronizer changed"}
if {[get_collection_size $ddram_head] == 1} {
    foreach {label source head} {
        ddram_flush {ddram|flush_req} {ddram|flush_req_sync[0]}
        ddram_flush_ack {ddram|flush_ack} {ddram|flush_ack_sync[0]}
    } {
        set launches [get_registers "${base}|${source}"]
        set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]
        if {[get_collection_size $launches] != 1 || [get_collection_size $first_d] != 1} {
            error "DE25 MiSTer shell $label synchronizer endpoints changed"
        }
        set_false_path -from $launches -to $first_d
    }
    foreach {fifo bits} {cmd_fifo 5 wdata_fifo 7 rdata_fifo 10} {
        foreach {source sink} {wgray wgray_sync0 rgray rgray_sync0} {
            set launches [get_registers "${base}|ddram|${fifo}|${source}[*]"]
            set captures [get_registers "${base}|ddram|${fifo}|${sink}[*]"]
            if {[get_collection_size $launches] != $bits || [get_collection_size $captures] != $bits} {
                error "DE25 MiSTer shell DDRAM $fifo $source pointer endpoints changed"
            }
            set_net_delay -max 10.000 -from $launches -to $captures
            set_data_delay 10.000 -from $launches -to $captures
            set_max_skew 5.000 -from $launches -to $captures
            set_max_delay 10.000 -from $launches -to $captures
            set_multicycle_path -hold -end 1 -from $launches -to $captures
        }
    }
}

# SDRAM (1.1). The core drives the pins itself and forwards SDRAM_CLK through
# the shell's altddio_out (sys/altddio_out.v), whose one form the port check
# admits: the pin is the controller clock inverted, so the chips sample on the
# controller's falling edge. The cell's reference register is the only node
# that names the controller clock behind the pin, whatever the core calls it.
# A core that ties SDRAM_* off has no cell, and its pins stay undriven.
set sdram_reference [get_pins -compatibility_mode -nocase -nowarn "${base}|emu|*|fes_sdram_clock_reference|clk"]
if {[get_collection_size $sdram_reference] > 1} {error "DE25 MiSTer shell forwards more than one SDRAM clock"}
if {[get_collection_size $sdram_reference] == 1} {
    create_generated_clock -name DRAM_CLK -source $sdram_reference -invert [get_ports {DRAM_CLK}]
    # ISSI IS42/45VM16320G data sheet Rev. 0A, Table 11, taking the worst of
    # the -5, -6 and -75 grades, as the DE25's own SDRAM machines do (see
    # ../atari-st/atari-st-clocks.sdc): command, address and data-in setup
    # 2.0 ns and hold 1.0 ns. No board trace delay is documented, so the pin
    # budget assumes zero external flight time for every signal. The read is
    # not timed here: its access time depends on the core's CAS latency and
    # its capture edge on the core's controller, so build.py writes the read
    # constraints after this file from the port's reviewed SDRAM table
    # (config/port-sdram/<core_id>.toml), and refuses an SDRAM port without one.
    set sdram_outputs [get_ports {DRAM_ADDR[*] DRAM_BA[*] DRAM_CS_n[*] DRAM_CKE DRAM_RAS_n DRAM_CAS_n DRAM_WE_n
        DRAM_LDQM DRAM_UDQM DRAM_DQ[*]}]
    set sdram_data [get_ports {DRAM_DQ[*]}]
    if {[get_collection_size $sdram_outputs] != 39 || [get_collection_size $sdram_data] != 16} {
        error "DE25 MiSTer shell SDRAM pins changed"
    }
    set_output_delay -clock DRAM_CLK -max 2.000 $sdram_outputs
    set_output_delay -clock DRAM_CLK -min -1.000 $sdram_outputs
}

# A core PLL of two IOPLLs (a cascade, or a first stage before a retunable HVIO
# IOPLL): the first IOPLL's output, halved by mid_div, is the second's
# reference (build.py MID_DIVIDER). Each PLL module has one mid_div at most.
set mid_index 0
foreach_in_collection mid_div [get_registers -nowarn "${base}|emu|*|mid_div"] {
    set mid_name [get_object_info -name $mid_div]
    create_generated_clock -name fes_mister_core_pll_mid${mid_index} -divide_by 2 \
        -source [get_pins -compatibility_mode -nocase "${mid_name}|clk"] $mid_div
    incr mid_index
}
unset mid_index

# Fractional-clock and dynamic-reconfig wrapper CDC paths: each IOPLL lock
# enters its first synchronizer stage. The captures are named as registers so
# a lock gated in the wrapper (the HVIO lock behind a first stage) still
# matches, and an HVIO IOPLL whose lock no synchronizer takes is an error.
set hvio_lock_cut 0
foreach {src dst} {
    u_s1|fes_mister_core_pll*_s1|tennm_ph2_iopll~pll_ctrl_reg {u_casc|pll1_lock_sync[0]}
    u_s2|fes_mister_core_pll*_s2|tennm_ph2_iopll~pll_ctrl_reg {u_reconfig|lock_sync[0]}
    u_hvio|fes_mister_core_pll*_hvio|tennm_ph2_iopll~pll_ctrl_reg {u_avl|lock_sync[0]}
    u_hvio|fes_mister_core_pll*_hvio|tennm_ph2_iopll~pll_ctrl_reg {u_reconfig|lock_sync[0]}
} {
    set launch [get_keepers -nowarn "${base}|emu|*${src}"]
    set first [get_keepers -nowarn "${base}|emu|*${dst}"]
    if {[get_collection_size $launch] > 0 && [get_collection_size $first] > 0} {
        set_false_path -from $launch -to $first
        if {[string match u_hvio* $src]} {
            incr hvio_lock_cut
        }
    }
}
if {[get_collection_size [get_keepers -nowarn "${base}|emu|*u_hvio|fes_mister_core_pll*_hvio|tennm_ph2_iopll~pll_ctrl_reg"]] > 0 &&
    $hvio_lock_cut == 0} {
    error "DE25 MiSTer shell HVIO lock synchroniser changed"
}
unset hvio_lock_cut
foreach pat {
    {u_casc|rst_sync[*]}
    {dps_rst_sync[*]}
    {locked_sync[*]}
} {
    set clr [get_pins -compatibility_mode -nocase -nowarn [list "${base}|emu|*|${pat}|aclr" "${base}|emu|*|${pat}|clrn"]]
    if {[get_collection_size $clr] > 0} {
        set_false_path -to $clr
    }
}
# Each PLL module's wrapper (two modules may each have one) releases its
# locked_sync from one ready register, as build.py generates it: ready_q (a
# cascade, or a first stage before an HVIO IOPLL), else the HVIO Avalon init.
# A first stage's u_casc|cascade_locked feeds ready_q, not locked_sync, and a
# false path from it would cover no paths (TMC-20025).
set locked_first_d [get_pins -compatibility_mode -nocase -nowarn "${base}|emu|*|locked_sync\[0\]|d"]
set locked_suffix "|locked_sync\[0\]|d"
foreach_in_collection locked_d $locked_first_d {
    set locked_name [get_object_info -name $locked_d]
    if {[string range $locked_name end-[expr {[string length $locked_suffix] - 1}] end] ne $locked_suffix} {
        error "DE25 MiSTer shell core PLL locked_sync pin $locked_name changed"
    }
    set wrapper [string map {[ \\[ ] \\]} [string range $locked_name 0 end-[string length $locked_suffix]]]
    set locked_launch {}
    foreach ready {ready_q u_avl|init_done} {
        set locked_launch [get_registers -nowarn "${wrapper}|${ready}"]
        if {[get_collection_size $locked_launch] > 0} {break}
    }
    if {[get_collection_size $locked_launch] > 0} {
        set_false_path -from $locked_launch -to $locked_d
    }
}
unset locked_suffix

# A core's two PLL modules (1.5) are its two clock sources, as in upstream
# MiSTer, where pll and pll2 run from separate oscillator inputs and the core
# cuts them whole. Here both come from CLK_50M, so without a group Quartus
# times every crossing between them against an edge relationship that does
# not exist (PSX: 53.69 MHz video against 33.87 and 67.74 MHz). As
# asynchronous groups, each crossing is a CDC finding instead, and the package
# gate admits it only as a reviewed row of the shell's or the port's table.
set core_pll_clocks [get_clocks -nowarn "${base}|emu|pll|*"]
set core_pll2_clocks [get_clocks -nowarn "${base}|emu|pll2|*"]
if {[get_collection_size $core_pll_clocks] > 0 && [get_collection_size $core_pll2_clocks] > 0} {
    set_clock_groups -asynchronous -group $core_pll_clocks -group $core_pll2_clocks
}
