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
    set_net_delay -max 10.000 -from $launches -to $captures
    set_data_delay 10.000 -from $launches -to $captures
    set_max_skew 10.000 -from $launches -to $captures
    set_max_delay 10.000 -from $launches -to $captures
    set_min_delay 0.000 -from $launches -to $captures
}

# STATUS_RING=0 (default after #316) omits pc386_status, letting synthesis sweep
# the debug pixel-count CDC; enforce all-or-nothing if any endpoint survives.
set counts_ask_l [get_registers -nowarn [list "${base}|system|pixel_counts_ask" "${base}|system|pixel_counts_ask~DUPLICATE"]]
set counts_ask_d [get_pins -compatibility_mode -nowarn -nocase "${base}|system|pixel_counts_ask_sync[0]|d"]
set counts_ans_l [get_registers -nowarn [list "${base}|system|pixel_counts_answer" "${base}|system|pixel_counts_answer~DUPLICATE"]]
set counts_ans_d [get_pins -compatibility_mode -nowarn -nocase "${base}|system|pixel_counts_answer_sync[0]|d"]
set counts_copy  [get_registers -nowarn "${base}|system|pixel_counts_copy[*]"]
set counts_snap  [get_registers -nowarn "${base}|system|pixel_counts_snapshot[*]"]
if {[get_collection_size $counts_ask_l] > 0 || [get_collection_size $counts_ask_d] > 0 ||
    [get_collection_size $counts_ans_l] > 0 || [get_collection_size $counts_ans_d] > 0 ||
    [get_collection_size $counts_copy] > 0 || [get_collection_size $counts_snap] > 0} {
    if {[get_collection_size $counts_ask_l] < 1 || [get_collection_size $counts_ask_l] > 2 || [get_collection_size $counts_ask_d] != 1} {
        error "Stage B2 486SX counts_ask synchronizer endpoints changed"
    }
    if {[get_collection_size $counts_ans_l] < 1 || [get_collection_size $counts_ans_l] > 2 || [get_collection_size $counts_ans_d] != 1} {
        error "Stage B2 486SX counts_answer synchronizer endpoints changed"
    }
    if {[get_collection_size $counts_copy] == 0 || [get_collection_size $counts_snap] == 0} {
        error "Stage B2 486SX held counts bundle endpoints changed"
    }
    set_false_path -from $counts_ask_l -to $counts_ask_d
    set_false_path -from $counts_ans_l -to $counts_ans_d
    set_net_delay -max $machine_bundle_max_ns -from $counts_copy -to $counts_snap
    set_data_delay $machine_bundle_max_ns -from $counts_copy -to $counts_snap
    set_max_skew $machine_bundle_max_ns -from $counts_copy -to $counts_snap
    set_max_delay $machine_bundle_max_ns -from $counts_copy -to $counts_snap
    set_min_delay 0.000 -from $counts_copy -to $counts_snap
}
