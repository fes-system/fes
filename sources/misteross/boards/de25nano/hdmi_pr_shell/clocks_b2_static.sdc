# Stage B2 static shell CDC exceptions for fes_hdmi_pr_video_mux (100 MHz <-> 74.25 MHz)
foreach {label source head} {
    mux_pr_frozen {pr_video_mux_inst|pr_frozen_src} {pr_video_mux_inst|pr_frozen_pix_sync[0]}
    mux_pix_reset {pr_video_mux_inst|scanout_rst_src} {pr_video_mux_inst|pix_reset_sync[0]}
} {
    set launches [get_registers $source]
    set first_d [get_pins -compatibility_mode -nocase "${head}|d"]
    if {[get_collection_size $launches] != 1 || [get_collection_size $first_d] != 1} {
        error "Stage B2 static video mux $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}
