# Minimal DE25 scanout timing constraints (clk_sys 100 MHz + pixel_clk 74.25 MHz,
# direct M20K dual-clock pixel FIFO with zero Qsys Avalon CDC bridges).

foreach {port head} {HDMI_I2C_SDA hdmi_sda_sync HDMI_TX_INT hdmi_int_sync} {
    set hdmi_input [get_ports $port]
    set hdmi_input_name [format {fes_video_inst|%s[0]|d} $head]
    set hdmi_input_head [get_pins -compatibility_mode -nocase -nowarn $hdmi_input_name]
    if {[get_collection_size $hdmi_input] != 1 || [get_collection_size $hdmi_input_head] != 1} {
        error "DE25 HDMI input synchronizer ingress changed: $port"
    }
    set_false_path -from $hdmi_input -to $hdmi_input_head
}

# Retained pixel/config reset-bridge clear pins (no mm_ccb reset controllers exist here).
# Keep same-clock clk_sys controllers (rst_controller, rst_controller_002) timed.
set scanout_aclr [get_pins -compatibility_mode -nocase -nowarn {fes_video_inst|config_reset|sync_regs*|aclr soc_inst|rst_controller_001|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain[0]|aclr soc_inst|rst_controller_001|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain[1]|aclr}]
set scanout_clrn [get_pins -compatibility_mode -nocase -nowarn {fes_video_inst|config_reset|sync_regs*|clrn soc_inst|rst_controller_001|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain[0]|clrn soc_inst|rst_controller_001|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain[1]|clrn}]
if {[get_collection_size $scanout_aclr] > 0} {set_false_path -to $scanout_aclr}
if {[get_collection_size $scanout_clrn] > 0} {set_false_path -to $scanout_clrn}

set scanout_visible_clear [get_pins -compatibility_mode -nocase -nowarn {fes_video_inst|visible_sync*|aclr fes_video_inst|visible_sync*|clrn fes_video_inst|video_active|aclr fes_video_inst|video_active|clrn}]
if {[get_collection_size $scanout_visible_clear] != 0} {error "DE25 minimal scanout retained visibility must not have asynchronous clear pins"}

# Board visibility/HDMI-ready/retained protocol CDCs
set scanout_visible_source [get_registers {fes_video_inst|visible_request}]
set scanout_visible_head [get_pins -compatibility_mode -nocase -nowarn {fes_video_inst|visible_sync[0]|d}]
if {[get_collection_size $scanout_visible_source] != 1 || [get_collection_size $scanout_visible_head] != 1} {error "DE25 scanout visibility synchronizer ingress changed"}
set_false_path -from $scanout_visible_source -to $scanout_visible_head

set scanout_ready_source [get_registers {fes_video_inst|hdmi_ready_source}]
set scanout_ready_head [get_pins -compatibility_mode -nocase -nowarn {fes_video_inst|hdmi_ready_sync[0]|d}]
if {[get_collection_size $scanout_ready_source] != 1 || [get_collection_size $scanout_ready_head] != 1} {error "DE25 scanout HDMI-ready synchronizer ingress changed"}
set_false_path -from $scanout_ready_source -to $scanout_ready_head

foreach {name source head} {
    system_ack {fes_video_inst|system_ack} system_ack_sync
    pixel_ack {fes_video_inst|pixel_ack} pixel_ack_sync
    pixel_active {fes_video_inst|video_active} pixel_active_sync
    system_epoch {fes_video_inst|epoch} system_epoch_sync
    monitor_ready {fes_video_inst|monitor_ready_source} monitor_ready_sync
    visible_allow {fes_video_inst|visible_allow} allow_sync
    pixel_epoch {fes_video_inst|epoch} pixel_epoch_sync
    pixel_qualified {fes_video_inst|config_reset|sync_regs[1]} qualified_sync
} {
    set retained_source [get_registers $source]
    set retained_head [get_pins -compatibility_mode -nocase -nowarn [format {fes_video_inst|%s[0]|d} $head]]
    if {[get_collection_size $retained_source] != 1 || [get_collection_size $retained_head] != 1} {
        error "DE25 scanout retained crossing source/stage0 D changed: $name"
    }
    set_false_path -from $retained_source -to $retained_head
}

# Dual-clock fes_de25_min_scanout CDCs (100 MHz clk_sys <-> 74.25 MHz pixel_clk).
if {[info exists fes_de25_min_scanout_base]} {
    set min_base $fes_de25_min_scanout_base
} else {
    set min_base {soc_inst|subsys_periph|fes_scanout|fes_scanout}
}

# Quartus Router may clone CDC launch/capture FFs as foo~DUPLICATE[0-9]* for routability.
# Verify the logical register set equals $expected fail-closed while returning all physical
# copies so every replica inherits the same cross-clock constraints.
proc _min_scanout_logical_regs {base patterns expected err_msg} {
    set full_patterns {}
    foreach pat $patterns {
        lappend full_patterns "${base}|${pat}" "${base}|${pat}~DUPLICATE*"
    }
    set col [get_registers -nowarn $full_patterns]
    set logical_seen {}
    foreach_in_collection node $col {
        set name [get_node_info -name $node]
        regsub {~DUPLICATE[0-9]*$} $name {} logical
        if {[string first "~" $logical] >= 0} {
            error "${err_msg} (unexpected replica suffix: ${name})"
        }
        dict set logical_seen $logical 1
    }
    set logical_count [dict size $logical_seen]
    if {$logical_count != $expected} {
        error "${err_msg} (expected ${expected} logical regs, got $logical_count, physical [get_collection_size $col])"
    }
    return $col
}

# Gray-coded FIFO pointers: cut raw launch->stage0 setup/hold while bounding total skew/flight below 9.9 ns.
set min_gray_14 [get_registers -nowarn "${min_base}|wr_gray_sys\[13\]*"]
foreach {label src dst} {
    wr_gray {wr_gray_sys[*]} {wr_gray_sync0[*]}
    rd_gray {rd_gray_pix[*]} {rd_gray_sync0[*]}
} {
    if {[get_collection_size $min_gray_14] > 0} {
        set src_regs [_min_scanout_logical_regs $min_base [list $src] 14 "DE25 minimal scanout Gray pointer launch registers changed: $label"]
        set dst_regs [get_registers "${min_base}|${dst}"]
        set dst_pins [get_pins -compatibility_mode -nocase "${min_base}|${dst}|d"]
        if {[get_collection_size $dst_regs] != 14 || [get_collection_size $dst_pins] != 14} {
            error "DE25 minimal scanout Gray pointer sync0 registers changed: $label"
        }
        set_false_path -from $src_regs -to $dst_pins
        set_net_delay -max 6.000 -from $src_regs -to $dst_regs
        set_data_delay 6.000 -from $src_regs -to $dst_regs
        set_max_skew 6.000 -from $src_regs -to $dst_regs
    } else {
        set src_regs [_min_scanout_logical_regs $min_base [list $src] 13 "DE25 minimal scanout Gray pointer launch registers changed: $label"]
        set dst_regs [get_registers "${min_base}|${dst}"]
        set dst_pins [get_pins -compatibility_mode -nocase "${min_base}|${dst}|d"]
        if {[get_collection_size $dst_regs] != 13 || [get_collection_size $dst_pins] != 13} {
            error "DE25 minimal scanout Gray pointer sync0 registers changed: $label"
        }
        set_false_path -from $src_regs -to $dst_pins
        set_net_delay -max 8.000 -from $src_regs -to $dst_regs
        set_data_delay 8.000 -from $src_regs -to $dst_regs
        set_max_skew 8.000 -from $src_regs -to $dst_regs
    }
}

# Single-bit level & toggle synchronizer stage-0 D inputs
foreach {label src dst_pin dst_next} {
    stop_now       {stop_now_sys}             {stop_now_sync[0]|d}       {stop_now_sync[1]}
    drain_req      {drain_req_toggle_sys}     {drain_req_sync[0]|d}      {drain_req_sync[1]}
    frame_arm      {frame_arm_toggle_sys}     {frame_arm_sync[0]|d}      {frame_arm_sync[1]}
    display_ready  {display_ready_src_pix}    {display_ready_sync[0]|d}  {display_ready_sync[1]}
    stream_ready   {stream_ready_src_pix}     {stream_ready_sync[0]|d}   {stream_ready_sync[1]}
    vblank_pref    {vblank_prefetch_pix}      {vblank_pref_sync[0]|d}    {vblank_pref_sync[1]}
    frame_started  {frame_started_toggle_pix} {frame_started_sync[0]|d}  {frame_started_sync[1]}
    frame_end      {frame_end_toggle_pix}     {frame_end_sync[0]|d}      {frame_end_sync[1]}
    drain_ack      {drain_ack_toggle_pix}     {drain_ack_sync[0]|d}      {drain_ack_sync[1]}
    mode_request   {mode_50_sys}              {mode_50_sync[0]|d}        {mode_50_sync[1]}
    mode_active    {mode_50_pix}              {mode_active_sync[0]|d}    {mode_active_sync[1]}
} {
    set sreg [_min_scanout_logical_regs $min_base [list $src] 1 "DE25 minimal scanout single-bit CDC launch changed: $label"]
    set dpin [get_pins -compatibility_mode -nocase "${min_base}|${dst_pin}"]
    set dnext [get_registers "${min_base}|${dst_next}"]
    if {[get_collection_size $dpin] != 1 || [get_collection_size $dnext] != 1} {
        error "DE25 minimal scanout single-bit CDC sync changed: $label"
    }
    set_false_path -from $sreg -to $dpin
}

# Optional ENABLE_1080P=1 single-bit mode crossings: absent when ENABLE_1080P=0, exact 1->1 when enabled.
set mode_1080p_src [get_registers -nowarn [list "${min_base}|g_mode_1080p.mode_1080p_sys*" "${min_base}|g_mode_1080p|mode_1080p_sys*"]]
set mode_1080p_pix_src [get_registers -nowarn [list "${min_base}|g_mode_1080p.mode_1080p_pix*" "${min_base}|g_mode_1080p|mode_1080p_pix*"]]
if {[get_collection_size $mode_1080p_src] != 0 || [get_collection_size $mode_1080p_pix_src] != 0} {
    foreach {label src_pats dst_pins_pats dst_next_pats} {
        mode_1080p_req {g_mode_1080p.mode_1080p_sys g_mode_1080p|mode_1080p_sys}
            {g_mode_1080p.mode_1080p_sync[0]|d g_mode_1080p|mode_1080p_sync[0]|d}
            {g_mode_1080p.mode_1080p_sync[1] g_mode_1080p|mode_1080p_sync[1]}
        mode_1080p_act {g_mode_1080p.mode_1080p_pix g_mode_1080p|mode_1080p_pix}
            {g_mode_1080p.mode_1080p_active_sync[0]|d g_mode_1080p|mode_1080p_active_sync[0]|d}
            {g_mode_1080p.mode_1080p_active_sync[1] g_mode_1080p|mode_1080p_active_sync[1]}
    } {
        set sreg [_min_scanout_logical_regs $min_base $src_pats 1 "DE25 minimal scanout single-bit CDC launch changed: $label"]
        set dpin_list {}
        set dnext_list {}
        foreach p $dst_pins_pats { lappend dpin_list "${min_base}|${p}" }
        foreach p $dst_next_pats { lappend dnext_list "${min_base}|${p}" }
        set dpin [get_pins -compatibility_mode -nocase -nowarn $dpin_list]
        set dnext [get_registers -nowarn $dnext_list]
        if {[get_collection_size $dpin] != 1 || [get_collection_size $dnext] != 1} {
            error "DE25 minimal scanout single-bit CDC sync changed: $label"
        }
        set_false_path -from $sreg -to $dpin
    }
}

# Held multi-cycle CDC payloads sampled >= 2 destination clocks after toggle edge
foreach {label src dst expected} {
    arm_crop       {arm_crop_sys} {armed_crop_pix} 1
    frame_start_ok {frame_started_ok_pix} {frame_started_ok_cap} 1
    frame_end_meta {frame_underflow_pix fault_h_pix[*] fault_v_pix[*] fault_lane_pix[*]}
        {frame_underflow_cap fault_h_cap[*] fault_v_cap[*] fault_lane_cap[*]} 24
} {
    set launches [_min_scanout_logical_regs $min_base $src $expected "DE25 minimal scanout held $label bundle launch endpoints changed"]
    set captures [_min_scanout_logical_regs $min_base $dst $expected "DE25 minimal scanout held $label bundle capture endpoints changed"]
    if {[get_collection_size $mode_1080p_src] != 0 || [get_collection_size $mode_1080p_pix_src] != 0} {
        set_net_delay -max 6.500 -from $launches -to $captures
        set_data_delay 6.500 -from $launches -to $captures
        set_max_skew 6.500 -from $launches -to $captures
        set_max_delay 6.500 -from $launches -to $captures
        set_min_delay 0.000 -from $launches -to $captures
    } else {
        set_net_delay -max 9.500 -from $launches -to $captures
        set_data_delay 9.500 -from $launches -to $captures
        set_max_skew 9.500 -from $launches -to $captures
        set_max_delay 9.500 -from $launches -to $captures
        set_min_delay 0.000 -from $launches -to $captures
    }
}

# Optional COMPLETE_FRAME_ACK=1 crossing: absent when COMPLETE_FRAME_ACK=0, exact 1->1 when enabled.
set complete_ack_src [get_registers -nowarn "${min_base}|g_complete_frame_ack|frame_complete_ok_pix*"]
set complete_ack_dst [get_registers -nowarn "${min_base}|g_complete_frame_ack|frame_complete_ok_cap*"]
if {[get_collection_size $complete_ack_src] != 0 || [get_collection_size $complete_ack_dst] != 0} {
    set launches [_min_scanout_logical_regs $min_base {g_complete_frame_ack|frame_complete_ok_pix} 1 "DE25 minimal scanout held frame_complete_ok launch endpoints changed"]
    set captures [_min_scanout_logical_regs $min_base {g_complete_frame_ack|frame_complete_ok_cap} 1 "DE25 minimal scanout held frame_complete_ok capture endpoints changed"]
    if {[get_collection_size $mode_1080p_src] != 0 || [get_collection_size $mode_1080p_pix_src] != 0} {
        set_net_delay -max 6.500 -from $launches -to $captures
        set_data_delay 6.500 -from $launches -to $captures
        set_max_skew 6.500 -from $launches -to $captures
        set_max_delay 6.500 -from $launches -to $captures
        set_min_delay 0.000 -from $launches -to $captures
    } else {
        set_net_delay -max 9.500 -from $launches -to $captures
        set_data_delay 9.500 -from $launches -to $captures
        set_max_skew 9.500 -from $launches -to $captures
        set_max_delay 9.500 -from $launches -to $captures
        set_min_delay 0.000 -from $launches -to $captures
    }
}

# Analog Devices ADV7513 output timing
set hdmi_clk_1080p_source [get_pins -nowarn {fes_video_inst|video_clock|iopll_0|tennm_ph2_iopll|out_clk[1]}]
if {[get_collection_size $hdmi_clk_1080p_source] == 1} {
    create_generated_clock -name HDMI_TX_CLK -source $hdmi_clk_1080p_source \
        -master_clock {fes_video_inst|video_clock|iopll_0_outclk1} -divide_by 1 [get_ports {HDMI_TX_CLK}]
} else {
    set hdmi_pixel_clock_source [get_pins {fes_video_inst|video_clock|iopll_0|tennm_ph2_iopll|out_clk[0]}]
    if {[get_collection_size $hdmi_pixel_clock_source] != 1} {error "DE25 HDMI pixel clock source changed"}
    create_generated_clock -name HDMI_TX_CLK -source $hdmi_pixel_clock_source \
        -master_clock {fes_video_inst|video_clock|iopll_0_outclk0} -divide_by 1 -invert [get_ports {HDMI_TX_CLK}]
}
set hdmi_video_ports [get_ports {HDMI_TX_D[*] HDMI_TX_DE HDMI_TX_HS HDMI_TX_VS}]
set_output_delay -clock HDMI_TX_CLK -max 1.800 $hdmi_video_ports
set_output_delay -clock HDMI_TX_CLK -min -1.300 $hdmi_video_ports

set hdmi_output_release [get_pins -compatibility_mode -nocase -nowarn {fes_video_inst|output_release[*]|aclr fes_video_inst|output_release[*]|clrn}]
if {[get_collection_size $hdmi_output_release] != 2} {error "DE25 HDMI requires two output-reset ingress pins"}
set_false_path -to $hdmi_output_release
