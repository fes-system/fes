# Stage B2 PC/XT PR persona 100 MHz <-> 74.25 MHz CDC constraints inside slot_inst
set base {slot_inst}

# Toggle/level synchronizers in pcxt_video_dynamic (100 MHz clk <-> 74.25 MHz pixel_clk).
foreach {label source head second} {
    frame_sent  {video|sent}           {video|sent_meta} {video|sent_sync}
    frame_ack   {video|received}       {video|ack_meta}  {video|ack_sync}
    video_hold  {video_hold_src}       {video|hold_meta} {video|hold_sync}
} {
    set launches [get_registers "${base}|${source}"]
    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]
    set next_stage [get_registers "${base}|${second}"]
    if {[get_collection_size $launches] != 1 ||
        [get_collection_size $first_d] != 1 || [get_collection_size $next_stage] != 1} {
        error "Stage B2 PC/XT $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}

# Held frame metadata (bank, mode, tint) crosses on adopt behind sent/sent_sync (< 9.5 ns flight).
foreach {label source sink} {
    frame_bank {video|published_bank[*]} {video|front[*] video|read_address_q[17] video|read_address_q[16]}
    frame_mode {video|published_mode[*]} {video|front_mode[*]}
    frame_tint {video|published_tint[*]} {video|front_tint[*]}
} {
    set launches [get_registers "${base}|${source}"]
    set sink_patterns {}
    foreach s $sink {
        lappend sink_patterns "${base}|${s}"
    }
    set captures [get_registers -nowarn $sink_patterns]
    if {[get_collection_size $launches] == 0 || [get_collection_size $captures] == 0} {
        error "Stage B2 PC/XT held $label bundle endpoints changed"
    }
    set_net_delay -max 9.500 -from $launches -to $captures
    set_data_delay 9.500 -from $launches -to $captures
    set_max_skew 9.500 -from $launches -to $captures
    set_max_delay 9.500 -from $launches -to $captures
    set_min_delay 0.000 -from $launches -to $captures
}
