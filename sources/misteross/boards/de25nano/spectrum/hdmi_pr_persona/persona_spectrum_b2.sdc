# Stage B2 Spectrum PR persona 100 MHz <-> 74.25 MHz CDC constraints inside slot_inst
set base {slot_inst}

# Toggle-qualified frame-bank swap in spectrum_video (100 MHz clk <-> 74.25 MHz pixel_clk).
foreach {label source head second} {
    frame_ready {video|ready_toggle} {video|ready_meta} {video|ready_sync}
    frame_shown {video|ready_seen}   {video|shown_meta} {video|shown_arrived}
} {
    set launches [get_registers "${base}|${source}"]
    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]
    set next_stage [get_registers "${base}|${second}"]
    if {[get_collection_size $launches] != 1 ||
        [get_collection_size $first_d] != 1 || [get_collection_size $next_stage] != 1} {
        error "Stage B2 Spectrum $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}

# Held 2-bit bank codes remain stable behind their toggles (< 9.5 ns flight).
foreach {label source sink} {
    ready_bank {video|ready_code[*]} {video|shown_code[*]}
    shown_bank {video|shown_code[*]} {video|shown_code_sys[*]}
} {
    set launches [get_registers "${base}|${source}"]
    set captures [get_registers "${base}|${sink}"]
    if {[get_collection_size $launches] != 2 || [get_collection_size $captures] != 2} {
        error "Stage B2 Spectrum held $label bundle endpoints changed"
    }
    set_net_delay -max 9.500 -from $launches -to $captures
    set_data_delay 9.500 -from $launches -to $captures
    set_max_skew 9.500 -from $launches -to $captures
    set_max_delay 9.500 -from $launches -to $captures
    set_min_delay 0.000 -from $launches -to $captures
}
