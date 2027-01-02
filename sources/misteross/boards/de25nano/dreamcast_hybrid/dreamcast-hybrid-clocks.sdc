# DE25 fes.dreamcast-hybrid Format-6 silicon bring-up core (pure BRAM, no SDRAM, no HPS window).
# Uses the shared machine PLL (52.222222 MHz machine_clk, 12.287582 MHz audio_clk)
# and minimal clk_sys scanout. No clock group is cut.
set fes_de25_min_scanout_base {soc_inst|subsys_periph|fes_scanout|fes_scanout|display|memory}
source [file join [file dirname [info script]] clocks.sdc]
unset fes_de25_min_scanout_base
set base {soc_inst|subsys_periph|fes_scanout|fes_scanout}

foreach {label source expected head second} {
    execution {core_mailbox|exec_reset} 1
        {display|execution_sync[0]} {display|execution_sync[1]}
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
    ui_active {ui_active_source} 1
        {ui_active_sync[0]} {ui_active_sync[1]}
    readiness {video_ready_source} 1
        {transport|video_ready_sync[0]} {transport|video_ready_sync[1]}
    readiness_machine {video_ready_source} 1
        {video_ready_machine_sync[0]} {video_ready_machine_sync[1]}
    status_toggle {status_toggle} 1
        {status_video|snap_sync[0]} {status_video|snap_sync[1]}
    status_ack {status_video|snap_ack} 1
        {status_ack_sync[0]} {status_ack_sync[1]}
} {
    set launches [get_registers "${base}|${source}"]
    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]
    set next_stage [get_registers "${base}|${second}"]
    if {[get_collection_size $launches] != $expected ||
        [get_collection_size $first_d] != 1 || [get_collection_size $next_stage] != 1} {
        error "DE25 Dreamcast Hybrid $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}

set coh_hold_launch [get_registers "${base}|core_mailbox|exec_reset"]
set coh_hold_first_d [get_pins -compatibility_mode -nocase {soc_inst|subsys_periph|fes_appcore_mmio|fes_appcore_mmio|ext_hold_sync[0]|d}]
set coh_hold_second [get_registers {soc_inst|subsys_periph|fes_appcore_mmio|fes_appcore_mmio|ext_hold_sync[1]}]
if {[get_collection_size $coh_hold_launch] != 1 ||
    [get_collection_size $coh_hold_first_d] != 1 || [get_collection_size $coh_hold_second] != 1} {
    error "DE25 Dreamcast Hybrid coherent_hold synchronizer endpoints changed"
}
set_false_path -from $coh_hold_launch -to $coh_hold_first_d

set launch [get_registers "${base}|status_payload\[*\]"]
set captures [get_registers "${base}|status_video|snapshot\[*\]"]
if {[get_collection_size $launch] == 0 || [get_collection_size $captures] == 0} {
    error "DE25 Dreamcast Hybrid status snapshot endpoints changed"
}
set_net_delay -max 10.000 -from $launch -to $captures
set_data_delay 10.000 -from $launch -to $captures
set_max_skew 10.000 -from $launch -to $captures
set_max_delay 10.000 -from $launch -to $captures
set_min_delay 0.000 -from $launch -to $captures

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
        error "DE25 Dreamcast Hybrid held $label bundle endpoints changed"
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
        error "DE25 Dreamcast Hybrid held $label bundle endpoints changed"
    }
    set_net_delay -max 10.000 -from $launches -to $captures
    set_data_delay 10.000 -from $launches -to $captures
    set_max_skew 10.000 -from $launches -to $captures
    set_max_delay 10.000 -from $launches -to $captures
    set_min_delay 0.000 -from $launches -to $captures
}

set machine_release [get_pins -compatibility_mode -nocase -nowarn "${base}|machine_release\[*\]|aclr ${base}|machine_release\[*\]|clrn"]
if {[get_collection_size $machine_release] != 2} {
    error "DE25 Dreamcast Hybrid machine reset release endpoints changed"
}
set_false_path -to $machine_release

set audio_sample [get_registers {fes_audio_inst|audio|held_sample[*]}]
set audio_pcm [get_registers {fes_audio_inst|audio|pcm[*]}]
if {[get_collection_size $audio_sample] == 0 || [get_collection_size $audio_sample] > 32 ||
    [get_collection_size $audio_pcm] == 0 || [get_collection_size $audio_pcm] > 32} {
    error "DE25 Dreamcast Hybrid PCM bundle endpoints changed"
}
set_net_delay -max 10.000 -from $audio_sample -to $audio_pcm
set_data_delay 10.000 -from $audio_sample -to $audio_pcm
set_max_skew 10.000 -from $audio_sample -to $audio_pcm
set_max_delay 10.000 -from $audio_sample -to $audio_pcm
set_min_delay 0.000 -from $audio_sample -to $audio_pcm
set app_audio_tog_launch [get_registers {soc_inst|subsys_periph|fes_appcore_mmio|fes_appcore_mmio|audio_hold_toggle}]
set app_audio_tog_d [get_pins -compatibility_mode -nocase "${base}|appcore_audio_toggle_sync[0]|d"]
set app_audio_tog_s2 [get_registers "${base}|appcore_audio_toggle_sync[1]"]
if {[get_collection_size $app_audio_tog_launch] != 1 || [get_collection_size $app_audio_tog_d] != 1 ||
    [get_collection_size $app_audio_tog_s2] != 1} {
    error "DE25 Dreamcast Hybrid appcore audio toggle synchronizer endpoints changed"
}
set_false_path -from $app_audio_tog_launch -to $app_audio_tog_d
set app_audio_sample [get_registers {soc_inst|subsys_periph|fes_appcore_mmio|fes_appcore_mmio|audio_hold_sample[*]}]
set app_audio_latched [get_registers "${base}|appcore_audio_latched[*]"]
if {[get_collection_size $app_audio_sample] != 16 || [get_collection_size $app_audio_latched] != 16} {
    error "DE25 Dreamcast Hybrid appcore audio bundle endpoints changed"
}
set_net_delay -max 10.000 -from $app_audio_sample -to $app_audio_latched
set_data_delay 10.000 -from $app_audio_sample -to $app_audio_latched
set_max_skew 10.000 -from $app_audio_sample -to $app_audio_latched
set_max_delay 10.000 -from $app_audio_sample -to $app_audio_latched
set_min_delay 0.000 -from $app_audio_sample -to $app_audio_latched
foreach {label source head} {
    pcm_request {fes_audio_inst|audio|request} {fes_audio_inst|audio|request_meta}
    pcm_acknowledge {fes_audio_inst|audio|acknowledge} {fes_audio_inst|audio|ack_meta}
    scanout_fault {fes_video_inst|fault} {fes_audio_inst|fault_sync[0]}
    pcm_mute {fes_audio_inst|mute} {fes_audio_inst|audio|hold_meta}
} {
    set launches [get_registers $source]
    set first_d [get_pins -compatibility_mode -nocase "${head}|d"]
    if {[get_collection_size $launches] != 1 || [get_collection_size $first_d] != 1} {
        error "DE25 Dreamcast Hybrid $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}
set audio_release [get_registers {fes_audio_inst|audio|lock_meta fes_audio_inst|audio|lock_sync}]
set audio_clear [get_pins -compatibility_mode -nocase -nowarn {fes_audio_inst|audio|lock_meta|aclr fes_audio_inst|audio|lock_meta|clrn fes_audio_inst|audio|lock_sync|aclr fes_audio_inst|audio|lock_sync|clrn}]
if {[get_collection_size $audio_release] != 2 || [get_collection_size $audio_clear] != 2} {
    error "DE25 Dreamcast Hybrid audio reset-release endpoints changed"
}
set_false_path -to $audio_clear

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
        error "DE25 Dreamcast Hybrid I2S $label endpoints changed"
    }
    create_generated_clock -name "de25_i2s_${label}" -source $source_clock -edges $edges $phase
    create_generated_clock -name "de25_i2s_${label}_output" -master_clock "de25_i2s_${label}" \
        -source $divided_clock -divide_by 1 $target
}

set i2s_data [get_ports {HDMI_I2S}]
set i2s_launch [get_registers {fes_audio_inst|audio|serializer|sdata}]
if {[get_collection_size $i2s_data] != 1 || [get_collection_size $i2s_launch] != 1} {
    error "DE25 Dreamcast Hybrid I2S data endpoints changed"
}
set_output_delay -clock de25_i2s_bit_clock_output -max 2.000 $i2s_data
set_output_delay -clock de25_i2s_bit_clock_output -min -2.000 $i2s_data
set_false_path -hold -from $i2s_launch -to $i2s_data

set i2s_lock [get_registers {fes_machine_pll|machine_pll|tennm_ph2_iopll~pll_ctrl_reg}]
if {[get_collection_size $i2s_lock] != 1} {
    error "DE25 Dreamcast Hybrid I2S lock gate changed"
}
set_false_path -from $i2s_lock -to $i2s_data
