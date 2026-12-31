# The machine PLL supplies the 188/3 MHz renderer and the audio clock.
# The direct reference PLL supplies the 100 MHz TMU and 125 MHz CPU.
set fes_de25_min_scanout_base {soc_inst|subsys_periph|fes_scanout|fes_scanout|display|memory}
source [file join [file dirname [info script]] clocks.sdc]
unset fes_de25_min_scanout_base
set base {soc_inst|subsys_periph|fes_scanout|fes_scanout}

# drained (display|quiesced_source -> quiesced_sync) is omitted because
# fes_core_mailbox has no display_quiesced input and the observation port is
# terminated in Qsys, so synthesis prunes the entire dead chain.
foreach {label source expected head second} {
    guest_launch {guest|link|active} 1 {guest|link|active_sync[0]} {guest|link|active_sync[1]}
    guest_running {guest|link|active_sync[1]} 1 {guest|link|return_sync[0]} {guest|link|return_sync[1]}
    guest_request {guest|link|tag} 1 {guest|link|tag_sync[0]} {guest|link|tag_sync[1]}
    guest_reply {guest|link|answer} 1 {guest|link|answer_sync[0]} {guest|link|answer_sync[1]}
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
    texture_request {sdram|tag} 1 {sdram|tag_sync[0]} {sdram|tag_sync[1]}
    texture_reply {sdram|ack} 1 {sdram|ack_sync[0]} {sdram|ack_sync[1]}
    feed_request {feed_tag} 1 {feed_request_sync[0]} {feed_request_sync[1]}
    feed_reply {feed_ack} 1 {feed_reply_sync[0]} {feed_reply_sync[1]}
    row_request {replay|display|request} 1
        {replay|display|request_sync[0]} {replay|display|request_sync[1]}
    row_complete {replay|display|ack} 1
        {replay|display|ack_sync[0]} {replay|display|ack_sync[1]}
    retrace {replay|display|vs_source} 1
        {replay|display|vs_sync[0]} {replay|display|vs_sync[1]}
    surface_ready {replay|display|ready_source} 1
        {replay|display|ready_sync[0]} {replay|display|ready_sync[1]}
    memory_fault {replay|display|error_source} 1
        {replay|display|error_sync[0]} {replay|display|error_sync[1]}
} {
    set launches [get_registers "${base}|${source}"]
    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]
    set next_stage [get_registers "${base}|${second}"]
    if {[get_collection_size $launches] != $expected ||
        [get_collection_size $first_d] != 1 || [get_collection_size $next_stage] != 1} {
        error "DE25 SST-1 $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}

# Guest cache transfers hold the bundle until the opposite domain has
# acknowledged capture. Bound every bit within one fast clock cycle.
foreach {source sink expected} {
    {guest|link|payload[*]} {guest|link|command[*]} 279
    {guest|link|reply[*]} {guest|link|result[*]} 256
} {
    set launches [get_registers "$base|$source"]
    set captures [get_registers "$base|$sink"]
    if {[get_collection_size $launches] != $expected || [get_collection_size $captures] != $expected} {
        error "DE25 SST-1 guest bundle endpoints changed for $source"
    }
    set_net_delay -max 7.000 -from $launches -to $captures
    set_data_delay 7.000 -from $launches -to $captures
    set_max_skew 7.000 -from $launches -to $captures
    set_max_delay 7.000 -from $launches -to $captures
    set_min_delay 0.000 -from $launches -to $captures
}

# Bound both flight and skew to less than the shortest interval between
# one-bit Gray pointer transitions. Only the first synchronizer D is cut.
foreach {source sink} {{wgray[*]} {wr_meta[*]} {rgray[*]} {rd_meta[*]}} {
    set launches [get_registers "$base|guest|fifo|$source"]
    set captures [get_registers "$base|guest|fifo|$sink"]
    set heads [get_pins -compatibility_mode -nocase "$base|guest|fifo|$sink|d"]
    if {[get_collection_size $launches] != 11 || [get_collection_size $captures] != 11 ||
        [get_collection_size $heads] != 11} {
        error "DE25 SST-1 posted-write FIFO pointer endpoints changed for $source"
    }
    set_false_path -from $launches -to $heads
    set_net_delay -max 7.000 -from $launches -to $captures
    set_data_delay 7.000 -from $launches -to $captures
    set_max_skew 7.000 -from $launches -to $captures
}

# LPDDR4 B calibration and the controller both use machine_clk.
# The row number is held from the request until the fill is acknowledged,
# covering both request synchronizer stages and the following capture.
set row_launch [get_registers "${base}|replay|display|request_y\[*\]"]
set row_latch [get_registers "${base}|replay|display|line_y\[*\]"]
if {[get_collection_size $row_launch] != 9 || [get_collection_size $row_latch] != 9} {
    error "DE25 SST-1 held row endpoints changed"
}
set_net_delay -max 10.000 -from $row_launch -to $row_latch
set_data_delay 10.000 -from $row_launch -to $row_latch
set_max_skew 10.000 -from $row_launch -to $row_latch
set_max_delay 10.000 -from $row_launch -to $row_latch
set_min_delay 0.000 -from $row_launch -to $row_latch

# Held display CDC bundles (machine_clk <-> clk_sys).
foreach {label source sink expected} {
    texture_request {sdram|payload[*]} {sdram|command[*]} 306
    texture_reply {sdram|reply[*]} {sdram|tmu_rdata[*]} 256
    feed_request {feed_request[*]} {feed_command[*]} 43
    feed_reply {feed_reply[*]} {feed_result[*]} 33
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
        error "DE25 SST-1 held $label bundle endpoints changed"
    }
    set_net_delay -max 10.000 -from $launches -to $captures
    set_data_delay 10.000 -from $launches -to $captures
    set_max_skew 10.000 -from $launches -to $captures
    set_max_delay 10.000 -from $launches -to $captures
    set_min_delay 0.000 -from $launches -to $captures
}

# Held GP words (clk_sys <-> machine_clk).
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
        error "DE25 SST-1 held $label bundle endpoints changed"
    }
    set_net_delay -max 10.000 -from $launches -to $captures
    set_data_delay 10.000 -from $launches -to $captures
    set_max_skew 10.000 -from $launches -to $captures
    set_max_delay 10.000 -from $launches -to $captures
    set_min_delay 0.000 -from $launches -to $captures
}

set machine_clock [get_clocks -nowarn {fes_machine_pll|machine_pll_outclk0}]
if {[get_collection_size $machine_clock] != 1} {
    error "DE25 SST-1 machine clock is missing or ambiguous"
}
set machine_period [get_clock_info -period $machine_clock]
set machine_bundle_max_ns [format %.3f [expr {min(10.0, (floor($machine_period * 1000.0) - 1.0) / 1000.0)}]]

# Window control block (fes_de25_hps_window_control).
foreach {label source head expected} {
    window_drained {window_control|drained_source} {window_control|drained_sync[0]} 1
    window_held {window_control|held_source} {window_control|held_sync[0]} 1
    window_fault_request {window_control|fault_request} {window_control|fault_request_sync[0]} 1
    window_fault_ack {window_control|fault_ack} {window_control|fault_ack_sync[0]} 1
    window_granted {window_control|granted} {window_control|granted_sync[0]} 1
    window_clear {window_control|clear_toggle} {window_control|clear_sync[0]} 1
} {
    set launches [get_registers "${base}|${source}"]
    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]
    if {[get_collection_size $launches] != $expected || [get_collection_size $first_d] != 1} {
        error "DE25 SST-1 $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}

foreach {label sources sinks launches_min launches_max captures_min captures_max} {
    window_base {window_control|base_lo[*] window_control|base_lo[*]~DUPLICATE*} {window_control|base_machine[*]} 20 64 20 32
    window_fault_record {window_control|fault_launch[*]} {window_control|machine_fault[*]} 5 5 5 5
} {
    set patterns {}
    foreach name $sources {lappend patterns "${base}|${name}"}
    set launches [get_registers -nowarn $patterns]
    set captures [get_registers -nowarn "${base}|${sinks}"]
    if {[get_collection_size $launches] < $launches_min || [get_collection_size $launches] > $launches_max ||
        [get_collection_size $captures] < $captures_min || [get_collection_size $captures] > $captures_max} {
        error "DE25 SST-1 held $label bundle endpoints changed"
    }
    set_net_delay -max $machine_bundle_max_ns -from $launches -to $captures
    set_data_delay $machine_bundle_max_ns -from $launches -to $captures
    set_max_skew $machine_bundle_max_ns -from $launches -to $captures
    set_max_delay $machine_bundle_max_ns -from $launches -to $captures
    set_min_delay 0.000 -from $launches -to $captures
}

# Coherent PCM crossing (machine_clk <-> audio_clk).
set audio_sample [get_registers {fes_audio_inst|audio|held_sample[*]}]
set audio_pcm [get_registers {fes_audio_inst|audio|pcm[*]}]
if {[get_collection_size $audio_sample] == 0 || [get_collection_size $audio_sample] > 32 ||
    [get_collection_size $audio_pcm] == 0 || [get_collection_size $audio_pcm] > 32} {
    error "DE25 SST-1 PCM bundle endpoints changed"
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
        error "DE25 SST-1 $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}
set audio_release [get_registers {fes_audio_inst|audio|lock_meta fes_audio_inst|audio|lock_sync}]
set audio_clear [get_pins -compatibility_mode -nocase -nowarn {fes_audio_inst|audio|lock_meta|aclr fes_audio_inst|audio|lock_meta|clrn fes_audio_inst|audio|lock_sync|aclr fes_audio_inst|audio|lock_sync|clrn}]
if {[get_collection_size $audio_release] != 2 || [get_collection_size $audio_clear] != 2} {
    error "DE25 SST-1 audio reset-release endpoints changed"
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
        error "DE25 SST-1 I2S $label endpoints changed"
    }
    create_generated_clock -name "de25_i2s_${label}" -source $source_clock -edges $edges $phase
    create_generated_clock -name "de25_i2s_${label}_output" -master_clock "de25_i2s_${label}" \
        -source $divided_clock -divide_by 1 $target
}

set i2s_data [get_ports {HDMI_I2S}]
set i2s_launch [get_registers {fes_audio_inst|audio|serializer|sdata}]
if {[get_collection_size $i2s_data] != 1 || [get_collection_size $i2s_launch] != 1} {
    error "DE25 SST-1 I2S data endpoints changed"
}
set_output_delay -clock de25_i2s_bit_clock_output -max 2.000 $i2s_data
set_output_delay -clock de25_i2s_bit_clock_output -min -2.000 $i2s_data
set_false_path -hold -from $i2s_launch -to $i2s_data

set i2s_lock [get_registers {fes_machine_pll|machine_pll|tennm_ph2_iopll~pll_ctrl_reg}]
if {[get_collection_size $i2s_lock] != 1} {
    error "DE25 SST-1 I2S lock gate changed"
}
set_false_path -from $i2s_lock -to $i2s_data

# Board SDRAM, same fixed CAS3 aperture as managed ramtest sdram100c3.
set ram_source [get_pins "${base}|ram_pll|fes_tmu_pll|tennm_ph2_iopll|out_clk\[0\]"]
set sdram_outputs [get_ports {DRAM_ADDR[*] DRAM_BA[*] DRAM_CS_n[*] DRAM_CKE DRAM_RAS_n DRAM_CAS_n DRAM_WE_n
    DRAM_LDQM DRAM_UDQM DRAM_DQ[*]}]
set sdram_data [get_ports {DRAM_DQ[*]}]
set sdram_capture [get_registers "${base}|sdram|phy|dq_capture\[*\]"]
if {[get_collection_size $ram_source] != 1 || [get_collection_size $sdram_outputs] != 39 ||
    [get_collection_size $sdram_data] != 16 || [get_collection_size $sdram_capture] != 16} {
    error "DE25 SST-1 board SDRAM endpoints changed"
}
create_generated_clock -name DRAM_CLK -source $ram_source -invert [get_ports {DRAM_CLK}]
set_output_delay -clock DRAM_CLK -max 1.500 $sdram_outputs
set_output_delay -clock DRAM_CLK -min -1.000 $sdram_outputs
set_input_delay -clock DRAM_CLK -max 5.500 $sdram_data
set_input_delay -clock DRAM_CLK -min 2.500 $sdram_data
# Capture 15.583 ns after launch. Hold checks the next word at that same edge.
set_multicycle_path -setup -end 2 -from [get_clocks DRAM_CLK] -to $sdram_capture
set_multicycle_path -hold -end 0 -from [get_clocks DRAM_CLK] -to $sdram_capture
