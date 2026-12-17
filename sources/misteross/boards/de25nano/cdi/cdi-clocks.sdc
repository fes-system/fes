# The CD-i 490 on clk_sys minimal scanout + HPS DDR raw FVC1 capture.
# One PLL on CLOCK1_50 makes the machine clock (30 MHz), the audio master
# clock (12.289 MHz), the SDRAM controller's clock (90 MHz, rising edges on the
# machine clock's) and its read-capture clock; the PLL IP declares them all.
# The machine and SDRAM clocks are one synchronous system: cdi_memory's
# crossing between them is timed as it is, a memory clock to each path. No
# clock group is cut, so every crossing between machine_clk, clk_sys,
# pixel_clk and the audio clock is bounded explicitly here or in clocks.sdc
# (clocks_min.sdc).
set fes_de25_min_scanout_base {soc_inst|subsys_periph|fes_scanout|fes_scanout|display|memory}
source [file join [file dirname [info script]] clocks.sdc]
unset fes_de25_min_scanout_base
set base {soc_inst|subsys_periph|fes_scanout|fes_scanout}

# Explicit launch registers and first-stage D pins. Interstage paths and all
# downstream logic retain their ordinary receiving-clock setup/hold checks.
foreach {label source expected head second} {
    readiness {video_ready_source} 1
        {transport|video_ready_sync[0]} {transport|video_ready_sync[1]}
    execution {core|gp_mailbox|exec_reset} 1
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
    hdmi_vsync {display|memory|hdmi_vsync_toggle} 1
        {hdmi_vsync_sync[0]} {hdmi_vsync_sync[1]}
    hdmi_line16 {display|memory|hdmi_line16_toggle} 1
        {hdmi_line16_sync[0]} {hdmi_line16_sync[1]}
    cpu_hdmi_owns {cpu_hdmi_owns_scanout} 1
        {cpu_hdmi_owns_sync[0]} {cpu_hdmi_owns_sync[1]}
    cpu_hdmi_crop {cpu_hdmi_crop_960} 1
        {cpu_hdmi_crop_sync[0]} {cpu_hdmi_crop_sync[1]}
} {
    set launches [get_registers "${base}|${source}"]
    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]
    set next_stage [get_registers "${base}|${second}"]
    if {[get_collection_size $launches] != $expected ||
        [get_collection_size $first_d] != 1 || [get_collection_size $next_stage] != 1} {
        error "DE25 CD-i $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}

set machine_clock [get_clocks -nowarn {fes_machine_pll|machine_pll_outclk0}]
if {[get_collection_size $machine_clock] != 1} {
    error "DE25 CD-i machine clock is missing or ambiguous"
}
set machine_period [get_clock_info -period $machine_clock]
set machine_bundle_max_ns [format %.3f [expr {min(10.0, (floor($machine_period * 1000.0) - 1.0) / 1000.0)}]]

# Held bundles between clk_sys (100 MHz) and machine_clk (30 MHz).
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
        error "DE25 CD-i held $label bundle endpoints changed"
    }
    set_net_delay -max $machine_bundle_max_ns -from $launches -to $captures
    set_data_delay $machine_bundle_max_ns -from $launches -to $captures
    set_max_skew $machine_bundle_max_ns -from $launches -to $captures
    set_max_delay $machine_bundle_max_ns -from $launches -to $captures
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
        error "DE25 CD-i held $label bundle endpoints changed"
    }
    set_net_delay -max $machine_bundle_max_ns -from $launches -to $captures
    set_data_delay $machine_bundle_max_ns -from $launches -to $captures
    set_max_skew $machine_bundle_max_ns -from $launches -to $captures
    set_max_delay $machine_bundle_max_ns -from $launches -to $captures
    set_min_delay 0.000 -from $launches -to $captures
}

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
        error "DE25 CD-i $label synchronizer endpoints changed"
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
        error "DE25 CD-i held $label bundle endpoints changed"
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
    error "DE25 CD-i PCM bundle endpoints changed"
}
set_net_delay -max 10.000 -from $audio_sample -to $audio_pcm
set_data_delay 10.000 -from $audio_sample -to $audio_pcm
set_max_skew 10.000 -from $audio_sample -to $audio_pcm
set_max_delay 10.000 -from $audio_sample -to $audio_pcm
set_min_delay 0.000 -from $audio_sample -to $audio_pcm
foreach {label source head} {
    pcm_request {fes_audio_inst|audio|request} {fes_audio_inst|audio|request_meta}
    pcm_acknowledge {fes_audio_inst|audio|acknowledge} {fes_audio_inst|audio|ack_meta}
} {
    set launches [get_registers $source]
    set first_d [get_pins -compatibility_mode -nocase "${head}|d"]
    if {[get_collection_size $launches] != 1 || [get_collection_size $first_d] != 1} {
        error "DE25 CD-i $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}

foreach {label source head} {
    scanout_fault {fes_video_inst|fault} {fes_audio_inst|fault_sync[0]}
    pcm_mute {fes_audio_inst|mute} {fes_audio_inst|audio|hold_meta}
} {
    set launches [get_registers $source]
    set first_d [get_pins -compatibility_mode -nocase "${head}|d"]
    if {[get_collection_size $launches] != 1 || [get_collection_size $first_d] != 1} {
        error "DE25 CD-i $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}

set audio_release [get_registers {fes_audio_inst|audio|lock_meta fes_audio_inst|audio|lock_sync}]
set audio_clear [get_pins -compatibility_mode -nocase -nowarn {fes_audio_inst|audio|lock_meta|aclr fes_audio_inst|audio|lock_meta|clrn fes_audio_inst|audio|lock_sync|aclr fes_audio_inst|audio|lock_sync|clrn}]
if {[get_collection_size $audio_release] != 2 || [get_collection_size $audio_clear] != 2} {
    error "DE25 CD-i audio reset-release endpoints changed"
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
        error "DE25 CD-i I2S $label endpoints changed"
    }
    create_generated_clock -name "de25_i2s_${label}" -source $source_clock -edges $edges $phase
    create_generated_clock -name "de25_i2s_${label}_output" -master_clock "de25_i2s_${label}" \
        -source $divided_clock -divide_by 1 $target
}

set i2s_data [get_ports {HDMI_I2S}]
set i2s_launch [get_registers {fes_audio_inst|audio|serializer|sdata}]
if {[get_collection_size $i2s_data] != 1 || [get_collection_size $i2s_launch] != 1} {
    error "DE25 CD-i I2S data endpoints changed"
}
set_output_delay -clock de25_i2s_bit_clock_output -max 2.000 $i2s_data
set_output_delay -clock de25_i2s_bit_clock_output -min -2.000 $i2s_data
set_false_path -hold -from $i2s_launch -to $i2s_data

set i2s_lock [get_registers {fes_machine_pll|machine_pll|tennm_ph2_iopll~pll_ctrl_reg}]
if {[get_collection_size $i2s_lock] != 1} {error "DE25 CD-i I2S lock gate changed"}
set_false_path -from $i2s_lock -to $i2s_data

# The SDRAM clock pin is the controller's clock (PLL output 2) inverted.
set sdram_clock_source [get_pins {fes_machine_pll|machine_pll|tennm_ph2_iopll|out_clk[2]}]
if {[get_collection_size $sdram_clock_source] != 1} {error "DE25 CD-i SDRAM clock source changed"}
create_generated_clock -name DRAM_CLK -source $sdram_clock_source -invert [get_ports {DRAM_CLK}]

set sdram_outputs [get_ports {DRAM_ADDR[*] DRAM_BA[*] DRAM_CS_n[*] DRAM_CKE DRAM_RAS_n DRAM_CAS_n DRAM_WE_n
    DRAM_LDQM DRAM_UDQM DRAM_DQ[*]}]
set sdram_data [get_ports {DRAM_DQ[*]}]
if {[get_collection_size $sdram_outputs] != 39 || [get_collection_size $sdram_data] != 16} {
    error "DE25 CD-i SDRAM pins changed"
}
set_output_delay -clock DRAM_CLK -max 2.000 $sdram_outputs
set_output_delay -clock DRAM_CLK -min -1.000 $sdram_outputs
# ISSI IS42/45VM16320G Rev. 0A, Table 11, the de25-board composite of the -5,
# -6 and -75 grades: at CAS latency 3, access time tAC <= 6.000 ns and
# data-out hold tOH >= 2.100 ns, against the DRAM_CLK edge that launches the word.
set_input_delay -clock DRAM_CLK -max 6.000 $sdram_data
set_input_delay -clock DRAM_CLK -min 2.100 $sdram_data
# The capture clock (PLL output 3, 10.008 ns after the controller's clock)
# samples the word 15.564 ns after the DRAM_CLK edge that launches it, the
# second capture edge after that DRAM_CLK edge: setup is checked there (a
# setup multicycle of 2), hold against the next DRAM_CLK edge's word (0).
# 15.564 ns is the nearest the PLL places to the 100 MHz CAS-3 row's sample
# time, 15.583 ns; it is not yet set for 90 MHz by a check fit.
set sdram_capture [get_registers "${base}|core|sdram|dq_capture\[*\]"]
if {[get_collection_size $sdram_capture] != 16} {error "DE25 CD-i SDRAM capture registers changed"}
set_multicycle_path -setup -end 2 -from [get_clocks DRAM_CLK] -to $sdram_capture
set_multicycle_path -hold -end 0 -from [get_clocks DRAM_CLK] -to $sdram_capture
