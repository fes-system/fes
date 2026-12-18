# Stage B2 pc286_system 100 MHz <-> 74.25 MHz CDC constraints inside slot_inst
set base {slot_inst}

set launches [get_registers "${base}|system|reset"]
set first_d [get_pins -compatibility_mode -nocase "${base}|system|pixel_reset_sync[0]|d"]
if {[get_collection_size $launches] != 1 || [get_collection_size $first_d] != 1} {
    error "Stage B2 PC286 pixel reset synchronizer endpoints changed"
}
set_false_path -from $launches -to $first_d

set pix_rst_d [get_pins -compatibility_mode -nowarn -nocase "${base}|system|timing_reset_sync[0]|d"]
if {[get_collection_size $pix_rst_d] == 1} {
    set_false_path -from [get_pins -compatibility_mode -nocase "${base}|pix_reset_n_q|q"] -to $pix_rst_d
}

foreach {label source head} {
    frame_sequence {system|frame_sequence[0]} {system|presenter_sequence_sync[0]}
    fetch_request {system|presenter_request_toggle} {system|presenter_request_sync[0]}
    fetch_loaded {system|presenter_loaded_flag} {system|presenter_loaded_sync[0]}
} {
    set launches [get_registers -nowarn [list "${base}|${source}" "${base}|${source}~DUPLICATE"]]
    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]
    if {[get_collection_size $launches] < 1 || [get_collection_size $launches] > 2 || [get_collection_size $first_d] != 1} {
        error "Stage B2 PC286 $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}

foreach {label sources sinks} {
    capture {system|frame_buffer[*] system|frame_width[*] system|frame_height[*]}
            {system|presenter_latest_buffer[*] system|presenter_latest_width[*] system|presenter_latest_height[*]}
    fetch {system|presenter_epoch[*] system|presenter_width[*] system|presenter_height[*] system|presenter_request_limit[*] system|presenter_shown_buffer[*]}
          {system|presenter_f_epoch[*] system|presenter_f_new_epoch system|presenter_f_width[*] system|presenter_f_height[*] system|presenter_f_limit[*] system|*present_buffer[*] system|presenter_f_buffer[*]}
    loaded {system|presenter_loaded_in[*] system|presenter_loaded_epoch_in[*]}
           {system|presenter_loaded[*] system|presenter_loaded_epoch[*]}
} {
    set patterns {}
    foreach name $sources {lappend patterns "${base}|${name}"}
    set launches [get_registers -nowarn $patterns]
    set patterns {}
    foreach name $sinks {lappend patterns "${base}|${name}"}
    set captures [get_registers -nowarn $patterns]
    if {[get_collection_size $launches] == 0 || [get_collection_size $captures] == 0} {
        error "Stage B2 PC286 held $label bundle endpoints changed"
    }
    set_net_delay -max 10.000 -from $launches -to $captures
    set_data_delay 10.000 -from $launches -to $captures
    set_max_skew 10.000 -from $launches -to $captures
    set_max_delay 10.000 -from $launches -to $captures
    set_min_delay 0.000 -from $launches -to $captures
}
