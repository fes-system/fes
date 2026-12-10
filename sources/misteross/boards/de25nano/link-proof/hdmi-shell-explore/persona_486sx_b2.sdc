# Stage B2 pc386_system 100 MHz <-> 74.25 MHz CDC constraints inside slot_inst
set base {slot_inst}
set machine_bundle_max_ns 9.999

set launches [get_registers "${base}|system|reset"]
set first_d [get_pins -compatibility_mode -nocase "${base}|system|machine_pixel_reset_sync[0]|d"]
if {[get_collection_size $launches] != 1 || [get_collection_size $first_d] != 1} {
    error "Stage B2 486SX pixel reset synchronizer endpoints changed"
}
set_false_path -from $launches -to $first_d

foreach {label source head} {
    frame_sequence {system|machine_frame_sequence[0]} {system|machine_presenter_sequence_sync[0]}
    fetch_request {system|machine_presenter_request_toggle} {system|machine_presenter_request_sync[0]}
    fetch_loaded {system|machine_presenter_loaded_flag} {system|machine_presenter_loaded_sync[0]}
    counts_ask {system|pixel_counts_ask} {system|pixel_counts_ask_sync[0]}
    counts_answer {system|pixel_counts_answer} {system|pixel_counts_answer_sync[0]}
} {
    set launches [get_registers -nowarn [list "${base}|${source}" "${base}|${source}~DUPLICATE"]]
    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]
    if {[get_collection_size $launches] < 1 || [get_collection_size $launches] > 2 || [get_collection_size $first_d] != 1} {
        error "Stage B2 486SX $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}

foreach {label sources sinks} {
    capture {system|frame_buffer[*] system|frame_width[*] system|frame_height[*]}
            {system|machine_presenter_latest_buffer[*] system|machine_presenter_latest_width[*] system|machine_presenter_latest_height[*]}
    fetch {system|machine_presenter_epoch[*] system|machine_presenter_width[*] system|machine_presenter_height[*] system|machine_presenter_request_limit[*] system|machine_presenter_shown_buffer[*]}
          {system|machine_presenter_f_epoch[*] system|machine_presenter_f_new_epoch system|machine_presenter_f_width[*] system|machine_presenter_f_height[*] system|machine_presenter_f_limit[*] system|machine_present_buffer[*] system|machine_presenter_f_buffer[*]}
    loaded {system|machine_presenter_loaded_in[*] system|machine_presenter_loaded_epoch_in[*]}
           {system|machine_presenter_loaded[*] system|machine_presenter_loaded_epoch[*]}
    counts {system|pixel_counts_copy[*]} {system|pixel_counts_snapshot[*]}
} {
    set patterns {}
    foreach name $sources {lappend patterns "${base}|${name}"}
    set launches [get_registers -nowarn $patterns]
    set patterns {}
    foreach name $sinks {lappend patterns "${base}|${name}"}
    set captures [get_registers -nowarn $patterns]
    if {[get_collection_size $launches] == 0 || [get_collection_size $captures] == 0} {
        error "Stage B2 486SX held $label bundle endpoints changed"
    }
    set bundle_max_ns [expr {$label eq "counts" ? $machine_bundle_max_ns : 10.000}]
    set_net_delay -max $bundle_max_ns -from $launches -to $captures
    set_data_delay $bundle_max_ns -from $launches -to $captures
    set_max_skew $bundle_max_ns -from $launches -to $captures
    set_max_delay $bundle_max_ns -from $launches -to $captures
    set_min_delay 0.000 -from $launches -to $captures
}
