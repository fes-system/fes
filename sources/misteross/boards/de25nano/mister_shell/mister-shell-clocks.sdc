# fes.mister-shell 1.2 on the managed DE25 board (see ../machine/board.py).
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
set fes_de25_standard_endpoint {soc_inst|subsys_periph|fes_scanout|fes_scanout}
source [file join [file dirname [info script]] clocks.sdc]
unset fes_de25_standard_endpoint
set base {soc_inst|subsys_periph|fes_scanout|fes_scanout}

# One launch register into one first-stage D pin. The display's drained
# synchronizer is not here: nothing in 1.0 reads the display's quiesced state
# (the transport reports DISPLAY_BUSY from its own command handshake), so
# synthesis removes it.
foreach {label source head} {
    core_reset {core_reset_source} {core_reset_sync[0]}
    gp_request {gp_crossing|request_toggle} {gp_crossing|request_sync[0]}
    gp_request_echo {gp_crossing|request_seen} {gp_crossing|request_echo[0]}
    gp_reply {gp_crossing|reply_toggle} {gp_crossing|reply_sync[0]}
    gp_reply_echo {gp_crossing|reply_seen} {gp_crossing|reply_echo[0]}
    video_ready {video_ready_source} {transport|video_ready_sync[0]}
    picture_valid {scaler|valid} {transport|picture_valid_sync[0]}
    picture_publish {scaler|pub_toggle} {scaler|pub_sync[0]}
    execution {core_reset_sync[1]} {display|execution_sync[0]}
    request {display|crossing|request_tag} {display|crossing|request_sync[0]}
    response {display|crossing|response_tag} {display|crossing|response_sync[0]}
} {
    set launches [get_registers "${base}|${source}"]
    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]
    if {[get_collection_size $launches] != 1 || [get_collection_size $first_d] != 1} {
        error "DE25 MiSTer shell $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}

# The output raster's vertical sync enters the core's I/O clock for UIO 0x30
# (wait for vsync). It is the display's registered pixel-clock output; only
# the first stage's D pin is asynchronous ingress.
set out_vs_head [get_pins -compatibility_mode -nocase "${base}|link|out_vs_sync[0]|d"]
if {[get_collection_size $out_vs_head] != 1} {error "DE25 MiSTer shell output vsync synchronizer changed"}
set_false_path -to $out_vs_head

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
# level, in its own clocks.
set core_reset [get_registers "${base}|core_reset_sync[1]"]
if {[get_collection_size $core_reset] != 1} {error "DE25 MiSTer shell core reset register changed"}
set_false_path -from $core_reset -to [get_registers "${base}|emu|*"]

# Held bundles. Each word is held from its toggle until the receiver has
# copied it (the GP words), or for a whole source frame after it (the picture
# geometry), or while the receiver's synchronized valid is high (the picture
# size the transport reports). A ten-nanosecond flight is less than either
# two-stage control delay. Keep physical net, data, skew and min/max path
# bounds rather than cutting the payloads. Constant bits leave synthesis
# with no register, so a bundle may be narrower than its declaration.
foreach {label source sink minimum maximum} {
    gp_request {gp_crossing|request_payload[*]} {gp_crossing|core_gpo[*]} 17 32
    gp_reply {gp_crossing|reply_payload[*]} {gp_crossing|gpi[*]} 17 32
    picture_geometry {scaler|pub_width[*] scaler|pub_height[*] scaler|pub_aspect[*]}
        {scaler|next_w[*] scaler|next_h[*] scaler|next_aspect[*]} 24 50
    picture_size {scaler|src_w[*] scaler|src_h[*]} {transport|picture_q[*]} 18 24
    command {display|crossing|payload[*]}
        {display|crossing|pixel_opcode[*] display|crossing|pixel_index[*] display|crossing|pixel_argument[*]} 31 31
    reply {display|crossing|returned_payload[*]}
        {display|crossing|response_error display|crossing|response_data[*]} 17 17
} {
    set patterns {}
    foreach name $source {lappend patterns "${base}|${name}"}
    set launches [get_registers $patterns]
    set patterns {}
    foreach name $sink {lappend patterns "${base}|${name}"}
    set captures [get_registers $patterns]
    foreach collection [list $launches $captures] {
        set size [get_collection_size $collection]
        if {$size < $minimum || $size > $maximum} {
            error "DE25 MiSTer shell held $label bundle endpoints changed ($size)"
        }
    }
    set_net_delay -max 10.000 -from $launches -to $captures
    set_data_delay 10.000 -from $launches -to $captures
    set_max_skew 10.000 -from $launches -to $captures
    set_max_delay 10.000 -from $launches -to $captures
    if {[string match gp_* $label]} {
        # The GP captures are enabled only after the toggle's two-stage
        # synchronizer, so the word has been stable for at least two receiving
        # clock edges. The core's IOPLL takes CLK_50M through the core clock
        # network, so its tree arrives 3-5 ns after clk_sys's and a zero hold
        # bound cannot be padded at every corner. Hold is checked one receiving
        # edge earlier instead (a set_min_delay would override this).
        set_multicycle_path -hold -end 1 -from $launches -to $captures
    } else {
        set_min_delay 0.000 -from $launches -to $captures
    }
}

# AUDIO_L/R/S as sys_top takes them: the shell registers them in the core's
# I/O clock, then samples those into the machine clock by a plain register
# stage. A sample can mix two adjacent core samples; the skew bound keeps that
# to one machine-clock edge in a million. The later stages stay timed.
set audio_launch [get_registers [list "${base}|core_left[*]" "${base}|core_right[*]" "${base}|core_signed"]]
set audio_capture [get_registers [list "${base}|left_q[*]" "${base}|right_q[*]" "${base}|signed_q"]]
if {[get_collection_size $audio_launch] != 33 || [get_collection_size $audio_capture] != 33} {
    error "DE25 MiSTer shell audio capture endpoints changed"
}
set_net_delay -max 10.000 -from $audio_launch -to $audio_capture
set_data_delay 10.000 -from $audio_launch -to $audio_capture
set_max_skew 10.000 -from $audio_launch -to $audio_capture
set_max_delay 10.000 -from $audio_launch -to $audio_capture
set_min_delay 0.000 -from $audio_launch -to $audio_capture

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
set_min_delay 0.000 -from $audio_sample -to $audio_pcm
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

# Core PLL settings (1.2). A core that retunes its PLL through sys/pll_cfg has
# one IOPLL per setting (emu|pll|pll_s<i>) and a glitch-free clock switch per
# output, every switch on the same select (fes_mister_pll_switch.v): one
# setting's clocks never share a net with another's. Each setting's clocks are
# physically exclusive with every other setting's; nothing else is cut.
if {[info exists ::env(FES_SDC_VARIANT)] && $::env(FES_SDC_VARIANT) eq "muxclk"} {
    for {set output 0} {$output < 32} {incr output} {
        set switched [get_pins -compatibility_mode -nowarn "${base}|emu|pll|switch_${output}|*|reduce_or_0|combout"]
        if {[get_collection_size $switched] == 0} continue
        for {set setting 0} {$setting < 4} {incr setting} {
            set master [get_clocks -nowarn "${base}|emu|pll|pll_s${setting}|fes_mister_core_pll_s${setting}_outclk${output}"]
            if {[get_collection_size $master] != 1} continue
            set name [get_clock_info -name $master]
            create_generated_clock -name "${base}|emu|pll|pll_s${setting}|fes_mister_core_pll_s${setting}_switched${output}" \
                -source [get_clock_info -targets $master] -master_clock $name -add $switched
            post_message -type info "DE25 MiSTer shell switched clock $output setting $setting from $name"
        }
    }
}
set core_settings {}
for {set setting 0} {$setting < 4} {incr setting} {
    set clocks [get_clocks -nowarn "${base}|emu|pll|pll_s${setting}|fes_mister_core_pll_s${setting}_*"]
    if {[get_collection_size $clocks] > 0} {lappend core_settings $clocks}
}
if {[llength $core_settings] == 1} {error "DE25 MiSTer shell found one core PLL setting"}

# SDRAM (1.1). The core drives the pins itself and forwards SDRAM_CLK through
# the shell's altddio_out (sys/altddio_out.v), whose one form the port check
# admits: the pin is the controller clock inverted, so the chips sample on the
# controller's falling edge. The cell's reference register is the only node
# that names the controller clock behind the pin, whatever the core calls it.
# A core that ties SDRAM_* off has no cell, and its pins stay undriven.
set sdram_reference [get_pins -compatibility_mode -nocase -nowarn "${base}|emu|*|fes_sdram_clock_reference|clk"]
if {[get_collection_size $sdram_reference] > 1} {error "DE25 MiSTer shell forwards more than one SDRAM clock"}
if {[get_collection_size $sdram_reference] == 1} {
    # The pin's clock, once per core PLL setting when the PLL is retuned: the
    # setting's output that reaches the reference register through its switch.
    set sdram_clocks {}
    if {[llength $core_settings] == 0} {
        create_generated_clock -name DRAM_CLK -source $sdram_reference -invert [get_ports {DRAM_CLK}]
        lappend sdram_clocks DRAM_CLK
    } else {
        set sources {}
        foreach_in_collection node [get_fanins -clock -stop_at_clocks $sdram_reference] {
            lappend sources [get_node_info -name $node]
        }
        set setting 0
        foreach clocks $core_settings {
            if {[info exists ::env(FES_SDC_VARIANT)] && $::env(FES_SDC_VARIANT) eq "s0only" && $setting > 0} break
            set masters {}
            foreach_in_collection clock $clocks {
                foreach_in_collection target [get_clock_info -targets $clock] {
                    if {[lsearch -exact $sources [get_node_info -name $target]] >= 0} {
                        lappend masters [get_clock_info -name $clock]
                    }
                }
            }
            if {[llength $masters] != 1} {
                error "DE25 MiSTer shell SDRAM clock has [llength $masters] masters in setting $setting: $masters (clock sources [lrange $sources 0 7])"
            }
            create_generated_clock -name DRAM_CLK_s${setting} -source $sdram_reference \
                -master_clock [lindex $masters 0] -invert -add [get_ports {DRAM_CLK}]
            lappend sdram_clocks DRAM_CLK_s${setting}
            incr setting
        }
    }
    # ISSI IS42/45VM16320G data sheet Rev. 0A, Table 11, taking the worst of
    # the -5, -6 and -75 grades, as the DE25's own SDRAM machines do (see
    # ../atari-st/atari-st-clocks.sdc): command, address and data-in setup
    # 2.0 ns and hold 1.0 ns; at CAS latency 2, access time tAC <= 8 ns and
    # data-out hold tOH >= 2.1 ns. No board trace delay is documented, so the
    # pin budget assumes zero external flight time for every signal. Which
    # core edge captures a read word is the core's own design: its reviewed
    # port constraints bind it, and without them a read is timed to the next
    # edge and fails, as it should.
    set sdram_outputs [get_ports {DRAM_ADDR[*] DRAM_BA[*] DRAM_CS_n[*] DRAM_CKE DRAM_RAS_n DRAM_CAS_n DRAM_WE_n
        DRAM_LDQM DRAM_UDQM DRAM_DQ[*]}]
    set sdram_data [get_ports {DRAM_DQ[*]}]
    if {[get_collection_size $sdram_outputs] != 39 || [get_collection_size $sdram_data] != 16} {
        error "DE25 MiSTer shell SDRAM pins changed"
    }
    set fes_variant [expr {[info exists ::env(FES_SDC_VARIANT)] ? $::env(FES_SDC_VARIANT) : ""}]
    post_message -type info "DE25 MiSTer shell SDC variant '$fes_variant', SDRAM clocks $sdram_clocks"
    foreach clock $sdram_clocks {
        set_output_delay -clock $clock -max 2.000 -add_delay $sdram_outputs
        set_output_delay -clock $clock -min -1.000 -add_delay $sdram_outputs
        if {$fes_variant eq "in0" && $clock ne [lindex $sdram_clocks 0]} continue
        if {$fes_variant eq "noin"} continue
        set_input_delay -clock $clock -max 8.000 -add_delay $sdram_data
        set_input_delay -clock $clock -min 2.100 -add_delay $sdram_data
    }
}
# The settings' groups, each with its SDRAM pin clock when the core has one.
if {[llength $core_settings] > 1} {
    set groups {}
    set setting 0
    foreach clocks $core_settings {
        set dram [get_clocks -nowarn DRAM_CLK_s${setting}]
        if {[get_collection_size $dram] == 1 && $fes_variant ne "nogroupdram"} {set clocks [add_to_collection $clocks $dram]}
        lappend groups -group $clocks
        incr setting
    }
    set_clock_groups -physically_exclusive {*}$groups
}
