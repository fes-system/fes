# Stage B2 Apple II PR persona 100 MHz -> 74.25 MHz CDC constraints inside slot_inst
set base {slot_inst}

# Four independent 2-FF soft-switch synchronizers in apple2_video (100 MHz clk -> 74.25 MHz pixel_clk).
foreach {label source head second} {
    video_text  {machine|video_text}  {video|mode_meta[0]} {video|mode_sync[0]}
    video_mixed {machine|video_mixed} {video|mode_meta[1]} {video|mode_sync[1]}
    video_page2 {machine|video_page2} {video|mode_meta[2]} {video|mode_sync[2]}
    video_hires {machine|video_hires} {video|mode_meta[3]} {video|mode_sync[3]}
} {
    set launches [get_registers "${base}|${source}"]
    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]
    set next_stage [get_registers "${base}|${second}"]
    if {[get_collection_size $launches] != 1 ||
        [get_collection_size $first_d] != 1 || [get_collection_size $next_stage] != 1} {
        error "Stage B2 Apple II $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}
