# Stage B2 C64 PR persona 100 MHz <-> 74.25 MHz CDC constraints inside slot_inst
set base {slot_inst}

# Toggle/level synchronizers inside c64_frame_store (100 MHz clk <-> 74.25 MHz pixel_clk).
foreach {label source head second} {
    frame_request     {machine|vic|frame_store|publish_toggle} {machine|vic|frame_store|request_meta} {machine|vic|frame_store|request_sync}
    frame_acknowledge {machine|vic|frame_store|acknowledge}    {machine|vic|frame_store|ack_meta}     {machine|vic|frame_store|ack_sync}
    frame_reset       {machine|vic|frame_store|reset_source}   {machine|vic|frame_store|reset_meta}   {machine|vic|frame_store|reset_pixel}
} {
    set launches [get_registers "${base}|${source}"]
    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]
    set next_stage [get_registers "${base}|${second}"]
    if {[get_collection_size $launches] != 1 ||
        [get_collection_size $first_d] != 1 || [get_collection_size $next_stage] != 1} {
        error "Stage B2 C64 $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}

# Held 2-bit page code remains stable behind the publish/ack toggles (< 9.5 ns flight).
foreach {label source sink} {
    page_code {machine|vic|frame_store|published_code[*]} {machine|vic|frame_store|read_code[*]}
} {
    set launches [get_registers "${base}|${source}"]
    set captures [get_registers "${base}|${sink}"]
    if {[get_collection_size $launches] != 2 || [get_collection_size $captures] != 2} {
        error "Stage B2 C64 held $label bundle endpoints changed"
    }
    set_net_delay -max 9.500 -from $launches -to $captures
    set_data_delay 9.500 -from $launches -to $captures
    set_max_skew 9.500 -from $launches -to $captures
    set_max_delay 9.500 -from $launches -to $captures
    set_min_delay 0.000 -from $launches -to $captures
}
