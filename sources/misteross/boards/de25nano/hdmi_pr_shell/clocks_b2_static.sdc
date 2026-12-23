# Stage B2 static shell CDC exception for fes_hdmi_pr_audio_mux (audio LRCLK -> 100 MHz clk_sys)
foreach {label source head} {
    audio_lrclk   {fes_audio_inst|audio|serializer|phase[7]} {pr_audio_mux_inst|audio_lrclk_sync[0]}
} {
    set launches [get_registers $source]
    set first_d [get_pins -compatibility_mode -nocase "${head}|d"]
    if {[get_collection_size $launches] != 1 || [get_collection_size $first_d] != 1} {
        error "Stage B2 static audio mux $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}

# Coherent PCM crossing (system_clk_100_internal <-> 12.288 MHz pr_audio_clk) and I2S outputs.
# fes_video_inst|fault -> fes_audio_inst|fault_sync[0] shares system_clk_100_internal and stays timed.
set audio_sample [get_registers {fes_audio_inst|audio|held_sample[*]}]
set audio_pcm [get_registers {fes_audio_inst|audio|pcm[*]}]
if {[get_collection_size $audio_sample] == 0 || [get_collection_size $audio_sample] > 32 ||
    [get_collection_size $audio_pcm] == 0 || [get_collection_size $audio_pcm] > 32} {
    error "Stage B2 static audio PCM bundle endpoints changed"
}
set_net_delay -max 10.000 -from $audio_sample -to $audio_pcm
set_data_delay 10.000 -from $audio_sample -to $audio_pcm
set_max_skew 10.000 -from $audio_sample -to $audio_pcm
set_max_delay 10.000 -from $audio_sample -to $audio_pcm
set_min_delay 0.000 -from $audio_sample -to $audio_pcm
foreach {label source head} {
    pcm_request {fes_audio_inst|audio|request} {fes_audio_inst|audio|request_meta}
    pcm_acknowledge {fes_audio_inst|audio|acknowledge} {fes_audio_inst|audio|ack_meta}
    pcm_mute {fes_audio_inst|mute} {fes_audio_inst|audio|hold_meta}
} {
    set launches [get_registers $source]
    set first_d [get_pins -compatibility_mode -nocase "${head}|d"]
    if {[get_collection_size $launches] != 1 || [get_collection_size $first_d] != 1} {
        error "Stage B2 static audio $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}
set audio_release [get_registers {fes_audio_inst|audio|lock_meta fes_audio_inst|audio|lock_sync}]
set audio_clear [get_pins -compatibility_mode -nocase -nowarn {fes_audio_inst|audio|lock_meta|aclr fes_audio_inst|audio|lock_meta|clrn fes_audio_inst|audio|lock_sync|aclr fes_audio_inst|audio|lock_sync|clrn}]
if {[get_collection_size $audio_release] != 2 || [get_collection_size $audio_clear] != 2} {
    error "Stage B2 static audio reset-release endpoints changed"
}
set_false_path -to $audio_clear

# Divided I2S bit/word clocks and ADV7513 data setup/hold (tASU >= 2 ns, tAHLD >= 2 ns).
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
        error "Stage B2 static I2S $label endpoints changed"
    }
    create_generated_clock -name "de25_i2s_${label}" -source $source_clock -edges $edges $phase
    create_generated_clock -name "de25_i2s_${label}_output" -master_clock "de25_i2s_${label}" \
        -source $divided_clock -divide_by 1 $target
}
set i2s_data [get_ports {HDMI_I2S}]
set i2s_launch [get_registers {fes_audio_inst|audio|serializer|sdata}]
if {[get_collection_size $i2s_data] != 1 || [get_collection_size $i2s_launch] != 1} {
    error "Stage B2 static I2S data endpoints changed"
}
set_output_delay -clock de25_i2s_bit_clock_output -max 2.000 $i2s_data
set_output_delay -clock de25_i2s_bit_clock_output -min -2.000 $i2s_data
set_false_path -hold -from $i2s_launch -to $i2s_data
set i2s_lock [get_registers {fes_machine_pll|machine_pll|tennm_ph2_iopll~pll_ctrl_reg}]
if {[get_collection_size $i2s_lock] != 1} {error "Stage B2 static I2S lock gate changed"}
set_false_path -from $i2s_lock -to $i2s_data

# Static PR-base hold guardband (#834):
# `root_b2.qdb` freezes the static `root_partition` at `pr_base_b2` final
# snapshot for reuse by every PR persona. Without extra hold margin during
# fitting, Quartus Router stops padding cross-PLL static transfers (such as
# `fes_de25_min_scanout` `video_clock -> pll_inst` and the I2S audio paths)
# at 0.000..0.004 ns slack, so a 1-2 ps Fast-corner shift under a dense PR
# persona (`persona_486sx_b2`) causes an unroutable frozen-static hold miss
# (Warning 23166). Ask `quartus_fit` alone for 40 ps of extra hold margin on
# these static clock crossings; `quartus_sta` sign-off checks the exact
# constraints above unchanged (same pattern as pc386-clocks.sdc / #422).
set static_video_clock [get_clocks {fes_video_inst|video_clock|iopll_0_outclk0}]
set static_sys_clock [get_clocks {pll_inst|iopll_0_outclk0}]
set static_audio_clock [get_clocks {fes_machine_pll|machine_pll_outclk1}]
set static_i2s_word_clock [get_clocks {de25_i2s_word_clock}]
if {[get_collection_size $static_video_clock] != 1 ||
    [get_collection_size $static_sys_clock] != 1 ||
    [get_collection_size $static_audio_clock] != 1 ||
    [get_collection_size $static_i2s_word_clock] != 1} {
    error "Stage B2 static hold-guardband clocks changed"
}
if {$::quartus(nameofexecutable) eq "quartus_fit"} {
    set_clock_uncertainty -hold -add -enable_same_physical_edge -from $static_video_clock -to $static_sys_clock 0.040
    set_clock_uncertainty -hold -add -enable_same_physical_edge -from $static_sys_clock -to $static_audio_clock 0.040
    set_clock_uncertainty -hold -add -enable_same_physical_edge -from $static_i2s_word_clock -to $static_audio_clock 0.040
}
