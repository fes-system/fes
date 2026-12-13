# Managed DE25 clock-synthesis test uses the same qualified board/reset/fabric
# shell as MENU and the managed RAM Tester. No clock group is cut: every CDC
# synchronizer ingress and held-payload bundle between CLOCK0_50, CLOCK1_50
# (PLL1/PLL2), and CLOCK2_50 is constrained explicitly here.
set fes_de25_standard_endpoint {soc_inst|subsys_periph|fes_scanout|fes_scanout}
source [file join [file dirname [info script]] clocks.sdc]
unset fes_de25_standard_endpoint
set base {soc_inst|subsys_periph|fes_scanout|fes_scanout}

# Mailbox, display crossing, and transport health synchronizer ingresses.
foreach {label source expected head second} {
    execution {gp_mailbox|exec_reset} 1
        {display|execution_sync[0]} {display|execution_sync[1]}
    drained {display|quiesced_source} 1
        {display|quiesced_sync[0]} {display|quiesced_sync[1]}
    request {display|crossing|request_tag} 1
        {display|crossing|request_sync[0]} {display|crossing|request_sync[1]}
    response {display|crossing|response_tag} 1
        {display|crossing|response_sync[0]} {display|crossing|response_sync[1]}
    transport_health {transport_ready_source} 1
        {transport_ready_sync[0]} {transport_ready_sync[1]}
    gp_request {gp_crossing|request_payload[31]} 1
        {gp_crossing|request_sync[0]} {gp_crossing|request_sync[1]}
    gp_reply {gp_crossing|reply_payload[23]} 1
        {gp_crossing|reply_sync[0]} {gp_crossing|reply_sync[1]}
    readiness {video_ready_source} 1
        {transport|video_ready_sync[0]} {transport|video_ready_sync[1]}
    snap_toggle {status_video|snap_toggle_sys} 1
        {status_video|snap_toggle_sync[0]} {status_video|snap_toggle_sync[1]}
    snap_ack {status_video|snap_ack_px} 1
        {status_video|ack_sync[0]} {status_video|ack_sync[1]}
    dps_enable {dps_en_source} 1
        {dps_en_sync[0]} {dps_en_sync[1]}
    dps_ctrl {dps_ctrl_en_src} 1
        {dps_ctrl_sync[0]} {dps_ctrl_sync[1]}
    ui_active {ui_active_src} 1
        {ui_active_sync[0]} {ui_active_sync[1]}
    display_faulted {display_faulted_src} 1
        {display_faulted_sync[0]} {display_faulted_sync[1]}
} {
    set launches [get_registers "${base}|${source}"]
    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]
    set next_stage [get_registers "${base}|${second}"]
    if {[get_collection_size $launches] != $expected ||
        [get_collection_size $first_d] != 1 || [get_collection_size $next_stage] != 1} {
        error "DE25 Clock Test $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}
for {set idx 0} {$idx < 3} {incr idx} {
    set launches [get_registers "${base}|dps_mode_src\[$idx\]"]
    set first_d [get_pins -compatibility_mode -nocase "${base}|dps_mode_sync0\[$idx\]|d"]
    set next_stage [get_registers "${base}|dps_mode_sync1\[$idx\]"]
    if {[get_collection_size $launches] != 1 ||
        [get_collection_size $first_d] != 1 || [get_collection_size $next_stage] != 1} {
        error "DE25 Clock Test dps_mode[$idx] synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}

# Frequency-meter CDC synchronizer ingresses (base, cascade, dps meters).
foreach meter {meter_base meter_cascade meter_dps} {
    foreach {label source head second} {
        gate gate_toggle_ref gate_sync[0] gate_sync[1]
        ack  ack_toggle_meas ack_sync[0]  ack_sync[1]
    } {
        set launches [get_registers "${base}|${meter}|${source}"]
        set first_d [get_pins -compatibility_mode -nocase "${base}|${meter}|${head}|d"]
        set next_stage [get_registers "${base}|${meter}|${second}"]
        if {[get_collection_size $launches] != 1 ||
            [get_collection_size $first_d] != 1 || [get_collection_size $next_stage] != 1} {
            error "DE25 Clock Test ${meter} ${label} synchronizer endpoints changed"
        }
        set_false_path -from $launches -to $first_d
    }
    set launches [get_registers "${base}|${meter}|held_count[*]"]
    set captures [get_registers "${base}|${meter}|captured[*]"]
    if {[get_collection_size $launches] != 32 || [get_collection_size $captures] != 32} {
        error "DE25 Clock Test ${meter} held_count bundle endpoints changed"
    }
    set_net_delay -max 10.000 -from $launches -to $captures
    set_data_delay 10.000 -from $launches -to $captures
    set_max_skew 10.000 -from $launches -to $captures
    set_max_delay 10.000 -from $launches -to $captures
    set_min_delay 0.000 -from $launches -to $captures
}

# Status video single-bit synchronizers (clk_sys -> pixel_clk).
foreach {src dst} {
    base_alive_src base_alive_sync
    casc_alive_src casc_alive_sync
    dps_alive_src  dps_alive_sync
    casc_pass_src  casc_pass_sync
    casc_fail_src  casc_fail_sync
    dps_pass_src   dps_pass_sync
    dps_fail_src   dps_fail_sync
    pll1_lock_src  pll1_lock_sync
    casc_lock_src  casc_lock_sync
    hvio_init_src  hvio_init_sync
    dps_over_src   dps_over_sync
    dps_en_src     dps_en_sync
} {
    set launch [get_registers "${base}|status_video|${src}"]
    set first_d [get_pins -compatibility_mode -nocase "${base}|status_video|${dst}[0]|d"]
    set next_stage [get_registers "${base}|status_video|${dst}[1]"]
    if {[get_collection_size $launch] != 1 || [get_collection_size $first_d] != 1 ||
        [get_collection_size $next_stage] != 1} {
        error "DE25 Clock Test status_video ${src} synchronizer endpoints changed"
    }
    set_false_path -from $launch -to $first_d
}

# Held 128-bit BCD snapshot bundle (clk_sys -> pixel_clk).
set snap_launch [get_registers "${base}|status_video|snap_payload[*]"]
set snap_capture [get_registers "${base}|status_video|px_bcd[*]"]
if {[get_collection_size $snap_launch] != 128 || [get_collection_size $snap_capture] != 128} {
    error "DE25 Clock Test status_video snap_payload bundle changed"
}
set_net_delay -max 10.000 -from $snap_launch -to $snap_capture
set_data_delay 10.000 -from $snap_launch -to $snap_capture
set_max_skew 10.000 -from $snap_launch -to $snap_capture
set_max_delay 10.000 -from $snap_launch -to $snap_capture
set_min_delay 0.000 -from $snap_launch -to $snap_capture

# Board-top PLL wrapper status & lock CDC ingresses.
foreach {label launch_pat head_sub next_sub} {
    wrap_pll1_lock {fes_clktest_pll|pll1|clktest_pll1|tennm_ph2_iopll~pll_ctrl_reg}
        {pll1_lock_sync[0]} {pll1_lock_sync[1]}
    wrap_casc_lock {fes_clktest_pll|cascade_locked_reg}
        {casc_lock_sync[0]} {casc_lock_sync[1]}
    wrap_hvio_init {fes_clktest_pll|hvio_init_done_reg}
        {hvio_init_sync[0]} {hvio_init_sync[1]}
    wrap_dps_over {fes_clktest_pll|dps_overrun_reg}
        {dps_over_sync[0]} {dps_over_sync[1]}
    wrap_dps_step {fes_clktest_pll|dps_step_toggle}
        {step_tog_sync[0]} {step_tog_sync[1]}
} {
    set launch [get_registers $launch_pat]
    set first_d [get_pins -compatibility_mode -nocase "${base}|${head_sub}|d"]
    set next_stage [get_registers "${base}|${next_sub}"]
    if {[get_collection_size $launch] != 1 || [get_collection_size $first_d] != 1 ||
        [get_collection_size $next_stage] != 1} {
        error "DE25 Clock Test $label synchronizer endpoints changed"
    }
    set_false_path -from $launch -to $first_d
}
foreach {label launch_pat head_pat next_pat} {
    casc_ctrl_lock1 {fes_clktest_pll|pll_casc1|clktest_pll_casc1|tennm_ph2_iopll~pll_ctrl_reg}
        {fes_clktest_pll|cascade_ctrl|pll1_lock_sync[0]} {fes_clktest_pll|cascade_ctrl|pll1_lock_sync[1]}
    casc_ctrl_lock2 {fes_clktest_pll|pll2|clktest_pll2|tennm_ph2_iopll~pll_ctrl_reg}
        {fes_clktest_pll|cascade_ctrl|pll2_lock_sync[0]} {fes_clktest_pll|cascade_ctrl|pll2_lock_sync[1]}
    hvio_avl_lock {fes_clktest_pll|pll1|clktest_pll1|tennm_ph2_iopll~pll_ctrl_reg}
        {fes_clktest_pll|dps_hvio|lock_sync[0]} {fes_clktest_pll|dps_hvio|lock_sync[1]}
} {
    set launch [get_registers $launch_pat]
    set first_d [get_pins -compatibility_mode -nocase "${head_pat}|d"]
    set next_stage [get_registers $next_pat]
    if {[get_collection_size $launch] != 1 || [get_collection_size $first_d] != 1 ||
        [get_collection_size $next_stage] != 1} {
        error "DE25 Clock Test $label synchronizer endpoints changed"
    }
    set_false_path -from $launch -to $first_d
}

# Upstream IOPLL locked -> downstream IOPLL permit_cal is an asynchronous
# static calibration-enable level required by Agilex 5 Error (20181) to wire
# structurally without intermediate registers; cascade_ctrl holds pll2_rst
# for 128 ref_clk cycles after lock before releasing pll2.
set permit_launch [get_registers {fes_clktest_pll|pll_casc1|clktest_pll_casc1|tennm_ph2_iopll~pll_ctrl_reg}]
set permit_pin [get_pins -compatibility_mode -nocase {fes_clktest_pll|pll2|clktest_pll2|tennm_ph2_iopll|permit_cal}]
set permit_capture [get_registers {fes_clktest_pll|pll2|clktest_pll2|tennm_ph2_iopll~pll_ctrl_reg}]
if {[get_collection_size $permit_launch] != 1 || [get_collection_size $permit_pin] != 1 ||
    [get_collection_size $permit_capture] != 1} {
    error "DE25 Clock Test permit_cal endpoints changed"
}
set_false_path -from $permit_launch -through $permit_pin -to $permit_capture

# Async reset-release clears on cascade_ctrl, dps_rst_sync, and audio lock chain.
foreach {label pat expected} {
    casc_rst_sync {fes_clktest_pll|cascade_ctrl|rst_sync[*]} 2
    dps_rst_sync  {fes_clktest_pll|dps_rst_sync[*]} 2
} {
    set regs [get_registers $pat]
    set clr [get_pins -compatibility_mode -nocase -nowarn [format {%s|aclr %s|clrn} $pat $pat]]
    if {[get_collection_size $regs] != $expected || [get_collection_size $clr] != $expected} {
        error "DE25 Clock Test $label reset-release endpoints changed"
    }
    set_false_path -to $clr
}
set audio_release [get_registers {fes_audio_inst|audio|lock_meta fes_audio_inst|audio|lock_sync}]
set audio_clear [get_pins -compatibility_mode -nocase -nowarn {fes_audio_inst|audio|lock_meta|aclr fes_audio_inst|audio|lock_meta|clrn fes_audio_inst|audio|lock_sync|aclr fes_audio_inst|audio|lock_sync|clrn}]
if {[get_collection_size $audio_release] != 2 || [get_collection_size $audio_clear] != 2} {
    error "DE25 Clock Test audio reset-release endpoints changed"
}
set_false_path -to $audio_clear

# Held bundles for display crossing and GP crossing.
foreach {label source sink expected} {
    command {display|crossing|payload[*]}
        {display|crossing|pixel_opcode[*] display|crossing|pixel_index[*] display|crossing|pixel_argument[*]} 31
    reply {display|crossing|returned_payload[*]}
        {display|crossing|response_error display|crossing|response_data[*]} 17
} {
    set launches [get_registers "${base}|${source}"]
    set patterns {}
    foreach name $sink {lappend patterns "${base}|${name}"}
    set captures [get_registers $patterns]
    if {[get_collection_size $launches] != $expected || [get_collection_size $captures] != $expected} {
        error "DE25 Clock Test held $label bundle endpoints changed"
    }
    set_net_delay -max 10.000 -from $launches -to $captures
    set_data_delay 10.000 -from $launches -to $captures
    set_max_skew 10.000 -from $launches -to $captures
    set_max_delay 10.000 -from $launches -to $captures
    set_min_delay 0.000 -from $launches -to $captures
}
foreach {label source sink toggle launches_expected captures_minimum} {
    gp_request request_payload machine_gpo 31 31 31
    gp_reply reply_payload gpi 23 31 17
} {
    set launches [remove_from_collection [get_registers "${base}|gp_crossing|${source}\[*\]"] \
        [get_registers "${base}|gp_crossing|${source}\[$toggle\]"]]
    set captures [remove_from_collection [get_registers "${base}|gp_crossing|${sink}\[*\]"] \
        [get_registers "${base}|gp_crossing|${sink}\[$toggle\]"]]
    if {[get_collection_size $launches] != $launches_expected ||
        [get_collection_size $captures] < $captures_minimum || [get_collection_size $captures] > 31} {
        error "DE25 Clock Test held $label bundle endpoints changed"
    }
    set_net_delay -max 10.000 -from $launches -to $captures
    set_data_delay 10.000 -from $launches -to $captures
    set_max_skew 10.000 -from $launches -to $captures
    set_max_delay 10.000 -from $launches -to $captures
    set_min_delay 0.000 -from $launches -to $captures
}
foreach {label launch_pat capture_pat width} {
    hvio_init_shadow {fes_clktest_pll|dps_hvio|init_shadow_word[*]} {init_shadow_sys[*]} 32
    hvio_init_rd_raw {fes_clktest_pll|dps_hvio|init_rd_raw[*]} {init_rd_raw_sys[*]} 80
} {
    set launches [get_registers $launch_pat]
    set captures [get_registers "${base}|${capture_pat}"]
    if {[get_collection_size $launches] != $width ||
        [get_collection_size $captures] != $width} {
        error "DE25 Clock Test held $label bundle endpoints changed"
    }
    set_net_delay -max 10.000 -from $launches -to $captures
    set_data_delay 10.000 -from $launches -to $captures
    set_max_skew 10.000 -from $launches -to $captures
    set_max_delay 10.000 -from $launches -to $captures
    set_min_delay 0.000 -from $launches -to $captures
}

# Audio crossings and I2S pin constraints. clktest ties audio_sample to 16'sd0,
# so synthesis folds constant-zero PCM datapath/sdata registers; guard their
# collections while always checking the active I2S bit/word clock dividers.
set audio_sample [get_registers -nowarn {fes_audio_inst|audio|held_sample[*]}]
set audio_pcm [get_registers -nowarn {fes_audio_inst|audio|pcm[*]}]
if {[get_collection_size $audio_sample] > 0 || [get_collection_size $audio_pcm] > 0} {
    if {[get_collection_size $audio_sample] == 0 || [get_collection_size $audio_sample] > 32 ||
        [get_collection_size $audio_pcm] == 0 || [get_collection_size $audio_pcm] > 32} {
        error "DE25 Clock Test PCM bundle endpoints changed"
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
            error "DE25 Clock Test $label synchronizer endpoints changed"
        }
        set_false_path -from $launches -to $first_d
    }
}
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
        error "DE25 Clock Test I2S $label endpoints changed"
    }
    create_generated_clock -name "de25_i2s_${label}" -source $source_clock -edges $edges $phase
    create_generated_clock -name "de25_i2s_${label}_output" -master_clock "de25_i2s_${label}" \
        -source $divided_clock -divide_by 1 $target
}
set i2s_data [get_ports {HDMI_I2S}]
set i2s_launch [get_registers -nowarn {fes_audio_inst|audio|serializer|sdata}]
set i2s_lock [get_registers {fes_clktest_pll|pll1|clktest_pll1|tennm_ph2_iopll~pll_ctrl_reg}]
if {[get_collection_size $i2s_launch] == 1} {
    if {[get_collection_size $i2s_data] != 1 || [get_collection_size $i2s_lock] != 1} {
        error "DE25 Clock Test I2S data endpoints changed"
    }
    set_output_delay -clock de25_i2s_bit_clock_output -max 2.000 $i2s_data
    set_output_delay -clock de25_i2s_bit_clock_output -min -2.000 $i2s_data
    set_false_path -hold -from $i2s_launch -to $i2s_data
    set_false_path -from $i2s_lock -to $i2s_data
}
