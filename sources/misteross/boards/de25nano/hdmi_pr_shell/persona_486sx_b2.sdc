# Stage B2 pc386_system (CPU-HDMI native capture, no fabric presenter) CDC constraints inside slot_inst
set base {slot_inst}

set pix_rst_d [get_pins -compatibility_mode -nowarn -nocase [list \
    "${base}|system|machine_timing_reset_sync[0]|d" \
    "${base}|system|timing_reset_sync[0]|d"]]
if {[get_collection_size $pix_rst_d] == 1} {
    set_false_path -from [get_pins -compatibility_mode -nocase "${base}|pix_reset_n_q|q"] -to $pix_rst_d
}
